package main

import (
	"strings"
	"testing"
)

func TestContentAttachmentFollowsPublication(t *testing.T) {
	_, root, reader := testSite(t)
	root.post("/posts", object{"kind": "announcement", "title": "Draft", "body": "text", "published": false})
	root.post("/posts", object{"kind": "announcement", "title": "Public", "body": "text", "published": true})
	endpoint := "/admin/posts/1/attachments?name=notice.pdf"
	reader.binary("POST", endpoint, []byte("%PDF-1.4\n"), 403)
	root.binary("POST", endpoint, []byte("<html>test</html>"), 400)
	root.binary("POST", endpoint, []byte("%PDF-1.4\n"), 200)
	reader.call("GET", "/posts/1/attachments", nil, 404)
	reader.call("GET", "/posts/1/attachments/1", nil, 404)
	reader.call("GET", "/posts/2/attachments/1", nil, 404)
	if body := root.get("/posts/1/attachments?manage=1"); !strings.Contains(body, "notice.pdf") {
		t.Fatal(body)
	}
	root.call("PUT", "/posts/1", object{"title": "Public", "body": "text", "published": true}, 200)
	if data := reader.get("/posts/1/attachments/1"); !strings.HasPrefix(data, "%PDF-") {
		t.Fatal(data)
	}
	root.call("DELETE", "/admin/posts/2/attachments/1", nil, 404)
	root.call("DELETE", "/posts/1", nil, 200)
	root.call("GET", "/posts/1/attachments/1?manage=1", nil, 404)
}
