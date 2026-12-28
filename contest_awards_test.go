package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestContestAwardBatch(t *testing.T) {
	a, root, user := testSite(t)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	now := time.Now().Unix()
	root.post("/admin/activities", object{"kind": "contest", "title": "校园编程赛", "public": true, "rule": "ACM", "start": now - 1000, "end": now + 100, "teamSize": 1, "items": []string{"P1001"}})
	user.post("/activities/1/join", object{})
	url := "/admin/activities/1/awards"
	user.call("POST", url, object{}, 403)
	root.call("POST", url, object{"ids": []int{2}, "title": "优秀奖"}, 400)
	if _, err := a.db.Exec("UPDATE activities SET end=? WHERE id=1", now-1); err != nil {
		t.Fatal(err)
	}
	root.call("POST", url, object{"ids": []int{2, 3}, "title": "优秀奖"}, 400)
	if result := root.get(url); result != "[]\n" {
		t.Fatal(result)
	}
	if r := root.post(url, object{"ids": []int{2}, "title": "优秀奖", "body": "校园赛奖项"}); !strings.Contains(r, `"created":1`) {
		t.Fatal(r)
	}
	if r := root.post(url, object{"ids": []int{2}, "title": "优秀奖", "body": "重复提交"}); !strings.Contains(r, `"skipped":1`) {
		t.Fatal(r)
	}
	var profile struct{ AwardDetails []award }
	if err := json.Unmarshal([]byte(user.get("/users/2")), &profile); err != nil {
		t.Fatal(err)
	}
	if len(profile.AwardDetails) != 1 || profile.AwardDetails[0].Title != "优秀奖" {
		t.Fatal(profile)
	}
	if got := root.get(url); !strings.Contains(got, "校园编程赛") {
		t.Fatal(got)
	}
	root.call("DELETE", "/admin/awards/1", nil, 200)
	if result := root.get(url); result != "[]\n" {
		t.Fatal(result)
	}
	if r := root.post(url, object{"ids": []int{2}, "title": "优秀奖"}); !strings.Contains(r, `"created":1`) {
		t.Fatal(r)
	}
}

func TestContestFreezeAndStableAttribution(t *testing.T) {
	a, root, alice := testSite(t)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	now := time.Now().Unix()
	root.post("/admin/activities", object{"kind": "contest", "title": "封榜联调", "public": true, "rule": "ACM", "start": now - 5400, "end": now + 900, "freeze": 30, "teamSize": 1, "items": []string{"P1001"}})
	alice.post("/activities/1/join", object{})
	for _, run := range []struct {
		at     int64
		status string
		score  int
	}{
		{now - 6000, "Accepted", 100}, {now - 1000, "Wrong Answer", 0}, {now - 600, "Accepted", 100},
	} {
		_, err := a.db.Exec("INSERT INTO submissions(uid,problem,activity,language,code,created,status,score) VALUES(2,'P1001',1,'python','print(0)',?,?,?)", run.at, run.status, run.score)
		if err != nil {
			t.Fatal(err)
		}
	}
	if r := alice.get("/activities/1"); !strings.Contains(r, `"score":0`) || !strings.Contains(r, `"results":{"P1001":-1}`) {
		t.Fatal(r)
	}
	if r := root.get("/activities/1"); !strings.Contains(r, `"results":{"P1001":1}`) {
		t.Fatal(r)
	}
	if csv := alice.get("/activities/1/scoreboard/csv"); !strings.Contains(csv, "WA 1") || strings.Contains(csv, "AC ") {
		t.Fatal(csv)
	}
	workbook, err := excelize.OpenReader(bytes.NewBufferString(root.get("/activities/1/scoreboard/xlsx")))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := workbook.GetRows("Sheet1")
	workbook.Close()
	if err != nil || len(rows) != 2 || !strings.Contains(rows[1][4], "AC ") {
		t.Fatalf("%v %v", rows, err)
	}
	if csvText("=标题") != "'=标题" {
		t.Fatal("spreadsheet text was not preserved")
	}
	root.post("/admin/users/2/transfer", object{"target": 3})
	if r := root.get("/activities/1"); !strings.Contains(r, "alice") || !strings.Contains(r, `"results":{"P1001":1}`) {
		t.Fatal(r)
	}
	root.call("DELETE", "/admin/activities/1/members/2", nil, 409)
	if _, err := a.db.Exec("UPDATE activities SET end=? WHERE id=1", now-1); err != nil {
		t.Fatal(err)
	}
	if r := alice.get("/activities/1"); !strings.Contains(r, `"results":{"P1001":1}`) {
		t.Fatal(r)
	}
}
