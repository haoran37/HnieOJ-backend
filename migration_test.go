package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func (c *client) binary(method, path string, data []byte, status int) string {
	c.t.Helper()
	r := httptest.NewRequest(method, "/api"+path, bytes.NewReader(data))
	r.AddCookie(&http.Cookie{Name: "oj_session", Value: c.token})
	r.Header.Set("X-OJ-Request", "1")
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != status {
		c.t.Fatalf("%s %d: %s", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}
func TestReviewAndTransfer(t *testing.T) {
	a, root, user := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"2", "1", "软件2301", "2023", "信息学院"}}, 200)
	root.call("PUT", "/admin/smtp", object{"smtpHost": "localhost", "smtpPort": 587, "smtpEmail": "noreply@example.org", "smtpSecurity": "TLS"}, 200)
	root.call("PUT", "/admin/config", object{"registration": "review", "allowedEmailSuffixes": []string{"@school.cn"}}, 200)
	bob := &client{t, user.h, ""}
	data := object{"username": "bob", "password": "test-only-123", "email": "b@otherschool.cn", "extra": personal{CollegeID: "1", ClassID: "2", Grade: "2023", QQ: "123456"}}
	bob.call("POST", "/auth/register", data, 400)
	data["email"] = "b@school.cn"
	bob.post("/auth/register/code", object{"email": data["email"]})
	data["code"] = pollAccountMail(t, a, "b@school.cn", "注册")
	bob.post("/auth/register", data)
	if !strings.Contains(root.get("/admin/registrations?state=pending"), "软件2301") {
		t.Fatal("review missing")
	}
	root.call("PUT", "/admin/registrations", object{"ids": []int{3}, "approve": true}, 200)
	bob.login("bob")
	rejected := &client{t, user.h, ""}
	data["username"], data["email"] = "cora", "cora@school.cn"
	rejected.post("/auth/register/code", object{"email": data["email"]})
	data["code"] = pollAccountMail(t, a, "cora@school.cn", "注册")
	rejected.post("/auth/register", data)
	loginData := object{"username": "cora", "password": "test-only-123"}
	if body := rejected.call("POST", "/auth/login", loginData, 400); !strings.Contains(body, "仍在审核") {
		t.Fatal(body)
	}
	root.call("PUT", "/admin/registrations", object{"ids": []int{4}, "approve": false, "reason": "请核对班级"}, 200)
	if body := rejected.call("POST", "/auth/login", loginData, 400); !strings.Contains(body, "请核对班级") || rejected.token != "" {
		t.Fatal(body)
	}
	if body := rejected.call("POST", "/auth/login", object{"username": "cora", "password": "wrong"}, 400); strings.Contains(body, "请核对班级") {
		t.Fatal(body)
	}
	if body := root.get("/admin/registrations?state=rejected&q=CORA&paged=1&size=1"); !strings.Contains(body, `"total":1`) || !strings.Contains(body, "cora") {
		t.Fatal(body)
	}
	user.call("PUT", "/me", object{"name": "Forged"}, 400)
	user.post("/me/changes", object{"name": "AliceNew", "reason": "更名"})
	if !strings.Contains(root.get("/requests?all=1"), "AliceNew") || strings.Contains(user.get("/me"), "AliceNew") {
		t.Fatal("review bypass")
	}
	root.call("PUT", "/admin/requests/1", object{"approve": true}, 200)
	if !strings.Contains(user.get("/me"), "AliceNew") {
		t.Fatal("approval failed")
	}
	user.post("/submissions", object{"problem": "P1001", "language": "python", "code": "print('private')"})
	root.post("/admin/users/2/transfer", object{"target": 3})
	if strings.Contains(user.get("/submissions/1"), "private") || !strings.Contains(bob.get("/submissions/1"), "private") {
		t.Fatal("wrong owner")
	}
	root.call("PUT", "/admin/users/2/ip", object{"restricted": true, "ips": []string{"::1"}}, 200)
	user.call("POST", "/auth/login", object{"username": "alice", "password": "test-only-123"}, 403)
	for _, action := range []string{"registration.approved", "users.transferSubmissions", "users.ipRestriction"} {
		if body := root.get("/admin/audit?q=" + action + "&paged=1"); !strings.Contains(body, `"total":1`) || strings.Contains(body, "::1") || strings.Contains(body, "@school.cn") {
			t.Fatal(body)
		}
	}
}
func TestImportsAndFiles(t *testing.T) {
	_, root, user := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"2", "1", "软件2301", "2023", "信息学院"}}, 200)
	for kind, row := range map[string][]string{"users": {"stu01", "Alice", "a@example.org"}, "registrations": {"stu02", "Bob", "test-only-123", "b@example.org", "1", "2", "2023", "123456"}} {
		url := "/admin/import/" + kind
		f, err := excelize.OpenReader(strings.NewReader(root.get(url)))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for _, cell := range []string{"A2", "A3"} {
			if err = f.SetSheetRow("Sheet1", cell, &row); err != nil {
				t.Fatal(err)
			}
		}
		buf, err := f.WriteToBuffer()
		if err != nil {
			t.Fatal(err)
		}
		result := root.binary("POST", url, buf.Bytes(), 200)
		if !strings.Contains(result, `"success":1`) || !strings.Contains(result, `"failed":1`) {
			t.Fatal(result)
		}
	}
	url := "/admin/problems/P1001/testdata"
	user.call("GET", url, nil, 403)
	user.call("GET", url+"?case=1", nil, 403)
	for _, selection := range []string{"0", "bad", "10000"} {
		root.call("GET", url+"?case="+selection, nil, 404)
	}
	root.binary("PUT", url, []byte("invalid"), 400)
	single := root.get(url + "?case=1")
	archive, err := zip.NewReader(strings.NewReader(single), int64(len(single)))
	if err != nil || len(archive.File) != 2 {
		t.Fatalf("expected a single input/output pair: %v", err)
	}
	for _, f := range archive.File {
		if f.Name != "1.in" && f.Name != "1.out" {
			t.Fatal(f.Name)
		}
	}
	root.binary("PUT", url, []byte(single), 200)
	user.binary("POST", "/me/evidence", []byte("%PDF-1.4\n"), 200)
	user.post("/requests", object{"kind": "award", "title": "奖项", "file": 1})
	root.get("/requests?all=1")
	root.get("/resources/1")
	anon := &client{t, user.h, ""}
	anon.call("GET", "/resources/1", nil, 404)
}

