package main

import (
	"database/sql"

	"fmt"
	"maps"

	"strings"
	"testing"
)

func d1v3Exec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec failed: %s: %v", q, err)
	}
}

func d1v3Check(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	var ok bool
	if err := db.QueryRow(q, args...).Scan(&ok); err != nil || !ok {
		t.Fatalf("check failed: %s args=%v ok=%v err=%v", q, args, ok, err)
	}
}

func d1v3Plan(t *testing.T, db *sql.DB) scorePlan {
	t.Helper()
	p, err := scorePlanFor(db)
	if err != nil {
		t.Fatalf("scorePlanFor: %v", err)
	}
	return p
}

func d1v3Snapshot(t *testing.T, db *sql.DB, q string) string {
	t.Helper()
	rows, err := db.Query(q)
	if err != nil {
		t.Fatalf("snapshot query %s: %v", q, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cols {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%v\n", vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func d1v3FiveTableSnapshot(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	queries := map[string]string{
		"rating_current":          "SELECT uid,points FROM rating_current ORDER BY uid",
		"contribution_total":      "SELECT uid,points,legacy,likes FROM contribution_total ORDER BY uid",
		"contribution_month":      "SELECT uid,month,points FROM contribution_month ORDER BY uid,month",
		"contribution_author_day": "SELECT uid,day,points FROM contribution_author_day ORDER BY uid,day",
		"contribution_day":        "SELECT uid,day,reader,reserved,active FROM contribution_day ORDER BY uid,day,reader",
	}
	out := make(map[string]string, len(queries))
	for k, q := range queries {
		out[k] = d1v3Snapshot(t, db, q)
	}
	return out
}

func TestD1UnratedMerge(t *testing.T) {
	for _, kind := range []string{"rejudge_to_wa_mixed_merge", "rebuild_after_user_becomes_unrated", "private_problem_ac_mixed_merge"} {
		t.Run(kind, func(t *testing.T) {
			run := func(overlap bool) map[string]string {
				a, _, _ := testSite(t)
				db := a.db
				tick := func() {
					if err := a.scoreTick(); err != nil {
						t.Fatal(err)
					}
				}
				d1v3Exec(t, db, `INSERT INTO users(username,password,name) VALUES('u3','x','U3');
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'p1','b1')`)
				private := strings.HasPrefix(kind, "private")
				rebuild := strings.HasPrefix(kind, "rebuild")
				if private {
					d1v3Exec(t, db, `INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker) VALUES('PPRIV','priv',2,'[]','',0,'{}','{}','null')`)
					tick()
					d1v3Exec(t, db, `INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'PPRIV','c','','Accepted')`)
				} else {
					d1v3Exec(t, db, `INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted')`)
					tick()
					d1v3Check(t, db, "SELECT points=612 FROM rating_current WHERE uid=2")
					d1v3Exec(t, db, `UPDATE submissions SET status='Wrong Answer',revision=revision+1 WHERE uid=2`)
				}
				if rebuild {
					tick()
					d1v3Check(t, db, "SELECT points IS NULL FROM rating_current WHERE uid=2")
					d1v3Exec(t, db, "INSERT INTO score_event(kind) VALUES('rebuild')")
				} else {
					d1v3Exec(t, db, "INSERT INTO votes VALUES(1,2,1)")
				}
				p := d1v3Plan(t, db)
				if !p.Users[2] || p.Books[2] != nil || p.AllVotes != rebuild || (!rebuild && !p.Authors[1]) {
					t.Fatal("unexpected plan")
				}
				d1v3Exec(t, db, "INSERT INTO votes VALUES(1,3,1)")
				if !overlap {
					p = d1v3Plan(t, db)
				}
				if err := p.publish(db); err != nil {
					t.Fatal(err)
				}
				d1v3Check(t, db, `SELECT current=(SELECT max(id) FROM score_event)
 AND EXISTS(SELECT 1 FROM score_release WHERE id=current AND watermark=current)
 AND EXISTS(SELECT 1 FROM rating_current WHERE uid=2 AND release=current AND points IS NULL)
 AND EXISTS(SELECT 1 FROM rating_state WHERE uid=2 AND release=current AND points IS NULL AND families=0 AND practice=600)
 AND NOT EXISTS(SELECT 1 FROM contribution_dirty WHERE uid=1) FROM score_job`)
				for _, table := range []string{"practice_first", "rating_history", "contest_rating_result"} {
					d1v3Check(t, db, "SELECT NOT EXISTS(SELECT 1 FROM "+table+" WHERE uid=2 AND release=current) FROM score_job")
				}
				if !private {
					d1v3Check(t, db, `SELECT EXISTS(SELECT 1 FROM rating_state s JOIN rating_history h USING(uid,release) JOIN practice_first f USING(uid,release) JOIN score_release r ON r.id=s.release WHERE uid=2 AND s.points=612)`)
				}
				snap := d1v3FiveTableSnapshot(t, db)
				snap["states"] = d1v3Snapshot(t, db, "SELECT * FROM rating_state ORDER BY release,uid")
				return snap
			}
			want, got := run(false), run(true)
			if !maps.Equal(want, got) {
				t.Fatalf("serial=%v merged=%v", want, got)
			}
		})
	}
}
func TestD1StaleStaging(t *testing.T) {
	t.Run("same_user_polluted_target_E_replaced", func(t *testing.T) {
		a, _, _ := testSite(t)
		d1v3Exec(t, a.db, `WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<45)
INSERT INTO users(username,password,name) SELECT 'u'||i,'x','U'||i FROM ids;
INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'a','a')`)
		if err := a.scoreTick(); err != nil {
			t.Fatal(err)
		}
		d1v3Exec(t, a.db, `WITH RECURSIVE ids(i) AS (SELECT 2 UNION ALL SELECT i+1 FROM ids WHERE i<47)
INSERT INTO submissions(uid,problem,language,code,status) SELECT i,'P1001','c','','Accepted' FROM ids;
INSERT INTO votes VALUES(1,2,1)`)
		p := d1v3Plan(t, a.db)
		d1v3Exec(t, a.db, "INSERT INTO votes VALUES(1,3,1)")
		var endID int64
		if err := a.db.QueryRow("SELECT max(id) FROM score_event").Scan(&endID); err != nil {
			t.Fatal(err)
		}
		// Pollute target release E for uid=2 (which IS in p.Users) across all 4 rating staging tables.
		d1v3Exec(t, a.db, `INSERT INTO rating_state VALUES(2,?,9999,9999,0,9999,0,9999,99,'[]');
INSERT INTO practice_first VALUES(2,?,'BOGUS',99999,0);
INSERT INTO rating_history VALUES(2,?,99,0,'BOGUS',0,9999,0,9999,0,0);
INSERT INTO contest_rating_result VALUES(999,?,2,1,'{}')`, endID, endID, endID, endID)
		if err := p.publish(a.db); err != nil {
			t.Fatalf("expected same-user polluted E to be cleanly replaced, got %v", err)
		}
		d1v3Check(t, a.db, `SELECT current=?
AND (SELECT points FROM rating_current WHERE uid=2)=612
AND (SELECT points FROM rating_state WHERE uid=2 AND release=?)=612
AND NOT EXISTS(SELECT 1 FROM practice_first WHERE release=? AND family='BOGUS')
AND NOT EXISTS(SELECT 1 FROM rating_history WHERE release=? AND seq=99)
AND NOT EXISTS(SELECT 1 FROM contest_rating_result WHERE release=? AND activity=999) FROM score_job`,
			endID, endID, endID, endID, endID)
	})

	t.Run("foreign_user_orphan_at_E_cleaned", func(t *testing.T) {
		a, _, _ := testSite(t)
		d1v3Exec(t, a.db, `INSERT INTO users(username,password,name) VALUES('u3','x','U3');
INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'a','a')`)
		if err := a.scoreTick(); err != nil {
			t.Fatal(err)
		}
		d1v3Exec(t, a.db, `INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted');
INSERT INTO votes VALUES(1,2,1)`)
		p := d1v3Plan(t, a.db)
		d1v3Exec(t, a.db, "INSERT INTO votes VALUES(1,3,1)")
		var endID int64
		if err := a.db.QueryRow("SELECT max(id) FROM score_event").Scan(&endID); err != nil {
			t.Fatal(err)
		}
		d1v3Exec(t, a.db, "INSERT INTO rating_state VALUES(999,?,9999,9999,0,9999,0,9999,1,'[]')", endID)
		if err := p.publish(a.db); err != nil {
			t.Fatal(err)
		}
		if err := a.scoreTick(); err != nil {
			t.Fatal(err)
		}
		d1v3Check(t, a.db, "SELECT current=? AND NOT EXISTS(SELECT 1 FROM rating_current WHERE uid=999) AND NOT EXISTS(SELECT 1 FROM rating_state WHERE uid=999) FROM score_job", endID)
	})
	t.Run("mid_chunk_abort_reclaimed", func(t *testing.T) {
		a, _, _ := testSite(t)
		d1v3Exec(t, a.db, `WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<45)
INSERT INTO users(username,password,name) SELECT 'u'||i,'x','U'||i FROM ids`)
		if err := a.scoreTick(); err != nil {
			t.Fatal(err)
		}
		d1v3Exec(t, a.db, `WITH RECURSIVE ids(i) AS (SELECT 2 UNION ALL SELECT i+1 FROM ids WHERE i<47)
INSERT INTO submissions(uid,problem,language,code,status) SELECT i,'P1001','c','','Accepted' FROM ids`)
		p1 := d1v3Plan(t, a.db)
		d1v3Exec(t, a.db, `CREATE TRIGGER stop_chunk2 AFTER INSERT ON rating_state
WHEN (SELECT count(*) FROM rating_state WHERE release=NEW.release)=41
BEGIN SELECT RAISE(ABORT,'chunk2 abort'); END`)
		if err := p1.publish(a.db); err == nil || !strings.Contains(err.Error(), "chunk2 abort") {
			t.Fatalf("expected chunk2 abort, got %v", err)
		}
		d1v3Exec(t, a.db, "DROP TRIGGER stop_chunk2; INSERT INTO score_event(kind) VALUES('grade')")
		if err := a.scoreTick(); err != nil {
			t.Fatalf("recovery tick at W2 failed: %v", err)
		}
		var ors, opf, orh int64
		if err := a.db.QueryRow(`SELECT
(SELECT count(*) FROM rating_state WHERE release=?),
(SELECT count(*) FROM practice_first WHERE release=?),
(SELECT count(*) FROM rating_history WHERE release=?)`, p1.Watermark, p1.Watermark, p1.Watermark).Scan(&ors, &opf, &orh); err != nil {
			t.Fatal(err)
		}
		t.Logf("uncollected orphans at aborted W1=%d after W2 published: rating_state=%d practice_first=%d rating_history=%d", p1.Watermark, ors, opf, orh)
		if ors != 0 || opf != 0 || orh != 0 {
			t.Fatalf("expected no residual bundle, states=%d", ors)
		}
	})
}
