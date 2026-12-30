package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScoreAtomic(t *testing.T) {
	a, root, alice := testSite(t)
	tick := func() {
		t.Helper()
		if err := a.scoreTick(); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	alice.call("GET", "/admin/scores", nil, 403)
	if !strings.Contains(root.get("/users/2"), `"rating":null`) {
		t.Fatal("unrated")
	}
	mustContestExec(t, a.db, `INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted'),(2,'P1001','c','','Accepted'),(1,'P1001','c','','Accepted')`)
	plan, err := scorePlanFor(a.db)
	if err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, "CREATE TRIGGER fail_release BEFORE UPDATE OF current ON score_job BEGIN SELECT raise(ABORT,'fault'); END")
	if plan.publish(a.db) == nil || root.get("/leaders?by=score") != "[]\n" {
		t.Fatal("partial publish")
	}
	mustContestExec(t, a.db, "DROP TRIGGER fail_release")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- plan.publish(a.db) }()
	}
	x, y := <-results, <-results
	if !(x == nil && errors.Is(y, scoreConflict) || y == nil && errors.Is(x, scoreConflict)) {
		t.Fatal(x, y)
	}
	tick()
	var personal struct{ Rating, Families, Release int }
	if err := json.Unmarshal([]byte(root.get("/users/2")), &personal); err != nil || personal.Rating != 612 || personal.Families != 1 {
		t.Fatal(err, personal)
	}
	page := root.get("/rank?by=score&paged=1&size=1&page=2")
	if !strings.Contains(page, `"rank":1`) || !strings.Contains(page, `"id":2`) {
		t.Fatal(page)
	}
	root.get("/users/2/rating-history?paged=1")
	mustContestExec(t, a.db, "UPDATE submissions SET status='Wrong Answer',revision=revision+1 WHERE id=1")
	tick()
	var first int
	if err := a.db.QueryRow("SELECT submission FROM practice_first JOIN rating_current USING(uid,release) WHERE uid=2").Scan(&first); err != nil || first != 2 {
		t.Fatal(err, first)
	}
	mustContestExec(t, a.db, "UPDATE submissions SET status='Wrong Answer' WHERE id=2")
	stale, err := scorePlanFor(a.db)
	if err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, "UPDATE submissions SET status='Accepted',revision=revision+1 WHERE id=1")
	if !errors.Is(stale.publish(a.db), scoreConflict) {
		t.Fatal("stale")
	}
	tick()
	if !strings.Contains(root.get("/users/2"), `"rating":612`) {
		t.Fatal("appeal")
	}
}
func TestScoreUpgrade24(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	original := v24SchemaBaseline(t)
	mustContestExec(t, db, original+`ALTER TABLE activities DROP COLUMN auto_similarity;ALTER TABLE activities DROP COLUMN similarity_generation;
 INSERT INTO users(username,name,password) VALUES('a','a','x'),('b','b','x');
 INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('p','p',4,'','',1,'','','');
 INSERT INTO submissions(uid,problem,language,code,status) VALUES(1,'p','c','','Accepted');
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'','');
 INSERT INTO votes VALUES(1,2,1);PRAGMA user_version=24;`)
	for range 2 {
		if err = migrate(db); err != nil {
			t.Fatal(err)
		}
	}
	a := app{db: db}
	if err = a.scoreTick(); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err = db.QueryRow(`SELECT (SELECT enabled FROM score_job)=0 AND (SELECT count(*) FROM votes)=1 AND (SELECT count(*) FROM submissions)=1 AND (SELECT points FROM rating_current WHERE uid=1)=690 AND (SELECT reason FROM rating_history)='期初成果' AND (SELECT legacy FROM contribution_total WHERE uid=1)=1 AND (SELECT count(*) FROM contribution_month)=0`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}
func TestScoreTenThousand(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	a, _, alice := testSite(t)
	mustContestExec(t, a.db, `WITH RECURSIVE ids(i) AS(SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<10000)
 INSERT INTO users(username,password,name) SELECT 'synthetic'||i,'','test' FROM ids;
 INSERT INTO submissions(uid,problem,language,code,status) SELECT id,'P1001','c','','Accepted' FROM users WHERE username LIKE 'synthetic%'`)
	start := time.Now()
	if err := a.scoreTick(); err != nil {
		t.Fatal(err)
	}
	t.Log("replay", time.Since(start))
	for _, mode := range []string{"legacy", "score", "practice"} {
		board := mode
		if mode == "legacy" {
			board = "score"
		}
		mustContestExec(t, a.db, "UPDATE score_job SET enabled=?", mode != "legacy")
		var reads, writes []time.Duration
		for i := range 25 {
			start = time.Now()
			body := alice.get("/rank?paged=1&size=20&by=" + board)
			reads = append(reads, time.Since(start))
			if !strings.Contains(body, `"total":10000`) {
				t.Fatal(body)
			}
			start = time.Now()
			mustContestExec(t, a.db, fmt.Sprintf("INSERT INTO submissions(uid,problem,language,code,status) VALUES(%d,'P1001','c','','Accepted')", 3+i))
			writes = append(writes, time.Since(start))
		}
		slices.Sort(reads)
		slices.Sort(writes)
		t.Log(mode, "rank p95", reads[23], "insert p95", writes[23])
	}
}

func TestScoreReleaseAndMonth(t *testing.T) {
	a, r, u := testSite(t)
	mustContestExec(t, a.db, `INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted');
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',2,'p','b');
 INSERT INTO votes VALUES(last_insert_rowid(),1,1);`)
	tick := func() {
		t.Helper()
		if err := a.scoreTick(); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	for _, path := range []string{"/users/2", "/rank?by=contribution&period=month&month=" + scoreMonth(), "/leaders?by=contribution"} {
		if s := u.get(path); !strings.Contains(s, `"contribution":1`) {
			t.Fatal(s)
		}
	}
	u.call("GET", "/rank?by=contribution&month=2026-13", nil, 400)
	mustContestExec(t, a.db, "UPDATE problems SET difficulty=4 WHERE id='P1001'")
	var status struct{ Watermark int64 }
	if err := json.Unmarshal([]byte(r.get("/admin/scores")), &status); err != nil {
		t.Fatal(err)
	}
	in := object{"action": "preview", "watermark": status.Watermark, "problem": "P1001", "reason": "test", "evidence": "batch-1"}
	if body := r.post("/admin/scores", in); !strings.Contains(body, `"after":830`) {
		t.Fatal(body)
	}
	if body := u.get("/users/2"); !strings.Contains(body, `"rating":612`) {
		t.Fatal(body)
	}
	in["action"] = "publish"
	r.post("/admin/scores", in)
	r.call("POST", "/admin/scores", in, 409)
	tick()
	if body := u.get("/users/2"); !strings.Contains(body, `"rating":614`) || !strings.Contains(body, "题难校准") {
		t.Fatal(body)
	}
	if err := json.Unmarshal([]byte(r.get("/admin/scores")), &status); err != nil {
		t.Fatal(err)
	}
	in["watermark"] = status.Watermark
	r.call("POST", "/admin/scores", in, 400)
	for _, action := range []string{"disable", "enable"} {
		in["action"] = action
		r.post("/admin/scores", in)
	}
	if body := u.get("/users/2"); !strings.Contains(body, `"rating":614`) {
		t.Fatal(body)
	}
}

func TestScoreDownstreamReplay(t *testing.T) {
	run := func(corrected bool) map[int64]*scoreBook {
		first := ratingContest{ID: 1, End: 10, Rated: true, Rows: []ratingRow{{1, 2, 0}, {2, 0, 0}}}
		if corrected {
			first.Rows[0].Score = 0
			first.Rows[1].Score = 2
		}
		later := ratingContest{ID: 2, End: 20, Rated: true, Rows: []ratingRow{{2, 0, 0}, {3, 1, 0}}, AC: []ratingAC{{3, 5, 16, "x"}}}
		return replayRating(scoreInput{Families: map[string]scoreFamily{"x": {"x", 2000, 0}, "y": {"x", 2000, 0}}, AC: []ratingAC{{3, 6, 20, "y"}}, Contests: []ratingContest{later, first}})
	}
	a, b := run(false), run(true)
	if a[3].C == b[3].C || b[3].Solved["x"].Submission != 5 || len(b[3].Steps) != 1 || encode(a) != encode(run(false)) {
		t.Fatal("later field or ordering")
	}
}
