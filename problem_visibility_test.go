package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestProblemPublicationKeepsContestAccessAndRollsBack(t *testing.T) {
	_, root, alice := testSite(t)
	for _, username := range []string{"teacher1", "assistant1"} {
		root.post("/admin/users", object{"username": username, "password": "test-only-123"})
	}
	root.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TEACHER"}, 200)
	root.call("PUT", "/admin/permissions", object{"ids": []int{4}, "role": "TA"}, 200)
	teacher, ta, guest := &client{t, root.h, ""}, &client{t, root.h, ""}, &client{t, root.h, ""}
	teacher.login("teacher1")
	ta.login("assistant1")
	now := time.Now().Unix()
	root.post("/admin/activities", object{
		"kind": "contest", "title": "私有题验收", "rule": "ACM", "items": []string{"P1001"}, "teamSize": 1,
		"public": true, "start": now - 60, "end": now + 300,
	})
	alice.post("/activities/1/join", object{})

	path := "/admin/problem-visibility"
	data := object{"ids": []string{"P1001", "P1002"}, "public": false}
	ta.call("PUT", path, data, 403)
	alice.call("PUT", path, data, 403)
	teacher.call("PUT", path, object{"ids": []string{"P1001", "missing"}, "public": false}, 404)
	guest.get("/problems/P1001")
	before := teacher.get("/admin/problems/P1001")
	teacher.call("PUT", path, data, 200)
	guest.call("GET", "/problems/P1001", nil, 404)
	guest.call("GET", "/problems/P1002", nil, 404)
	guest.call("GET", "/problems/P1001?activity=1", nil, 403)
	alice.get("/problems/P1001?activity=1")
	if body := teacher.get("/admin/problems?visibility=private&size=1&paged=1"); !strings.Contains(body, `"total":2`) {
		t.Fatal(body)
	}
	if body := teacher.call("PUT", path, data, 200); !strings.Contains(body, `"count":0`) {
		t.Fatal(body)
	}
	data["public"] = true
	teacher.call("PUT", path, data, 200)
	guest.get("/problems/P1001")
	var first, last problem
	if err := json.Unmarshal([]byte(before), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(teacher.get("/admin/problems/P1001")), &last); err != nil {
		t.Fatal(err)
	}
	if encode(first) != encode(last) {
		t.Fatal("publication modified saved problem content")
	}
	if body := root.get("/admin/audit?q=problem.visibility&paged=1"); !strings.Contains(body, `"total":2`) {
		t.Fatal(body)
	}
}

func TestProblemSourceListAndFilterUseIndividualNames(t *testing.T) {
	a, _, student := testSite(t)
	if _, err := a.db.Exec("UPDATE problems SET source='课程训练, HNIEOJ' WHERE id='P1001'"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("UPDATE problems SET source='私有来源',public=0 WHERE id='P1002'"); err != nil {
		t.Fatal(err)
	}
	if body := student.get("/sources"); !strings.Contains(body, `"课程训练"`) || !strings.Contains(body, `"HNIEOJ"`) ||
		strings.Contains(body, "课程训练, HNIEOJ") || strings.Contains(body, "私有来源") {
		t.Fatal(body)
	}
	if body := student.get("/problems?source=HNIEOJ&paged=1"); !strings.Contains(body, `"id":"P1001"`) || strings.Contains(body, `"id":"P1002"`) {
		t.Fatal(body)
	}
}
