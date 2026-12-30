package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestContestRatingField(t *testing.T) {
	attempts := []contestAttempt{
		{Account: 1, Person: 1, Problem: "A", Status: "Wrong Answer", Score: 20},
		{Account: 1, Person: 1, Problem: "A", Status: "Accepted", Created: 180, Score: 100},
		{Account: 2, Person: 2, Problem: "A", Status: "Accepted", Created: 2100, Score: 100},
		{Account: 3, Person: 3, Problem: "A", Status: "Runtime Error"},
		{Account: 4, Person: 4, Problem: "A", Status: "Compile Error"},
		{Account: 5, Person: 5, Problem: "A", Status: "Accepted", Team: "group"},
		{Account: 6, Problem: "A", Status: "Accepted"},
	}
	for _, tc := range []struct {
		declared, personal bool
		families           int
		rule               string
		count              int
		status             string
	}{
		{false, true, 2, "ACM", 7, "unrated"}, {true, false, 2, "ACM", 7, "unrated"}, {true, true, 1, "ACM", 7, "unrated"},
		{true, true, 2, "unknown", 7, "pending"}, {true, true, 2, "ACM", 0, "no_evidence"}, {true, true, 2, "ACM", 2, "no_evidence"},
		{true, true, 2, "ACM", 3, "no_evidence"}, {true, true, 2, "ACM", 7, "rated"}, {true, true, 2, "OI", 7, "rated"},
	} {
		f := contestFacts{Declared: tc.declared, Personal: tc.personal, Rule: tc.rule, Attempts: attempts[:tc.count]}
		status, _ := f.calculate(tc.families)
		if status != tc.status || f.Contest.Rated != (tc.status == "rated") {
			t.Fatalf("%+v: %+v", tc, f)
		}
		if status == "rated" {
			rows := f.Contest.Rows
			if len(rows) != 3 || len(f.Contest.AC) != 2 || rows[2].Score != 0 {
				t.Fatal(f)
			}
			if tc.rule == "ACM" && (rows[0].Penalty != 23 || rows[1].Penalty != 35) {
				t.Fatal(rows)
			}
			if tc.rule == "OI" && (rows[0].Score != 100 || rows[1].Score != 100 || rows[0].Penalty != 0) {
				t.Fatal(rows)
			}
		}
	}
	f := contestFacts{Declared: true, Personal: true, Rule: "OI", Attempts: []contestAttempt{
		{Account: 1, Person: 1, Problem: "A", Status: "Wrong Answer", Score: 20},
		{Account: 1, Person: 1, Problem: "A", Status: "Wrong Answer", Score: 10},
		{Account: 2, Person: 2, Problem: "A", Status: "Time Limit Exceeded", Score: 10},
		{Account: 3, Person: 3, Problem: "A", Status: "Output Limit Exceeded"},
	}}
	if status, _ := f.calculate(2); status != "rated" || len(f.Contest.AC) != 0 || f.Contest.Rows[0].Score != 20 {
		t.Fatal(f)
	}
	f.Attempts[0].Score = 0
	f.Attempts[1].Score = 0
	f.Attempts[2].Score = 0
	if status, _ := f.calculate(2); status != "no_evidence" {
		t.Fatal(f)
	}
	for _, v := range []contestAttempt{{Status: "Running"}, {Status: "System Error"}, {Status: "Accepted", InFlight: true}, {Account: 7, Person: 1, Status: "Accepted"}} {
		f.Attempts = append(f.Attempts[:3], v)
		if status, _ := f.calculate(2); status != "pending" {
			t.Fatal(f)
		}
	}
}

