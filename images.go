package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Keys are immutable digests. Access control always uses the resource ID.
type imageStore interface {
	Put([]byte) (string, error)
	Get(string) ([]byte, error)
	Sweep(map[string]bool) error
}
type localImages string

var imageKey = regexp.MustCompile("^[a-f0-9]{64}$")

func (d localImages) Get(key string) ([]byte, error) {
	if !imageKey.MatchString(key) {
		return nil, missing
	}
	b, err := os.ReadFile(filepath.Join(string(d), key))
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != key {
		return nil, fmt.Errorf("图片摘要不匹配 %s", key)
	}
	return b, nil
}
func (d localImages) Put(b []byte) (string, error) {
	key := fmt.Sprintf("%x", sha256.Sum256(b))
	f, err := os.CreateTemp(string(d), ".upload-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(string(d), key))
	}
	if err == nil {
		_, err = d.Get(key)
	}
	return key, err
}
func (d localImages) Sweep(live map[string]bool) error {
	entries, err := os.ReadDir(string(d))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || live[e.Name()] || (!imageKey.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), ".upload-")) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if time.Since(info.ModTime()) > 24*time.Hour {
			if err = os.Remove(filepath.Join(string(d), e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

type processedImage struct {
	mime                    string
	data                    []byte
	width, height, original int
}

var imageWorkers = make(chan struct{}, 2)

func processImage(data []byte, avatar bool) (processedImage, error) {
	imageWorkers <- struct{}{}
	defer func() { <-imageWorkers }()
	var out processedImage
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 24000000 || format != "png" && format != "jpeg" && format != "webp" {
		return out, bad("请上传有效的 JPG、PNG 或 WebP，最多 2400 万像素，单边不超过 16384")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return out, bad("图片内容损坏")
	}
	limit := 2560
	if avatar {
		limit = 256
	}
	if side := max(cfg.Width, cfg.Height); side > limit {
		dst := image.NewNRGBA(image.Rect(0, 0, max(1, (cfg.Width*limit+side/2)/side), max(1, (cfg.Height*limit+side/2)/side)))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	out.mime = "image/png"
	if format == "jpeg" {
		out.mime = "image/jpeg"
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88})
	} else {
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		err = enc.Encode(&buf, img)
	}
	if err != nil {
		return out, err
	}
	// Keep alpha and small diagrams lossless. For dense opaque pictures,
	// switch only when the high-quality JPEG saves at least a quarter.
	if opaque, ok := img.(interface{ Opaque() bool }); ok && format != "jpeg" && buf.Len() > 512<<10 && opaque.Opaque() {
		var photo bytes.Buffer
		if e := jpeg.Encode(&photo, img, &jpeg.Options{Quality: 93}); e == nil && photo.Len()*4 < buf.Len()*3 {
			out.mime = "image/jpeg"
			buf = photo
		}
	}
	if buf.Len() > 10<<20 {
		return out, bad("图片处理后超过 10 MiB，请缩小图片")
	}
	out.width, out.height = img.Bounds().Dx(), img.Bounds().Dy()
	out.original = len(data)
	out.data = buf.Bytes()
	return out, nil
}

// Positive IDs are resources, negative IDs are user avatars.
func (a *app) recordImage(tx *sql.Tx, id int64, img processedImage) error {
	key, err := a.images.Put(img.data)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO image_files(id,key,width,height,original_bytes,stored_bytes) VALUES(?,?,?,?,?,?)", id, key, img.width, img.height, img.original, len(img.data))
	return err
}
func (a *app) insertImage(tx *sql.Tx, uid int64, img processedImage) (int64, error) {
	var id int64
	err := tx.QueryRow("INSERT INTO resources(id,owner,kind,mime,data) VALUES(max((SELECT coalesce(max(id),0) FROM resources),(SELECT last_id FROM image_state))+1,?,'image',?,x'') RETURNING id", uid, img.mime).Scan(&id)
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec("UPDATE image_state SET last_id=?", id); err != nil {
		return 0, err
	}
	return id, a.recordImage(tx, id, img)
}
func readUpload(q *request) (processedImage, error) {
	data, err := io.ReadAll(io.LimitReader(q.Body, (10<<20)+1))
	if err != nil || len(data) > 10<<20 {
		return processedImage{}, bad("图片不能超过 10 MiB")
	}
	return processImage(data, q.URL.Path == "/api/me/avatar")
}
func uploadMarkdownImage(q *request) (any, error) {
	if err := q.limit("uploads", 20); err != nil {
		return nil, err
	}
	img, err := readUpload(q)
	if err != nil {
		return nil, err
	}
	var id int64
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := q.collectImages(tx); err != nil {
			return err
		}
		var err error
		id, err = q.insertImage(tx, q.user.ID, img)
		if err != nil {
			return err
		}
		if pid := q.PathValue("id"); pid != "" {
			var found int
			if err = tx.QueryRow("SELECT 1 FROM problems WHERE id=?", pid).Scan(&found); err != nil {
				return err
			}
		}
		return nil
	})
	return object{"id": id, "width": img.width, "height": img.height, "originalBytes": img.original, "storedBytes": len(img.data)}, err
}
