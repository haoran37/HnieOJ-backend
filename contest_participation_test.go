package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestContestJoinAndCancellation(t *testing.T) {
	a, root, alice := testSite(t)
	now := time.Now().Unix()

	// Personal contest: personal account joins/cancels before start.
	root.post("/admin/activities", object{"kind": "contest", "title": "个人赛取消", "public": true, "rule": "ACM", "start": now + 3600, "end": now + 7200, "teamSize": 1, "items": []string{"P1001"}})

	// Team contest (must be private) with a contest-scoped team account binding alice.
	tcRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "团队账号赛",
		"public":     false,
		"rule":       "ACM",
		"accessMode": "private",
		"rankName":   "name",
		"start":      now + 3600,
		"end":        now + 7200,
		"teamSize":   2,
		"items":      []string{"P1001"},
	})
	var tc struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(tcRaw), &tc); err != nil || tc.ID <= 0 {
		t.Fatalf("create team contest: %s %v", tcRaw, err)
	}
	tcID := jsonNum(tc.ID)

	teamRaw := root.post("/admin/contests/"+tcID+"/accounts", object{
		"name":     "阿尔法队",
		"password": "TeamPassword123!",
		"members":  []string{"alice"},
	})
	var teamCreated struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal([]byte(teamRaw), &teamCreated); err != nil || teamCreated.ID <= 0 || teamCreated.Username == "" {
		t.Fatalf("create team account: %s %v", teamRaw, err)
	}
	root.call("PUT", "/admin/activities/"+tcID+"/publication", object{"public": true}, 200)

	teamClient := &client{t, alice.h, ""}
	teamClient.post("/auth/login", object{"username": teamCreated.Username, "password": "TeamPassword123!"})

	// Team account blocked from personal contest.
	teamClient.call("POST", "/activities/1/join", object{}, 403)
	alice.post("/activities/1/join", object{})
	alice.call("DELETE", "/activities/1/join", nil, 200)
	alice.call("DELETE", "/activities/1/join", nil, 404)
	alice.post("/activities/1/join", object{})

	if _, err := a.db.Exec("UPDATE activities SET start=? WHERE id=1", now-60); err != nil {
		t.Fatal(err)
	}
	alice.call("DELETE", "/activities/1/join", nil, 409)
	if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(2,'P1001',1,'python','print(1)','Accepted',100)"); err != nil {
		t.Fatal(err)
	}
	if got := alice.get("/activities/1"); !strings.Contains(got, `"solved":true`) {
		t.Fatal(got)
	}

	// Team contest: personal account blocked; team account scoreboard includes bound members.
	alice.call("POST", "/activities/"+tcID+"/join", object{}, 403)
	if _, err := a.db.Exec("UPDATE activities SET start=? WHERE id=?", now-60, tc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(?,'P1001',?,'python','print(1)','Accepted',100)", teamCreated.ID, tc.ID); err != nil {
		t.Fatal(err)
	}
	board := teamClient.get("/activities/" + tcID + "/scoreboard")
	if !strings.Contains(board, `"阿尔法队"`) || !strings.Contains(board, `"members":["alice"]`) {
		t.Fatalf("expected team name and bound members on scoreboard, got: %s", board)
	}

	// Even before start, recorded results prevent cancellation.
	root.post("/admin/activities", object{"kind": "contest", "title": "历史成绩保护", "public": true, "rule": "ACM", "start": now + 3600, "end": now + 7200, "teamSize": 1, "items": []string{"P1001"}})
	alice.post("/activities/3/join", object{})
	if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(2,'P1001',3,'python','print(1)','Accepted',100)"); err != nil {
		t.Fatal(err)
	}
	alice.call("DELETE", "/activities/3/join", nil, 409)
}
