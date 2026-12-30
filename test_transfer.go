package main

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

func problemBodyLimit(pattern string) int64 {
	switch pattern {
	case "POST /api/admin/jplag/upload":
		return 513 << 20
	case "POST /api/admin/problems/import":
		return packageUploadLimit
	case "POST /api/admin/testdata/preview", "PUT /api/admin/problems/{id}/testdata":
		return testZipLimit
	}
	return 16 << 20
}

func (q *request) persistProblem(p *problem) (any, error) {
	create := q.Method == "POST"
	if !create && p.ID != q.PathValue("id") {
		return nil, bad("不能修改编号")
	}
	var current *testManifest
	var old string
	plan := p.TestData
	if plan != nil && p.Tests != nil {
		return nil, bad("请只提供一种测试数据来源")
	}
	if !create {
		saved, err := q.problem(p.ID, true)
		if err != nil {
			return nil, err
		}
		current = saved.TestData
		old = encode(current)
		if plan != nil && plan.Version != current.Version {
			return nil, problemError{409, "测试数据已更新，请刷新后重试"}
		}
		if plan == nil && p.Tests == nil {
			p.TestData = current
		}
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	p.Uploader = q.user.Username
	if !create && p.Tests == nil && (plan == nil || slices.Equal(plan.Pairs, current.Pairs)) {
		args := p.args()
		return nil, q.saveWithImages(p, "UPDATE problems SET title=?,difficulty=?,tags=?,source=?,public=?,statement=?,checker=?,updated=unixepoch() WHERE id=?", append(args[1:7:7], args[8], p.ID)...)
	}
	b, err := q.newBatch(p.ID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			b.discard()
		}
	}()
	if p.Tests != nil {
		err = b.inline(p.Tests)
	} else {
		err = q.compose(b, plan, current)
	}
	if err != nil {
		return nil, err
	}
	p.TestData = &b.manifest
	args := p.args()
	if create {
		err = q.saveWithImages(p, insertProblem, args...)
		return object{"id": p.ID}, err
	}
	err = q.saveWithImages(p, "UPDATE problems SET title=?,difficulty=?,tags=?,source=?,public=?,statement=?,tests=?,checker=?,updated=unixepoch() WHERE id=? AND tests=?", append(args[1:9], p.ID, old)...)
	if err == missing {
		err = problemError{409, "测试数据已更新，请刷新后重试"}
	}
	return nil, err
}

// ZIP readers need random access. Spool only the compressed stream to a private
// temporary file, then consume each member through a bounded reader.
func (a *app) withArchive(r io.Reader, limit int64, fn func(*zip.Reader) error) error {
	f, err := os.CreateTemp(a.testRoot, "upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if err != nil || n > limit {
		return bad("ZIP 上传中断或超过限制")
	}
	z, err := zip.NewReader(f, n)
	if err != nil {
		return bad("ZIP 格式无效")
	}
	return fn(z)
}

func (b *testBatch) extract(z *zip.Reader, order []string) error {
	if len(z.File) > 400 {
		return bad("测试数据不能超过 200 组")
	}
	for _, f := range z.File {
		if !f.Mode().IsRegular() || f.UncompressedSize64 > testFileLimit {
			return bad("测试文件类型无效或超过 16 MiB")
		}
		r, err := f.Open()
		if err != nil {
			return bad("ZIP 文件不可读")
		}
		err = b.add(f.Name, r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return b.finish(order)
}

func (q *request) receive(b *testBatch) error {
	if !strings.HasPrefix(q.Header.Get("Content-Type"), "multipart/form-data") {
		return q.withArchive(q.Body, testZipLimit, func(z *zip.Reader) error { return b.extract(z, nil) })
	}
	mr, err := q.MultipartReader()
	if err != nil {
		return bad("上传格式无效")
	}
	for {
		part, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return bad("上传中断")
		}
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			return bad("文件名无效")
		}
		if err = b.add(params["filename"], part); err != nil {
			return err
		}
	}
	return b.finish(nil)
}

