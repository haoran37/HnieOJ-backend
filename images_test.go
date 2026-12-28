package main

import (
	"bytes"
	"image"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
)

func sampleImage(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func TestImageDraftAndSharing(t *testing.T) {
	a, root, user := testSite(t)
	anon := &client{t, user.h, ""}
	raw := sampleImage(t, 3000, 200)
	anon.binary("POST", "/images", raw, 401)
	user.binary("POST", "/images", raw[:12], 400)
	user.binary("POST", "/images", raw, 200)
	url := "/resources/1"
	anon.call("GET", url, nil, 404)
	root.call("GET", url, nil, 404)
	cfg, err := png.DecodeConfig(strings.NewReader(user.get(url)))
	if err != nil || cfg.Width != 2560 || cfg.ColorModel == nil {
		t.Fatal(cfg, err)
	}
	body := "![图](/api/resources/1 \"width=50%\")"
	root.call("POST", "/posts", object{"kind": "discuss", "title": "禁止引用", "body": body}, 400)
	for _, title := range []string{"讨论1", "讨论2"} {
		user.post("/posts", object{"kind": "discuss", "title": title, "body": body})
	}
	anon.get(url)
	if _, err = a.db.Exec("DELETE FROM posts WHERE title='讨论1'"); err != nil {
		t.Fatal(err)
	}
	anon.get(url)
	if _, err = a.db.Exec("DELETE FROM posts WHERE title='讨论2'"); err != nil {
		t.Fatal(err)
	}
	anon.call("GET", url, nil, 404)
	if _, err = a.db.Exec("UPDATE image_files SET unused_since=0; UPDATE image_state SET collected=0"); err != nil {
		t.Fatal(err)
	}
	if err = transaction(a.db, a.collectImages); err != nil {
		t.Fatal(err)
	}
	user.call("GET", url, nil, 404)
}
func TestImageMigration(t *testing.T) {
	a, _, user := testSite(t)
	dir := filepath.Dir(string(a.images.(localImages)))
	raw := sampleImage(t, 600, 300)
	if _, err := a.db.Exec("INSERT INTO avatars(uid,mime,data) VALUES(2,'image/png',?);INSERT INTO resources(owner,kind,problem,mime,data) VALUES(1,'image','P1001','image/png',x'89')", raw); err != nil {
		t.Fatal(err)
	}
	if err := a.initImages(dir); err == nil {
		t.Fatal("invalid image accepted")
	}
	var n int
	if err := a.db.QueryRow("SELECT length(data) FROM avatars").Scan(&n); err != nil || n != len(raw) {
		t.Fatal("migration did not roll back", err)
	}
	if _, err := a.db.Exec("UPDATE resources SET data=?", raw); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.initImages(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db.QueryRow("SELECT length(data) FROM resources").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	user.get("/resources/1")
	cfg, err := png.DecodeConfig(strings.NewReader(user.get("/users/2/avatar")))
	if err != nil || cfg.Width != 256 || cfg.Height != 128 {
		t.Fatal(cfg, err)
	}
}

func TestCompressOpaqueAndPreserveAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 480, 480))
	var seed uint32 = 17
	for i := range img.Pix {
		seed = 1664525*seed + 1013904223
		img.Pix[i] = byte(seed >> 24)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	for _, alpha := range []byte{255, 0} {
		img.Pix[3] = alpha
		var raw bytes.Buffer
		if err := png.Encode(&raw, img); err != nil {
			t.Fatal(err)
		}
		got, err := processImage(raw.Bytes(), false)
		if err != nil {
			t.Fatal(err)
		}
		if alpha == 255 && (got.mime != "image/jpeg" || len(got.data) >= raw.Len()) {
			t.Fatal(got.mime, len(got.data))
		}
		if alpha == 0 && got.mime != "image/png" {
			t.Fatal("alpha lost")
		}
	}
}
