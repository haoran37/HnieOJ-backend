package main

import (
	"strings"
	"testing"
	"time"
)

func TestCollegeRenameAndHomeworkRoster(t *testing.T) {
	_, admin, alice := testSite(t)
	admin.call("PUT", "/admin/classes", []group{
		{"101", "21", "软件01", "2025", "信息学院"},
		{"102", "21", "软件02", "2025", "信息学院"},
		{"201", "22", "软件01", "2025", "理学院"},
	}, 200)
	admin.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	for _, user := range []struct{ name, class, college string }{
		{"sam", "101", ""}, {"bob", "201", ""}, {"kim", "", "21"},
	} {
		admin.post("/admin/users", object{"username": user.name, "password": "test-only-123",
			"extra": personal{ClassID: user.class, CollegeID: user.college}})
	}
	alice.login("alice")
	sam, bob, kim := &client{t, alice.h, ""}, &client{t, alice.h, ""}, &client{t, alice.h, ""}
	sam.login("sam")
	bob.login("bob")
	kim.login("kim")
	now := time.Now().Unix()
	hw := object{"kind": "homework", "title": "限定练习", "rule": "OI", "public": true, "teamSize": 1,
		"start": now - 60, "end": now + 3600, "classIds": []string{"101"}, "items": []string{"P1001"},
		"accountNames": []string{"alice"}}
	admin.post("/admin/activities", hw)
	college := "/admin/colleges/21/name"
	alice.call("PUT", college, object{"name": "计算机学院"}, 403)
	admin.call("PUT", college, object{"name": "计算机学院"}, 200)
	admin.call("PUT", college, object{"name": "计算机学院"}, 200)
	if got := admin.get("/classes"); strings.Count(got, "计算机学院") != 2 || !strings.Contains(got, "理学院") {
		t.Fatal(got)
	}
	for _, user := range []*client{alice, sam, kim} {
		if got := user.get("/me"); !strings.Contains(got, "计算机学院") {
			t.Fatal(got)
		}
	}
	if got := bob.get("/me"); !strings.Contains(got, "理学院") {
		t.Fatal(got)
	}
	if got := admin.get("/activities/1"); !strings.Contains(got, `"studentCount":1`) {
		t.Fatal(got)
	}
	if got := sam.get("/activities?kind=homework&user=3"); strings.Contains(got, "限定练习") {
		t.Fatal(got)
	}
	alice.get("/problems/P1001?activity=1")
	sam.call("GET", "/problems/P1001?activity=1", nil, 403)
	if got := admin.get("/admin/audit?q=college.rename"); strings.Count(got, "college.rename") != 1 {
		t.Fatal(got)
	}
	hw["accountNames"] = []string{"sam", "bob"}
	admin.call("PUT", "/admin/activities/1", hw, 400)
	if got := admin.get("/admin/activities/1/accounts"); !strings.Contains(got, "alice") || strings.Contains(got, "sam") {
		t.Fatal(got)
	}
	delete(hw, "accountNames")
	admin.call("PUT", "/admin/activities/1", hw, 200)
	sam.call("GET", "/problems/P1001?activity=1", nil, 403)
	hw["accountNames"] = []string{}
	admin.call("PUT", "/admin/activities/1", hw, 200)
	sam.get("/problems/P1001?activity=1")
	bob.call("GET", "/problems/P1001?activity=1", nil, 403)
}
