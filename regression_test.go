package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestQAConnectionReplacement(t *testing.T) {
	a, _, _ := testSite(t)
	var before, after, busy int
	if err := a.db.QueryRow("PRAGMA foreign_keys").Scan(&before); err != nil {
		t.Fatal(err)
	}
	a.db.SetMaxIdleConns(0)
	if err := a.db.QueryRow("PRAGMA foreign_keys").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	_, err := a.db.Exec("INSERT INTO members(activity,uid) VALUES(99999,2)")
	if before != 1 || after != 1 || busy != 5000 || err == nil {
		t.Errorf("foreign_keys=%d -> %d, busy_timeout=%d, orphan insert err=%v", before, after, busy, err)
	}
}

func TestQAPrivateProblemImage(t *testing.T) {
	a, root, user := testSite(t)
	if _, err := a.db.Exec("UPDATE problems SET public=0,statement=json_set(statement,'$.body','![chart](/api/resources/1)') WHERE id='P1001'; INSERT INTO resources(owner,problem,kind,mime,data) VALUES(1,'P1001','image','image/png',x'89504e470d0a1a0a')"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	root.post("/admin/activities", object{"kind": "contest", "title": "chart", "public": true, "rule": "ACM", "start": now - 60, "end": now + 3600, "teamSize": 1, "items": []string{"P1001"}})
	user.call("GET", "/resources/1?activity=1", nil, 403)
	user.post("/activities/1/join", object{})
	user.call("GET", "/resources/1", nil, 404)
	if !strings.Contains(user.get("/problems/P1001?activity=1"), "/api/resources/1?activity=1") {
		t.Fatal("fixture")
	}
	user.call("GET", "/resources/1?activity=1", nil, 200)
}

func TestQATransferContest(t *testing.T) {
	a, root, alice := testSite(t)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	now := time.Now().Unix()
	root.post("/admin/activities", object{"kind": "contest", "title": "qa", "public": true, "rule": "OI", "start": now - 10, "end": now + 3600, "teamSize": 1, "items": []string{"P1001"}})
	alice.post("/activities/1/join", object{})
	if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(2,'P1001',1,'python','print(0)','Accepted',100)"); err != nil {
		t.Fatal(err)
	}
	root.post("/admin/users/2/transfer", object{"target": 3})
	var page struct {
		Problems []struct {
			Score  int
			Solved bool
		}
		Board []standing
	}
	if err := json.Unmarshal([]byte(alice.get("/activities/1")), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Board) != 1 || len(page.Problems) != 1 {
		t.Fatal("fixture")
	}
	if page.Board[0].Score != 100 || !page.Problems[0].Solved || page.Problems[0].Score != page.Board[0].Score {
		t.Errorf("board %s=%d problem score=%d solved=%t", page.Board[0].Name, page.Board[0].Score, page.Problems[0].Score, page.Problems[0].Solved)
	}
}
