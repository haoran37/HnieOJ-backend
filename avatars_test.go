package main

import (
	"bytes"
	"image"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicAvatarLifecycle(t *testing.T) {
	_, root, user := testSite(t)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	anon := &client{t, user.h, ""}
	anon.call("GET", "/users/2/avatar", nil, 404)
	anon.binary("PUT", "/me/avatar", data.Bytes(), 401)
	user.binary("PUT", "/me/avatar", []byte("not an image"), 400)
	user.binary("PUT", "/me/avatar", data.Bytes(), 200)
	if !strings.Contains(anon.get("/users/2"), "/api/users/2/avatar?v=1") {
		t.Fatal("missing public avatar")
	}
	if image := anon.get("/users/2/avatar"); !strings.HasPrefix(image, "\x89PNG") {
		t.Fatal("wrong mime body")
	}
	readAvatar := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/users/2/avatar?v=1", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		user.h.ServeHTTP(w, r)
		return w
	}
	first := readAvatar("")
	tag := first.Header().Get("ETag")
	if tag == "" || first.Header().Get("Cache-Control") != "public, no-cache" {
		t.Fatal(first.Header())
	}
	if next := readAvatar(tag); next.Code != 304 || next.Body.Len() != 0 {
		t.Fatal("expected empty 304", next.Code)
	}
	user.binary("PUT", "/me/avatar", data.Bytes(), 200)
	if !strings.Contains(user.get("/me"), "/api/users/2/avatar?v=2") {
		t.Fatal("avatar cache revision not bumped")
	}
	root.call("POST", "/admin/users/batch", object{"ids": []int64{2}, "action": "disabled"}, 200)
	if next := readAvatar(tag); next.Code != 404 || next.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cached disabled user avatar", next.Code)
	}
	root.call("POST", "/admin/users/batch", object{"ids": []int64{2}, "action": "active"}, 200)
	user.login("alice")
	user.call("DELETE", "/me/avatar", nil, 200)
	anon.call("GET", "/users/2/avatar", nil, 404)
}
