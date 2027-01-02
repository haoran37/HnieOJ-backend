package main

import (
	"context"
	"testing"
	"time"
)

// Hold the only reader so planning has to wait. The writer must still
// accept a transaction before the reader is released.
func TestScorePlanningLeavesWriterAvailable(t *testing.T) {
	a, _, _ := testSite(t)
	if _, err := a.db.Exec("INSERT INTO score_event(kind) VALUES('rebuild')"); err != nil {
		t.Fatal(err)
	}
	a.readDB.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reader, err := a.readDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := a.readDB.Stats().WaitCount
	var tickErr error
	done := make(chan struct{})
	go func() { tickErr = a.scoreTick(); close(done) }()
	defer func() {
		reader.Close()
		<-done
		if tickErr != nil {
			t.Error(tickErr)
		}
	}()
	for a.readDB.Stats().WaitCount == before {
		select {
		case <-done:
			t.Fatal("score planning bypassed the blocked reader")
		case <-ctx.Done():
			t.Fatal("score planning never requested a reader")
		case <-time.After(time.Millisecond):
		}
	}
	if _, err := a.db.ExecContext(ctx, "UPDATE score_job SET attempts=attempts WHERE id=1"); err != nil {
		t.Fatal(err)
	}
}
