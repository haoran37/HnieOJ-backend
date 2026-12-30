package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func assertAllDerivedStatsMatch(t *testing.T, db *sql.DB) {
	t.Helper()
	assertPracticeStatsMatch(t, db)
	var diffFwd, diffRev int
	if err := db.QueryRow(`SELECT count(*) FROM (
		SELECT uid, total FROM user_submission_stats
		EXCEPT
		SELECT uid, count(*) FROM submissions GROUP BY uid
	)`).Scan(&diffFwd); err != nil || diffFwd != 0 {
		t.Fatalf("user_submission_stats fwd mismatch=%d err=%v", diffFwd, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM (
		SELECT uid, count(*) FROM submissions GROUP BY uid
		EXCEPT
		SELECT uid, total FROM user_submission_stats
	)`).Scan(&diffRev); err != nil || diffRev != 0 {
		t.Fatalf("user_submission_stats rev mismatch=%d err=%v", diffRev, err)
	}
}

func oracleSubmissions(t *testing.T, db *sql.DB, u User, contestMode int64, params map[string]string, size, off int64) (int64, []int64) {
	t.Helper()
	isAdmin := u.level() >= admin
	isTeacher := u.level() == teacher && contestMode == 0
	where := ` WHERE (s.uid=? OR ? OR (? AND ` + staffSubmissionAccess + `) OR (s.activity IS NULL AND p.public=1))`
	args := []any{u.ID, isAdmin, isTeacher, u.Username, u.ID}
	for _, kv := range []struct{ k, col string }{
		{"problem", "s.problem"},
		{"username", "u.username"},
		{"status", "s.status"},
		{"language", "s.language"},
		{"activity", "s.activity"},
	} {
		if v := params[kv.k]; v != "" {
			where += " AND " + kv.col + "=?"
			args = append(args, v)
		}
	}
	var total int64
	base := ` FROM submissions s JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem` + where
	if err := db.QueryRow(`SELECT count(*)`+base, args...).Scan(&total); err != nil {
		t.Fatalf("oracle count: %v", err)
	}
	rows, err := db.Query(`SELECT s.id`+base+` ORDER BY s.id DESC LIMIT ? OFFSET ?`, append(args, size, off)...)
	if err != nil {
		t.Fatalf("oracle rows: %v", err)
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return total, ids
}

func rawGet(t *testing.T, h http.Handler, path, token string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api"+path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: token})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

func TestPhase1B1OpenAppFailureCleanup(t *testing.T) {
	// 1. readDB open returns (nil, err): must NOT panic, must close write db, next open succeeds.
	t.Run("ReadDBOpenNilErr", func(t *testing.T) {
		dir := t.TempDir()
		var opened []*sql.DB
		calls := 0
		a, err := openAppWith(dir, func(driver, dsn string) (*sql.DB, error) {
			calls++
			if calls == 2 {
				return nil, errors.New("injected read open failure")
			}
			db, e := sql.Open(driver, dsn)
			if e == nil {
				opened = append(opened, db)
			}
			return db, e
		})
		if err == nil || a != nil {
			t.Fatalf("expected error and nil app, got app=%v err=%v", a, err)
		}
		if len(opened) != 1 {
			t.Fatalf("expected 1 write db opened, got %d", len(opened))
		}
		if err := opened[0].Ping(); err == nil {
			t.Fatal("expected write db to be closed after readDB open failure")
		}
		// Subsequent normal open must succeed cleanly.
		a2, err := openApp(dir)
		if err != nil {
			t.Fatalf("reopen after fault failed: %v", err)
		}
		a2.closeDB()
	})

	// 2. readDB open returns (non-nil, err): both readDB and writeDB must be closed.
	t.Run("ReadDBOpenNonNilErr", func(t *testing.T) {
		dir := t.TempDir()
		var writeDB, readDB *sql.DB
		calls := 0
		_, err := openAppWith(dir, func(driver, dsn string) (*sql.DB, error) {
			calls++
			db, e := sql.Open(driver, dsn)
			if calls == 1 {
				writeDB = db
				return db, e
			}
			readDB = db
			return db, errors.New("injected read open failure with handle")
		})
		if err == nil {
			t.Fatal("expected error")
		}
		if writeDB.Ping() == nil {
			t.Fatal("writeDB was not closed")
		}
		if readDB.Ping() == nil {
			t.Fatal("readDB was not closed")
		}
	})

	// 3. Init failure AFTER app struct construction (migrate fails on unsupported version): BOTH pools must be closed!
	t.Run("MigrateFailureClosesBothPools", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "oj.db")
		setup, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Exec("PRAGMA user_version = 999"); err != nil {
			setup.Close()
			t.Fatal(err)
		}
		setup.Close()

		var opened []*sql.DB
		_, err = openAppWith(dir, func(driver, dsn string) (*sql.DB, error) {
			db, e := sql.Open(driver, dsn)
			if e == nil {
				opened = append(opened, db)
			}
			return db, e
		})
		if err == nil {
			t.Fatal("expected migrate failure for user_version=999")
		}
		if len(opened) != 2 {
			t.Fatalf("expected 2 pools opened, got %d", len(opened))
		}
		if opened[0].Ping() == nil {
			t.Fatal("writeDB leaked open after migrate failure")
		}
		if opened[1].Ping() == nil {
			t.Fatal("readDB leaked open after migrate failure")
		}
		// Reset version and verify clean reopen.
		fix, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fix.Exec("PRAGMA user_version = 0"); err != nil {
			fix.Close()
			t.Fatal(err)
		}
		fix.Close()
		a2, err := openApp(dir)
		if err != nil {
			t.Fatalf("reopen after clearing fault failed: %v", err)
		}
		a2.closeDB()
	})

	// 4. initImages failure (file blocking images directory): BOTH pools closed, reopen succeeds once removed.
	t.Run("InitImagesFailureClosesBothPools", func(t *testing.T) {
		dir := t.TempDir()
		blocker := filepath.Join(dir, "images")
		if err := os.WriteFile(blocker, []byte("block"), 0600); err != nil {
			t.Fatal(err)
		}
		var opened []*sql.DB
		_, err := openAppWith(dir, func(driver, dsn string) (*sql.DB, error) {
			db, e := sql.Open(driver, dsn)
			if e == nil {
				opened = append(opened, db)
			}
			return db, e
		})
		if err == nil {
			t.Fatal("expected initImages failure")
		}
		if len(opened) != 2 {
			t.Fatalf("expected 2 pools opened, got %d", len(opened))
		}
		for i, db := range opened {
			if db.Ping() == nil {
				t.Fatalf("pool %d leaked open after initImages failure", i)
			}
		}
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		a2, err := openApp(dir)
		if err != nil {
			t.Fatalf("reopen failed: %v", err)
		}
		a2.closeDB()
	})
}

func TestPhase1B1MeDoesNotBlockOnWriteTx(t *testing.T) {
	a, _, stu := testSite(t)
	h := a.routes(t.TempDir())

	// Hold the single write connection in an exclusive write transaction for 500ms.
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE settings SET value=value WHERE key='config'"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(500 * time.Millisecond)
		_ = tx.Rollback()
	}()

	start := time.Now()
	code, body := rawGet(t, h, "/me", stu.token)
	dur := time.Since(start)
	<-done

	if code != 200 {
		t.Fatalf("GET /api/me status=%d body=%s", code, string(body))
	}
	// On R1, details(q.db) blocks for the entire 500ms write tx duration.
	if dur >= 250*time.Millisecond {
		t.Fatalf("GET /api/me blocked on write pool: took %v (expected non-blocking via readDB)", dur)
	}
	t.Logf("GET /api/me completed in %v while write tx held 500ms", dur)
}

func TestPhase1B1MigrationAndDerivedStats(t *testing.T) {
	// Test v25 -> v27 and idempotent re-run
	t.Run("V25ToV27", func(t *testing.T) {
		dir := t.TempDir()
		db, err := sql.Open("sqlite", filepath.Join(dir, "v25.db")+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO users(id,username,password,name,role) VALUES(10,'s10','x','S10','STUDENT'),(11,'s11','x','S11','STUDENT');
INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('P1001','T1',1,'[]','',1,'{}','{}','null'),('P1002','T2',1,'[]','',0,'{}','{}','null');
INSERT INTO activities(id,kind,title,body,rule,start,end,public,password,class,teamSize,freeze) VALUES(1,'contest','C1','','ACM',1,9999999999,1,'','',1,0);
INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES
 (10,'P1001',NULL,'cpp','a','Accepted',100),
 (10,'P1002',NULL,'cpp','b','Wrong Answer',0),
 (10,'P1001',1,'cpp','c','Accepted',100),
 (11,'P1001',NULL,'cpp','d','Pending',0);`); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := migrate(db); err != nil {
				t.Fatalf("migrate v25->v27 failed: %v", err)
			}
		}
		var ver int
		if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != 27 {
			t.Fatalf("user_version=%d err=%v", ver, err)
		}
		assertAllDerivedStatsMatch(t, db)
	})

	// Test v26 -> v27 compatibility (existing Phase 1AB experimental DB)
	t.Run("V26ToV27", func(t *testing.T) {
		dir := t.TempDir()
		db, err := sql.Open("sqlite", filepath.Join(dir, "v26.db")+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(schema); err != nil {
			t.Fatal(err)
		}
		if err := transaction(db, applyV26Migration); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO users(id,username,password,name,role) VALUES(10,'s10','x','S10','STUDENT');
INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('P1001','T1',1,'[]','',1,'{}','{}','null');
INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(10,'P1001',NULL,'cpp','a','Accepted',100);`); err != nil {
			t.Fatal(err)
		}
		var ver int
		_ = db.QueryRow("PRAGMA user_version").Scan(&ver)
		if ver != 26 {
			t.Fatalf("expected setup v26, got %d", ver)
		}
		for range 2 {
			if err := migrate(db); err != nil {
				t.Fatalf("migrate v26->v27 failed: %v", err)
			}
		}
		_ = db.QueryRow("PRAGMA user_version").Scan(&ver)
		if ver != 27 {
			t.Fatalf("expected v27, got %d", ver)
		}
		assertAllDerivedStatsMatch(t, db)
	})

	// Test mutations + rebuildAllDerivedStats
	t.Run("TriggersAndRebuild", func(t *testing.T) {
		a, _, _ := testSite(t)
		db := a.db
		if _, err := db.Exec(`INSERT INTO users(id,username,password,name,role) VALUES(20,'u20','x','U20','STUDENT'),(21,'u21','x','U21','STUDENT');
INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('H100','Hidden',1,'[]','',0,'{}','{}','null');
INSERT INTO activities(id,kind,title,body,rule,start,end,public,password,class,teamSize,freeze) VALUES(10,'contest','C','','ACM',1,9999999999,1,'','',1,0);`); err != nil {
			t.Fatal(err)
		}
		res, err := db.Exec(`INSERT INTO submissions(uid,problem,activity,language,code,status) VALUES(20,'P1001',NULL,'cpp','a','Pending')`)
		if err != nil {
			t.Fatal(err)
		}
		sid, _ := res.LastInsertId()
		mustExec := func(q string, args ...any) {
			t.Helper()
			if _, err := db.Exec(q, args...); err != nil {
				t.Fatal(err)
			}
			assertAllDerivedStatsMatch(t, db)
		}
		mustExec("UPDATE submissions SET status='Compiling' WHERE id=?", sid)
		mustExec("UPDATE submissions SET status='Running' WHERE id=?", sid)
		mustExec("UPDATE submissions SET status='Accepted' WHERE id=?", sid)
		mustExec("INSERT INTO submissions(uid,problem,activity,language,code,status) VALUES(20,'H100',NULL,'cpp','b','Accepted'),(20,'P1001',10,'cpp','c','Wrong Answer')")
		mustExec("UPDATE submissions SET uid=21 WHERE id=?", sid)
		mustExec("UPDATE submissions SET activity=10 WHERE id=?", sid)
		mustExec("UPDATE submissions SET activity=NULL WHERE id=?", sid)
		mustExec("UPDATE problems SET public=0 WHERE id='P1001'")
		mustExec("UPDATE problems SET public=1 WHERE id='P1001'")
		mustExec("DELETE FROM submissions WHERE id=?", sid)
		if err := transaction(db, rebuildAllDerivedStats); err != nil {
			t.Fatal(err)
		}
		assertAllDerivedStatsMatch(t, db)
	})
}

func TestPhase1B1SubmissionsPaginationMatrix(t *testing.T) {
	a, root, stu1 := testSite(t)
	h := a.routes(t.TempDir())
	now := time.Now().Unix()

	// Create classes and users: stu2, ta1, tch1 (bound to class c1), tch2 (contest author), adm=root
	root.call("PUT", "/admin/classes", []group{
		{"10", "1", "计科1班", "2025", "计科院"},
		{"11", "1", "计科2班", "2025", "计科院"},
	}, 200)
	fixture := rand.Text() + "!2aA"
	pw, err := passwordHash(fixture)
	if err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO users(id,username,password,name,role,college,class) VALUES
		(101,'StuTwo',?,'S2','STUDENT','计科院','计科1班'),
		(102,'ta1',?,'TA1','TA','计科院','计科1班'),
		(103,'tch1',?,'T1','TEACHER','计科院','计科1班'),
		(104,'tch2',?,'T2','TEACHER','计科院','计科2班');`, pw, pw, pw, pw)
	mustExec(`INSERT INTO class_staff(class_id,uid) VALUES('10',103);`)
	mustExec(`INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES
		('P_HID','HiddenProb',1,'[]','',0,'{}','{}','null');`)

	// Activities:
	// 1) Active contest with freeze window (author tch2)
	// 2) Homework bound to c1 (author root)
	// 3) Unbound homework (author tch1)
	// 4) Training (public)
	mustExec(`INSERT INTO activities(id,kind,title,body,rule,start,end,public,password,class,teamSize,freeze,author) VALUES
		(101,'contest','FreezeContest','','ACM',?,?,1,'','',1,30,'tch2'),
		(102,'homework','HW-C1','','OI',?,?,1,'','',1,0,'admin'),
		(103,'homework','HW-Unbound','','OI',?,?,1,'','',1,0,'tch1'),
		(104,'training','Train1','','OI',?,?,1,'','',1,0,'admin');`,
		now-3600, now+900, now-3600, now+3600, now-3600, now+3600, now-3600, now+3600)
	mustExec(`INSERT INTO activity_classes(activity,class_id) VALUES(102,'10');`)

	// Create logins for each user
	mkClient := func(uname string) *client {
		c := &client{t, h, ""}
		c.call("POST", "/auth/login", object{"username": uname, "password": fixture}, 200)
		return c
	}
	stu2 := mkClient("StuTwo")
	ta1 := mkClient("ta1")
	tch1 := mkClient("tch1")
	tch2 := mkClient("tch2")
	guest := &client{t, h, ""}

	loadUser := func(uid int64) User {
		if uid == 0 {
			return User{}
		}
		u, err := scanUser(a.db.QueryRow("SELECT "+userCols+" FROM users u WHERE u.id=?", uid))
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	// Seed 1,060 diverse submissions to cross offset 1000 boundary cleanly!
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	// Mix of public practice, hidden problem practice, contest (incl. inside freeze), homework c1, unbound homework, training
	probs := []string{"P1001", "P1002", "P_HID"}
	langs := []string{"cpp", "python"}
	stats := []string{"Accepted", "Wrong Answer", "Time Limit Exceeded"}
	acts := []any{nil, nil, nil, 101, 102, 103, 104}
	uids := []int64{1, 2, 101, 102, 103, 104}
	for i := 0; i < 1060; i++ {
		uid := uids[i%len(uids)]
		prob := probs[i%len(probs)]
		act := acts[i%len(acts)]
		lang := langs[i%len(langs)]
		st := stats[i%len(stats)]
		created := now - int64(1060-i)
		if _, err := tx.Exec(`INSERT INTO submissions(uid,problem,activity,language,code,status,score,created) VALUES(?,?,?,?,?,?,?,?)`,
			uid, prob, act, lang, "code", st, 100*(i%2), created); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	assertAllDerivedStatsMatch(t, a.db)

	type roleCase struct {
		name string
		uid  int64
		tok  string
	}
	roles := []roleCase{
		{"guest", 0, guest.token},
		{"stu_default", 2, stu1.token},
		{"stu2", 101, stu2.token},
		{"ta1", 102, ta1.token},
		{"tch1_hw_staff", 103, tch1.token},
		{"tch2_contest_author", 104, tch2.token},
		{"root", 1, root.token},
	}

	paramSets := []struct {
		name   string
		params map[string]string
		pages  [][2]int64 // (page, size)
	}{
		{"unfiltered_page1", map[string]string{}, [][2]int64{{1, 20}, {1, 30}, {2, 20}}},
		{"unfiltered_offset_1000_boundary", map[string]string{}, [][2]int64{{1000, 1}, {1001, 1}, {1002, 1}, {51, 20}, {52, 20}, {99, 20}}},
		{"filter_public_problem", map[string]string{"problem": "P1001"}, [][2]int64{{1, 20}, {3, 20}}},
		{"filter_hidden_problem", map[string]string{"problem": "P_HID"}, [][2]int64{{1, 20}}},
		{"filter_username_nocase", map[string]string{"username": "stutwo"}, [][2]int64{{1, 20}}},
		{"filter_status_lang", map[string]string{"status": "Accepted", "language": "cpp"}, [][2]int64{{1, 20}}},
		{"filter_activity_freeze_contest", map[string]string{"activity": "101"}, [][2]int64{{1, 20}}},
		{"filter_activity_hw_c1", map[string]string{"activity": "102"}, [][2]int64{{1, 20}}},
		{"filter_activity_hw_unbound", map[string]string{"activity": "103"}, [][2]int64{{1, 20}}},
		{"filter_activity_training", map[string]string{"activity": "104"}, [][2]int64{{1, 20}}},
		{"empty_result", map[string]string{"problem": "NO_SUCH_PROB"}, [][2]int64{{1, 20}}},
		{"combo_all_filters", map[string]string{"problem": "P1001", "username": "stutwo", "status": "Accepted", "language": "cpp"}, [][2]int64{{1, 20}}},
	}

	verifyAll := func(phase string) {
		t.Helper()
		checked := 0
		for _, rc := range roles {
			u := loadUser(rc.uid)
			for _, ps := range paramSets {
				for _, pg := range ps.pages {
					page, size := pg[0], pg[1]
					off := (page - 1) * size
					// Note: request.page() caps size to 200 and page >= 1.
					wantTotal, wantIDs := oracleSubmissions(t, a.db, u, 0, ps.params, size, off)

					qs := fmt.Sprintf("page=%d&size=%d", page, size)
					for k, v := range ps.params {
						qs += "&" + k + "=" + v
					}
					// Paged response
					code, body := rawGet(t, h, "/submissions?"+qs+"&paged=1", rc.tok)
					if code != 200 {
						t.Fatalf("[%s %s %s p=%d s=%d] paged status=%d body=%s", phase, rc.name, ps.name, page, size, code, string(body))
					}
					var pagedResp struct {
						Total int64                `json:"total"`
						Rows  []struct{ ID int64 } `json:"rows"`
					}
					if err := json.Unmarshal(body, &pagedResp); err != nil {
						t.Fatalf("unmarshal paged: %v body=%s", err, string(body))
					}
					gotIDs := make([]int64, len(pagedResp.Rows))
					for i, r := range pagedResp.Rows {
						gotIDs[i] = r.ID
					}
					if pagedResp.Total != wantTotal || !slices.Equal(gotIDs, wantIDs) {
						t.Fatalf("[%s %s %s p=%d s=%d] paged mismatch: got total=%d ids=%v, want total=%d ids=%v",
							phase, rc.name, ps.name, page, size, pagedResp.Total, gotIDs, wantTotal, wantIDs)
					}

					// Array response
					codeA, bodyA := rawGet(t, h, "/submissions?"+qs, rc.tok)
					if codeA != 200 {
						t.Fatalf("[%s %s %s p=%d s=%d] array status=%d", phase, rc.name, ps.name, page, size, codeA)
					}
					var arrResp []struct{ ID int64 }
					if err := json.Unmarshal(bodyA, &arrResp); err != nil {
						t.Fatalf("unmarshal array: %v", err)
					}
					gotArrIDs := make([]int64, len(arrResp))
					for i, r := range arrResp {
						gotArrIDs[i] = r.ID
					}
					if !slices.Equal(gotArrIDs, wantIDs) {
						t.Fatalf("[%s %s %s p=%d s=%d] array mismatch: got=%v want=%v",
							phase, rc.name, ps.name, page, size, gotArrIDs, wantIDs)
					}
					checked++
				}
			}
		}
		t.Logf("phase=%s verified %d (role x filter x page) cases for both paged=1 and array", phase, checked)
	}

	verifyAll("initial")

	// Dynamic permission / visibility mutations
	mustExec("UPDATE problems SET public=0 WHERE id='P1002'")
	assertAllDerivedStatsMatch(t, a.db)
	verifyAll("after_hide_P1002")

	mustExec("DELETE FROM class_staff WHERE class_id='10' AND uid=103")
	verifyAll("after_revoke_tch1_class_staff")

	mustExec("UPDATE users SET role='ADMIN' WHERE id=102")
	verifyAll("after_promote_ta1_admin")
	mustExec("UPDATE users SET role='TA' WHERE id=102")
	mustExec("UPDATE problems SET public=1 WHERE id='P1002'")
	mustExec("INSERT INTO class_staff(class_id,uid) VALUES('10',103)")
	assertAllDerivedStatsMatch(t, a.db)
	verifyAll("after_restore")

	// Edge case: exact offset 1000 / 1001 via page=1001 size=1 (off=1000) and page=1002 size=1 (off=1001)
	for _, offPage := range []int64{1000, 1001, 1002} {
		wantTotal, wantIDs := oracleSubmissions(t, a.db, loadUser(2), 0, map[string]string{}, 1, offPage-1)
		code, body := rawGet(t, h, fmt.Sprintf("/submissions?page=%d&size=1&paged=1", offPage), stu1.token)
		if code != 200 {
			t.Fatalf("offPage=%d status=%d", offPage, code)
		}
		var pr struct {
			Total int64
			Rows  []struct{ ID int64 }
		}
		_ = json.Unmarshal(body, &pr)
		var g []int64
		for _, r := range pr.Rows {
			g = append(g, r.ID)
		}
		if pr.Total != wantTotal || !slices.Equal(g, wantIDs) {
			t.Fatalf("exact offset=%d mismatch got=(%d,%v) want=(%d,%v)", offPage-1, pr.Total, g, wantTotal, wantIDs)
		}
	}
}

func TestPhase1B1SubmissionsPagedSnapshotConsistency(t *testing.T) {
	a, _, stu := testSite(t)
	h := a.routes(t.TempDir())
	if _, err := a.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<200)
		INSERT INTO submissions(uid,problem,activity,language,code,status) SELECT 2,'P1001',NULL,'cpp','x','Accepted' FROM n`); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	var wg sync.WaitGroup
	var errCnt atomic.Int64
	// Writer goroutine inserting + toggling status + deleting
	wg.Go(func() {
		for i := 0; i < 60 && !stop.Load(); i++ {
			res, err := a.db.Exec(`INSERT INTO submissions(uid,problem,activity,language,code,status) VALUES(2,'P1001',NULL,'cpp','w','Pending')`)
			if err != nil {
				errCnt.Add(1)
				continue
			}
			id, _ := res.LastInsertId()
			_, err = a.db.Exec(`UPDATE submissions SET status='Accepted' WHERE id=?`, id)
			if err != nil {
				errCnt.Add(1)
			}
			if i%3 == 0 {
				if _, err := a.db.Exec(`DELETE FROM submissions WHERE id=?`, id); err != nil {
					errCnt.Add(1)
				}
			}
			time.Sleep(time.Millisecond)
		}
		stop.Store(true)
	})
	// 4 concurrent readers asserting exact snapshot invariants
	var reads atomic.Int64
	for range 4 {
		wg.Go(func() {
			for !stop.Load() {
				code, body := rawGet(t, h, "/submissions?page=2&size=150&paged=1", stu.token)
				if code != 200 {
					errCnt.Add(1)
					continue
				}
				var pr struct {
					Total int64
					Rows  []struct{ ID int64 }
				}
				if err := json.Unmarshal(body, &pr); err != nil {
					errCnt.Add(1)
					continue
				}
				if pr.Total != 150+int64(len(pr.Rows)) {
					errCnt.Add(1)
				}
				for i := 1; i < len(pr.Rows); i++ {
					if pr.Rows[i].ID >= pr.Rows[i-1].ID {
						errCnt.Add(1)
					}
				}
				reads.Add(1)
			}
		})
	}
	wg.Wait()
	if reads.Load() == 0 || errCnt.Load() != 0 {
		t.Fatalf("concurrent snapshot errors=%d", errCnt.Load())
	}
	assertAllDerivedStatsMatch(t, a.db)
	t.Logf("snapshot test passed: %d concurrent paged reads, 0 errors", reads.Load())
}

func BenchmarkPhase1B1SubmissionsPaged100k(b *testing.B) {
	dir := b.TempDir()
	app, err := openApp(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer app.closeDB()
	tok := rand.Text()
	if _, err := app.db.Exec(`WITH RECURSIVE nums(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM nums WHERE i<100000)
		INSERT INTO submissions(uid,problem,language,code,status) SELECT 1,'P1001','python','print(3)','Wrong Answer' FROM nums`); err != nil {
		b.Fatal(err)
	}
	h := app.routes(dir)
	if _, err := app.db.Exec("INSERT INTO sessions(token,uid,expires,revoked_reason,created,last_active) VALUES(?,1,unixepoch()+3600,'',unixepoch(),unixepoch())", digest(tok)); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", "/api/submissions?size=20&page=1&paged=1", nil)
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: tok})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			b.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}
}

func TestMigrationObjectCollision(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(schema + "CREATE TABLE user_submission_stats(uid INTEGER PRIMARY KEY,total INTEGER); INSERT INTO user_submission_stats VALUES(7,99)"); err != nil {
		t.Fatal(err)
	}
	if migrate(db) == nil {
		t.Fatal("unexpected upgrade over existing object")
	}
	var version, total, extra int
	if err = db.QueryRow("SELECT user_version, (SELECT total FROM user_submission_stats WHERE uid=7), (SELECT count(*) FROM sqlite_schema WHERE name='practice_user_stats') FROM pragma_user_version").Scan(&version, &total, &extra); err != nil || version != 25 || total != 99 || extra != 0 {
		t.Fatalf("version=%d total=%d extra=%d err=%v", version, total, extra, err)
	}
}
