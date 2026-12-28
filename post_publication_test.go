package main

import (
	"strings"
	"testing"
	"time"
)

func TestEditorialPublicationKeepsContentAndSchedule(t *testing.T) {
	a, admin, student := testSite(t)
	visitor := &client{t, admin.h, ""}
	later := time.Now().Add(time.Hour).Unix()
	admin.post("/posts", object{"kind": "announcement", "title": "欢迎预告", "body": "原有正文", "starts": later, "requireRead": true, "pinned": true})
	admin.post("/posts", object{"kind": "announcement", "title": "学院快讯", "body": "公告正文", "pinned": true})
	admin.call("POST", "/posts", object{"kind": "news", "title": "已下线新闻", "body": "拒绝"}, 400)
	admin.call("GET", "/posts?kind=news", nil, 400)
	student.post("/posts", object{"kind": "discuss", "title": "讨论", "body": "不能用资讯接口发布"})
	student.call("PUT", "/admin/posts/1/publication", object{"published": true}, 403)
	admin.call("PUT", "/admin/posts/3/publication", object{"published": true}, 404)
	admin.call("PUT", "/admin/posts/1/publication", object{}, 400)
	admin.call("PUT", "/admin/posts/1/publication", object{"published": true}, 200)
	admin.call("PUT", "/admin/posts/1/publication", object{"published": true}, 200)
	visitor.call("GET", "/posts/1", nil, 404)
	list := "/posts?manage=1&kind=announcement&paged=1&size=1&q=欢迎"
	if body := admin.get(list + "&state=scheduled"); !strings.Contains(body, "原有正文") || !strings.Contains(body, `"total":1`) {
		t.Fatal(body)
	}
	if body := visitor.get(list + "&state=scheduled"); strings.Contains(body, "欢迎预告") {
		t.Fatal(body)
	}
	var count int
	if err := a.db.QueryRow("SELECT count(*) FROM admin_audit WHERE action='announcement.publication'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("audit rows: %d, %v", count, err)
	}
	admin.call("PUT", "/posts/1", object{"title": "欢迎预告", "body": "更新正文", "starts": 0, "requireRead": true, "pinned": true}, 200)
	if body := visitor.get("/posts/1"); !strings.Contains(body, "更新正文") || !strings.Contains(body, `"requireRead":true`) || !strings.Contains(body, `"pinned":true`) {
		t.Fatal(body)
	}
	student.call("PUT", "/me/announcements/1/read", object{}, 200)
	admin.call("PUT", "/admin/posts/1/publication", object{"published": false}, 200)
	visitor.call("GET", "/posts/1", nil, 404)
	admin.call("PUT", "/admin/posts/1/publication", object{"published": true}, 200)
	if body := student.get("/me/announcements/required"); strings.Contains(body, "欢迎预告") {
		t.Fatal(body)
	}
	admin.call("PUT", "/admin/posts/2/publication", object{"published": true}, 200)
	if body := visitor.get("/posts/2"); !strings.Contains(body, "公告正文") || !strings.Contains(body, `"pinned":true`) {
		t.Fatal(body)
	}
	admin.call("DELETE", "/posts/2", nil, 200)
	if body := admin.get("/admin/audit?q=announcement.delete"); !strings.Contains(body, "announcement.delete") {
		t.Fatal(body)
	}
}
