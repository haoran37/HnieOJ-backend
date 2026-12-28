package main

import (
	"strings"
	"testing"
	"time"
)

func TestActivityEditConfigurationAndIntegrity(t *testing.T) {
	a, root, alice := testSite(t)
	now := time.Now().Unix()
	training := object{"kind": "training", "title": "进阶题单", "public": true, "rule": "OI",
		"teamSize": 1, "start": now - 300, "end": now + 7200, "key": "training-sample",
		"accounts": []int64{2}, "items": []string{"P1001", "P1002"},
		"itemSettings": []activityItem{{"P1001", "Z1", "目录内题名", "#008000"}},
	}
	root.post("/admin/activities", training)
	alice.call("GET", "/admin/activities/1", nil, 403)
	for _, fragment := range []string{`"rule":"OI"`, `"title":"A + B Problem"`, `"displayTitle":"目录内题名"`, `"username":"alice"`} {
		if body := root.get("/admin/activities/1"); !strings.Contains(body, fragment) || strings.Contains(body, "training-sample") {
			t.Fatal(body)
		}
	}
	alice.post("/activities/1/join", object{"key": "training-sample"})
	alice.post("/submissions", object{"activity": 1, "problem": "P1001", "language": "python", "code": "print(1)"})
	training["items"] = []string{"P1002"}
	delete(training, "itemSettings")
	root.call("PUT", "/admin/activities/1", training, 400)
	root.call("DELETE", "/admin/activities/1", nil, 409)
	if got := alice.get("/activities/1"); !strings.Contains(got, "目录内题名") {
		t.Fatal(got)
	}
	contest := object{"kind": "contest", "title": "比赛规则", "public": true, "rule": "ACM",
		"start": now - 300, "end": now + 7200, "teamSize": 1, "items": []string{"P1001"},
	}
	root.post("/admin/activities", contest)
	alice.post("/activities/2/join", object{})
	contest["teamSize"] = 2
	root.call("PUT", "/admin/activities/2", contest, 400)
	contest["teamSize"], contest["scope"], contest["link"] = 1, "EXTERNAL", "https://example.org/contest"
	contest["items"] = []string{}
	root.call("PUT", "/admin/activities/2", contest, 400)
	contest["title"] = "外部活动卡片"
	root.post("/admin/activities", contest)
	alice.call("POST", "/activities/3/join", object{}, 404)
	var members int
	if err := a.db.QueryRow("SELECT count(*) FROM members WHERE activity=3").Scan(&members); err != nil || members != 0 {
		t.Fatalf("external contest members: %d, %v", members, err)
	}
}

func TestBulkActivityPublicationRespectsHomeworkScope(t *testing.T) {
	_, root, student := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"1", "1", "01班", "2025", "信息学院"}, {"2", "1", "02班", "2025", "信息学院"}}, 200)
	root.post("/admin/users", object{"username": "teacher1", "password": "test-only-123"})
	root.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TEACHER"}, 200)
	root.call("PUT", "/admin/classes/1/staff", object{"teacher": "teacher1"}, 200)
	teacher := &client{t, root.h, ""}
	teacher.login("teacher1")
	for _, class := range []string{"1", "2"} {
		root.post("/admin/activities", object{"kind": "homework", "title": class + " 班作业", "public": true,
			"rule": "OI", "teamSize": 1, "items": []string{"P1001"}, "classIds": []string{class}})
	}
	training := object{"kind": "training", "title": "测试发布", "public": true, "rule": "ACM", "teamSize": 1, "items": []string{"P1001"}}
	root.post("/admin/activities", training)
	batch := "/admin/activities/publication"
	teacher.call("GET", "/admin/activities/2", nil, 403)
	teacher.call("PUT", batch, object{"ids": []int{1, 2}, "public": false}, 403)
	teacher.call("PUT", batch, object{"ids": []int{1, 99}, "public": false}, 404)
	student.get("/activities/1")
	student.get("/activities/2")
	if got := root.get("/admin/audit?q=publication"); strings.Contains(got, "homework.publication") {
		t.Fatal(got)
	}
	for _, expected := range []string{`"count":2`, `"count":0`} {
		if got := teacher.call("PUT", batch, object{"ids": []int{1, 3}, "public": false}, 200); !strings.Contains(got, expected) {
			t.Fatal(got)
		}
	}
	student.call("GET", "/activities/1", nil, 404)
	student.call("GET", "/activities/3", nil, 404)
	student.get("/activities/2")
	teacher.call("PUT", batch, object{"ids": []int{1, 3}, "public": true}, 200)
	student.get("/activities/3")
}
