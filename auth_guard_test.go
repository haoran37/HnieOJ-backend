package main

import (
	"strings"
	"testing"
	"time"
)

func TestRegistrationDirectoryAndNotice(t *testing.T) {
	a, root, user := testSite(t)
	guest := &client{t, user.h, ""}
	root.call("PUT", "/admin/classes", []group{{"9", "8", "一班", "2025", "学院"}}, 200)
	reg := object{"username": "student3", "password": "test-only-123", "class": "伪造", "role": "ROOT"}
	guest.call("POST", "/auth/register", reg, 400)
	reg["extra"] = personal{CollegeID: "8", Grade: "2024", ClassID: "9"}
	guest.call("POST", "/auth/register", reg, 400)
	reg["extra"] = personal{CollegeID: "8", Grade: "2025", ClassID: "9"}
	guest.post("/auth/register", reg)
	guest.login("student3")
	if me := guest.get("/me"); !strings.Contains(me, "一班") || !strings.Contains(me, "STUDENT") || strings.Contains(me, "伪造") {
		t.Fatal(me)
	}
	root.call("PUT", "/admin/config", object{"registration": "review"}, 200)
	reg["username"] = "pending4"
	anon := &client{t, user.h, ""}
	anon.post("/auth/register", reg)
	anon.call("POST", "/auth/login", object{"username": "pending4", "password": "test-only-123"}, 400)
	var n int
	if err := a.db.QueryRow("SELECT count(*) FROM deliveries d JOIN posts p ON p.id=d.post WHERE p.link='/admin/user/registration' AND d.uid=1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("notices=%d, %v", n, err)
	}
}

func TestLoginGuardAndMaintenance(t *testing.T) {
	a, root, user := testSite(t)
	guest := &client{t, user.h, ""}
	in := object{"username": "alice", "password": "wrong"}
	for range 5 {
		guest.call("POST", "/auth/login", in, 400)
	}
	in["password"] = "test-only-123"
	guest.call("POST", "/auth/login", in, 429)
	a.loginGuard.mu.Lock()
	for k, v := range a.loginGuard.attempts {
		v.until = time.Now().Add(-time.Second)
		a.loginGuard.attempts[k] = v
	}
	a.loginGuard.mu.Unlock()
	guest.login("alice")
	old := guest.token
	root.call("PUT", "/admin/config", object{"maintenanceMode": true}, 200)
	guest.call("GET", "/me", nil, 401)
	if v := guest.call("POST", "/auth/login", in, 503); !strings.Contains(v, "维护") {
		t.Fatal(v)
	}
	root.login("admin")
	root.call("PUT", "/admin/config", object{"maintenanceMode": false}, 200)
	guest.token = old
	guest.call("GET", "/me", nil, 401)
	guest.login("alice")
}

func TestRegistrationCodeLifecycle(t *testing.T) {
	a, root, user := testSite(t)
	guest := &client{t, user.h, ""}
	root.call("PUT", "/admin/classes", []group{{"9", "8", "一班", "2025", "学院"}}, 200)
	root.call("PUT", "/admin/smtp", object{"smtpHost": "localhost", "smtpPort": 587, "smtpEmail": "noreply@example.org", "smtpSecurity": "TLS"}, 200)
	root.call("PUT", "/admin/config", object{"allowedEmailSuffixes": []string{"@campus.edu"}}, 200)
	guest.call("POST", "/auth/register/code", object{"email": "a@badcampus.edu"}, 400)
	email := "a@campus.edu"
	guest.post("/auth/register/code", object{"email": email})
	guest.call("POST", "/auth/register/code", object{"email": email}, 429)
	reg := object{"username": "fresh", "password": "test-only-123", "email": email, "extra": personal{CollegeID: "8", Grade: "2025", ClassID: "9"}}
	guest.call("POST", "/auth/register", reg, 400)
	reg["code"] = pollAccountMail(t, a, email, "注册")
	guest.post("/auth/register", reg)
	reg["username"] = "repeat"
	guest.call("POST", "/auth/register", reg, 400)
	guest.call("POST", "/auth/password-reset/request", object{}, 404)
	root.call("PUT", "/admin/config", object{"passwordResetEnabled": true}, 200)
	guest.post("/auth/password-reset/request", object{"username": "fresh", "email": email})
	code := pollAccountMail(t, a, email, "找回")
	root.call("PUT", "/admin/config", object{"passwordResetEnabled": false}, 200)
	guest.call("POST", "/auth/password-reset/confirm", object{"code": code, "password": "new-test-pass"}, 404)
}