func replaceCases(q *request) (any, error) {
	draft := q.Method == "POST"
	id := q.PathValue("id")
	var b *testBatch
	var err error
	if draft {
		token := rand.Text()
		dir := q.draftDir(q.user.ID, token)
		parent := filepath.Dir(dir)
		entries, _ := os.ReadDir(parent)
		for _, e := range entries {
			if info, statErr := e.Info(); statErr == nil && e.IsDir() && testToken.MatchString(e.Name()) && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.RemoveAll(filepath.Join(parent, e.Name()))
			}
		}
		b, err = newTestBatch(dir)
	} else {
		if _, err = q.problem(id, true); err != nil {
			return nil, err
		}
		b, err = q.newBatch(id)
	}
	if err != nil {
		return nil, err
	}
	if err = q.receive(b); err != nil {
		b.discard()
		return nil, err
	}
	if draft {
		for i := range b.manifest.Pairs {
			b.manifest.Pairs[i].Draft = b.manifest.Version
		}
		return b.manifest.Pairs, nil
	}
	err = changed(q.db.Exec("UPDATE problems SET tests=?,updated=unixepoch() WHERE id=?", encode(b.manifest), id))
	if err != nil {
		b.discard()
	}
	return object{"count": len(b.manifest.Pairs)}, err
}

type zipStream struct {
	name  string
	write func(*zip.Writer) error
}

func (s zipStream) send(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote(s.name))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	z := zip.NewWriter(w)
	err := s.write(z)
	if err == nil {
		err = z.Close()
	}
	if err != nil {
		log.Printf("stream %s: %v", s.name, err)
		panic(http.ErrAbortHandler)
	}
}

func (a *app) writePairs(z *zip.Writer, id string, m *testManifest) error {
	for _, p := range m.Pairs {
		for _, ext := range []string{".in", ".out"} {
			size, hash := p.Input, p.InHash
			if ext == ".out" {
				size, hash = p.Output, p.OutHash
			}
			name := p.Name + ext
			w, err := z.Create(name)
			if err != nil {
				return err
			}
			f, err := os.Open(filepath.Join(a.testDir(id, m.Version), name))
			if err != nil {
				return err
			}
			h := sha256.New()
			n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(f, size+1))
			f.Close()
			if err != nil || n != size || hex.EncodeToString(h.Sum(nil)) != hash {
				return fmt.Errorf("%s: failed to export %s", id, name)
			}
		}
	}
	return nil
}

func downloadCases(q *request) (any, error) {
	p, err := q.problem(q.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if version := q.param("version"); version != "" && version != p.TestData.Version {
		return nil, problemError{409, "测试数据已更新，请刷新"}
	}
	name := p.ID + ".zip"
	if raw := q.param("case"); raw != "" {
		i, err := strconv.Atoi(raw)
		if err != nil || i < 1 || i > len(p.TestData.Pairs) {
			return nil, missing
		}
		p.TestData.Pairs = p.TestData.Pairs[i-1 : i]
		name = fmt.Sprintf("%s-testdata-%d.zip", p.ID, i)
	}
	return zipStream{name, func(z *zip.Writer) error { return q.writePairs(z, p.ID, p.TestData) }}, nil
}

func packageTests(i int) string { return fmt.Sprintf("testdata/%d.zip", i+1) }

type testImport struct {
	*app
	batches []*testBatch
	total   int64
}

func (t *testImport) cleanup() {
	for _, b := range t.batches {
		b.discard()
	}
}

func (t *testImport) prepare(p *problem, entry *zip.File) error {
	if !problemPattern.MatchString(p.ID) {
		return bad("题目编号无效")
	}
	b, err := t.newBatch(p.ID)
	if err != nil {
		return err
	}
	t.batches = append(t.batches, b)
	if entry == nil {
		err = b.inline(p.Tests)
	} else {
		if entry.UncompressedSize64 > testZipLimit {
			return bad("测试数据 ZIP 过大")
		}
		r, e := entry.Open()
		if e != nil {
			return bad("无法读取测试数据 ZIP")
		}
		defer r.Close()
		var order []string
		if p.TestData != nil {
			for _, pair := range p.TestData.Pairs {
				order = append(order, pair.Name)
			}
		}
		err = t.withArchive(r, testZipLimit, func(z *zip.Reader) error { return b.extract(z, order) })
	}
	if err != nil {
		return err
	}
	if p.TestData != nil && !slices.Equal(b.manifest.Pairs, p.TestData.Pairs) {
		return bad("题包测试文件摘要不符")
	}
	t.total += b.total
	if t.total > batchLimit {
		return bad("题包内测试数据合计不能超过 256 MiB")
	}
	p.Tests = nil
	p.TestData = &b.manifest
	return nil
}
