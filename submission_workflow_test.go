package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func sendSourceFile(c *client, fields map[string]string, code string, status int) string {
	c.t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			c.t.Fatal(err)
		}
	}
	part, err := writer.CreateFormFile("file", "solution.py")
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err = io.WriteString(part, code); err != nil {
		c.t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		c.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/submissions", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-OJ-Request", "1")
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: c.token})
	}
	response := httptest.NewRecorder()
	c.h.ServeHTTP(response, req)
	if response.Code != status {
		c.t.Fatalf("submission status %d, want %d: %s", response.Code, status, response.Body.String())
	}
	return response.Body.String()
}

func TestSourceFileUsesSubmissionAccessAndLimits(t *testing.T) {
	_, root, student := testSite(t)
	guest := &client{t, root.h, ""}
	fields := map[string]string{"problemCode": "P1001", "language": "python"}
	const solution = "print(sum(map(int, input().split())))"
	sendSourceFile(guest, fields, solution, 401)
	sendSourceFile(student, fields, string([]byte{0xff}), 400)
	sendSourceFile(student, fields, strings.Repeat("x", maxSourceBytes+1), 400)
	fields["contestId"] = "-1"
	sendSourceFile(student, fields, solution, 400)
	delete(fields, "contestId")
	root.call("PUT", "/admin/problem-visibility", object{"ids": []string{"P1001"}, "public": false}, 200)
	sendSourceFile(student, fields, solution, 404)
	root.call("PUT", "/admin/problem-visibility", object{"ids": []string{"P1001"}, "public": true}, 200)
	var submitted struct{ ID int64 }
	result := sendSourceFile(student, fields, "\uFEFF"+solution, 200)
	if err := json.Unmarshal([]byte(result), &submitted); err != nil || submitted.ID != 1 {
		t.Fatal(result)
	}
	var detail struct{ Code, Language string }
	if err := json.Unmarshal([]byte(student.get("/submissions/1")), &detail); err != nil || detail.Code != solution || detail.Language != "python" {
		t.Fatalf("source was not preserved: %+v (%v)", detail, err)
	}
}

func TestRejudgeHistoryDistinguishesPendingAndReplacedRuns(t *testing.T) {
	a, root, student := testSite(t)
	student.post("/submissions", object{"problem": "P1001", "language": "python", "code": "print(1)"})
	if _, err := a.db.Exec("UPDATE submissions SET status='Accepted' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	root.post("/admin/rejudge", object{"id": 1})
	body := root.get("/admin/rejudge/1?all=1&paged=1")
	if !strings.Contains(body, `"pending":true`) || !strings.Contains(body, `"originalStatus":"Accepted"`) {
		t.Fatal(body)
	}
	root.post("/admin/rejudge", object{"id": 1})
	body = root.get("/admin/rejudge/2?all=1&paged=1")
	if !strings.Contains(body, `"pending":true`) || !strings.Contains(body, `"originalStatus":"Accepted"`) {
		t.Fatal(body)
	}
	body = root.get("/admin/rejudge/1?all=1&paged=1")
	if !strings.Contains(body, `"superseded":true`) || !strings.Contains(body, `"changed":false`) {
		t.Fatal(body)
	}
	if body = root.get("/admin/rejudge/1?paged=1"); !strings.Contains(body, `"total":0`) {
		t.Fatal(body)
	}
	if body = root.get("/admin/rejudge?paged=1"); !strings.Contains(body, `"supersededCount":1`) {
		t.Fatal(body)
	}
	student.call("GET", "/admin/rejudge/1?all=1&paged=1", nil, 403)
}
