package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpgradeLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "oj.db"))
	if err != nil {
		t.Fatal(err)
	}
	prepareDevelopmentDB(t, db, 21)
	if _, err = db.Exec("INSERT INTO users(username,password,name) VALUES('legacy','test-only','旧用户')"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		a, err := openApp(dir)
		if err != nil {
			t.Fatal(err)
		}
		var version int
		var name string
		if err = a.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != latestSchemaVersion {
			t.Fatalf("migration version %d: %v", version, err)
		}
		if err = a.db.QueryRow("SELECT name FROM users WHERE username='legacy'").Scan(&name); err != nil || name != "旧用户" {
			t.Fatalf("legacy user %s: %v", name, err)
		}
		a.closeDB()
	}
}

func TestNoticeAndMaintenanceFlow(t *testing.T) {
	_, root, user := testSite(t)
	root.post("/admin/users", object{"username": "teacher", "password": "test-only-123"})
	root.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TEACHER"}, 200)
	staff := &client{t, user.h, ""}
	staff.login("teacher")
	sent := root.post("/admin/notices", object{"roles": []string{"STUDENT"}, "title": "only students", "body": "private message"})
	var created struct {
		ID    int64 `json:"id"`
		Count int   `json:"count"`
	}
	if err := json.Unmarshal([]byte(sent), &created); err != nil || created.ID <= 0 {
		t.Fatalf("missing notice id in response: %s (%v)", sent, err)
	}
	noticePath := fmt.Sprintf("/posts/%d", created.ID)
	readPath := fmt.Sprintf("/me/notices/%d/read", created.ID)
	if !strings.Contains(root.get("/posts?kind=notice&manage=1"), `"delivered":1`) {
		t.Fatal("missing delivery summary")
	}
	if !strings.Contains(user.get("/me/notices/unread"), `"unread":1`) {
		t.Fatal("missing delivery")
	}
	staff.call("GET", noticePath, nil, 404)
	user.call("PUT", readPath, object{}, 200)
	user.call("PUT", readPath, object{}, 200)
	if !strings.Contains(user.get("/me/notices/unread"), `"unread":0`) {
		t.Fatal("not marked read")
	}
	if strings.Contains(user.get("/posts?kind=notice"), `"readAt":0`) {
		t.Fatal("missing timestamp")
	}
	root.call("PUT", "/admin/config", object{"maintenanceMode": true}, 200)
	user.call("POST", "/posts", object{"kind": "discuss", "title": "blocked", "body": "blocked"}, 401)
	user.get("/config")
	root.call("PUT", "/admin/config", object{"maintenanceMode": false}, 200)
	user.login("alice")
	user.post("/posts", object{"kind": "discuss", "title": "allowed", "body": "published"})
	root.call("DELETE", noticePath, nil, 200)
	user.call("GET", noticePath, nil, 404)
	if !strings.Contains(root.get("/admin/audit?q=notice.delete"), "notice.delete") {
		t.Fatal("missing notice deletion audit")
	}
}

func TestClassAndBatchIsolation(t *testing.T) {
	_, root, alice := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"2", "1", "软工01", "2023", "信息学院"}, {"3", "1", "软工02", "2023", "信息学院"}}, 200)
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "2"}}, 200)
	alice.login("alice")
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123", "extra": personal{ClassID: "3"}})
	bob := &client{t, alice.h, ""}
	bob.login("bob")
	now := time.Now().Unix()
	root.post("/admin/activities", object{"kind": "homework", "title": "限定班级作业", "rule": "OI", "start": now - 10, "end": now + 90, "public": true, "teamSize": 1, "classIds": []string{"2"}, "items": []string{"P1001"}, "itemSettings": []activityItem{{Problem: "P1001", DisplayID: "A", Title: "作业第一题"}}})
	if !strings.Contains(alice.get("/activities/1"), "作业第一题") || strings.Contains(bob.get("/activities/1"), "作业第一题") {
		t.Fatal("class access mismatch")
	}
	bob.call("POST", "/submissions", object{"problem": "P1001", "activity": 1, "language": "python", "code": "print(0)"}, 403)
	alice.post("/submissions", object{"problem": "P1001", "activity": 1, "language": "python", "code": "print(0)"})
	stats := root.get("/activities/1")
	if !strings.Contains(stats, "\"studentCount\":1") || !strings.Contains(stats, "\"submittedCount\":1") {
		t.Fatal(stats)
	}
	root.call("POST", "/admin/users/batch", object{"ids": []int{2, 1}, "action": "disabled"}, 403)
	alice.login("alice")
	root.post("/admin/awards", object{"username": "alice", "title": "优秀学员"})
	if !strings.Contains(alice.get("/users/2"), "优秀学员") {
		t.Fatal("direct award missing")
	}
}

func TestArticleVisibility(t *testing.T) {
	_, root, user := testSite(t)
	now := time.Now().Unix()
	root.post("/posts", object{"kind": "announcement", "title": "future", "body": "text", "published": true, "starts": now + 3600})
	root.post("/posts", object{"kind": "announcement", "title": "draft", "body": "text", "published": false})
	root.post("/posts", object{"kind": "announcement", "title": "expired", "body": "text", "published": true, "starts": now - 60, "ends": now - 1})
	for _, id := range []string{"1", "2", "3"} {
		user.call("GET", "/posts/"+id, nil, 404)
	}
	if !strings.Contains(root.get("/posts?kind=announcement&manage=1&q=future"), "future") {
		t.Fatal("cannot manage future announcement")
	}
	root.call("PUT", "/posts/1", object{"title": "now published", "body": "text", "published": true}, 200)
	if !strings.Contains(user.get("/posts?kind=announcement"), "now published") {
		t.Fatal("missing published announcement")
	}
}

func TestTrainingCategoryOrder(t *testing.T) {
	_, root, user := testSite(t)
	for _, v := range []struct {
		title, tag string
		order      int
	}{{"starter set", "入门", 1}, {"first set", "入门", 3}, {"advanced set", "进阶", 8}} {
		root.post("/admin/activities", object{"kind": "training", "title": v.title, "tags": []string{v.tag}, "trainingOrder": v.order, "public": true, "rule": "OI", "teamSize": 1, "items": []string{"P1001"}})
	}
	result := user.get("/activities?kind=training&tag=入门")
	if strings.Contains(result, "advanced set") || strings.Index(result, "first set") < 0 || strings.Index(result, "starter set") < strings.Index(result, "first set") {
		t.Fatal(result)
	}
}

func TestAdminResetRequiresPasswordChange(t *testing.T) {
	_, root, user := testSite(t)
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "password": "reset-only-123"}, 200)
	if !strings.Contains(user.post("/auth/login", object{"username": "alice", "password": "reset-only-123"}), "\"resetRequired\":true") {
		t.Fatal("missing forced reset")
	}
	user.call("POST", "/posts", object{"kind": "discuss", "title": "blocked", "body": "blocked"}, 403)
	user.call("PUT", "/me", object{"name": "Alice", "oldPassword": "reset-only-123", "password": "changed-only-123"}, 200)
	user.post("/auth/login", object{"username": "alice", "password": "changed-only-123"})
	user.post("/posts", object{"kind": "discuss", "title": "unblocked", "body": "unblocked"})
}
