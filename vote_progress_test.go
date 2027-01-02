package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestD1VoteProgress(t *testing.T) {
	for _, kind := range []string{"rebuild", "mixed"} {
		t.Run(kind, func(t *testing.T) {
			a, _, _ := testSite(t)
			exec := func(s string) { t.Helper(); mustContestExec(t, a.db, s) }
			check := func(q string, args ...any) {
				t.Helper()
				var ok bool
				if err := a.db.QueryRow(q, args...).Scan(&ok); err != nil || !ok {
					t.Fatal(q, args, err)
				}
			}
			plan := func() scorePlan {
				t.Helper()
				p, e := scorePlanFor(a.db)
				if e != nil {
					t.Fatal(e)
				}
				return p
			}
			tick := func() {
				t.Helper()
				if e := a.scoreTick(); e != nil {
					t.Fatal(e)
				}
			}
			exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<45)
 INSERT INTO users(username,password,name) SELECT 'u'||i,'x','U'||i FROM ids;
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'a','a'),('discuss',2,'b','b');
 CREATE TABLE once(n INTEGER PRIMARY KEY)`)
			tick()
			exec(`CREATE TRIGGER inject AFTER INSERT ON rating_state WHEN NOT EXISTS(SELECT 1 FROM once)
 BEGIN
 INSERT INTO once VALUES(1);
 DELETE FROM votes WHERE uid=3;
 INSERT INTO votes VALUES(2,3,1);
 INSERT INTO votes VALUES(1,3,1);
 UPDATE problems SET difficulty=CASE difficulty WHEN 1 THEN 2 ELSE 1 END WHERE id='P1001';
 END`)
			for round := 0; round < 5; round++ {
				exec("DELETE FROM votes WHERE uid=2; DELETE FROM once")
				exec(`WITH RECURSIVE ids(i) AS (SELECT 2 UNION ALL SELECT i+1 FROM ids WHERE i<47)
 INSERT INTO submissions(uid,problem,language,code,status) SELECT i,'P1001','c','','Accepted' FROM ids;
 INSERT INTO votes VALUES(1,2,1)`)
				if kind == "rebuild" {
					exec("INSERT INTO score_event(kind) VALUES('rebuild')")
				}
				p := plan()
				if len(p.Users) <= 40 || p.AllVotes != (kind == "rebuild") || !p.AllVotes && (!p.Authors[1] || p.Authors[2]) {
					t.Fatal("plan shape")
				}
				if round == 0 {
					exec("CREATE TRIGGER rollback_cut BEFORE UPDATE OF current ON score_job BEGIN SELECT RAISE(ABORT,'cut fault'); END")
					if e := p.publish(a.db); e == nil || !strings.Contains(e.Error(), "cut fault") {
						t.Fatal(e)
					}
					check(`SELECT current=? AND NOT EXISTS(SELECT 1 FROM score_release WHERE id>current)
 AND NOT EXISTS(SELECT 1 FROM rating_current WHERE release>current)
 AND NOT EXISTS(SELECT 1 FROM contribution_history WHERE release>current)
 AND NOT EXISTS(SELECT 1 FROM contribution_total WHERE points>0)
 AND (SELECT count(DISTINCT uid) FROM contribution_dirty)=2 FROM score_job`, p.Current)
					exec("DROP TRIGGER rollback_cut")
				}
				if e := p.publish(a.db); e != nil {
					t.Fatal(e)
				}
				check(`SELECT current>=?+3 AND current=(SELECT max(id) FROM score_event)
 AND EXISTS(SELECT 1 FROM score_release WHERE id=current AND watermark=current AND people=?)
 AND (SELECT count(*) FROM rating_current WHERE release=current)=?
 AND EXISTS(SELECT 1 FROM practice_first WHERE uid=2 AND release=current)
 AND EXISTS(SELECT 1 FROM rating_history WHERE uid=2 AND release=current)
 AND (SELECT count(*) FROM contribution_history WHERE release=current AND ((uid=1 AND points=2) OR (uid=2 AND points=1)))=2
 AND NOT EXISTS(SELECT 1 FROM contribution_dirty) FROM score_job`, p.Watermark, len(p.Users), len(p.Users))
				if !errors.Is(p.publish(a.db), scoreConflict) {
					t.Fatal("stale retry")
				}
				t.Logf("round %d advanced from %d past %d", round+1, p.Current, p.Watermark)
			}
			exec("DROP TRIGGER inject; DELETE FROM votes WHERE uid=3")
			tick()
			check("SELECT current=(SELECT max(id) FROM score_event) AND NOT EXISTS(SELECT 1 FROM contribution_dirty) AND (SELECT sum(points) FROM contribution_total)=1 FROM score_job")
			snapshot := func(db *sql.DB, q string) string {
				t.Helper()
				rows, err := db.Query(q)
				if err != nil {
					t.Fatal(err)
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
			queries := map[string]string{
				"rating_current":          "SELECT uid,points FROM rating_current ORDER BY uid",
				"contribution_total":      "SELECT uid,points,legacy,likes FROM contribution_total ORDER BY uid",
				"contribution_month":      "SELECT uid,month,points FROM contribution_month ORDER BY uid,month",
				"contribution_author_day": "SELECT uid,day,points FROM contribution_author_day ORDER BY uid,day",
				"contribution_day":        "SELECT uid,day,reader,reserved,active FROM contribution_day ORDER BY uid,day,reader",
			}
			before := map[string]string{}
			for k, q := range queries {
				before[k] = snapshot(a.db, q)
			}
			exec("INSERT INTO score_event(kind) VALUES('rebuild')")
			if err := a.scoreTick(); err != nil {
				t.Fatal(err)
			}
			for k, q := range queries {
				after := snapshot(a.db, q)
				if before[k] != after {
					t.Fatalf("reconciliation mismatch on %s:\nBEFORE:\n%s\nAFTER:\n%s", k, before[k], after)
				}
			}
		})
	}
}

func TestD1VoteCannotMaskRevision(t *testing.T) {
	a, _, _ := testSite(t)
	if err := a.scoreTick(); err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, `INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted');
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'a','a');
 INSERT INTO votes VALUES(1,2,1)`)
	p, err := scorePlanFor(a.db)
	if err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, `DELETE FROM votes; UPDATE submissions SET status='Wrong Answer',revision=revision+1`)
	if !errors.Is(p.publish(a.db), scoreConflict) {
		t.Fatal("vote masked revision")
	}
	var ok bool
	if err := a.db.QueryRow("SELECT current=? AND EXISTS(SELECT 1 FROM contribution_dirty WHERE uid=1) FROM score_job", p.Current).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
