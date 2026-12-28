package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestPersonalSingleSessionAndTeamMultiSession(t *testing.T) {
	_, root, aliceA := testSite(t)

	// Device B logs in as personal user alice -> replaces device A.
	aliceB := &client{t, root.h, ""}
	aliceB.login("alice")

	body := aliceA.call("GET", "/me", nil, 401)
	if !strings.Contains(body, "SESSION_REPLACED") {
		t.Fatalf("expected SESSION_REPLACED, got %s", body)
	}
	aliceB.get("/me")

	// SSE stream route is removed.
	aliceB.call("GET", "/me/notices/stream", nil, 404)

	// Admin is exempt from single-device restriction.
	rootB := &client{t, root.h, ""}
	rootB.login("admin")
	root.get("/admin/config")
	rootB.get("/admin/config")

	// Create a team contest first (team accounts must be scoped to a contest).
	now := time.Now().Unix()
	tcRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "团队会话测试赛",
		"rule":       "ACM",
		"accessMode": "private",
		"start":      now - 60,
		"end":        now + 3600,
		"teamSize":   2,
		"public":     false,
		"items":      []string{"P1001"},
	})
	var tc struct{ ID int64 `json:"id"` }
	if err := json.Unmarshal([]byte(tcRaw), &tc); err != nil {
		t.Fatal(err)
	}
	tcID := jsonNum(tc.ID)

	// Reject batch generation without contestId.
	root.call("POST", "/admin/users/batch-generate", object{
		"accountType":   "team",
		"namePrefix":    "orphan_",
		"startNumber":   1,
		"count":         1,
		"digits":        3,
		"passwordMode":  "fixed",
		"fixedPassword": "TeamPass123!",
	}, 400)

	// Create team accounts via batch generation bound to contest (random unique login IDs).
	genRaw := root.post("/admin/users/batch-generate", object{
		"accountType":   "team",
		"contestId":     tc.ID,
		"startNumber":   1,
		"digits":        3,
		"customNames":   []string{"红队", "蓝队"},
		"passwordMode":  "fixed",
		"fixedPassword": "TeamPass123!",
		"resetRequired": false,
	})
	var genResp struct {
		BatchTag string             `json:"batchTag"`
		Accounts []generatedAccount `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(genRaw), &genResp); err != nil {
		t.Fatal(err)
	}
	if len(genResp.Accounts) != 2 || !strings.HasPrefix(genResp.Accounts[0].Username, "ct"+tcID+"_") || genResp.Accounts[0].Name != "红队" || genResp.Accounts[0].AccountType != "team" || genResp.Accounts[0].ContestID != tc.ID {
		t.Fatalf("unexpected generated accounts: %s", genRaw)
	}
	root.call("PUT", "/admin/activities/"+tcID+"/publication", object{"public": true}, 200)

	// Three devices stay online simultaneously for the generated team account.
	teamLogin := genResp.Accounts[0].Username
	t1, t2, t3 := &client{t, root.h, ""}, &client{t, root.h, ""}, &client{t, root.h, ""}
	for _, c := range []*client{t1, t2, t3} {
		c.post("/auth/login", object{"username": teamLogin, "password": "TeamPass123!"})
	}
	for _, c := range []*client{t1, t2, t3} {
		c.get("/me")
	}

	// Team account cannot self-change password.
	t1.call("PUT", "/me", object{"name": "红队", "oldPassword": "TeamPass123!", "password": "NewPassword123!"}, 403)

	// Admin kick-sessions revokes all team sessions.
	kicked := root.post("/admin/users/"+jsonNum(genResp.Accounts[0].UID)+"/kick-sessions", nil)
	if !strings.Contains(kicked, `"kicked":3`) {
		t.Fatalf("expected 3 kicked sessions, got %s", kicked)
	}
	if body := t1.call("GET", "/me", nil, 401); !strings.Contains(body, "SESSION_KICKED") {
		t.Fatalf("expected SESSION_KICKED, got %s", body)
	}

	// Export credentials xlsx works.
	w := httptest.NewRecorder()
	reqExp := httptest.NewRequest("POST", "/api/admin/users/export-credentials", strings.NewReader(encode(object{
		"title":    "2026-school",
		"accounts": genResp.Accounts,
	})))
	reqExp.Header.Set("X-OJ-Request", "1")
	reqExp.AddCookie(&http.Cookie{Name: "oj_session", Value: root.token})
	root.h.ServeHTTP(w, reqExp)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "spreadsheetml") || w.Body.Len() < 100 {
		t.Fatalf("unexpected export response: code=%d ct=%s len=%d", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}

	// Duplicate display name within the same contest fails atomically.
	root.call("POST", "/admin/users/batch-generate", object{
		"accountType":   "team",
		"contestId":     tc.ID,
		"customNames":   []string{"蓝队", "绿队"},
		"passwordMode":  "fixed",
		"fixedPassword": "TeamPass123!",
	}, 409)
}

func TestThreeAccessModesAndGuestScoreboard(t *testing.T) {
	_, root, alice := testSite(t)
	now := time.Now().Unix()

	// open mode is rejected for contests.
	root.call("POST", "/admin/activities", object{
		"kind":       "contest",
		"title":      "已移除的完全公开",
		"rule":       "ACM",
		"accessMode": "open",
		"start":      now - 60,
		"end":        now + 3600,
		"teamSize":   1,
		"public":     true,
		"items":      []string{"P1001"},
	}, 400)

	// register mode: must join first, guest can view scoreboard after start.
	regRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "公开报名赛",
		"rule":       "ACM",
		"accessMode": "register",
		"start":      now - 60,
		"end":        now + 3600,
		"teamSize":   1,
		"public":     true,
		"items":      []string{"P1001"},
	})
	var regRes struct{ ID int64 `json:"id"` }
	_ = json.Unmarshal([]byte(regRaw), &regRes)
	regID := jsonNum(regRes.ID)

	alice.call("GET", "/problems/P1001?activity="+regID, nil, 403)
	alice.post("/activities/"+regID+"/join", object{})
	alice.get("/problems/P1001?activity=" + regID)
	alice.post("/submissions", object{"activity": regRes.ID, "problem": "P1001", "language": "python", "code": "print(0)"})

	anon := &client{t, root.h, ""}
	if got := anon.get("/activities/" + regID + "/scoreboard"); !strings.Contains(got, `"公开报名赛"`) {
		t.Fatalf("guest scoreboard failed: %s", got)
	}
	anon.call("GET", "/problems/P1001?activity="+regID, nil, 403)
	anon.call("GET", "/activities/"+regID+"/scoreboard/csv", nil, 403)

	// private mode clears password; whitelisted solo account enters directly; guest sees scoreboard.
	bob := &client{t, root.h, ""}
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	bob.login("bob")

	privRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "私有白名单赛",
		"rule":       "ACM",
		"accessMode": "private",
		"key":        "should-be-cleared",
		"accounts":   []int{2},
		"start":      now - 60,
		"end":        now + 3600,
		"teamSize":   1,
		"public":     true,
		"items":      []string{"P1001"},
	})
	var privRes struct{ ID int64 `json:"id"` }
	_ = json.Unmarshal([]byte(privRaw), &privRes)
	privID := jsonNum(privRes.ID)

	if edit := root.get("/admin/activities/" + privID); strings.Contains(edit, `"locked":true`) {
		t.Fatalf("private contest should clear password: %s", edit)
	}
	alice.get("/problems/P1001?activity=" + privID)
	bob.call("GET", "/problems/P1001?activity="+privID, nil, 403)
	if got := anon.get("/activities/" + privID + "/scoreboard"); !strings.Contains(got, `"私有白名单赛"`) {
		t.Fatalf("guest private scoreboard failed: %s", got)
	}
	root.call("PUT", "/admin/activities/"+privID, object{
		"kind":        "contest",
		"title":       "私有白名单赛",
		"rule":        "ACM",
		"accessMode":  "private",
		"rankPrivate": true,
		"accounts":    []int{2},
		"start":       now - 60,
		"end":         now + 3600,
		"teamSize":    1,
		"public":      true,
		"items":       []string{"P1001"},
	}, 200)
	anon.call("GET", "/activities/"+privID+"/scoreboard", nil, 403)
}

func TestTeamAccountMemberBindingAndCRUD(t *testing.T) {
	a, root, alice := testSite(t)
	bob := &client{t, root.h, ""}
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	bob.login("bob")

	now := time.Now().Unix()
	// Team contest rejects non-private access modes.
	root.call("POST", "/admin/activities", object{
		"kind":       "contest",
		"title":      "拒绝公开团队赛",
		"rule":       "ACM",
		"accessMode": "register",
		"start":      now - 60,
		"end":        now + 3600,
		"teamSize":   2,
		"public":     true,
		"items":      []string{"P1001"},
	}, 400)

	// Create team contest as draft first.
	cidRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "团队榜测试",
		"rule":       "ACM",
		"accessMode": "private",
		"start":      now + 600,
		"end":        now + 3600,
		"teamSize":   2,
		"rankName":   "name",
		"public":     false,
		"items":      []string{"P1001"},
	})
	var created struct{ ID int64 `json:"id"` }
	_ = json.Unmarshal([]byte(cidRaw), &created)
	cid := jsonNum(created.ID)

	// Standalone /admin/team-accounts route is removed.
	root.call("POST", "/admin/team-accounts", object{"username": "team_old", "name": "旧接口"}, 405)

	// Create unbound & bound team accounts inside the contest (usernames auto-generated).
	unboundRaw := root.post("/admin/contests/"+cid+"/accounts", object{
		"name":     "自由队",
		"password": "TeamPass123!",
	})
	var unbound struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal([]byte(unboundRaw), &unbound)

	boundRaw := root.post("/admin/contests/"+cid+"/accounts", object{
		"name":     "绑定队",
		"password": "TeamPass123!",
		"members":  []string{"alice", "bob"},
	})
	var bound struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal([]byte(boundRaw), &bound)
	if !strings.HasPrefix(unbound.Username, "ct"+cid+"_") || !strings.HasPrefix(bound.Username, "ct"+cid+"_") {
		t.Fatalf("expected auto-generated ct%s_ usernames, got %q %q", cid, unbound.Username, bound.Username)
	}

	// Cannot bind a team account inside another team account.
	root.call("PUT", "/admin/contests/"+cid+"/accounts/"+jsonNum(bound.ID), object{
		"name":    "绑定队",
		"state":   "active",
		"members": []string{unbound.Username},
	}, 400)

	// Publish contest and verify pre-start scoped login restriction.
	root.call("PUT", "/admin/activities/"+cid+"/publication", object{"public": true}, 200)
	teamClient := &client{t, root.h, ""}
	teamClient.post("/auth/login", object{"username": bound.Username, "password": "TeamPass123!"})
	teamClient.get("/activities/" + cid)
	teamClient.call("GET", "/problems/P1001", nil, 403)
	teamClient.call("GET", "/problems/P1001?activity="+cid, nil, 403)

	// Start contest: team sees own contest problems, blocked from global routes.
	if _, err := a.db.Exec("UPDATE activities SET start=? WHERE id=?", now-60, created.ID); err != nil {
		t.Fatal(err)
	}
	teamClient.get("/problems/P1001?activity=" + cid)
	teamClient.call("GET", "/problems/P1001", nil, 403)

	editRaw := root.get("/admin/activities/" + cid)
	if !strings.Contains(editRaw, bound.Username) || !strings.Contains(editRaw, `"alice"`) || !strings.Contains(editRaw, unbound.Username) {
		t.Fatalf("unexpected edit accounts: %s", editRaw)
	}

	// Self-team routes are removed.
	alice.call("GET", "/me/team-invites", nil, 404)
	alice.call("GET", "/activities/1/my-team", nil, 404)

	// Delete unbound account without submissions succeeds; bound with submission blocked.
	if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,activity,language,code,status,score) VALUES(?,'P1001',?,'python','print(1)','Accepted',100)", bound.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	board := root.get("/activities/" + cid + "/scoreboard")
	if !strings.Contains(board, `"isTeam":true`) || !strings.Contains(board, `"members":["alice","bob"]`) {
		t.Fatalf("unexpected team scoreboard: %s", board)
	}
	root.call("DELETE", "/admin/contests/"+cid+"/accounts/"+jsonNum(bound.ID), nil, 409)
	root.call("DELETE", "/admin/contests/"+cid+"/accounts/"+jsonNum(unbound.ID), nil, 200)

	// End contest -> active session returns 401 CONTEST_ACCOUNT_EXPIRED and re-login returns 403.
	if _, err := a.db.Exec("UPDATE activities SET end=? WHERE id=?", now-10, created.ID); err != nil {
		t.Fatal(err)
	}
	if body := teamClient.call("GET", "/me", nil, 401); !strings.Contains(body, "CONTEST_ACCOUNT_EXPIRED") {
		t.Fatalf("expected CONTEST_ACCOUNT_EXPIRED, got %s", body)
	}
	teamClient.call("POST", "/auth/login", object{"username": bound.Username, "password": "TeamPass123!"}, 403)
}

func TestContestExcelTemplatesImportAndCascadeDelete(t *testing.T) {
	a, root, _ := testSite(t)
	now := time.Now().Unix()

	// Template downloads work for all 3 kinds.
	for _, kind := range []string{"personal", "team", "site-whitelist"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/admin/contest-accounts/template/"+kind, nil)
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: root.token})
		root.h.ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "spreadsheetml") || w.Body.Len() < 100 {
			t.Fatalf("template %s failed: code=%d ct=%s len=%d", kind, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
	}

	// Create team draft contest and import team excel with optional member binding.
	cidRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "Excel 队伍导入测试",
		"rule":       "ACM",
		"accessMode": "private",
		"start":      now + 3600,
		"end":        now + 7200,
		"teamSize":   2,
		"public":     false,
		"items":      []string{"P1001"},
	})
	var created struct{ ID int64 `json:"id"` }
	_ = json.Unmarshal([]byte(cidRaw), &created)
	cid := jsonNum(created.ID)

	wb := excelize.NewFile()
	_ = wb.SetSheetRow("Sheet1", "A1", &[]string{"name", "password", "members", "ips"})
	_ = wb.SetSheetRow("Sheet1", "A2", &[]string{"表格队伍1", "TeamPass123!", "alice", ""})
	_ = wb.SetSheetRow("Sheet1", "A3", &[]string{"表格队伍2", "", "", ""})
	buf, err := wb.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/admin/contests/"+cid+"/accounts/import-excel", buf)
	req.Header.Set("X-OJ-Request", "1")
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: root.token})
	root.h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"表格队伍1"`) || !strings.Contains(w.Body.String(), `"alice"`) || !strings.Contains(w.Body.String(), `"表格队伍2"`) || !strings.Contains(w.Body.String(), `"ct`+cid+`_`) {
		t.Fatalf("import team excel failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// Delete contest cascades contest-scoped users.
	root.call("DELETE", "/admin/activities/"+cid, nil, 200)
	var remaining int
	if err := a.db.QueryRow("SELECT count(*) FROM users WHERE contest_id=?", created.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 remaining scoped accounts after contest delete, got %d", remaining)
	}
}

func TestCreateContestWithPendingAccountsAtomic(t *testing.T) {
	a, root, _ := testSite(t)
	now := time.Now().Unix()

	// Preview validate catches bad member and resolves valid member without writing DB.
	root.call("POST", "/admin/contest-accounts/preview-validate", object{
		"accountType": "team",
		"accounts": []object{
			{"name": "预创建队1", "members": []string{"nonexistent_user"}},
		},
	}, 400)
	prevRaw := root.post("/admin/contest-accounts/preview-validate", object{
		"accountType": "team",
		"accounts": []object{
			{"name": "预创建队1", "members": []string{"alice"}},
			{"name": "预创建队2"},
		},
	})
	if !strings.Contains(prevRaw, `"预创建队1"`) || !strings.Contains(prevRaw, `"alice"`) {
		t.Fatalf("unexpected preview-validate output: %s", prevRaw)
	}
	var countBefore int
	if err := a.db.QueryRow("SELECT count(*) FROM users WHERE name LIKE '预创建队%'").Scan(&countBefore); err != nil || countBefore != 0 {
		t.Fatalf("preview-validate must not write DB, got %d (%v)", countBefore, err)
	}

	// Parse Excel preview without writing DB (no username column).
	wb := excelize.NewFile()
	_ = wb.SetSheetRow("Sheet1", "A1", &[]string{"name", "password", "members", "ips"})
	_ = wb.SetSheetRow("Sheet1", "A2", &[]string{"Excel预览队", "", "alice", ""})
	buf, err := wb.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/admin/contest-accounts/parse-excel?accountType=team", buf)
	req.Header.Set("X-OJ-Request", "1")
	req.AddCookie(&http.Cookie{Name: "oj_session", Value: root.token})
	root.h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"Excel预览队"`) || !strings.Contains(w.Body.String(), `"alice"`) {
		t.Fatalf("parse-excel preview failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// Atomically rollback entire contest if pending accounts contain duplicate display names.
	var contestsBefore int
	_ = a.db.QueryRow("SELECT count(*) FROM activities").Scan(&contestsBefore)
	root.call("POST", "/admin/activities", object{
		"kind":       "contest",
		"title":      "回滚测试赛",
		"rule":       "ACM",
		"accessMode": "private",
		"start":      now + 600,
		"end":        now + 7200,
		"teamSize":   2,
		"public":     true,
		"items":      []string{"P1001"},
		"pendingAccounts": []object{
			{"name": "重复队"},
			{"name": "重复队"},
		},
	}, 400)
	var contestsAfter int
	_ = a.db.QueryRow("SELECT count(*) FROM activities").Scan(&contestsAfter)
	if contestsAfter != contestsBefore {
		t.Fatalf("expected rollback on duplicate pending display name: before=%d after=%d", contestsBefore, contestsAfter)
	}

	// Atomic create published team contest + pending accounts succeeds in one call.
	resRaw := root.post("/admin/activities", object{
		"kind":       "contest",
		"title":      "原子创建团队赛",
		"rule":       "ACM",
		"accessMode": "private",
		"start":      now - 60,
		"end":        now + 3600,
		"teamSize":   2,
		"public":     true,
		"items":      []string{"P1001"},
		"pendingAccounts": []object{
			{"name": "预创建队1", "members": []string{"alice"}, "batchTag": "stage-batch"},
			{"name": "预创建队2", "password": "CustomPassword123!"},
		},
	})
	var created struct {
		ID              int64              `json:"id"`
		BatchTag        string             `json:"batchTag"`
		CreatedAccounts []generatedAccount `json:"createdAccounts"`
	}
	if err := json.Unmarshal([]byte(resRaw), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID <= 0 || len(created.CreatedAccounts) != 2 || !strings.HasPrefix(created.CreatedAccounts[0].Username, "ct"+jsonNum(created.ID)+"_") || created.CreatedAccounts[0].Password == "" || created.CreatedAccounts[1].Password != "CustomPassword123!" {
		t.Fatalf("unexpected atomic create response: %s", resRaw)
	}
	// Newly created account can log in immediately using its auto-generated username and access its contest.
	team := &client{t, root.h, ""}
	team.post("/auth/login", object{"username": created.CreatedAccounts[0].Username, "password": created.CreatedAccounts[0].Password})
	team.get("/problems/P1001?activity=" + jsonNum(created.ID))
	team.call("GET", "/problems/P1001", nil, 403)
	// Confirm duplicate display-name preview-validate inside the SAME contest detects conflict, while another contest allows it.
	root.call("POST", "/admin/contest-accounts/preview-validate", object{
		"contestId":   created.ID,
		"accountType": "team",
		"accounts":    []object{{"name": "预创建队1"}},
	}, 409)
	root.call("POST", "/admin/contest-accounts/preview-validate", object{
		"contestId":   0,
		"accountType": "team",
		"accounts":    []object{{"name": "预创建队1"}},
	}, 200)
}

func TestIPRangesAndPrivateContestModeLifecycle(t *testing.T) {
	t.Setenv("OJ_TRUSTED_PROXY_CIDRS", "198.51.100.1/32")
	a, root, alice := testSite(t)
	bob := &client{t, root.h, ""}
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	bob.login("bob")

	root.call("PUT", "/admin/config", object{"loginIpRestricted": true, "loginIpWhitelist": []string{"0.0.0.0/0"}}, 400)
	root.call("PUT", "/admin/config", object{"loginIpRestricted": true, "loginIpWhitelist": []string{"10.0.0.5-10.0.0.1"}}, 400)

	root.call("PUT", "/admin/config", object{"loginIpRestricted": true, "loginIpWhitelist": []string{"10.10.0.0/16", "192.168.5.10-192.168.5.20"}}, 200)
	reqFrom := func(ip, path string, body any, token string, want int) {
		t.Helper()
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest("POST", "/api"+path, strings.NewReader(encode(body)))
		} else {
			r = httptest.NewRequest("GET", "/api"+path, nil)
		}
		r.RemoteAddr = "198.51.100.1:9000"
		r.Header.Set("X-Forwarded-For", ip)
		r.Header.Set("X-OJ-Request", "1")
		if token != "" {
			r.AddCookie(&http.Cookie{Name: "oj_session", Value: token})
		}
		w := httptest.NewRecorder()
		root.h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s from %s: got %d want %d: %s", r.Method, path, ip, w.Code, want, w.Body.String())
		}
	}
	reqFrom("203.0.113.9", "/auth/login", object{"username": "alice", "password": "test-only-123"}, "", 403)
	reqFrom("10.10.2.3", "/auth/login", object{"username": "alice", "password": "test-only-123"}, "", 200)
	reqFrom("192.168.5.15", "/auth/login", object{"username": "alice", "password": "test-only-123"}, "", 200)
	reqFrom("203.0.113.9", "/auth/login", object{"username": "admin", "password": "test-only-123"}, "", 200)

	now := time.Now().Unix()
	cidRaw := root.post("/admin/activities", object{
		"kind":         "contest",
		"title":        "正式私有比赛",
		"rule":         "ACM",
		"accessMode":   "private",
		"accounts":     []int{2},
		"ipRestricted": true,
		"ipWhitelist":  []string{"192.168.5.10-192.168.5.20"},
		"start":        now + 600,
		"end":          now + 7200,
		"teamSize":     1,
		"public":       true,
		"items":        []string{"P1001"},
	})
	var created struct{ ID int64 `json:"id"` }
	_ = json.Unmarshal([]byte(cidRaw), &created)
	cid := jsonNum(created.ID)

	root.call("PUT", "/admin/config", object{"loginIpRestricted": false, "contestMode": true, "contestId": created.ID}, 200)
	bob.call("GET", "/me", nil, 401)
	reqFrom("192.168.5.15", "/auth/login", object{"username": "bob", "password": "test-only-123"}, "", 403)
	reqFrom("203.0.113.9", "/auth/login", object{"username": "alice", "password": "test-only-123"}, "", 403)

	// Re-login alice from allowed IP range.
	r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(encode(object{"username": "alice", "password": "test-only-123"})))
	r.RemoteAddr = "198.51.100.1:9000"
	r.Header.Set("X-Forwarded-For", "192.168.5.15")
	r.Header.Set("X-OJ-Request", "1")
	w := httptest.NewRecorder()
	root.h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("alice allowed login failed: %d %s", w.Code, w.Body.String())
	}
	for _, ck := range w.Result().Cookies() {
		if ck.Name == "oj_session" {
			alice.token = ck.Value
		}
	}

	// Pre-start: scoreboard blocked.
	reqFrom("192.168.5.15", "/activities/"+cid+"/scoreboard", nil, "", 403)

	// Start: guest scoreboard open, whitelisted alice can view problem from allowed IP.
	if _, err := a.db.Exec("UPDATE activities SET start=unixepoch()-60 WHERE id=?", created.ID); err != nil {
		t.Fatal(err)
	}
	reqFrom("203.0.113.9", "/activities/"+cid+"/scoreboard", nil, "", 200)
	reqFrom("192.168.5.15", "/problems/P1001?activity="+cid, nil, alice.token, 200)

	// End: Contest Mode stays active, problems blocked, guest scoreboard STILL open.
	if _, err := a.db.Exec("UPDATE activities SET end=unixepoch()-1 WHERE id=?", created.ID); err != nil {
		t.Fatal(err)
	}
	reqFrom("192.168.5.15", "/problems/P1001?activity="+cid, nil, alice.token, 403)
	reqFrom("203.0.113.9", "/activities/"+cid+"/scoreboard", nil, "", 200)
	reqFrom("203.0.113.9", "/system/contest-mode", nil, "", 200)
}

func jsonNum(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
