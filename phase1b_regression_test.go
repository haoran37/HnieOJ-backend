package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestPhase1BRWSplitPragmasAndReadOnly(t *testing.T) {
	a, _, _ := testSite(t)
	if a.readDB == nil || a.readDB == a.db {
		t.Fatal("expected distinct readDB pool")
	}
	ctx := context.Background()
	conns := make([]*sql.Conn, 0, 4)
	for i := 0; i < 4; i++ {
		c, err := a.readDB.Conn(ctx)
		if err != nil {
			t.Fatalf("acquire read conn %d: %v", i, err)
		}
		conns = append(conns, c)
		var fk, bt, qo, cs, mm string
		if err := c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != "1" {
			t.Fatalf("conn %d foreign_keys=%q err=%v", i, fk, err)
		}
		if err := c.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&bt); err != nil || bt != "5000" {
			t.Fatalf("conn %d busy_timeout=%q err=%v", i, bt, err)
		}
		if err := c.QueryRowContext(ctx, "PRAGMA query_only").Scan(&qo); err != nil || qo != "1" {
			t.Fatalf("conn %d query_only=%q err=%v", i, qo, err)
		}
		if err := c.QueryRowContext(ctx, "PRAGMA cache_size").Scan(&cs); err != nil || cs != "-65536" {
			t.Fatalf("conn %d cache_size=%q err=%v", i, cs, err)
		}
		if err := c.QueryRowContext(ctx, "PRAGMA mmap_size").Scan(&mm); err != nil || mm != "268435456" {
			t.Fatalf("conn %d mmap_size=%q err=%v", i, mm, err)
		}
	}
	if _, err := conns[0].ExecContext(ctx, "CREATE TABLE should_fail(id INT)"); err == nil {
		t.Fatal("readDB unexpectedly allowed write")
	}
	for _, c := range conns {
		_ = c.Close()
	}
	// Verify writeDB is writable and foreign_keys=1
	var wqo, wfk string
	if err := a.db.QueryRow("PRAGMA query_only").Scan(&wqo); err != nil || wqo != "0" {
		t.Fatalf("writeDB query_only=%q err=%v", wqo, err)
	}
	if err := a.db.QueryRow("PRAGMA foreign_keys").Scan(&wfk); err != nil || wfk != "1" {
		t.Fatalf("writeDB foreign_keys=%q err=%v", wfk, err)
	}
}

