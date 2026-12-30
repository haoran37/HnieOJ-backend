package main

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/haoran37/HnieOJ-backend/internal/similarity"
)

func simFixture(t *testing.T, n int) *app {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "fixture.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if err = migrate(db); err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, db, `INSERT INTO activities(kind,title,body,rule,start,end,public,password,class,teamSize,freeze,author,auto_similarity)
 VALUES('contest','旧赛','','ACM',10,20,0,'','',1,0,'owner',1),('contest','其他','','ACM',10,20,0,'','',1,0,'other',0);
 INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('P','例题',1,'[]','',0,'{}','[]','');
 INSERT INTO items(activity,problem,position) VALUES(1,'P',1);`)
	for i := 1; i <= n; i++ {
		mustContestExec(t, db, "INSERT INTO users(id,username,name,password) VALUES(?,?,?,'x')", i, fmt.Sprint("user", i), fmt.Sprint("合成", i))
		mustContestExec(t, db, `INSERT INTO submissions(uid,problem,activity,language,code,created,status,score) VALUES(?,'P',1,'C++17',?,10,'Accepted',50)`, i, fmt.Sprintf("int f(){return %d;}", i))
	}
	return &app{db: db, testRoot: filepath.Join(dir, "testdata")}
}

func simAssert(t *testing.T, a *app, query string, want any) {
	t.Helper()
	var v any
	if err := a.db.QueryRow(query).Scan(&v); err != nil || fmt.Sprint(v) != fmt.Sprint(want) {
		t.Fatalf("%s: got %v want %v (%v)", query, v, want, err)
	}
}

func simCall(a *app, role, username, path, body string) (any, error) {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req := httptest.NewRequest(method, "/api/admin/contests/1/similarity/runs"+path, strings.NewReader(body))
	req.SetPathValue("id", "1")
	prefix, _, _ := strings.Cut(path, "?")
	keys := strings.Split(prefix, "/")
	if len(keys) > 1 {
		req.SetPathValue("run", keys[1])
		keys[1] = "{run}"
	}
	if len(keys) > 3 {
		req.SetPathValue("pair", keys[3])
		keys[3] = "{pair}"
	}
	return simRoute(strings.Join(keys, "/"))(&request{app: a, Request: req, user: User{Username: username, Role: role}})
}

func simOwner(t *testing.T, a *app, path, body string) any {
	t.Helper()
	v, err := simCall(a, "TEACHER", "owner", path, body)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

func TestSimilarityQueue(t *testing.T) {
	a := simFixture(t, 2)
	mustContestExec(t, a.db, "UPDATE submissions SET status='Pending' WHERE id=2")
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if i%2 == 0 {
				if err := simScanQueue(a.db); err != nil {
					t.Error(err)
				}
				return
			}
			if _, err := simCall(a, "TEACHER", "owner", "", `{"requestId":"test"}`); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	simAssert(t, a, "SELECT count(*) FROM similarity_runs", 1)
	simAssert(t, a, "SELECT manual FROM similarity_runs", 1)
	if err := a.simPrepare(); err != nil {
		t.Fatal(err)
	}
	simAssert(t, a, "SELECT reason FROM similarity_runs", "等待评测或重判完成")
	mustContestExec(t, a.db, "UPDATE activities SET auto_similarity=0 WHERE id=1;UPDATE submissions SET status='Accepted' WHERE id=2")
	if err := a.simPrepare(); err != nil {
		t.Fatal(err)
	}
	simAssert(t, a, "SELECT state FROM similarity_runs", "waiting")
	simAssert(t, a, "SELECT reason LIKE '%程序%' FROM similarity_runs", 1)
	mustContestExec(t, a.db, "UPDATE activities SET end=unixepoch()+600 WHERE id=1")
	simAssert(t, a, "SELECT state FROM similarity_runs", "cancelled")
	for _, body := range []string{"", `{"requestId":"early"}`} {
		if _, err := simCall(a, "ROOT", "root", "", body); err == nil {
			t.Fatal("early access")
		}
	}
	mustContestExec(t, a.db, "UPDATE activities SET end=21,auto_similarity=1,similarity_generation=2 WHERE id=1")
	if err := simScanQueue(a.db); err != nil {
		t.Fatal(err)
	}
	simOwner(t, a, "/2/cancel", "{}")
	for range 2 {
		if err := simScanQueue(a.db); err != nil {
			t.Fatal(err)
		}
	}
	simAssert(t, a, "SELECT count(*) FROM similarity_runs", 2)
}

func TestSimilaritySelection(t *testing.T) {
	a := simFixture(t, 4)
	mustContestExec(t, a.db, `INSERT INTO submissions(uid,problem,activity,language,code,created,status,score) VALUES
 (1,'P',1,'py','best',11,'Wrong Answer',80),(1,'P',1,'java','equal',11,'Accepted',80),
 (1,'P',1,'go','late',20,'Accepted',99),(1,'P',null,'java','practice',12,'Accepted',99);
 UPDATE submissions SET contest_team='T' WHERE uid IN (2,3);
 UPDATE submissions SET status='System Error' WHERE uid=4;`)
	c, err := simReadContest(a.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := simSnapshotFor(a.db, c, "")
	if err != nil || len(snap.Groups) != 1 || len(snap.Groups[0].Samples) != 2 || snap.Groups[0].Samples[0].ID != 1 || len(snap.Omissions) != 1 {
		t.Fatalf("%s %v", encode(snap), err)
	}
	c.Rule = "OI"
	snap, err = simSnapshotFor(a.db, c, "P")
	if err != nil || len(snap.Groups) != 2 || snap.Groups[0].Language != "python3" || snap.Groups[0].Samples[0].ID != 5 {
		t.Fatalf("%s %v", encode(snap), err)
	}
	mustContestExec(t, a.db, "UPDATE submissions SET uid=2 WHERE uid=1 AND activity=1")
	snap, err = simSnapshotFor(a.db, c, "")
	if err != nil || len(snap.Groups) != 0 || len(snap.Omissions) != 3 {
		t.Fatalf("conflict %s %v", encode(snap), err)
	}
}

func simSynthetic(t *testing.T, a *app) (simJob, map[string]string, similarity.Report) {
	t.Helper()
	if err := simScanQueue(a.db); err != nil {
		t.Fatal(err)
	}
	c, err := simReadContest(a.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := simSnapshotFor(a.db, c, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = transaction(a.db, func(tx *sql.Tx) error { return simFreeze(tx, 1, "fixed", snap) }); err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, "UPDATE similarity_runs SET state='running';UPDATE similarity_groups SET state='running'")
	sources, err := simReadSources(a.db, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for k := range sources {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	report := similarity.Report{}
	for i, x := range keys {
		for _, y := range keys[i+1:] {
			p := similarity.Pair{A: x, B: y, Avg: 0.75, Max: 1}
			if len(report.Pairs) < 50 {
				p.Matches = []similarity.Match{{StartA: 1, EndA: 1, StartB: 1, EndB: 1}}
				p.First = 1
				p.Second = 0.5
			}
			report.Pairs = append(report.Pairs, p)
		}
	}
	return simJob{gid: 1, run: 1, activity: 1}, sources, report
}

func TestSimilarityReport(t *testing.T) {
	a := simFixture(t, 100)
	j, sources, r := simSynthetic(t, a)
	if err := simValidate(sources, similarity.Report{Pairs: r.Pairs[:4949]}); err == nil {
		t.Fatal("missing pair accepted")
	}
	if err := j.publish(a.db, sources, r); err != nil {
		t.Fatal(err)
	}
	simAssert(t, a, "SELECT count(*) FROM similarity_pairs", 4950)
	simAssert(t, a, "SELECT count(*) FROM similarity_pairs WHERE detail_state='ready'", 50)
	simOwner(t, a, "", "")
	simOwner(t, a, "/1", "")
	v := simOwner(t, a, "/1/pairs?page=50&size=100", "").(object)
	if v["total"] != 4950 || len(v["items"].([]object)) != 50 {
		t.Fatal("pagination")
	}
	if simOwner(t, a, "/1/pairs?keyword=合成100&problem=P&language=cpp", "").(object)["total"] != 99 {
		t.Fatal("filter")
	}
	for _, path := range []string{"", "/1", "/1/pairs", "/1/pairs/1"} {
		for _, role := range []string{"STUDENT", "TEACHER"} {
			if v, e := simCall(a, role, "other", path, ""); e == nil || v != nil {
				t.Fatal("unauthorized", path, role)
			}
		}
	}
	if _, err := simCall(a, "ROOT", "root", "/2/pairs/1", ""); err == nil {
		t.Fatal("wrong run")
	}
	v = simOwner(t, a, "/1/pairs/1", "").(object)
	if v["codeA"] != sources["s1"] || v["codeB"] != sources["s10"] || v["first"] != 1.0 {
		t.Fatal("incorrect orientation")
	}
	for range 2 {
		simOwner(t, a, "/1/pairs/1/review", `{"status":"excluded","note":"模板"}`)
	}
	simAssert(t, a, "SELECT count(*) FROM similarity_reviews", 1)
	simAssert(t, a, "SELECT count(*) FROM admin_audit WHERE action LIKE 'similarity.%'", 2)
	simAssert(t, a, "SELECT sum(score) FROM submissions", 5000)
	simOwner(t, a, "/1/pairs/51/generate", "{}")
	p := r.Pairs[50]
	p.Matches = r.Pairs[0].Matches
	p.First = 1
	p.Second = .5
	j.x, j.y, j.pair = p.A, p.B, 51
	mustContestExec(t, a.db, "UPDATE similarity_pairs SET detail_state='running' WHERE id=51")
	if err := j.publish(a.db, map[string]string{p.A: sources[p.A], p.B: sources[p.B]}, similarity.Report{Pairs: []similarity.Pair{p}}); err != nil {
		t.Fatal(err)
	}
	simOwner(t, a, "/1/pairs/51", "")
	mustContestExec(t, a.db, "UPDATE submissions SET code='changed' WHERE id=1")
	if _, err := simCall(a, "ROOT", "root", "/1/pairs/1", ""); err == nil {
		t.Fatal("replaced source exposed")
	}
	mustContestExec(t, a.db, "UPDATE similarity_dirty SET changed=0")
	if err := simScanQueue(a.db); err != nil {
		t.Fatal(err)
	}
	simAssert(t, a, "SELECT stale FROM similarity_runs WHERE id=1", 1)
	simAssert(t, a, "SELECT count(*) FROM similarity_runs", 2)
}

func TestSimilarityRecovery(t *testing.T) {
	a := simFixture(t, 3)
	j, sources, report := simSynthetic(t, a)
	mustContestExec(t, a.db, `INSERT INTO similarity_pairs(gid,a,b,avg,max,first,second,matches,detail_state) VALUES(1,'s1','s2',0,0,0,0,'[]','none')`)
	if simOwner(t, a, "/1/pairs", "").(object)["total"] != 0 {
		t.Fatal("partial import visible")
	}
	if err := simRecover(a.db); err != nil {
		t.Fatal(err)
	}
	simAssert(t, a, "SELECT count(*) FROM similarity_pairs", 0)
	mustContestExec(t, a.db, "UPDATE similarity_runs SET state='running';UPDATE similarity_groups SET state='running'")
	if err := j.fail(a.db, "timeout"); err != nil {
		t.Fatal(err)
	}
	simOwner(t, a, "/1/retry", "{}")
	simAssert(t, a, "SELECT state FROM similarity_runs", "queued")
	mustContestExec(t, a.db, "UPDATE similarity_runs SET state='running';UPDATE similarity_groups SET state='running'")
	report.Failed = map[string]string{"s3": "过短"}
	report.Pairs = report.Pairs[:1]
	if err := j.publish(a.db, sources, report); err != nil {
		t.Fatal(err)
	}
	simAssert(t, a, "SELECT state FROM similarity_runs", "partial")
	simAssert(t, a, "SELECT parsed FROM similarity_groups", 2)
}
