package main

import (
	"strings"
	"testing"
	"time"
)

func TestAdminAndStudentFlow(t *testing.T) {
	_, root, u := testSite(t)
	for _, path := range []string{"/admin/dashboard", "/admin/users?paged=1", "/admin/problems?paged=1", "/activities?kind=contest&scope=INTERNAL&paged=1", "/posts?kind=announcement&paged=1", "/users/1", "/admin/rejudge?paged=1", "/requests?all=1&paged=1", "/tag-groups"} {
		root.get(path)
	}
	root.call("PUT", "/admin/tag-groups", []object{{"title": "类别", "tags": []string{"入门"}}}, 200)
	if !strings.Contains(u.get("/tag-groups"), "入门") {
		t.Fatal("tag was not persisted")
	}
	root.post("/posts", object{"kind": "announcement", "title": "future", "body": "hidden", "published": true, "starts": time.Now().Unix() + 600})
	if strings.Contains(u.get("/posts?kind=announcement&manage=1"), "future") {
		t.Fatal("future announcement leaked")
	}
	if !strings.Contains(root.get("/posts?kind=announcement&manage=1"), "future") {
		t.Fatal("missing announcement")
	}
	data := object{"recipients": []int{2}, "title": "student only", "body": "private", "category": "SYSTEM"}
	u.call("POST", "/admin/notices", data, 403)
	root.post("/admin/notices", data)
	if !strings.Contains(u.get("/posts?kind=notice"), "private") || strings.Contains(root.get("/posts?kind=notice"), "private") {
		t.Fatal("incorrect notification recipients")
	}
	contest := object{"title": "school", "kind": "contest", "rule": "ACM", "items": []string{"P1001"}, "teamSize": 1, "public": true, "end": time.Now().Unix() + 600, "accounts": []int{2}}
	root.post("/admin/activities", contest)
	root.call("POST", "/activities/1/join", object{}, 403)
	u.post("/activities/1/join", object{})
	if !strings.Contains(root.get("/admin/activities/1/members"), "alice") {
		t.Fatal("missing contest member")
	}
	u.get("/problems/P1001?activity=1")
	u.post("/submissions", object{"problem": "P1001", "language": "cpp", "code": "int main(){}"})
	root.post("/admin/rejudge", object{"problem": "P1001"})
	if !strings.Contains(root.get("/admin/rejudge?paged=1"), "totalCount") {
		t.Fatal("missing rejudge task")
	}
	root.get("/admin/rejudge/1")
}
