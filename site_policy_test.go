package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContestModeAllowsOnlySelectedEvent(t *testing.T) {
	a, root, user := testSite(t)
	now := time.Now().Unix()
	for _, title := range []string{"指定比赛", "另一场比赛"} {
		root.post("/admin/activities", object{"kind": "contest", "title": title, "rule": "ACM", "start": now - 60, "end": now + 7200, "teamSize": 1, "public": true, "items": []string{"P1001"}})
	}
	user.post("/activities/1/join", object{})
	user.post("/activities/2/join", object{})
	root.call("PUT", "/admin/config", object{"contestMode": true, "contestId": 200}, 400)
	root.call("PUT", "/admin/config", object{"contestMode": true, "contestId": 1}, 200)
	if got := user.get("/config"); !strings.Contains(got, `"contestId":1`) || !strings.Contains(got, `"registration":"closed"`) {
		t.Fatal(got)
	}
	if got := user.get("/system/contest-mode"); !strings.Contains(got, "指定比赛") {
		t.Fatal(got)
	}
	user.get("/health")
	user.get("/activities/1")
	user.get("/problems/P1001?activity=1")
	user.call("GET", "/problems/P1001?activity=2", nil, 403)
	user.call("GET", "/problems/P1001", nil, 403)
	user.call("GET", "/activities/2", nil, 403)
	user.call("GET", "/posts?kind=announcement", nil, 403)
	user.call("POST", "/submissions", object{"activity": 2, "problem": "P1001", "language": "python", "code": "print(0)"}, 403)
	user.post("/submissions", object{"activity": 1, "problem": "P1001", "language": "python", "code": "print(0)"})
	user.get("/submissions?activity=1")
	root.get("/activities/2")
	if _, err := a.db.Exec("UPDATE activities SET end=unixepoch()-1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	// 比赛结束后比赛模式仍保持开启，仅开放榜单，直到管理员关闭。
	user.call("GET", "/activities/2", nil, 403)
	user.call("GET", "/problems/P1001?activity=1", nil, 403)
	user.get("/activities/1/scoreboard")
	user.get("/system/contest-mode")
	root.call("PUT", "/admin/config", object{"contestMode": false, "contestId": 0}, 200)
	user.get("/activities/2")
	user.call("GET", "/system/contest-mode", nil, 404)
}

func TestIntranetPolicyAndTrustedProxy(t *testing.T) {
	t.Setenv("OJ_INTRANET_CIDRS", "192.0.2.0/24,2001:db8:1::/48")
	t.Setenv("OJ_TRUSTED_PROXY_CIDRS", "198.51.100.10/32")
	_, root, _ := testSite(t)
	root.call("PUT", "/admin/config", object{"intranetAccessOnly": true}, 200)
	request := func(peer string, forwarded []string, path string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = peer
		for _, value := range forwarded {
			r.Header.Add("X-Forwarded-For", value)
		}
		w := httptest.NewRecorder()
		root.h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d want %d", peer, w.Code, want)
		}
	}
	request("203.0.113.3:9000", []string{"192.0.2.99"}, "/api/config", 403)
	request("203.0.113.3:9000", nil, "/", 403)
	request("192.0.2.12:9000", nil, "/api/config", 200)
	request("[2001:db8:1::abcd]:9000", nil, "/api/config", 200)
	request("198.51.100.10:9000", nil, "/api/config", 403)
	request("198.51.100.10:9000", []string{"192.0.2.20", "203.0.113.95"}, "/api/config", 403)
	request("198.51.100.10:9000", []string{"203.0.113.95", "192.0.2.20"}, "/api/config", 200)
	root.call("PUT", "/admin/config", object{"intranetAccessOnly": false}, 200)
	request("203.0.113.3:9000", nil, "/api/config", 200)
}
