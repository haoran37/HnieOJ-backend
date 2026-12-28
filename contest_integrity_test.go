package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func integrityContest(size int, public bool) object {
	now := time.Now().Unix()
	return object{"kind": "contest", "title": "integrity", "rule": "ACM", "accessMode": "private", "start": now - 60, "end": now + 3600, "public": public, "teamSize": size, "items": []string{"P1001"}}
}

func mustContestExec(t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.Exec(stmt, args...); err != nil {
		t.Fatal(err)
	}
}

func TestContestUpgradePreservesHistory(t *testing.T) {
	for _, version := range []int{16, 18} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy.db")+"?_pragma=foreign_keys(1)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			prepareDevelopmentDB(t, db, version)
			mustContestExec(t, db, `INSERT INTO users(username,name,password,account_type) VALUES
 ('one','one','x','team'),('two','two','x','team'),('orphan','orphan','x','team'),('a1','A','x','personal'),('b1','B','x','personal');
 INSERT INTO activities(kind,title,body,rule,start,end,public,password,class,teamSize,freeze,access_mode) VALUES
 ('contest','one','','ACM',0,unixepoch()+60,1,'','',2,0,'private'),
 ('contest','two','','ACM',0,unixepoch()+60,1,'','',2,0,'private');
 INSERT INTO allowed_users VALUES(1,1),(1,2),(2,2);
 INSERT INTO posts(kind,uid,title,body) VALUES('notice',3,'old','keep');
 INSERT INTO sessions(token,uid,expires) VALUES('old',3,unixepoch()+60);
 INSERT INTO problems(id,title,difficulty,statement,tests,checker,uploader,tags,source,public) VALUES('X','X',1,'{}','[]','','','[]','',0);
 INSERT INTO items(activity,problem,position) VALUES(1,'X',1);
 INSERT INTO members VALUES(1,4,'Legacy'),(1,5,'Legacy');
 INSERT INTO submissions(uid,problem,activity,language,code,status) VALUES(4,'X',1,'python','x','Accepted'),(5,'X',1,'python','x','Accepted');`)
			if version == 18 {
				mustContestExec(t, db, "UPDATE members SET team=''; UPDATE users SET contest_id=1 WHERE id=2")
			}
			if err := migrate(db); err != nil {
				t.Fatal(err)
			}
			if err := migrate(db); err != nil {
				t.Fatal(err)
			}
			var ok bool
			if err := db.QueryRow(`SELECT (SELECT contest_id FROM users WHERE id=1)=1
 AND (SELECT count(*) FROM users WHERE id IN (2,3) AND state='disabled')=2
 AND (SELECT count(*) FROM members WHERE team='Legacy')=2
 AND (SELECT count(*) FROM contest_account_review)=2
 AND EXISTS(SELECT 1 FROM posts WHERE uid=3)
 AND EXISTS(SELECT 1 FROM sessions WHERE uid=3 AND revoked_reason='kicked')`).Scan(&ok); err != nil || !ok {
				t.Fatal(err, ok)
			}
			q := request{app: &app{db: db}}
			board, err := q.scoreboard(activity{ID: 1, Rule: "ACM"}, time.Now().Unix(), false)
			if err != nil || len(board) != 1 || board[0].Key != "TLegacy" || !board[0].IsTeam {
				t.Fatal(board, err)
			}
		})
	}
}

