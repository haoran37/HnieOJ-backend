package main

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func readSSEEvent(t *testing.T, r *bufio.Reader, timeout time.Duration) (event, data string) {
	t.Helper()
	type res struct{ e, d string }
	ch := make(chan res, 1)
	go func() {
		var ev, da string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(line, ":") {
				continue
			}
			if line == "" {
				if ev != "" || da != "" {
					ch <- res{ev, da}
					return
				}
				continue
			}
			if strings.HasPrefix(line, "event:") {
				ev = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				da = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}()
	select {
	case v := <-ch:
		return v.e, v.d
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for SSE event")
		return "", ""
	}
}

func TestSSENotificationStreamLifecycle(t *testing.T) {
	a, root, student := testSite(t)
	srv := httptest.NewServer(a.routes(t.TempDir()))
	defer srv.Close()
	defer a.hub.CloseAll()

	// 未登录访问 SSE 返回 401
	resp, err := http.Get(srv.URL + "/api/me/notifications/stream")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("anon SSE status=%d, want 401", resp.StatusCode)
	}

	// 恶意 link 被拒
	root.call("POST", "/admin/notices", object{
		"roles":    []string{"STUDENT"},
		"title":    "bad link",
		"body":     "body",
		"category": "SYSTEM",
		"link":     "https://evil.example/phish",
	}, 400)
	root.call("POST", "/admin/notices", object{
		"roles":    []string{"STUDENT"},
		"title":    "js link",
		"body":     "body",
		"category": "SYSTEM",
		"link":     "//evil.example",
	}, 400)

	// 已登录学生建连并接收 init 事件
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/me/notifications/stream", nil)
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: student.token})
	streamResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer streamResp.Body.Close()
	if streamResp.StatusCode != 200 || !strings.Contains(streamResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response: %d %s", streamResp.StatusCode, streamResp.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(streamResp.Body)
	ev, data := readSSEEvent(t, reader, 2*time.Second)
	if ev != "init" || !strings.Contains(data, `"unread":0`) {
		t.Fatalf("got init=%s data=%s", ev, data)
	}

	// 管理员发送紧急通知 -> 实时推送 notice 事件
	root.post("/admin/notices", object{
		"roles":    []string{"STUDENT"},
		"title":    "服务器维护通知",
		"body":     "今晚 **23:00** 维护",
		"category": "URGENT",
		"link":     "/announcements",
	})
	ev, data = readSSEEvent(t, reader, 2*time.Second)
	if ev != "notice" || !strings.Contains(data, `"category":"URGENT"`) || !strings.Contains(data, `"unread":1`) || !strings.Contains(data, `"link":"/announcements"`) {
		t.Fatalf("got notice=%s data=%s", ev, data)
	}

	// 标记已读 -> 同步推送 unread:0
	student.call("PUT", "/me/notices/read-all", object{}, 200)
	ev, data = readSSEEvent(t, reader, 2*time.Second)
	if ev != "unread" || !strings.Contains(data, `"unread":0`) {
		t.Fatalf("got unread=%s data=%s", ev, data)
	}

	// 管理员强踢会话 -> 收到 session_revoked 事件
	root.post("/admin/users/2/kick-sessions", object{})
	ev, data = readSSEEvent(t, reader, 2*time.Second)
	if ev != "session_revoked" || !strings.Contains(data, "SESSION_KICKED") {
		t.Fatalf("got revoke=%s data=%s", ev, data)
	}
}

func TestSSEBlockedInContestMode(t *testing.T) {
	a, root, student := testSite(t)
	now := time.Now().Unix()
	root.post("/admin/activities", object{"kind": "contest", "title": "封闭赛", "rule": "ACM", "start": now - 10, "end": now + 3600, "teamSize": 1, "public": true, "items": []string{"P1001"}})
	root.call("PUT", "/admin/config", object{"contestMode": true, "contestId": 1}, 200)
	req := httptest.NewRequest("GET", "/api/me/notifications/stream", nil)
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: student.token})
	w := httptest.NewRecorder()
	a.routes(t.TempDir()).ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("contest mode SSE status=%d, want 403", w.Code)
	}
}