func TestPhase1BMigrationV25ToV26Idempotent(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "legacy.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users(id,username,password,name,role) VALUES(10,'s1','x','S1','STUDENT');
INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('P1001','T',1,'[]','',1,'{}','{}','null');
INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(10,'P1001',NULL,'cpp','x','Accepted',100);
INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(10,'P1001',NULL,'cpp','x','Wrong Answer',0);`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(db); err != nil {
			t.Fatalf("migrate v25->v26 failed: %v", err)
		}
	}
	var ver, solved, accepted, total int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != latestSchemaVersion {
		t.Fatalf("user_version=%d err=%v (expected %d)", ver, err, latestSchemaVersion)
	}
	if err := db.QueryRow("SELECT solved,accepted,total FROM practice_user_stats WHERE uid=10").Scan(&solved, &accepted, &total); err != nil || solved != 1 || accepted != 1 || total != 2 {
		t.Fatalf("backfill mismatch solved=%d acc=%d total=%d err=%v", solved, accepted, total, err)
	}
}

func assertPracticeStatsMatch(t *testing.T, db *sql.DB) {
	t.Helper()
	var diffProb, diffUserProb, diffUser int
	err := db.QueryRow(`SELECT count(*) FROM (
		SELECT problem,total,accepted FROM problem_practice_stats
		EXCEPT
		SELECT problem,count(*),count(*) FILTER(WHERE status='Accepted') FROM submissions WHERE activity IS NULL GROUP BY problem
	) UNION ALL SELECT count(*) FROM (
		SELECT problem,count(*),count(*) FILTER(WHERE status='Accepted') FROM submissions WHERE activity IS NULL GROUP BY problem
		EXCEPT
		SELECT problem,total,accepted FROM problem_practice_stats
	)`).Scan(&diffProb)
	if err != nil || diffProb != 0 {
		t.Fatalf("problem_practice_stats mismatch=%d err=%v", diffProb, err)
	}
	err = db.QueryRow(`SELECT count(*) FROM (
		SELECT uid,problem,total,accepted FROM practice_user_problem_stats
		EXCEPT
		SELECT uid,problem,count(*),count(*) FILTER(WHERE status='Accepted') FROM submissions WHERE activity IS NULL GROUP BY uid,problem
	)`).Scan(&diffUserProb)
	if err != nil || diffUserProb != 0 {
		t.Fatalf("practice_user_problem_stats mismatch=%d err=%v", diffUserProb, err)
	}
	err = db.QueryRow(`SELECT count(*) FROM (
		SELECT uid,solved,accepted,total FROM practice_user_stats
		EXCEPT
		SELECT s.uid,count(DISTINCT s.problem) FILTER(WHERE s.status='Accepted'),
		       count(*) FILTER(WHERE s.status='Accepted'),count(*)
		FROM submissions s JOIN problems p ON p.id=s.problem
		WHERE s.activity IS NULL AND p.public=1 GROUP BY s.uid
	)`).Scan(&diffUser)
	if err != nil || diffUser != 0 {
		t.Fatalf("practice_user_stats mismatch=%d err=%v", diffUser, err)
	}
	var revDiff int
	err = db.QueryRow(`SELECT count(*) FROM (
		SELECT s.uid,count(DISTINCT s.problem) FILTER(WHERE s.status='Accepted'),
		       count(*) FILTER(WHERE s.status='Accepted'),count(*)
		FROM submissions s JOIN problems p ON p.id=s.problem
		WHERE s.activity IS NULL AND p.public=1 GROUP BY s.uid
		EXCEPT
		SELECT uid,solved,accepted,total FROM practice_user_stats
	)`).Scan(&revDiff)
	if err != nil || revDiff != 0 {
		t.Fatalf("practice_user_stats reverse mismatch=%d err=%v", revDiff, err)
	}
}

func TestPhase1BPracticeStatsTriggersConsistency(t *testing.T) {
	a, _, _ := testSite(t)
	db := a.db
	if _, err := db.Exec(`INSERT INTO users(id,username,password,name,role) VALUES(20,'u20','x','U20','STUDENT'),(21,'u21','x','U21','STUDENT');`); err != nil {
		t.Fatal(err)
	}
	// 1. Insert Pending, transition Pending->Compiling->Running->Accepted
	res, err := db.Exec(`INSERT INTO submissions(uid,problem,activity,language,code,status) VALUES(20,'P1001',NULL,'cpp','a','Pending')`)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := res.LastInsertId()
	for _, st := range []string{"Compiling", "Running", "Accepted"} {
		if _, err := db.Exec("UPDATE submissions SET status=? WHERE id=?", st, sid); err != nil {
			t.Fatal(err)
		}
	}
	assertPracticeStatsMatch(t, db)
	// 2. Second AC on same problem + WA on P1002
	if _, err := db.Exec(`INSERT INTO submissions(uid,problem,activity,language,code,status) VALUES(20,'P1001',NULL,'cpp','b','Accepted'),(20,'P1002',NULL,'cpp','c','Wrong Answer')`); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
	// 3. Rejudge AC -> WA (still solved because of second AC)
	if _, err := db.Exec("UPDATE submissions SET status='Wrong Answer' WHERE id=?", sid); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
	// 4. Transfer submission owner uid 20 -> 21
	if _, err := db.Exec("UPDATE submissions SET uid=21 WHERE id=?", sid); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
	// 5. Problem visibility flip public 1 -> 0 -> 1
	if _, err := db.Exec("UPDATE problems SET public=0 WHERE id='P1001'"); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
	if _, err := db.Exec("UPDATE problems SET public=1 WHERE id='P1001'"); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
	// 6. Delete submission
	if _, err := db.Exec("DELETE FROM submissions WHERE id=?", sid); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
	// 7. Rebuild reconciliation
	if err := transaction(db, rebuildPracticeStats); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, db)
}

func TestPhase1BReconnectPragmasAndConfigInvalidation(t *testing.T) {
	a, root, _ := testSite(t)
	ctx := context.Background()
	// Force pool to drop idle connections and verify PRAGMAs persist on new physical conn
	a.readDB.SetMaxIdleConns(0)
	c, err := a.readDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"foreign_keys": "1",
		"busy_timeout": "5000",
		"query_only":   "1",
		"cache_size":   "-65536",
		"mmap_size":    "268435456",
	} {
		var got string
		if err := c.QueryRowContext(ctx, "PRAGMA "+k).Scan(&got); err != nil || got != want {
			c.Close()
			t.Fatalf("reconnect PRAGMA %s=%q want=%q err=%v", k, got, want, err)
		}
	}
	c.Close()
	a.readDB.SetMaxIdleConns(4)

	// Verify lock-free atomic config invalidation is immediately visible
	_ = root.get("/config")
	root.call("PUT", "/admin/config", object{"websiteName": "Phase1B-TestOJ"}, 200)
	body := root.get("/config")
	if !containsStr(body, "Phase1B-TestOJ") {
		t.Fatalf("expected updated websiteName immediately, got: %s", body)
	}
}

func TestPhase1BPracticeRankOrderingAndClassFilter(t *testing.T) {
	a, root, _ := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"10", "1", "测试班1", "2025", "学院"}}, 200)
	if _, err := a.db.Exec(`INSERT INTO users(id,username,password,name,role,college,class) VALUES(30,'r30','x','R30','STUDENT','学院','测试班1'),(31,'r31','x','R31','STUDENT','学院','测试班1'),(32,'r32','x','R32','STUDENT','学院','其他班');
INSERT INTO account_details(uid,profile) VALUES(30,'{"classId":"10","collegeId":"1","grade":"2025"}'),(31,'{"classId":"10","collegeId":"1","grade":"2025"}');
INSERT INTO submissions(uid,problem,activity,language,code,status,created) VALUES
 (30,'P1001',NULL,'cpp','a','Accepted',unixepoch()-60),
 (30,'P1001',NULL,'cpp','b','Wrong Answer',unixepoch()-50),
 (31,'P1001',NULL,'cpp','c','Accepted',unixepoch()-40),
 (32,'P1001',NULL,'cpp','d','Accepted',unixepoch()-30),
 (32,'P1002',NULL,'cpp','e','Accepted',unixepoch()-20);`); err != nil {
		t.Fatal(err)
	}
	assertPracticeStatsMatch(t, a.db)
	// Class filter + paged=1 should show r31 (1 solved, 1 total) before r30 (1 solved, 2 total)
	res := root.get("/rank?classId=10&paged=1&size=10&page=1")
	if !containsStr(res, `"total":2`) {
		t.Fatalf("expected total=2 for class c10, got %s", res)
	}
	i31 := indexStr(res, `"r31"`)
	i30 := indexStr(res, `"r30"`)
	if i31 < 0 || i30 < 0 || i31 > i30 {
		t.Fatalf("tie-break order wrong r31=%d r30=%d body=%s", i31, i30, res)
	}
	// Week rank uses INDEXED BY idx_p1b_sub_prac_created and returns all 3 users
	wres := root.get("/rank?period=week&paged=1&size=10&page=1")
	if !containsStr(wres, `"total":3`) {
		t.Fatalf("expected total=3 for week rank, got %s", wres)
	}
}

func containsStr(s, sub string) bool { return indexStr(s, sub) >= 0 }
func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestReadPoolSizeBounds(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int
	}{
		{"3", 3}, {"0", 1}, {"-2", 1}, {"bad", 1}, {"18446744073709551619", 1},
	} {
		t.Setenv("OJ_DB_READ_CONNS", tc.input)
		a, err := openApp(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		got := a.readDB.Stats().MaxOpenConnections
		a.closeDB()
		if got != tc.want {
			t.Errorf("read pool size for %q: got %d, want %d", tc.input, got, tc.want)
		}
	}
}
