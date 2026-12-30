package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func splitContributionSQL() (base, contrib string) {
	var baseParts, contribParts []string
	var buf strings.Builder
	inTrigger := false
	for _, line := range strings.Split(schema, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(trimmed), "PRAGMA USER_VERSION") {
			continue
		}
		if buf.Len() == 0 && strings.HasPrefix(strings.ToUpper(trimmed), "CREATE TRIGGER ") {
			inTrigger = true
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
		done := false
		if inTrigger {
			if strings.ToUpper(trimmed) == "END;" {
				done = true
				inTrigger = false
			}
		} else if strings.HasSuffix(trimmed, ";") {
			done = true
		}
		if done {
			stmt := buf.String()
			buf.Reset()
			if strings.Contains(stmt, "contribution_") {
				contribParts = append(contribParts, stmt)
			} else {
				baseParts = append(baseParts, stmt)
			}
		}
	}
	return strings.Join(baseParts, "\n"), strings.Join(contribParts, "\n")
}

func contributionSchema() string {
	_, contrib := splitContributionSQL()
	return contrib
}

func checkContribution(t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	var ok bool
	if err := db.QueryRow("SELECT "+stmt, args...).Scan(&ok); err != nil || !ok {
		t.Fatalf("%s %v: %v", stmt, args, err)
	}
}

func releaseContribution(t *testing.T, db *sql.DB, release int64, authors map[int64]bool) {
	t.Helper()
	if err := transaction(db, func(tx *sql.Tx) error { return publishContribution(tx, release, authors) }); err != nil {
		t.Fatal(err)
	}
}

func TestContributionCutover(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	base, _ := splitContributionSQL()
	mustContestExec(t, db, base)
	mustContestExec(t, db, `INSERT INTO users(username,password,name) VALUES('writer','x',''),('reader','x',''),('new','x','');
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'',''),('discuss',1,'',''),('discuss',1,'','');
 INSERT INTO votes VALUES(1,2,1),(2,2,-1),(3,2,1);`)
	stop := errors.New("abort cutover")
	if err := transaction(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(contributionSchema()); err != nil {
			return err
		}
		return stop
	}); err != stop {
		t.Fatal(err)
	}
	checkContribution(t, db, "count(*)=3 FROM votes")
	mustContestExec(t, db, contributionSchema())
	releaseContribution(t, db, 1, nil)
	checkContribution(t, db, "points=0 AND legacy=1 AND likes=2 FROM contribution_total WHERE uid=1")
	checkContribution(t, db, "count(*)=0 FROM contribution_month")
	mustContestExec(t, db, `DELETE FROM votes WHERE post=1;INSERT INTO votes VALUES(1,2,1),(1,3,1);UPDATE votes SET direction=1 WHERE post=2`)
	mustContestExec(t, db, contributionSchema())
	releaseContribution(t, db, 2, map[int64]bool{1: true})
	checkContribution(t, db, "points=2 AND legacy=1 AND likes=4 FROM contribution_total WHERE uid=1")
	checkContribution(t, db, "count(*)=3 FROM contribution_legacy")
	mustContestExec(t, db, "UPDATE posts SET published=0 WHERE id=1")
	releaseContribution(t, db, 3, nil)
	checkContribution(t, db, "points=1 AND legacy=0 AND likes=2 FROM contribution_total WHERE uid=1")
	checkContribution(t, db, "points=2 AND legacy=1 AND likes=4 FROM contribution_history WHERE uid=1 AND release=2")
}

func TestContributionChainAndRecovery(t *testing.T) {
	a, root, alice := testSite(t)
	db := a.db
	mustContestExec(t, db, contributionSchema())
	mustContestExec(t, db, `INSERT INTO posts(kind,uid,title,body,problem) VALUES('discuss',1,'','','P1001');
 INSERT INTO posts(kind,uid,title,body,parent) VALUES('answer',2,'','',1),('comment',2,'','',2)`)
	path := "/posts/3/vote"
	vote := object{"direction": 1, "requestId": "first"}
	alice.call("POST", path, vote, 403)
	first := root.post(path, vote)
	if first != root.post(path, vote) {
		t.Fatal("response changed")
	}
	root.call("POST", path, object{"direction": 0, "requestId": "first"}, 409)
	root.call("POST", "/posts/2/vote", vote, 409)
	root.call("POST", path, object{"direction": 0, "requestId": ""}, 400)
	root.call("POST", path, object{"requestId": "missing"}, 400)
	checkContribution(t, db, "count(*)=1 FROM contribution_event WHERE request_id='first' AND root=1 AND problem='P1001'")
	checkContribution(t, db, "count(*)=1 FROM score_event WHERE kind='vote' AND uid=2")
	author := map[int64]bool{2: true}
	releaseContribution(t, db, 101, author)
	checkContribution(t, db, "points=1 FROM contribution_total WHERE uid=2")
	root.post(path, object{"direction": -1, "requestId": "negative"})
	if root.post(path, vote) != first {
		t.Fatal("lost original response")
	}
	checkContribution(t, db, "direction=-1 FROM votes WHERE post=3")
	checkContribution(t, db, "before_vote=1 AND after_vote=-1 FROM contribution_event WHERE request_id='negative'")
	fail := errors.New("before release")
	if err := transaction(db, func(tx *sql.Tx) error {
		if err := publishContribution(tx, 102, author); err != nil {
			return err
		}
		return fail
	}); err != fail {
		t.Fatal(err)
	}
	checkContribution(t, db, "points=1 FROM contribution_total WHERE uid=2")
	checkContribution(t, db, "count(*)=0 FROM contribution_history WHERE release=102")
	releaseContribution(t, db, 102, author)
	checkContribution(t, db, "points=0 FROM contribution_total WHERE uid=2")
	root.post(path, object{"direction": 0, "requestId": "cancel"})
	root.post(path, object{"direction": 1, "requestId": "again"})
	checkContribution(t, db, "count(*)=1 FROM contribution_recognition")
	for i, stmt := range []string{
		"UPDATE posts SET published=0 WHERE id=1",
		"UPDATE posts SET published=1 WHERE id=1",
		"UPDATE problems SET public=0 WHERE id='P1001'",
		"UPDATE problems SET public=1 WHERE id='P1001'",
		"UPDATE posts SET published=0 WHERE id=2",
		"UPDATE posts SET published=1 WHERE id=2",
		"DELETE FROM posts WHERE id=1",
	} {
		mustContestExec(t, db, stmt)
		releaseContribution(t, db, int64(103+i), author)
		checkContribution(t, db, "points=? AND likes=? FROM contribution_total WHERE uid=2", i%2, i%2)
	}
	checkContribution(t, db, "count(*)=0 FROM votes")
	checkContribution(t, db, "count(*)=1 FROM contribution_event WHERE kind='delete' AND post=3 AND root=1 AND problem='P1001'")
	checkContribution(t, db, "reserved=1 AND active=0 FROM contribution_day WHERE uid=2")
	releaseContribution(t, db, 110, nil)
	checkContribution(t, db, "points=0 FROM contribution_total WHERE uid=2")
}

