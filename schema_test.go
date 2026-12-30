package main

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

func v24SchemaBaseline(t *testing.T) string {
	t.Helper()
	coreTables, _, ok := strings.Cut(schema, "-- v25 tables")
	if !ok {
		t.Fatal("missing -- v25 tables marker")
	}
	_, afterIdx, ok := strings.Cut(schema, "-- Indexes and triggers")
	if !ok {
		t.Fatal("missing -- Indexes and triggers marker")
	}
	coreIdx, _, ok := strings.Cut(afterIdx, "-- v25 views, indexes, initialization and triggers")
	if !ok {
		t.Fatal("missing -- v25 views, indexes, initialization and triggers marker")
	}
	return coreTables + "-- Indexes and triggers\n" + coreIdx
}

// Restore only the pre-release differences needed by the upgrade fixtures.
// The baseline itself is tested separately as a standalone SQL script.
func prepareDevelopmentDB(t *testing.T, db *sql.DB, version int) {
	t.Helper()
	base := v24SchemaBaseline(t)
	mustContestExec(t, db, base+"ALTER TABLE activities DROP COLUMN auto_similarity;ALTER TABLE activities DROP COLUMN similarity_generation;")
	mustContestExec(t, db, "ALTER TABLE sessions DROP COLUMN last_active;DROP TABLE college_grades;DROP TABLE colleges;ALTER TABLE posts DROP COLUMN link")
	if version < 21 {
		mustContestExec(t, db, "DROP INDEX users_contest_name")
	}
	if version < 19 {
		mustContestExec(t, db, `DROP TRIGGER expire_contest_sessions; DROP TRIGGER remember_contest_sessions;
 DROP TABLE expired_contest_sessions; DROP TABLE contest_account_review`)
	}
	if version < 18 {
		mustContestExec(t, db, "DROP INDEX users_contest_id;ALTER TABLE users DROP COLUMN contest_id")
	}
	if version < 17 {
		mustContestExec(t, db, "DROP TABLE team_account_members")
	}
	mustContestExec(t, db, fmt.Sprintf("PRAGMA user_version=%d", version))
}

func TestMigrationConvertsLegacyNews(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	prepareDevelopmentDB(t, db, 21)
	mustContestExec(t, db, `INSERT INTO users(username,name,password,college) VALUES('u','U','x','工学院');
 INSERT INTO class_catalog(id,college_id,college,name,grade) VALUES('1','10','工学院','A','24'),('2','11','工学院','B','25'),('3','12','工学院 (11)','C','26');
 INSERT INTO account_details(uid,profile) VALUES(1,'{"classId":"2","collegeId":"11"}');
 INSERT INTO posts(kind,uid,title,body,published,views) VALUES('news',1,'旧新闻','正文',1,8);
 INSERT INTO content_attachments(post,name,mime,data) VALUES(1,'sample','text/plain',x'00');`)
	for range 2 {
		if err = migrate(db); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	err = db.QueryRow(`SELECT
 (SELECT count(*) FROM colleges)=3 AND
 (SELECT count(*) FROM college_grades)=3 AND
 (SELECT count(*) FROM admin_audit WHERE action='college.rename')=1 AND
 (SELECT count(*) FROM pragma_foreign_key_check)=0 AND
 EXISTS(SELECT 1 FROM colleges c JOIN class_catalog k ON c.id=k.college_id AND c.name=k.college
 JOIN users u ON u.college=c.name WHERE k.id='2' AND c.id='11' AND c.name='工学院 (11)-2') AND
 EXISTS(SELECT 1 FROM posts p JOIN content_attachments a ON p.id=a.post WHERE p.kind='announcement'
 AND p.title='旧新闻' AND p.body='正文' AND p.category='NORMAL' AND p.views=8 AND p.link='')`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("upgrade integrity %v %v", ok, err)
	}
}

func TestBaselineAndFutureVersion(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for range 2 {
		mustContestExec(t, db, schema)
	}
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("baseline version %d: %v", v, err)
	}
	mustContestExec(t, db, "PRAGMA user_version=999")
	if err := migrate(db); err == nil {
		t.Fatal("accepted future database")
	}
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != 999 {
		t.Fatal("changed future database")
	}
}

// testSite initializes the latest schema. Remove newer objects before
// simulating a historical database, so name collisions remain fatal.
func removePerformanceFixtures(t *testing.T, db *sql.DB) {
	t.Helper()
	mustContestExec(t, db, `DROP TRIGGER p1b_sub_stats_ins;
DROP TRIGGER p1b_sub_stats_del;
DROP TRIGGER p1b_sub_stats_upd;
DROP TRIGGER p1b_problem_pub_stats;
DROP TRIGGER p1b1_sub_cnt_ins;
DROP TRIGGER p1b1_sub_cnt_del;
DROP TRIGGER p1b1_sub_cnt_upd;
DROP INDEX idx_p1b_sub_created_problem;
DROP INDEX idx_p1b_sub_prac_created;
DROP INDEX idx_p1b_sub_prac_uid_cover;
DROP INDEX idx_p1b_sub_problem_id;
DROP INDEX idx_p1b_sub_uid_id;
DROP INDEX idx_p1b_posts_kind_pub;
DROP INDEX idx_p1b_notice_reads_uid;
DROP INDEX idx_p1b_pups_problem;
DROP INDEX idx_p1b_pus_rank;
DROP TABLE problem_practice_stats;
DROP TABLE practice_user_problem_stats;
DROP TABLE practice_user_stats;
DROP TABLE user_submission_stats;`)
}

func TestUpgradeV22KeepsExistingDirectory(t *testing.T) {
	a, root, _ := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"9", "8", "一班", "2025", "学院"}}, 200)
	removePerformanceFixtures(t, a.db)
	mustContestExec(t, a.db, "ALTER TABLE sessions DROP COLUMN last_active;DROP TABLE registration_codes;PRAGMA user_version=22")
	for range 2 {
		if err := migrate(a.db); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := a.db.QueryRow("SELECT count(*) FROM class_catalog g JOIN colleges c ON g.college_id=c.id WHERE c.name='学院' AND g.id='9'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	mustContestExec(t, a.db, "INSERT INTO registration_codes(email,token) VALUES('test@example.org',x'01')")
}

func TestUpgradeV23PreservesSessionAndStartsIdleClock(t *testing.T) {
	a, _, user := testSite(t)
	token := digest(user.token)
	var created, expires, started int64
	if err := a.db.QueryRow("SELECT created,expires,unixepoch() FROM sessions WHERE token=?", token).Scan(&created, &expires, &started); err != nil {
		t.Fatal(err)
	}
	removePerformanceFixtures(t, a.db)
	mustContestExec(t, a.db, "ALTER TABLE sessions DROP COLUMN last_active;PRAGMA user_version=23")
	for range 2 {
		if err := migrate(a.db); err != nil {
			t.Fatal(err)
		}
	}
	var valid bool
	if err := a.db.QueryRow("SELECT created=? AND expires=? AND last_active BETWEEN ? AND unixepoch() FROM sessions WHERE token=?", created, expires, started, token).Scan(&valid); err != nil || !valid {
		t.Fatal("existing session was not preserved", err)
	}
	user.get("/me")
}