func TestStaffAndMailSettings(t *testing.T) {
	_, root, user := testSite(t)
	root.post("/admin/users", object{"username": "tutor", "password": "test-only-123"})
	root.call("PUT", "/admin/permissions", object{"ids": []int{3, 1}, "role": "TA"}, 403)
	if !strings.Contains(root.get("/admin/users?q=tutor"), "STUDENT") {
		t.Fatal("partial role update")
	}
	root.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TA"}, 200)
	root.call("PUT", "/admin/classes", []group{{"2", "1", "软件2301", "2023", "信息学院"}}, 200)
	root.call("PUT", "/admin/classes/2/staff", object{"assistants": []string{"tutor"}}, 200)
	root.call("PUT", "/admin/classes/2/staff", object{"teacher": "tutor"}, 400)
	if !strings.Contains(user.get("/classes/2/staff"), "tutor") {
		t.Fatal("partial staff update")
	}
	user.call("GET", "/admin/smtp", nil, 403)
	root.call("PUT", "/admin/smtp", mailSettings{Host: "localhost", Port: 587, Email: "sender@example.org", Security: "TLS", Password: "test-mail-password"}, 200)
	if strings.Contains(root.get("/admin/smtp"), "test-mail-password") {
		t.Fatal("mail secret exposed")
	}
	root.call("POST", "/admin/smtp/test", object{"recipient": "bad\r\naddress@example.org"}, 400)
}
