package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestRankUsesClassCatalogAndAcceptedSubmissions(t *testing.T) {
	a, root, alice := testSite(t)
	root.call("PUT", "/admin/classes", []group{
		{"101", "11", "软件01", "2025", "信息学院"},
		{"102", "12", "软件01", "2024", "理学院"},
	}, 200)
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123", "extra": personal{ClassID: "102"}})
	for _, row := range []struct {
		uid    int
		status string
	}{{2, "Accepted"}, {2, "Accepted"}, {2, "Wrong Answer"}, {3, "Accepted"}} {
		if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,language,code,status) VALUES(?,'P1001','python','print(0)',?)", row.uid, row.status); err != nil {
			t.Fatal(err)
		}
	}
	rank := func(filters string, want int) []struct{ ID, Solved, Accepted, Total, Duplicate int } {
		t.Helper()
		var page struct {
			Rows  []struct{ ID, Solved, Accepted, Total, Duplicate int }
			Total int
		}
		body := alice.get("/rank?paged=1" + filters)
		if err := json.Unmarshal([]byte(body), &page); err != nil || page.Total != want || len(page.Rows) != want {
			t.Fatalf("%s: %s (%v)", filters, body, err)
		}
		return page.Rows
	}
	row := rank("&collegeId=11&grade=2025&classId=101", 1)[0]
	if row.ID != 2 || row.Accepted != 2 || row.Solved != 1 || row.Total != 3 || row.Duplicate != 2 {
		t.Fatalf("unexpected rank statistics: %+v", row)
	}
	rank("&collegeId=11&classId=102", 0)
	rank("&grade=2024", 1)
	rank("&class=%E8%BD%AF%E4%BB%B601", 2)
}

func TestMetricRankMatchesPublicProfiles(t *testing.T) {
	a, root, alice := testSite(t)
	guest := &client{t, root.h, ""}
	root.call("PUT", "/admin/classes", []group{{"101", "11", "软件01", "2025", "信息学院"}}, 200)
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	alice.login("alice")
	if _, err := a.db.Exec(`INSERT INTO submissions(uid,problem,language,code,status,score) VALUES
 (2,'P1001','python','print(0)','Accepted',100),
 (2,'P1001','python','print(0)','Accepted',100),
 (2,'P1002','python','print(0)','Wrong Answer',30),
 (1,'P1001','python','print(0)','Accepted',100)`); err != nil {
		t.Fatal(err)
	}
	postID := func(body string) int64 {
		t.Helper()
		var res struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil || res.ID <= 0 {
			t.Fatalf("missing id in response: %s (%v)", body, err)
		}
		return res.ID
	}
	d1 := postID(alice.post("/posts", object{"kind": "discuss", "title": "公开讨论", "body": "讨论正文"}))
	root.post(fmt.Sprintf("/posts/%d/vote", d1), object{"direction": 1})
	d2 := postID(root.post("/posts", object{"kind": "discuss", "title": "准备下架的讨论", "body": "下架后隐藏回复", "published": true}))
	r1 := postID(alice.post("/posts", object{"parent": d2, "body": "回复正文"}))
	root.post(fmt.Sprintf("/posts/%d/vote", r1), object{"direction": 1})
	root.call("PUT", fmt.Sprintf("/posts/%d", d2), object{"title": "已下架", "body": "下架后隐藏回复", "published": false}, 200)
	a1 := postID(root.post("/posts", object{"kind": "announcement", "title": "未来公告", "body": "尚未发布", "published": true, "starts": time.Now().Unix() + 3600}))
	root.post(fmt.Sprintf("/posts/%d/vote", a1), object{"direction": 1})
	n1 := postID(root.post("/admin/notices", object{"title": "定向通知", "body": "仅 Alice 可读", "recipients": []int{2}}))
	alice.post(fmt.Sprintf("/posts/%d/vote", n1), object{"direction": 1})

	type row struct{ ID, Points int }
	check := func(path string, dst any) {
		t.Helper()
		body := guest.get(path)
		if err := json.Unmarshal([]byte(body), dst); err != nil {
			t.Fatalf("%s: %v (%s)", path, err, body)
		}
	}
	for by, want := range map[string]int{"score": 130, "contribution": 1} {
		var top []row
		check("/leaders?by="+by, &top)
		if len(top) == 0 || top[0] != (row{2, want}) {
			t.Fatalf("%s homepage: %+v", by, top)
		}
		if by == "contribution" && len(top) != 1 {
			t.Fatalf("non-public votes in contributions: %+v", top)
		}
		var page struct {
			Rows  []row
			Total int
		}
		check("/rank?paged=1&by="+by+"&classId=101&size=1", &page)
		if page.Total != 1 || len(page.Rows) != 1 || page.Rows[0] != top[0] {
			t.Fatalf("%s rank page: %+v", by, page)
		}
	}
	var profile struct{ Rating, Contribution int }
	check("/users/2", &profile)
	if profile.Rating != 130 || profile.Contribution != 1 {
		t.Fatalf("inconsistent profile: %+v", profile)
	}
}
