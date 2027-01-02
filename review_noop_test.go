package main

import (
	"strings"
	"testing"
)

func TestReviewNoopAtomic(t *testing.T) {
	a, _, _ := testSite(t)
	if err := a.scoreTick(); err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, "INSERT INTO score_event(kind) VALUES('grade')")
	var old, after, records int64
	if err := a.db.QueryRow("SELECT current FROM score_job").Scan(&old); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("CREATE TRIGGER review_stop BEFORE INSERT ON score_release BEGIN SELECT RAISE(ABORT,'review fail'); END"); err != nil {
		t.Fatal(err)
	}
	p, err := scorePlanFor(a.db)
	if err != nil || p.Current != old || p.Watermark <= old || len(p.Users) != 0 || p.AllVotes || len(p.Authors) != 0 {
		t.Fatal(p, err)
	}
	err = p.publish(a.db)
	if e := a.db.QueryRow("SELECT current,(SELECT count(*) FROM score_release WHERE id=?) FROM score_job", p.Watermark).Scan(&after, &records); e != nil {
		t.Fatal(e)
	}
	t.Logf("before=%d after=%d release_rows=%d err=%v", old, after, records, err)
	if after != old || records != 0 || err == nil || !strings.Contains(err.Error(), "review fail") {
		t.Fatal("release failure must be reported and watermark must not advance")
	}
}
