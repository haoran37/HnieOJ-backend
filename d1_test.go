package main

import (
	"errors"
	"testing"
)

func TestD1Publication(t *testing.T) {
	a, _, _ := testSite(t)
	exec := func(stmt string) { t.Helper(); mustContestExec(t, a.db, stmt) }
	plan := func() scorePlan {
		t.Helper()
		p, e := scorePlanFor(a.db)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	publish := func(p scorePlan) {
		t.Helper()
		if e := p.publish(a.db); e != nil {
			t.Fatal(e)
		}
	}
	check := func(q string) {
		t.Helper()
		var ok bool
		if e := a.db.QueryRow(q).Scan(&ok); e != nil || !ok {
			t.Fatal(q, e)
		}
	}
	publish(plan())
	exec("INSERT INTO submissions(uid,problem,language,code,status) VALUES(2,'P1001','c','','Accepted')")
	p := plan()
	exec("INSERT INTO posts(kind,uid,title,body) VALUES('discuss',1,'title','body'); INSERT INTO votes VALUES(1,2,1)")
	publish(p)
	check("SELECT current=(SELECT max(id) FROM score_event)-1 AND (SELECT points FROM rating_current WHERE uid=2)=612 AND EXISTS(SELECT 1 FROM contribution_dirty WHERE uid=1) FROM score_job")
	votes := plan()
	exec("DELETE FROM votes WHERE post=1 AND uid=2")
	publish(votes)
	if !errors.Is(votes.publish(a.db), scoreConflict) {
		t.Fatal("already published plan")
	}
	check("SELECT current=(SELECT max(id) FROM score_event) AND (SELECT points FROM contribution_total WHERE uid=1)=0 AND NOT EXISTS(SELECT 1 FROM contribution_dirty) FROM score_job")

	exec("INSERT INTO score_event(kind) VALUES('grade')")
	empty := plan()
	for _, when := range []string{"INSERT ON score_release", "UPDATE OF current ON score_job"} {
		exec("CREATE TRIGGER stop BEFORE " + when + " BEGIN SELECT RAISE(IGNORE); END")
		if !errors.Is(empty.publish(a.db), scoreConflict) {
			t.Fatal(when)
		}
		check("SELECT current=(SELECT max(id) FROM score_release) AND current<(SELECT max(id) FROM score_event) FROM score_job")
		exec("DROP TRIGGER stop")
	}
	publish(empty)
	exec("UPDATE submissions SET status='Wrong Answer'; CREATE TRIGGER during_stage AFTER INSERT ON rating_state BEGIN INSERT INTO score_event(kind) VALUES('unknown'); END")
	if !errors.Is(plan().publish(a.db), scoreConflict) {
		t.Fatal("changed during staging")
	}
	check("SELECT points=612 FROM rating_current WHERE uid=2")
	exec("DROP TRIGGER during_stage")
	publish(plan())
	check("SELECT current=(SELECT max(id) FROM score_event) AND current=(SELECT max(id) FROM score_release) FROM score_job")
}
