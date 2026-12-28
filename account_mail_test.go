package main

import (
	"strings"
	"testing"
)

func pollAccountMail(t *testing.T, a *app, to, subject string) string {
	t.Helper()
	select {
	case job := <-a.accountMail:
		if job.destination != to || !strings.Contains(job.subject, subject) {
			t.Fatalf("incorrect email, subject %s", job.subject)
		}
		parts := strings.Fields(job.body)
		if len(parts) < 2 || parts[1] == "" {
			t.Fatal("missing code")
		}
		return parts[1]
	default:
		t.Fatal("mail was not queued")
		return ""
	}
}

func noAccountMail(t *testing.T, a *app) {
	t.Helper()
	select {
	case <-a.accountMail:
		t.Fatal("mail unexpectedly queued")
	default:
	}
}

func TestVerifiedEmailAndPasswordRecovery(t *testing.T) {
	a, root, user := testSite(t)
	guest := &client{t, user.h, ""}
	email := "alice@example.org"
	verify := "/me/email/verify/"
	reset := "/auth/password-reset/"
	details := object{"name": "Alice", "role": "STUDENT", "state": "active", "email": email}
	root.call("PUT", "/admin/users/2", details, 200)
	user.login("alice")
	user.call("POST", verify+"request", object{"password": "test-only-123"}, 404)
	root.call("PUT", "/admin/config", object{"accountEmailEnabled": true}, 400)
	root.call("PUT", "/admin/smtp", object{"smtpHost": "localhost", "smtpPort": 587, "smtpEmail": "noreply@example.org", "smtpSecurity": "TLS"}, 200)
	root.call("PUT", "/admin/config", object{"accountEmailEnabled": true, "passwordResetEnabled": true}, 200)
	unknown := guest.post(reset+"request", object{"username": "unknown", "email": email})
	unverified := guest.post(reset+"request", object{"username": "alice", "email": email})
	if unknown != unverified {
		t.Fatal("reset response leaks account state")
	}
	noAccountMail(t, a)

	user.call("POST", verify+"request", object{"password": "wrong"}, 400)
	user.post(verify+"request", object{"password": "test-only-123"})
	code := pollAccountMail(t, a, email, "验证")
	user.post(verify+"request", object{"password": "test-only-123"})
	noAccountMail(t, a)
	user.post(verify+"confirm", object{"code": code})
	user.call("POST", verify+"confirm", object{"code": code}, 400)
	if !strings.Contains(user.get("/me"), `"emailVerified":true`) || strings.Contains(guest.get("/users/2"), "emailVerified") {
		t.Fatal("verified flag not confined to self or admins")
	}
	if result := guest.post(reset+"request", object{"username": "alice", "email": email}); result != unknown {
		t.Fatal(result)
	}
	resetCode := pollAccountMail(t, a, email, "找回")
	user.call("POST", verify+"confirm", object{"code": resetCode}, 400)
	guest.post(reset+"confirm", object{"code": resetCode, "password": "changed-only-123"})
	guest.call("POST", reset+"confirm", object{"code": resetCode, "password": "changed-again-123"}, 400)
	if strings.Contains(user.get("/me"), "alice") {
		t.Fatal("old session still valid")
	}
	guest.call("POST", "/auth/login", object{"username": "alice", "password": "test-only-123"}, 400)
	guest.post("/auth/login", object{"username": "alice", "password": "changed-only-123"})

	details["email"] = "other@example.org"
	root.call("PUT", "/admin/users/2", details, 200)
	user.post("/auth/login", object{"username": "alice", "password": "changed-only-123"})
	if strings.Contains(user.get("/me"), "emailVerified") {
		t.Fatal("new email inherited verification")
	}
	guest.post(reset+"request", object{"username": "alice", "email": "other@example.org"})
	noAccountMail(t, a)
}
