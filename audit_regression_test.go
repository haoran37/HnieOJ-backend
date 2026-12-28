package main

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAuditLiveStream(t *testing.T) {
	for _, mode := range []string{"logout", "contest", "private"} {
		t.Run(mode, func(t *testing.T) {
			a, r, s := testSite(t)
			server := httptest.NewServer(s.h)
			defer server.Close()
			defer a.hub.CloseAll()
			req, _ := http.NewRequest("GET", server.URL+"/api/me/notifications/stream", nil)
			req.AddCookie(&http.Cookie{Name: "oj_session", Value: s.token})
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b := bufio.NewReader(res.Body)
			ev, _ := readSSEEvent(t, b, time.Second)
			if ev != "init" {
				t.Fatal(ev)
			}
			if mode == "logout" {
				s.post("/auth/logout", object{})
			} else {
				now := time.Now().Unix()
				contest := object{"kind": "contest", "title": "test", "rule": "ACM", "start": now - 10, "end": now + 3600, "teamSize": 1, "public": true, "items": []string{"P1001"}}
				if mode == "private" {
					contest["accessMode"] = "private"
					contest["accounts"] = []int{2}
				}
				r.post("/admin/activities", contest)
				r.call("PUT", "/admin/config", object{"contestMode": true, "contestId": 1}, 200)
			}
			r.post("/admin/notices", object{"roles": []string{"STUDENT"}, "title": "test", "body": "body"})
			if a.hub.HasClient(2) {
				t.Fatal("old stream remained registered")
			}
			drained := make(chan string, 1)
			go func() { data, _ := io.ReadAll(b); drained <- string(data) }()
			select {
			case tail := <-drained:
				if strings.Contains(tail, "event: notice") {
					t.Fatal(tail)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("stale stream still open")
			}
			if mode != "logout" {
				s.get("/me")
				r.call("GET", "/me/notifications/stream", nil, 403)
			}
		})
	}
}

func TestAuditTitles(t *testing.T) {
	a, r, s := testSite(t)
	defer a.hub.CloseAll()
	title := strings.Repeat("测", 80)
	s.post("/posts", object{"kind": "discuss", "title": title, "body": "body"})
	r.post("/posts", object{"parent": 1, "body": "answer"})
	r.post("/admin/awards", object{"uid": 2, "title": title})
	var good bool
	if err := a.db.QueryRow("SELECT (SELECT count(*) FROM posts WHERE kind='answer')=1 AND (SELECT count(*) FROM requests WHERE kind='award' AND title=?)=1", title).Scan(&good); err != nil || !good {
		t.Fatal(good, err)
	}
	titles, err := list(a.db, func(row scanner) (string, error) { var text string; err := row.Scan(&text); return text, err }, "SELECT title FROM posts WHERE kind='notice'")
	if err != nil || len(titles) != 2 {
		t.Fatal(err, titles)
	}
	for _, v := range titles {
		if !utf8.ValidString(v) || len(v) > 240 || !strings.Contains(v, "…") {
			t.Fatal(v)
		}
	}
}

func TestAuditBroadcast(t *testing.T) {
	a, r, s := testSite(t)
	defer a.hub.CloseAll()
	r.post("/posts", object{"kind": "notice", "title": "all", "body": "body", "published": true, "link": "/announcements"})
	if !strings.Contains(s.get("/me/notices"), "/announcements") {
		t.Fatal("missing notice link")
	}
	r.call("PUT", "/posts/1", object{"title": "all", "body": "body", "link": "//example.org"}, 400)
	c, err := a.hub.Register(2)
	if err != nil {
		t.Fatal(err)
	}
	r.call("DELETE", "/posts/1", nil, 200)

	if len(c.ch) == 0 {
		t.Fatal("no unread event on broadcast deletion")
	}
	if msg := <-c.ch; msg.Event != "unread" || msg.Data != `{"unread":0}` {
		t.Fatal(msg)
	}
}

func TestAuditClass(t *testing.T) {
	a, r, _ := testSite(t)
	defer a.hub.CloseAll()
	r.call("GET", "/admin/users/2/classes", nil, 400)
	r.post("/admin/colleges", object{"id": "10", "name": "Engineering"})
	r.post("/admin/grades", object{"collegeId": "10", "grade": "24"})
	r.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{CollegeID: "10", Grade: "25"}}, 400)
	r.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{CollegeID: "10", Grade: "24"}}, 200)
}