func TestContestLifecycleGuards(t *testing.T) {
	a, r, u := testSite(t)
	c := integrityContest(1, false)
	r.post("/admin/activities", c)
	r.call("PUT", "/admin/activities/1/publication", object{"public": true}, 400)
	r.call("PUT", "/admin/activities/publication", object{"ids": []int{1}, "public": true}, 400)
	c["public"] = true
	c["accessMode"] = "register"
	r.post("/admin/activities", c)
	r.call("POST", "/admin/contests/2/accounts", object{"name": "blocked"}, 400)
	r.call("PUT", "/admin/config", object{"contestMode": true, "contestId": 2}, 200)
	r.call("PUT", "/admin/activities/2/publication", object{"public": false}, 409)
	r.call("DELETE", "/admin/activities/2", nil, 409)
	u.call("GET", "/activities/1", nil, 403)
	r.call("PUT", "/admin/config", object{"contestMode": false}, 200)
	c = integrityContest(2, true)
	c["pendingAccounts"] = []object{{"name": "bad_team", "resetRequired": true}}
	r.call("POST", "/admin/activities", c, 400)
	c["start"] = time.Now().Unix() + 60
	c["pendingAccounts"] = []object{{"name": "scope_team", "password": "test-only-123", "members": []string{"alice"}}}
	var result struct {
		ID              int64
		CreatedAccounts []generatedAccount
	}
	if err := json.Unmarshal([]byte(r.post("/admin/activities", c)), &result); err != nil || len(result.CreatedAccounts) != 1 {
		t.Fatal(err)
	}
	cid := jsonNum(result.ID)
	uid := jsonNum(result.CreatedAccounts[0].UID)
	teamUsername := result.CreatedAccounts[0].Username
	accountPath := "/admin/contests/" + cid + "/accounts/" + uid
	r.call("DELETE", accountPath, nil, 400)
	r.call("PUT", "/admin/permissions", object{"ids": []int64{result.CreatedAccounts[0].UID}, "role": "ADMIN"}, 400)
	guest := &client{t, r.h, ""}
	if b := guest.get("/users/" + uid); strings.Contains(b, "contestBatch") || strings.Contains(b, "contestId") {
		t.Fatal(b)
	}
	team := &client{t, r.h, ""}
	team.login(teamUsername)
	r.call("PUT", "/admin/config", object{"contestMode": true, "contestId": result.ID}, 200)
	team.get("/activities/" + cid + "/announcements")
	r.call("PUT", "/admin/config", object{"contestMode": false}, 200)
	r.call("PUT", accountPath, object{"name": "scope", "ips": []string{"192.0.2.5"}}, 200)
	team.call("GET", "/me", nil, 401)
	r.call("PUT", accountPath, object{"name": "scope", "ips": []string{}}, 200)
	team.login(teamUsername)
	mustContestExec(t, a.db, "UPDATE activities SET start=unixepoch()-60 WHERE id=?", result.ID)
	team.get("/problems/P1001?activity=" + cid)
	r.call("DELETE", "/admin/activities/"+cid, nil, 200)
	if b := team.call("GET", "/me", nil, 401); !strings.Contains(b, "CONTEST_ACCOUNT_EXPIRED") || team.token != "" {
		t.Fatal(b)
	}
}

func TestContestRosterAndPermissions(t *testing.T) {
	a, r, _ := testSite(t)
	r.post("/admin/users", object{"username": "instructor", "password": "test-only-123"})
	mustContestExec(t, a.db, "UPDATE users SET role='TEACHER' WHERE username='instructor'")
	teacherClient := &client{t, r.h, ""}
	teacherClient.login("instructor")
	c := integrityContest(1, true)
	c["accounts"] = []int{2}
	c["pendingAccounts"] = []object{{"name": "contest_one", "password": "test-only-123"}}
	var out struct{ CreatedAccounts []generatedAccount }
	if e := json.Unmarshal([]byte(r.post("/admin/activities", c)), &out); e != nil || len(out.CreatedAccounts) != 1 {
		t.Fatal(e)
	}
	oneUID := out.CreatedAccounts[0].UID
	oneUsername := out.CreatedAccounts[0].Username
	path := "/admin/contests/1/accounts/" + jsonNum(oneUID)
	teacherClient.call("GET", "/admin/activities/1", nil, 403)
	teacherClient.call("POST", "/admin/contests/1/accounts", object{"name": "other"}, 403)
	teacherClient.call("PUT", path, object{"name": "other"}, 403)
	teacherClient.call("DELETE", path, nil, 403)
	r.call("PUT", path, object{"name": "one", "state": "disabled"}, 200)
	r.call("PUT", path, object{"name": "changed"}, 200)
	var state string
	if err := a.db.QueryRow("SELECT state FROM users WHERE id=?", oneUID).Scan(&state); err != nil || state != "disabled" {
		t.Fatal(state, err)
	}
	r.call("PUT", path, object{"name": "one", "state": "active"}, 200)
	u := &client{t, r.h, ""}
	u.login(oneUsername)
	delete(c, "pendingAccounts")
	c["accessMode"] = "register"
	r.call("PUT", "/admin/activities/1", c, 400)
	c["accessMode"] = "private"
	r.call("PUT", "/admin/activities/1", c, 200)
	u.call("GET", "/me", nil, 401)
	teacherClient.post("/admin/activities", c)
	teacherClient.post("/admin/contests/2/accounts", object{"name": "teachers_own"})
	mustContestExec(t, a.db, "UPDATE users SET role='ADMIN' WHERE username='instructor'")
	teacherClient.call("PUT", "/admin/config", object{"loginIpRestricted": true, "loginIpWhitelist": []string{"10.0.0.1"}}, 403)
}

