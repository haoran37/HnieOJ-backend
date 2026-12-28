package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

// Bound one judge iteration separately from disk-backed uploads and batch imports.
const (
	testFileLimit      = 16 << 20
	testSetLimit       = 128 << 20
	testZipLimit       = 132 << 20
	batchLimit         = 256 << 20
	packageUploadLimit = 280 << 20
)

type testPair struct {
	Name    string `json:"name"`
	Input   int64  `json:"inputSize"`
	Output  int64  `json:"outputSize"`
	InHash  string `json:"inputHash"`
	OutHash string `json:"outputHash"`
	Draft   string `json:"draft,omitempty"`
}
type testManifest struct {
	Version string     `json:"version"`
	Pairs   []testPair `json:"pairs"`
}

var testToken = regexp.MustCompile("^[A-Z2-7]{26}$")
var testName = regexp.MustCompile(`^[\pL\pN_-][\pL\pN_.-]*$`)

func validStem(s string) bool {
	return len(s) <= 120 && testName.MatchString(s) && !strings.HasSuffix(s, ".") && filepath.IsLocal(s+".in")
}

// Preserve case-sensitive problem IDs even on Windows and avoid reserved device names.
func (a *app) testDir(id, version string) string {
	return filepath.Join(a.testRoot, "p-"+hex.EncodeToString([]byte(id)), version)
}

func (a *app) draftDir(uid int64, token string) string {
	return filepath.Join(a.testRoot, "drafts", fmt.Sprint(uid), token)
}

func (m *testManifest) size() int64 {
	var n int64
	for _, p := range m.Pairs {
		n += p.Input + p.Output
	}
	return n
}

func (m *testManifest) check() error {
	if m == nil || !testToken.MatchString(m.Version) || len(m.Pairs) < 1 || len(m.Pairs) > 200 {
		return bad("测试清单无效")
	}
	seen := map[string]bool{}
	for _, p := range m.Pairs {
		k := strings.ToLower(p.Name)
		if !validStem(p.Name) || seen[k] || p.Draft != "" || p.Input < 0 || p.Output < 0 || p.Input > testFileLimit || p.Output > testFileLimit || len(p.InHash) != 64 || len(p.OutHash) != 64 {
			return bad("测试文件清单无效或重名")
		}
		seen[k] = true
	}
	if m.size() > testSetLimit {
		return bad("每题测试数据不能超过 128 MiB")
	}
	return nil
}

