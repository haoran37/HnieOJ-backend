package main

import (
	"strings"
	"testing"
	"time"
)

func TestDailyLookupAndDiscussion(t *testing.T) {
	a, _, user := testSite(t)
	guest := &client{t, user.h, ""}
	guest.call("GET", "/users/search", nil, 400)
	user.post("/posts", object{"kind": "discuss", "title": "topic", "body": "body"})
	user.post("/posts", object{"parent": 1, "body": "reply"})
	user.post("/posts", object{"parent": 2, "body": "comment"})
	if _, err := a.db.Exec("UPDATE users SET name=username WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if v := guest.get("/posts/1"); !strings.Contains(v, "匿名用户") || strings.Contains(v, "alice") {
		t.Fatal(v)
	}
	if _, err := a.db.Exec("UPDATE users SET name='Twin', class='CS1' WHERE id IN (1,2)"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/posts?kind=discuss&q=Twin", "/posts/1", "/posts?parent=1", "/posts?parent=2"} {
		if v := guest.get(path); !strings.Contains(v, `"author":"Twin"`) || strings.Contains(v, "alice") {
			t.Fatal(path, v)
		}
	}
	if v := guest.get("/users/search?name=Twin&class=CS1&paged=1&size=1&page=2"); !strings.Contains(v, `"total":2`) || !strings.Contains(v, `"id":2`) {
		t.Fatal(v)
	}
	if v := guest.get("/users/search?studentId=alice&name=Twin&class=CS1"); !strings.Contains(v, `"id":2`) || strings.Contains(v, "email") {
		t.Fatal(v)
	}
	for _, path := range []string{"studentId=ali", "studentId=alice&class=other", "studentId=alice&name=other"} {
		if v := guest.get("/users/search?" + path); strings.Contains(v, "Twin") {
			t.Fatal(v)
		}
	}
}

func TestDailyStatementSearch(t *testing.T) {
	a, _, user := testSite(t)
	if _, err := a.db.Exec(`UPDATE problems SET statement=json_set(statement,
 '$.body','bodyOnly','$.input','inputOnly','$.output','outputOnly','$.hint','hintOnly'),
 checker='hiddenChecker',public=(id='P1001') WHERE id IN ('P1001','P1002')`); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"bodyOnly", "inputOnly", "outputOnly", "hintOnly"} {
		path := "/problems?paged=1&q=" + term
		if v := user.get(path); !strings.Contains(v, `"total":0`) {
			t.Fatal(v)
		}
		if v := user.get(path + "&full=1"); !strings.Contains(v, `"total":1`) || !strings.Contains(v, "P1001") {
			t.Fatal(v)
		}
		if v := user.get(path + "&full=1&difficulty=1&tagName=入门&source=HNIEOJ&size=1&page=2"); !strings.Contains(v, `"total":1`) || strings.Contains(v, "P1001") {
			t.Fatal(v)
		}
	}
	for _, term := range []string{"hiddenChecker", "-12%208"} {
		if v := user.get("/problems?full=1&q=" + term); strings.Contains(v, "P1001") {
			t.Fatal(v)
		}
	}
}

func TestDailyContestScope(t *testing.T) {
	_, root, _ := testSite(t)
	now := time.Now().Unix()
	v := object{"kind": "contest", "scope": "USER", "title": "Test", "rule": "ACM", "items": []string{"P1001"}, "start": now + 600, "end": now + 3600, "public": true, "teamSize": 1}
	if msg := root.call("POST", "/admin/activities", v, 400); !strings.Contains(msg, "暂未开放") {
		t.Fatal(msg)
	}
	v["scope"] = "INTERNAL"
	root.post("/admin/activities", v)
}
