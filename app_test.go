package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type client struct {
	t     *testing.T
	h     http.Handler
	token string
}

func (c *client) call(method, path string, data any, code int) string {
	c.t.Helper()
	var body string
	if data != nil {
		body = encode(data)
	}
	req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
	req.Header.Set("X-OJ-Request", "1")
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: c.token})
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	if w.Code != code {
		c.t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, code, w.Body.String())
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "oj_session" {
			c.token = cookie.Value
		}
	}
	return w.Body.String()
}

func (c *client) get(path string) string { c.t.Helper(); return c.call("GET", path, nil, 200) }

func (c *client) post(path string, data any) string {
	c.t.Helper()
	return c.call("POST", path, data, 200)
}

func (c *client) login(name string) {
	c.t.Helper()
	c.post("/auth/login", object{"username": name, "password": "test-only-123"})
}

func testSite(t *testing.T) (*app, *client, *client) {
	t.Helper()
	t.Setenv("OJ_REGISTRATION", "open")
	t.Setenv("OJ_ADMIN_PASSWORD", "test-only-123")
	t.Setenv("OJ_JUDGE_LINUX", "1")
	dir := t.TempDir()
	a, err := openApp(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	h := a.routes(dir)
	root := &client{t, h, ""}
	root.login("admin")
	student := &client{t, h, ""}
	root.post("/admin/users", object{"username": "alice", "password": "test-only-123"})
	student.login("alice")
	return a, root, student
}

func TestAccountAndPrivacy(t *testing.T) {
	_, root, user := testSite(t)
	anon := &client{t, user.h, ""}
	if v := user.get("/me"); !strings.Contains(v, "STUDENT") || strings.Contains(v, "hidden") {
		t.Fatal(v)
	}
	user.call("POST", "/admin/judge/restart", nil, 403)
	anon.call("GET", "/admin/users", nil, 401)
	w := httptest.NewRecorder()
	root.h.ServeHTTP(w, httptest.NewRequest("POST", "/api/auth/register", nil))
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	if v := user.get("/problems/P1001"); strings.Contains(v, "tests") || strings.Contains(v, "-12 8") {
		t.Fatal(v)
	}
	if v := root.get("/admin/problems/P1001"); strings.Contains(v, "-12 8") || !strings.Contains(v, `"testData"`) {
		t.Fatal(v)
	}
	user.post("/submissions", object{"problem": "P1001", "language": "python", "code": "print('secret')"})
	if strings.Contains(anon.get("/submissions/1"), "secret") {
		t.Fatal("source exposed")
	}
	if !strings.Contains(user.get("/submissions/1"), "secret") {
		t.Fatal("source missing")
	}
	for _, url := range []string{"/config", "/stats", "/users/2", "/tags", "/problems?full=1&q=输入", "/rank", "/posts?kind=announcement", "/activities?kind=training", "/submissions?problem=P1001"} {
		anon.get(url)
	}
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "disabled"}, 200)
	user.call("POST", "/submissions", nil, 401)
	user.call("POST", "/auth/login", object{"username": "alice", "password": "test-only-123"}, 400)
	root.call("PUT", "/admin/users/1", object{"name": "root", "role": "ADMIN", "state": "active"}, 403)
}

