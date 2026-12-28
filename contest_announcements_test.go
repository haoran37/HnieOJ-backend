package main

import (
	"strings"
	"testing"
	"time"
)

func TestContestAnnouncementsVisibility(t *testing.T) {
	_, root, user := testSite(t)
	now := time.Now().Unix()
	for _, title := range []string{"校园赛", "另一场比赛"} {
		root.post("/admin/activities", object{"kind": "contest", "title": title, "rule": "ACM", "start": now + 60, "end": now + 3600, "public": true, "teamSize": 1, "items": []string{"P1001"}, "accounts": []int{2}})
	}
	target := "/admin/activities/1/announcements"
	root.post(target, object{"title": "赛前提醒", "body": "请提前检查工具", "published": true})
	root.post(target, object{"title": "管理草稿", "body": "草稿"})
	anon := &client{t, user.h, ""}
	anon.call("GET", "/activities/1/announcements", nil, 404)
	outsider := &client{t, user.h, ""}
	root.post("/admin/users", object{"username": "outsider", "password": "test-only-123"})
	outsider.login("outsider")
	outsider.call("GET", "/activities/1/announcements", nil, 404)
	// 白名单内的单人账号（private + teamSize=1）无需手动报名即可查看公告。
	if body := user.get("/activities/1/announcements"); !strings.Contains(body, "赛前提醒") || strings.Contains(body, "管理草稿") {
		t.Fatal(body)
	}
	root.call("PUT", "/admin/activities/2/announcements/1", object{"title": "错误比赛", "body": "正文"}, 404)
	root.call("PUT", target+"/1", object{"title": "赛前提醒", "body": "更新正文", "published": false}, 200)
	if body := user.get("/activities/1/announcements"); body != "[]\n" {
		t.Fatal(body)
	}
	// Body-only announcement (empty title) is accepted and visible once published.
	root.post(target, object{"body": "纯正文公告内容", "published": true})
	if body := user.get("/activities/1/announcements"); !strings.Contains(body, "纯正文公告内容") {
		t.Fatalf("expected body-only announcement, got: %s", body)
	}
	root.call("DELETE", target+"/2", nil, 200)
}