func TestAuditGuards(t *testing.T) {
	a, r, s := testSite(t)
	defer a.hub.CloseAll()
	anon := &client{t, s.h, ""}
	anon.call("POST", "/admin/judge/upload", nil, 401)
	s.call("POST", "/admin/judge/upload", nil, 403)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/admin/judge/upload", nil)
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: r.token})
	s.h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	r.call("GET", "/posts?kind=news", nil, 400)
	r.call("POST", "/posts", object{"kind": "news", "title": "test", "body": "test"}, 400)
	r.post("/admin/notices", object{"recipients": []int{2, 2}, "title": "Title", "body": "body", "link": "/test"})
	c, err := a.hub.Register(2)
	if err != nil {
		t.Fatal(err)
	}
	s.call("PUT", "/me/notices/1/read", object{}, 200)
	if len(c.ch) != 1 {
		t.Fatal("expected unread update")
	}
	if msg := <-c.ch; msg.Event != "unread" || !strings.Contains(msg.Data, "\"unread\":0") {
		t.Fatal(msg)
	}
	for _, v := range []string{s.get("/me/notices"), s.get("/posts/1"), s.get("/posts?kind=notice&manage=1")} {
		if strings.Contains(v, "readCount") || !strings.Contains(v, "/test") {
			t.Fatal(v)
		}
	}
	if !strings.Contains(r.get("/posts/1?manage=1"), "\"readCount\":1") {
		t.Fatal("readCount")
	}
	r.call("DELETE", "/posts/1", nil, 200)
	if len(c.ch) != 1 {
		t.Fatal("target deletion")
	}
	mustContestExec(t, a.db, "INSERT INTO account_details(uid,reset_required) VALUES(2,1) ON CONFLICT(uid) DO UPDATE SET reset_required=1")
	s.call("GET", "/me/notifications/stream", nil, 403)
}

func TestAuditLimits(t *testing.T) {
	h := newNotificationHub()
	defer h.CloseAll()
	c, _ := h.Register(1)
	for i := 0; i < 5; i++ {
		h.Register(1)
	}
	select {
	case <-c.done:
	default:
		t.Error("oldest")
	}
	if h.total != 5 {
		t.Fatal(h.total)
	}
	for i := 0; i < 33; i++ {
		h.Send(1, sseMessage{Event: "test"})
	}
	if h.total != 0 {
		t.Fatal(h.total)
	}
	for i := 1; i <= 2000; i++ {
		if _, err := h.Register(int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Register(2001); err != errSSEOverload {
		t.Fatal(err)
	}
	h.CloseAll()
	if h.total != 0 {
		t.Fatal(h.total)
	}
}

func TestAuditTA(t *testing.T) {
	a, r, _ := testSite(t)
	defer a.hub.CloseAll()
	r.call("PUT", "/admin/classes", []group{{ID: "101", CollegeID: "10", College: "Engineering", Grade: "24", Name: "A"}}, 200)
	r.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	r.call("PUT", "/admin/permissions", object{"ids": []int{2}, "role": "TA", "classIds": []string{"101"}}, 200)
	r.call("PUT", "/admin/users/2/classes", object{"classIds": []string{"101"}}, 200)

	var link string
	if err := a.db.QueryRow("SELECT link FROM posts WHERE kind='notice' ORDER BY id DESC LIMIT 1").Scan(&link); err != nil {
		t.Fatal(err)
	}
	if link != "/user/2/homework" {
		t.Fatal(link)
	}
}

func TestAuditInvalidAction(t *testing.T) {
	t.Setenv("OJ_JUDGE_ADDR", "")
	t.Setenv("OJ_CONTROL", "")
	a, r, _ := testSite(t)
	defer a.hub.CloseAll()

	// The test manager has no child and no external control directory.
	r.call("POST", "/admin/judge/stop", object{"version": 123}, 400)
	for _, body := range []string{`{"version":false}`, `{"version":null}`, `{"version":" "}`, `{"unknown":"version"}`, `{}{}`, "null", "{"} {
		req := httptest.NewRequest("POST", "/api/admin/judge/stop", strings.NewReader(body))
		req.ContentLength = -1
		req.Header.Set("X-OJ-Request", "1")
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: r.token})
		w := httptest.NewRecorder()
		r.h.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Errorf("body %q: %d", body, w.Code)
		}
	}
	var n int
	if err := a.db.QueryRow("SELECT count(*) FROM admin_audit WHERE action='judge.stop'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestAuditSessionIsolation(t *testing.T) {
	a, r, _ := testSite(t)
	defer a.hub.CloseAll()
	other := &client{t: t, h: r.h}
	other.login("admin")
	first, _ := a.hub.register(1, string(digest(r.token)))
	second, _ := a.hub.register(1, string(digest(other.token)))
	r.post("/auth/logout", object{})
	select {
	case <-first.done:
	default:
		t.Fatal("logout did not close matching stream")
	}
	select {
	case <-second.done:
		t.Fatal("unrelated session disconnected")
	default:
	}
}

func TestAuditStreamExpires(t *testing.T) {
	a, _, s := testSite(t)
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	defer a.hub.CloseAll()
	mustContestExec(t, a.db, "UPDATE sessions SET expires=unixepoch()+2 WHERE uid=2")
	req, _ := http.NewRequest("GET", srv.URL+"/api/me/notifications/stream", nil)
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: s.token})
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(body), "event: init") || a.hub.HasClient(2) {
		t.Fatal(err, string(body))
	}
}