func (a *app) initTestData(dir string) error {
	a.testRoot = filepath.Join(dir, "testdata")
	if err := os.MkdirAll(a.testRoot, 0700); err != nil {
		return err
	}
	ids, err := list(a.db, func(s scanner) (string, error) { var id string; err := s.Scan(&id); return id, err }, "SELECT id FROM problems ORDER BY id")
	if err != nil {
		return err
	}
	live := map[string]bool{}
	// Each row switches only after every pair is written and read back. A restart
	// skips completed rows and retries the first unfinished conversion.
	for _, id := range ids {
		var raw string
		if err = a.db.QueryRow("SELECT tests FROM problems WHERE id=?", id).Scan(&raw); err != nil {
			return err
		}
		var m testManifest
		if strings.HasPrefix(strings.TrimSpace(raw), "[") {
			var cases []judge.Case
			if err = json.Unmarshal([]byte(raw), &cases); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
			b, err := a.newBatch(id)
			if err != nil {
				return err
			}
			if err = b.inline(cases); err != nil {
				b.discard()
				return fmt.Errorf("%s: %w", id, err)
			}
			m = b.manifest
			for _, p := range m.Pairs {
				if _, err = a.readPair(id, m.Version, p); err != nil {
					b.discard()
					return err
				}
			}
			if err = changed(a.db.Exec("UPDATE problems SET tests=? WHERE id=? AND tests=?", encode(m), id, raw)); err != nil {
				return err
			}
		} else {
			if err = json.Unmarshal([]byte(raw), &m); err != nil {
				return err
			}
			if err = m.check(); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		}
		live[a.testDir(id, m.Version)] = true
	}
	// Startup is the only time no evaluator or download can hold an old version.
	dirs, err := os.ReadDir(a.testRoot)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || !strings.HasPrefix(d.Name(), "p-") {
			continue
		}
		parent := filepath.Join(a.testRoot, d.Name())
		versions, err := os.ReadDir(parent)
		if err != nil {
			return err
		}
		for _, v := range versions {
			path := filepath.Join(parent, v.Name())
			if v.IsDir() && testToken.MatchString(v.Name()) && !live[path] {
				if err = os.RemoveAll(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type testBatch struct {
	dir      string
	manifest testManifest
	files    map[string]testFile
	total    int64
}
type testFile struct {
	size int64
	hash string
}

func newTestBatch(dir string) (*testBatch, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	return &testBatch{dir: dir, manifest: testManifest{Version: filepath.Base(dir)}, files: map[string]testFile{}}, nil
}
func (a *app) newBatch(id string) (*testBatch, error) {
	return newTestBatch(a.testDir(id, rand.Text()))
}
func (b *testBatch) discard() { _ = os.RemoveAll(b.dir) }

func (b *testBatch) add(name string, r io.Reader) error {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if (ext != ".in" && ext != ".out") || !validStem(stem) || len(b.files) >= 400 {
		return bad("只允许根目录下最多 200 对同名 .in 和 .out 文件")
	}
	for existing := range b.files {
		if strings.EqualFold(existing, name) {
			return bad("测试文件重名")
		}
	}
	f, err := os.OpenFile(filepath.Join(b.dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, min(testFileLimit, testSetLimit-b.total)+1))
	if err != nil || n > testFileLimit || n+b.total > testSetLimit {
		return bad("文件损坏、单文件超过 16 MiB 或总量超过 128 MiB")
	}
	if err = f.Sync(); err != nil {
		return err
	}
	b.files[name] = testFile{n, hex.EncodeToString(h.Sum(nil))}
	b.total += n
	return nil
}

func (b *testBatch) finish(order []string) error {
	if order == nil {
		for n := range b.files {
			if strings.HasSuffix(n, ".in") {
				order = append(order, strings.TrimSuffix(n, ".in"))
			}
		}
		slices.SortFunc(order, func(x, y string) int {
			if len(x) != len(y) {
				return len(x) - len(y)
			}
			return strings.Compare(x, y)
		})
	}
	if len(order)*2 != len(b.files) {
		return bad("测试文件不配对")
	}
	for _, k := range order {
		i, ok := b.files[k+".in"]
		o, paired := b.files[k+".out"]
		if !ok || !paired {
			return bad("测试文件不配对")
		}
		b.manifest.Pairs = append(b.manifest.Pairs, testPair{Name: k, Input: i.size, Output: o.size, InHash: i.hash, OutHash: o.hash})
	}
	return b.manifest.check()
}

func (b *testBatch) inline(cases []judge.Case) error {
	for i, c := range cases {
		k := strconv.Itoa(i + 1)
		if err := b.add(k+".in", strings.NewReader(c.Input)); err != nil {
			return err
		}
		if err := b.add(k+".out", strings.NewReader(c.Expected)); err != nil {
			return err
		}
	}
	return b.finish(nil)
}

func (a *app) readPair(id, version string, p testPair) (judge.Case, error) {
	read := func(ext, hash string, size int64) (string, error) {
		f, err := os.Open(filepath.Join(a.testDir(id, version), p.Name+ext))
		if err != nil {
			return "", err
		}
		defer f.Close()
		var s strings.Builder
		s.Grow(int(size))
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(&s, h), io.LimitReader(f, size+1))
		if err != nil || n != size || hex.EncodeToString(h.Sum(nil)) != hash {
			return "", fmt.Errorf("%s: corrupt test file %s%s", id, p.Name, ext)
		}
		return s.String(), nil
	}
	in, err := read(".in", p.InHash, p.Input)
	if err != nil {
		return judge.Case{}, err
	}
	out, err := read(".out", p.OutHash, p.Output)
	return judge.Case{Input: in, Expected: out}, err
}

func (q *request) compose(b *testBatch, plan *testManifest, current *testManifest) error {
	if len(plan.Pairs) < 1 || len(plan.Pairs) > 200 {
		return bad("需要 1–200 组测试数据")
	}
	var order []string
	for _, p := range plan.Pairs {
		if !validStem(p.Name) {
			return bad("测试文件名无效")
		}
		var dir string
		if p.Draft != "" {
			if !testToken.MatchString(p.Draft) {
				return bad("暂存标识无效")
			}
			dir = q.draftDir(q.user.ID, p.Draft)
			info, err := os.Stat(dir)
			if err != nil || time.Since(info.ModTime()) > 24*time.Hour {
				return bad("测试文件暂存已过期，请重新上传")
			}
		} else if current != nil && slices.Contains(current.Pairs, p) {
			dir = q.testDir(q.PathValue("id"), current.Version)
		} else {
			return bad("找不到原测试点")
		}
		for _, ext := range []string{".in", ".out"} {
			name := p.Name + ext
			f, err := os.Open(filepath.Join(dir, name))
			if err != nil {
				return bad("测试文件不存在，请重新上传")
			}
			err = b.add(name, f)
			f.Close()
			if err != nil {
				return err
			}
		}
		order = append(order, p.Name)
	}
	if err := b.finish(order); err != nil {
		return err
	}
	for i, p := range plan.Pairs {
		p.Draft = ""
		if p != b.manifest.Pairs[i] {
			return bad("测试文件校验失败")
		}
	}
	return nil
}
