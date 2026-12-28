package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiscussionRelationsAndPublicVisibility(t *testing.T) {
	a, root, student := testSite(t)
	guest := &client{t, root.h, ""}
	for _, p := range []string{"P1001", "P1001", "P1002"} {
		student.post("/posts", object{"kind": "discuss", "problem": p, "title": "讨论 " + p, "body": "问题正文"})
	}
	for _, body := range []string{"回答一", "回答二"} {
		student.post("/posts", object{"parent": 1, "body": body})
	}
	student.post("/posts", object{"parent": 5, "body": "公开评论"})
	root.post("/posts/5/vote", object{"direction": 1})
	var page struct {
		Rows  []post
		Total int
	}
	body := guest.get("/posts?parent=1&sort=Votes&paged=1&size=1")
	if err := json.Unmarshal([]byte(body), &page); err != nil || page.Total != 2 || len(page.Rows) != 1 || page.Rows[0].ID != 5 {
		t.Fatal(body)
	}
	if body := guest.get("/posts?kind=discuss&problem=P1001&exclude=1"); !strings.Contains(body, `"id":2`) || strings.Contains(body, `"id":3`) {
		t.Fatal(body)
	}
	root.call("PUT", "/posts/2", object{"title": "移到另一题", "body": "正文", "problem": "P1002", "published": true}, 200)
	if body := guest.get("/posts?kind=discuss&problem=P1001&exclude=1"); body != "[]\n" {
		t.Fatal(body)
	}
	root.call("PUT", "/posts/2", object{"title": "无效题号", "body": "正文", "problem": "absent", "published": true}, 400)
	if _, err := a.db.Exec("UPDATE problems SET public=0 WHERE id='P1001'"); err != nil {
		t.Fatal(err)
	}
	guest.call("GET", "/posts/1", nil, 404)
	guest.call("GET", "/posts/6", nil, 404)
	guest.call("GET", "/posts?parent=5", nil, 404)
	root.get("/posts/1?manage=1")
	if body := guest.get("/leaders?by=contribution"); body != "[]\n" {
		t.Fatal(body)
	}
	if body := root.get("/admin/audit?q=discussion.update&paged=1"); !strings.Contains(body, `"total":1`) {
		t.Fatal(body)
	}
}