func TestContestRatingPolicyAndRevision(t *testing.T) {
	a, root, user := testSite(t)
	for _, name := range []string{"bob", "instructor", "unrelated"} {
		root.post("/admin/users", object{"username": name, "password": "test-only-123"})
	}
	mustContestExec(t, a.db, `UPDATE users SET role='TEACHER' WHERE username IN ('instructor','unrelated');
 INSERT INTO problems(id,title,difficulty,statement,tests,checker,uploader,tags,source,public) VALUES('R2','R2',1,'{}','[]','','','[]','',1);`)
	owner, other, guest := &client{t, root.h, ""}, &client{t, root.h, ""}, &client{t, root.h, ""}
	owner.login("instructor")
	other.login("unrelated")
	now := time.Now().Unix()
	body := object{"kind": "contest", "title": "synthetic", "start": now + 600, "end": now + 3600, "public": true, "rule": "ACM", "items": []string{"P1001", "R2"}, "teamSize": 1, "ratingEnabled": true, "ratingMaterials": "独立作答，闭卷", "autoSimilarityCheck": true}
	const path = "/admin/activities/1"
	const preview = path + "/rating-preview"
	const confirm = path + "/rating-confirm"
	mustContestExec(t, a.db, "UPDATE problem_family SET family='P1001' WHERE problem='R2'")
	owner.call("POST", "/admin/activities", body, 400)
	mustContestExec(t, a.db, "UPDATE problem_family SET family='R2' WHERE problem='R2'")
	owner.post("/admin/activities", body)
	guest.call("GET", preview, nil, 401)
	user.call("GET", preview, nil, 403)
	other.call("GET", preview, nil, 403)
	other.call("POST", confirm, object{"token": "x"}, 403)
	if r := root.get(preview); !strings.Contains(r, "pending") {
		t.Fatal(r)
	}
	delete(body, "autoSimilarityCheck")
	delete(body, "ratingEnabled")
	delete(body, "ratingMaterials")
	owner.call("PUT", path, body, 200)
	if r := owner.get(path); !strings.Contains(r, `"autoSimilarityCheck":true`) || !strings.Contains(r, `"ratingEnabled":true`) {
		t.Fatal(r)
	}
	body["start"] = now - 3600
	body["end"] = now - 10
	mustContestExec(t, a.db, "UPDATE activities SET start=?,end=? WHERE id=1", body["start"], body["end"])
	mustContestExec(t, a.db, "UPDATE contest_rating_policy SET locked_at=? WHERE activity=1", body["start"])
	body["ratingEnabled"] = false
	owner.call("PUT", path, body, 400)
	body["ratingEnabled"] = true
	body["rule"] = "OI"
	owner.call("PUT", path, body, 400)
	body["rule"] = "ACM"
	body["autoSimilarityCheck"] = false
	owner.call("PUT", path, body, 200)
	owner.call("PUT", path, body, 200)
	var gen int
	if err := a.db.QueryRow("SELECT similarity_generation FROM activities WHERE id=1").Scan(&gen); err != nil || gen != 2 {
		t.Fatal(gen, err)
	}
	mustContestExec(t, a.db, `INSERT INTO submissions(uid,problem,activity,language,code,status,created)
 VALUES (2,'P1001',1,'python','sample','Accepted',unixepoch()-100),
 (3,'P1001',1,'python','sample','Wrong Answer',unixepoch()-90),
 (3,'R2',1,'python','sample','Accepted',unixepoch()+30)`)
	read := func() contestPreview {
		var p contestPreview
		if err := json.Unmarshal([]byte(owner.get(preview)), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := read()
	if !p.CanConfirm || !p.Rated || p.Participants != 2 || p.ACCount != 1 {
		t.Fatalf("%+v", p)
	}
	if c, err := ratingContests(a.db); err != nil || len(c) != 0 {
		t.Fatal(c, err)
	}
	req := object{"token": p.Token, "revision": 0}
	owner.post(confirm, req)
	owner.post(confirm, req)
	mustContestExec(t, a.db, "UPDATE submissions SET status='Wrong Answer',revision=revision+1 WHERE id=1")
	owner.call("POST", confirm, req, 409)
	p = read()
	if p.Status != "changed" || p.Rated || p.Revision != 1 {
		t.Fatal(p)
	}
	if c, err := ratingContests(a.db); err != nil || len(c) != 1 || !c[0].Rated || len(c[0].AC) != 1 {
		t.Fatal(c, err)
	}
	req = object{"token": p.Token, "revision": 1}
	owner.call("POST", confirm, req, 400)
	req["reason"] = "合成重判"
	root.post(confirm, req)
	if c, err := ratingContests(a.db); err != nil || len(c) != 1 || c[0].Rated || len(c[0].AC) != 0 {
		t.Fatal(c, err)
	}
	if p = read(); p.Status != "confirmed" || p.Revision != 2 || p.CanConfirm {
		t.Fatal(p)
	}
	var ok bool
	if err := a.db.QueryRow(`SELECT (SELECT count(*) FROM contest_rating_revision)=2 AND (SELECT count(*) FROM score_event WHERE kind='contest')=2 AND (SELECT count(*) FROM admin_audit WHERE action='contest.rating.confirm')=2`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}

func TestContestRatingPracticeAndLegacy(t *testing.T) {
	a, r, u := testSite(t)
	now := time.Now().Unix()
	v := object{"kind": "contest", "title": "练习", "start": now - 600, "end": now - 10, "public": true, "rule": "OI", "items": []string{"P1001"}, "teamSize": 1}
	r.post("/admin/activities", v)
	r.post("/admin/activities", v)
	mustContestExec(t, a.db, `DELETE FROM contest_rating_policy WHERE activity=2;
 INSERT INTO submissions(uid,problem,activity,language,code,status,created)
 VALUES (2,'P1001',1,'python','a','Accepted',unixepoch()-100),(2,'P1001',2,'python','b','Accepted',unixepoch()-90)`)
	v["autoSimilarityCheck"] = true
	r.call("PUT", "/admin/activities/2", v, 200)
	if p := r.get("/admin/activities/2/rating-preview"); !strings.Contains(p, "legacy") {
		t.Fatal(p)
	}
	if c, err := ratingContests(a.db); err != nil || len(c) != 1 || c[0].ID != 1 || c[0].Rated || len(c[0].AC) != 1 {
		t.Fatal(c, err)
	}
	mustContestExec(t, a.db, "UPDATE problems SET public=0 WHERE id='P1001'")
	if c, err := ratingContests(a.db); err != nil || len(c) != 1 || len(c[0].AC) != 0 {
		t.Fatal(c, err)
	}
	v["kind"] = "training"
	r.call("POST", "/admin/activities", v, 400)
	u.call("PUT", "/admin/activities/1/rating-binding", object{}, 403)
}