func TestContestRollbackAndCancellation(t *testing.T) {
	a, r, _ := testSite(t)
	mustContestExec(t, a.db, "CREATE TRIGGER fail_second BEFORE INSERT ON users WHEN NEW.name='second' BEGIN SELECT RAISE(ABORT,'UNIQUE constraint failed: users.name'); END")
	c := integrityContest(2, true)
	c["pendingAccounts"] = []object{{"name": "first", "members": []string{"alice"}}, {"name": "second"}}
	r.call("POST", "/admin/activities", c, 409)
	var n int
	if err := a.db.QueryRow("select (select count(*) from activities)+(select count(*) from users where name='first')+(select count(*) from team_account_members)+(select count(*) from allowed_users)").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hashPasswordsConcurrently(ctx, []string{"test-only-123"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestContestCredentialsRoundTrip(t *testing.T) {
	_, r, _ := testSite(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/admin/users/export-credentials", strings.NewReader(encode(object{"accounts": []object{{"username": "demo", "name": "=1+1", "password": "+example123"}}})))
	req.Header.Set("X-OJ-Request", "1")
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: r.token})
	r.h.ServeHTTP(w, req)
	f, e := excelize.OpenReader(w.Body)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for cell, want := range map[string]string{"D2": "+example123", "B2": "=1+1"} {
		if v, e := f.GetCellValue(f.GetSheetName(0), cell); e != nil || v != want {
			t.Fatal(cell, e)
		}
		if formula, e := f.GetCellFormula(f.GetSheetName(0), cell); e != nil || formula != "" {
			t.Fatal(cell, e)
		}
	}
}

func TestContestConcurrentCreation(t *testing.T) {
	a, r, _ := testSite(t)
	r.post("/admin/activities", integrityContest(1, false))
	start := make(chan struct{})
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest("POST", "/api/admin/users/batch-generate", strings.NewReader(encode(object{"contestId": 1, "namePrefix": "collision_", "count": 2, "passwordMode": "fixed", "fixedPassword": "test-only-123"})))
			req.Header.Set("X-OJ-Request", "1")
			req.AddCookie(&http.Cookie{Name: "oj_session", Value: r.token})
			<-start
			r.h.ServeHTTP(w, req)
			codes <- w.Code
		}()
	}
	close(start)
	x, y := <-codes, <-codes
	if !(x == 200 && y == 409 || x == 409 && y == 200) {
		t.Fatal(x, y)
	}
	var count, uniqueHashes, links int
	if err := a.db.QueryRow("SELECT count(*),count(DISTINCT password),(SELECT count(*) FROM allowed_users WHERE activity=1) FROM users WHERE contest_id=1").Scan(&count, &uniqueHashes, &links); err != nil || count != 2 || uniqueHashes != 2 || links != 2 {
		t.Fatal(count, uniqueHashes, links, err)
	}
}

