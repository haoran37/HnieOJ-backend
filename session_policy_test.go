package main

import (
	"strings"
	"testing"
)

func TestSessionPolicy(t *testing.T) {
	a, root, user := testSite(t)
	p := defaultSessionPolicy()
	if p.limits(User{Role: "TEACHER"}).Hours != 72 || p.limits(User{Role: "TA"}).Minutes != 60 || p.limits(User{Role: "ROOT"}).Hours != 24 {
		t.Fatal(p)
	}
	root.call("PUT", "/admin/config", object{"sessionPolicy": object{"student": object{"minutes": 0}}}, 400)
	mustContestExec(t, a.db, "UPDATE sessions SET last_active=unixepoch()-120 WHERE uid=2")
	user.get("/config")
	user.get("/me")
	var stale bool
	if err := a.db.QueryRow("SELECT last_active<unixepoch()-110 FROM sessions WHERE uid=2").Scan(&stale); err != nil || !stale {
		t.Fatal("poll extended session", err)
	}
	user.post("/auth/activity", object{"uid": 2})
	p.Student.Minutes = 1
	root.call("PUT", "/admin/config", object{"sessionPolicy": p}, 200)
	if !strings.Contains(user.get("/config"), `"seconds":60`) {
		t.Fatal("stale config")
	}
	mustContestExec(t, a.db, "UPDATE sessions SET last_active=unixepoch()-61 WHERE uid=2")
	token := user.token
	user.call("POST", "/auth/activity", object{"uid": 2}, 401)
	user.token = token
	mustContestExec(t, a.db, "UPDATE sessions SET revoked_reason='' WHERE uid=2")
	p.IdleEnabled = false
	root.call("PUT", "/admin/config", object{"sessionPolicy": p}, 200)
	user.call("GET", "/me", nil, 401)
	mustContestExec(t, a.db, "UPDATE sessions SET last_active=unixepoch()-7200 WHERE uid=1")
	root.get("/me")
	mustContestExec(t, a.db, "UPDATE sessions SET created=unixepoch()-86401 WHERE uid=1")
	root.call("GET", "/me", nil, 401)
}
