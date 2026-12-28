package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

const nativeProblemFormat = "hnieoj-go-problem-export-v2"
const problemPackageLimit = 16 << 20

type packageImage struct {
	ID   int64  `json:"id"`
	MIME string `json:"mime"`
	Data []byte `json:"data"`
}

type packageProblem struct {
	Problem problem        `json:"problem"`
	Images  []packageImage `json:"images,omitempty"`
}

var problemMediaURL = regexp.MustCompile(`/api/resources/([0-9]+)`)

func (p *packageProblem) validateImages() error {
	seen := map[int64]bool{}
	for _, image := range p.Images {
		if image.ID < 1 || seen[image.ID] || len(image.Data) == 0 || len(image.Data) > 10<<20 {
			return bad("题面图片编号或大小无效")
		}
		seen[image.ID] = true
		switch image.MIME {
		case "image/png", "image/jpeg", "image/webp":
			if http.DetectContentType(image.Data) == image.MIME {
				continue
			}
		}
		return bad("题面图片类型无效")
	}
	return nil
}

func (p *packageProblem) importImages(tx *sql.Tx, q *request) error {
	if len(p.Images) == 0 {
		return q.bindProblemImages(tx, &p.Problem)
	}
	links := map[string]string{}
	for _, image := range p.Images {
		img, err := processImage(image.Data, false)
		if err != nil {
			return err
		}
		id, err := q.insertImage(tx, q.user.ID, img)
		if err != nil {
			return err
		}
		links["/api/resources/"+strconv.FormatInt(image.ID, 10)] = "/api/resources/" + strconv.FormatInt(id, 10)
	}
	for _, text := range []*string{&p.Problem.Body, &p.Problem.Input, &p.Problem.Output, &p.Problem.Hint} {
		*text = problemMediaURL.ReplaceAllStringFunc(*text, func(url string) string {
			if link := links[url]; link != "" {
				return link
			}
			return url
		})
	}
	_, err := tx.Exec("UPDATE problems SET statement=? WHERE id=?", encode(p.Problem.statement), p.Problem.ID)
	if err != nil {
		return err
	}
	return q.bindProblemImages(tx, &p.Problem)
}

func exportProblemPackage(q *request) (any, error) {
	var in struct{ IDs []string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 100 {
		return nil, bad("一次可导出 1 至 100 道题")
	}
	var content bytes.Buffer
	var snapshots []problem
	var total int64
	content.WriteString(`{"format":"` + nativeProblemFormat + `","items":[`)
	seen := map[string]bool{}
	for index, id := range in.IDs {
		id = strings.TrimSpace(id)
		if seen[id] {
			return nil, bad("导出题号重复：" + id)
		}
		seen[id] = true
		p, err := q.problem(id, true)
		if err != nil {
			return nil, err
		}
		remaining := (problemPackageLimit-content.Len())*3/4
		images, err := list(q.db, func(s scanner) (packageImage, error) {
			var image packageImage
			var key string
			var size int
			if err := s.Scan(&image.ID, &image.MIME, &key, &size); err != nil {
				return image, err
			}
			remaining -= size
			if remaining < 0 {
				return image, bad("题面图片超出题包容量，可减少选中的题目")
			}
			data, err := q.images.Get(key)
			image.Data = data
			return image, err
		}, "SELECT r.id,r.mime,i.key,i.stored_bytes FROM image_refs b JOIN resources r ON r.id=b.resource JOIN image_files i ON i.id=r.id WHERE b.kind='problems' AND b.target=? ORDER BY r.id", p.ID)
		if err != nil {
			return nil, err
		}
		if index > 0 {
			content.WriteByte(',')
		}
		total += p.TestData.size()
		if total > batchLimit {
			return nil, bad("题包内测试数据合计不能超过 256 MiB")
		}
		snapshots = append(snapshots, p)
		item := packageProblem{Problem: p, Images: images}
		for _, image := range images {
			if image.Data == nil {
				return nil, bad("题面图片超出题包容量，可减少选中的题目")
			}
		}
		data, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		if content.Len()+len(data)+2 > problemPackageLimit {
			return nil, bad("题包清单及图片超过 16 MiB，请减少选中的题目")
		}
		content.Write(data)
	}
	content.WriteString("]}")
	return zipStream{"hnieoj-problems.zip", func(archive *zip.Writer) error {
		manifest, err := archive.Create("manifest.json")
		if err != nil {
			return err
		}
		if _, err = manifest.Write(content.Bytes()); err != nil {
			return err
		}
		for i, p := range snapshots {
			w, err := archive.CreateHeader(&zip.FileHeader{Name: packageTests(i), Method: zip.Store})
			if err != nil {
				return err
			}
			nested := zip.NewWriter(w)
			if err = q.writePairs(nested, p.ID, p.TestData); err != nil {
				return err
			}
			if err = nested.Close(); err != nil {
				return err
			}
		}
		return nil
	}}, nil
}