func TestContributionCalendarAndReview(t *testing.T) {
	a, root, alice := testSite(t)
	db := a.db
	mustContestExec(t, db, contributionSchema())
	mustContestExec(t, db, `INSERT INTO users(username,password,name,role) VALUES('teacher','x','','TEACHER');
 INSERT INTO users(username,password,name,account_type,contest_id) VALUES('team','x','','team',0),('special','x','','personal',8);
 INSERT INTO posts(kind,uid,title,body) VALUES('discuss',3,'',''),('discuss',3,'',''),('discuss',3,'',''),('discuss',3,'',''),('discuss',3,'',''),('discuss',3,'',''),('discuss',3,'','');
 INSERT INTO votes VALUES(1,3,1),(1,4,1),(1,5,1)`)
	checkContribution(t, db, "count(*)=0 FROM contribution_recognition")
	for i, at := range []string{"09-28 15:59:59", "09-28 15:59:59", "09-28 15:59:59", "09-28 16:00:00", "09-28 16:00:01", "09-29 16:00:00", "09-30 16:00:00"} {
		mustContestExec(t, db, `INSERT INTO contribution_event(created,kind,reader,uid,post,root,problem,before_vote,after_vote,visible)
 VALUES(unixepoch(?),'vote',2,3,?,?,'',0,1,1)`, "2026-"+at, i+1, i+1)
		mustContestExec(t, db, "INSERT INTO votes VALUES(?,2,1)", i+1)
	}
	releaseContribution(t, db, 201, nil)
	checkContribution(t, db, "points=4 AND likes=7 FROM contribution_total WHERE uid=3")
	checkContribution(t, db, "points=3 FROM contribution_month WHERE uid=3 AND month='2026-09'")
	checkContribution(t, db, "points=1 FROM contribution_month WHERE uid=3 AND month='2026-10'")
	mustContestExec(t, db, "DELETE FROM votes WHERE post=1 AND uid=2")
	releaseContribution(t, db, 202, map[int64]bool{3: true})
	checkContribution(t, db, "points=4 FROM contribution_total WHERE uid=3")
	var event int64
	if err := db.QueryRow("SELECT first_event FROM contribution_recognition WHERE post=2 AND reader=2").Scan(&event); err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("/admin/contribution/%d/review", event)
	request := object{"invalid": true, "reason": "confirmed", "revision": 0}
	alice.call("PUT", url, request, 403)
	root.call("PUT", url, request, 200)
	root.call("PUT", url, request, 409)
	releaseContribution(t, db, 203, map[int64]bool{3: true})
	checkContribution(t, db, "points=3 FROM contribution_total WHERE uid=3")
	checkContribution(t, db, "points=0 FROM contribution_author_day WHERE uid=3 AND day='2026-09-30'")
	root.call("PUT", url, object{"invalid": false, "reason": "appeal", "revision": 1}, 200)
	mustContestExec(t, db, "UPDATE users SET state='banned' WHERE id=2")
	releaseContribution(t, db, 204, nil)
	checkContribution(t, db, "points=4 FROM contribution_total WHERE uid=3")
	checkContribution(t, db, "count(*)=2 FROM admin_audit WHERE action LIKE 'contribution.%'")
}

func TestContributionConcurrentRetry(t *testing.T) {
	a, root, _ := testSite(t)
	mustContestExec(t, a.db, contributionSchema())
	mustContestExec(t, a.db, "INSERT INTO posts(kind,uid,title,body) VALUES('discuss',2,'','')")
	var wg sync.WaitGroup
	for range 12 {
		c := *root
		wg.Go(func() { c.post("/posts/1/vote", object{"direction": 1, "requestId": "concurrent"}) })
	}
	wg.Wait()
	checkContribution(t, a.db, "count(*)=1 FROM contribution_recognition")
	checkContribution(t, a.db, "count(*)=1 FROM contribution_event")
	checkContribution(t, a.db, "count(*)=1 FROM contribution_request")
}
