package main

import (
	"strings"
	"testing"
	"time"
)

func TestRequiredAnnouncementAcknowledgement(t *testing.T) {
	a, root, user := testSite(t)
	root.post("/posts", object{"kind": "announcement", "title": "阅读须知", "body": "请确认", "requireRead": true, "published": true})
	root.post("/posts", object{"kind": "announcement", "title": "计划公告", "body": "暂不开放", "requireRead": true, "published": true, "starts": time.Now().Unix() + 3600})
	user.call("PUT", "/me/announcements/2/read", object{}, 404)
	if pending := user.get("/me/announcements/required"); !strings.Contains(pending, "阅读须知") || strings.Contains(pending, "计划公告") {
		t.Fatal(pending)
	}
	body := object{"problem": "P1001", "language": "python", "code": "print(0)"}
	user.call("POST", "/submissions", body, 409)
	user.call("PUT", "/me/announcements/1/read", object{}, 200)
	user.call("PUT", "/me/announcements/1/read", object{}, 200)
	if pending := user.get("/me/announcements/required"); pending != "[]\n" {
		t.Fatal(pending)
	}
	user.post("/submissions", body)
	root.call("PUT", "/posts/1", object{"title": "阅读须知", "body": "新增说明", "requireRead": true, "published": true}, 200)
	if pending := user.get("/me/announcements/required"); !strings.Contains(pending, "新增说明") {
		t.Fatal(pending)
	}
	root.call("PUT", "/admin/config", object{"maintenanceMode": true}, 200)
	user.call("PUT", "/me/announcements/1/read", object{}, 401)
	root.call("PUT", "/admin/config", object{"maintenanceMode": false}, 200)
	user.login("alice")
	user.call("PUT", "/me/announcements/1/read", object{}, 200)
	var readers int
	if err := a.db.QueryRow("SELECT count(*) FROM notice_reads WHERE post=1 AND uid=2").Scan(&readers); err != nil || readers != 1 {
		t.Fatalf("readers=%d err=%v", readers, err)
	}
}

func TestWelcomeOnlyFollowsFirstLogin(t *testing.T) {
	_, root, returning := testSite(t)
	root.call("PUT", "/admin/config", object{"welcomeEnabled": true, "welcomeRequired": true, "welcomeBody": "欢迎新同学"}, 200)
	returning.login("alice")
	if got := returning.get("/me/welcome"); got != "{}\n" {
		t.Fatalf("returning user: %s", got)
	}
	root.post("/admin/users", object{"username": "newcomer", "password": "test-only-123"})
	first := &client{t, returning.h, ""}
	first.login("newcomer")
	if got := first.get("/me/welcome"); !strings.Contains(got, "欢迎新同学") {
		t.Fatal(got)
	}
	first.call("POST", "/posts", object{"kind": "discuss", "title": "测试", "body": "暂缓"}, 409)
	first.call("PUT", "/me/welcome/read", object{}, 200)
	first.login("newcomer")
	if got := first.get("/me/welcome"); got != "{}\n" {
		t.Fatalf("welcome repeated: %s", got)
	}
	first.post("/posts", object{"kind": "discuss", "title": "测试", "body": "通过"})
}