func TestContestAccessAndScoring(t *testing.T) {
	a, root, u := testSite(t)
	p, err := a.problem("P1001", true)
	if err != nil {
		t.Fatal(err)
	}
	p.Tests = fixturePairs(t, a, p)
	p.TestData = nil
	p.ID = "H1"
	p.Public = false
	root.post("/admin/problems", p)
	now := time.Now().Unix()
	v := object{"kind": "contest", "title": "Test", "rule": "ACM", "items": []string{"H1"}, "start": now + 600, "end": now + 3600, "public": true, "teamSize": 1, "key": "joinme", "freeze": 5}
	root.post("/admin/activities", v)
	if strings.Contains(u.get("/activities/1"), "H1") {
		t.Fatal("problem before start")
	}
	u.call("POST", "/activities/1/join", object{"key": "no"}, 400)
	u.post("/activities/1/join", object{"key": "joinme"})
	u.call("GET", "/problems/H1?activity=1", nil, 403)
	v["start"] = now - 600
	root.call("PUT", "/admin/activities/1", v, 200)
	u.get("/problems/H1?activity=1")
	u.call("GET", "/problems/H1", nil, 404)
	for _, s := range []string{"Wrong Answer", "Accepted", "Accepted"} {
		u.post("/submissions", object{"activity": 1, "problem": "H1", "language": "cpp", "code": "int main(){}"})
		if _, err := a.db.Exec("UPDATE submissions SET status=?,created=? WHERE status='Pending'", s, now); err != nil {
			t.Fatal(err)
		}
	}
	if v := u.get("/activities/1"); !strings.Contains(v, `"penalty":30`) || !strings.Contains(v, `"score":1`) {
		t.Fatal(v)
	}
	v["end"] = now + 60
	root.call("PUT", "/admin/activities/1", v, 200)
	if res := u.get("/activities/1"); !strings.Contains(res, `"board":[]`) {
		t.Fatal(res)
	}
	v["end"] = now - 1
	root.call("PUT", "/admin/activities/1", v, 400)
	// 模拟时间跨过截止点。业务接口不会抹除已经计入的提交。
	if _, err := a.db.Exec("UPDATE activities SET end=? WHERE id=1", now-1); err != nil {
		t.Fatal(err)
	}
	u.call("POST", "/submissions", object{"activity": 1, "problem": "H1", "language": "cpp", "code": "int main(){}"}, 400)
}

func TestCommunity(t *testing.T) {
	_, root, u := testSite(t)
	u.post("/posts", object{"kind": "discuss", "title": "abc", "body": "test", "pinned": true})
	u.post("/posts", object{"parent": 1, "body": "reply"})
	u.post("/posts", object{"parent": 2, "body": "comment"})
	u.post("/posts/1/vote", nil)
	if v := u.get("/posts/1"); !strings.Contains(v, `"votes":1`) || strings.Contains(v, `"pinned":true`) {
		t.Fatal(v)
	}
	if v := u.get("/posts?parent=2"); !strings.Contains(v, "comment") {
		t.Fatal(v)
	}
	root.post("/posts", object{"kind": "notice", "title": "new", "body": "private", "recipient": 1, "published": true})
	u.call("GET", "/posts/4", nil, 404)
	u.call("POST", "/requests", object{"kind": "award", "title": "没有证明"}, 400)
	u.binary("POST", "/me/evidence", []byte("%PDF-1.4\n"), 200)
	u.post("/requests", object{"kind": "award", "title": "Gold", "file": 1})
	root.call("PUT", "/admin/requests/1", object{"approve": true}, 200)
	if !strings.Contains(u.get("/users/2"), "Gold") {
		t.Fatal("missing award")
	}
	root.call("DELETE", "/posts/1", nil, 200)
	u.call("GET", "/posts/3", nil, 404)
}

func TestDurableQueue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"buildVersion":"test"}`)
			return
		}
		var in struct {
			Cmd []struct {
				Args  []string
				Files []struct{ Content string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if len(in.Cmd) != 1 || len(in.Cmd[0].Files) != 3 {
			t.Error("invalid command")
			w.WriteHeader(400)
			return
		}
		var a, b int
		fmt.Sscan(in.Cmd[0].Files[0].Content, &a, &b)
		fmt.Fprintf(w, `[{"status":"Accepted","time":1000000,"memory":2048,"files":{"stdout":"%d"}}]`, a+b)
	}))
	defer srv.Close()
	t.Setenv("OJ_JUDGE_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	a, root, u := testSite(t)
	u.post("/submissions", object{"problem": "P1001", "language": "python", "code": "print('x')"})
	if _, err := a.processOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := u.get("/submissions/1"); !strings.Contains(v, `"score":100`) || !strings.Contains(v, `"memory":2`) || strings.Contains(v, `"judged":0`) {
		t.Fatal(v)
	}
	root.post("/admin/rejudge", object{"id": 1})
	if v := u.get("/submissions/1"); !strings.Contains(v, `"revision":1`) || !strings.Contains(v, "Pending") || !strings.Contains(v, `"judged":0`) {
		t.Fatal(v)
	}
	var path string
	if err := a.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("UPDATE submissions SET status='Running'"); err != nil {
		t.Fatal(err)
	}
	a.db.Close()
	site, err := openApp(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer site.db.Close()
	if more, err := site.processOne(context.Background()); err != nil || !more {
		t.Fatal(more, err)
	}
}