func TestContestExcelLimits(t *testing.T) {
	_, r, _ := testSite(t)
	for _, test := range []struct {
		header        string
		count, status int
	}{{"other", 1, 400}, {"username", 1000, 200}, {"username", 1001, 400}} {
		f := excelize.NewFile()
		if err := f.SetCellStr("Sheet1", "A1", test.header); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < test.count; i++ {
			if err := f.SetCellStr("Sheet1", fmt.Sprintf("A%d", i+2), "alice"); err != nil {
				t.Fatal(err)
			}
		}
		b, err := f.WriteToBuffer()
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/admin/activities/accounts/resolve-excel", b)
		req.Header.Set("X-OJ-Request", "1")
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: r.token})
		r.h.ServeHTTP(w, req)
		if w.Code != test.status {
			t.Fatal(test, w.Code)
		}
	}
}

func TestConcurrentContestsSameDisplayNamesAndMigration021(t *testing.T) {
	a, r, _ := testSite(t)
	r.post("/admin/activities", integrityContest(2, false))
	r.post("/admin/activities", integrityContest(2, false))

	gen := func(cid int64) []generatedAccount {
		t.Helper()
		raw := r.post("/admin/users/batch-generate", object{
			"contestId":     cid,
			"accountType":   "team",
			"namePrefix":    "参赛队伍 ",
			"startNumber":   1,
			"digits":        3,
			"count":         5,
			"passwordMode":  "fixed",
			"fixedPassword": "TeamPass123!",
		})
		var resp struct {
			Accounts []generatedAccount `json:"accounts"`
		}
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Accounts) != 5 {
			t.Fatalf("expected 5 accounts for contest %d, got %d", cid, len(resp.Accounts))
		}
		return resp.Accounts
	}

	accs1 := gen(1)
	accs2 := gen(2)
	seen := map[string]bool{}
	for _, acc := range append(accs1, accs2...) {
		if seen[acc.Username] {
			t.Fatalf("duplicate globally generated username: %s", acc.Username)
		}
		seen[acc.Username] = true
	}
	if !strings.HasPrefix(accs1[0].Username, "ct1_") || !strings.HasPrefix(accs2[0].Username, "ct2_") {
		t.Fatalf("unexpected prefixes: %s / %s", accs1[0].Username, accs2[0].Username)
	}
	// Same display name inside the SAME contest must be rejected.
	r.call("POST", "/admin/contests/1/accounts", object{"name": "参赛队伍001", "password": "TeamPass123!"}, 409)
	// Same display name inside another contest succeeds if unused there.
	r.call("POST", "/admin/contests/2/accounts", object{"name": "参赛队伍006", "password": "TeamPass123!"}, 200)

	// Migration 021 deduplicates legacy same-contest display names and enforces unique index.
	var totalDup int
	if err := a.db.QueryRow("SELECT count(*) FROM users WHERE contest_id IN (1,2) AND name='参赛队伍001'").Scan(&totalDup); err != nil || totalDup != 2 {
		t.Fatalf("expected 2 contests to share display name, got %d (%v)", totalDup, err)
	}
	legacyDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "legacy20.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	legacyDB.SetMaxOpenConns(1)
	prepareDevelopmentDB(t, legacyDB, 20)
	mustContestExec(t, legacyDB, `INSERT INTO activities(id,kind,title,body,rule,start,end,public,password,class,teamSize,freeze,access_mode) VALUES(1,'contest','L','','ACM',100,200,1,'','',2,0,'private')`)
	mustContestExec(t, legacyDB, `INSERT INTO users(id,username,password,name,role,state,account_type,contest_id) VALUES(10,'t_a','x','DupTeam','STUDENT','active','team',1),(11,'t_b','x','dupteam','STUDENT','active','team',1)`)
	if err := migrate(legacyDB); err != nil {
		t.Fatalf("migrate 021 failed: %v", err)
	}
	var renamed string
	if err := legacyDB.QueryRow("SELECT name FROM users WHERE id=11").Scan(&renamed); err != nil || renamed != "dupteam (t_b)" {
		t.Fatalf("expected deduplicated name 'dupteam (t_b)', got %q (%v)", renamed, err)
	}
}
