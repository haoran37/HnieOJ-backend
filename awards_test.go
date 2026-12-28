package main

import (
	"strings"
	"testing"
)

func TestAwardDateAndRevocationKeepReviewHistory(t *testing.T) {
	_, root, alice := testSite(t)
	visitor := &client{t, root.h, ""}
	alice.call("GET", "/admin/users/2/awards", nil, 403)
	alice.call("POST", "/requests", object{"uid": 1, "kind": "award", "title": "无权代办"}, 400)
	alice.call("POST", "/requests", object{"kind": "award", "title": "缺少证明", "body": "证明说明"}, 400)
	alice.binary("POST", "/me/evidence", []byte("%PDF-1.4\n"), 200)
	alice.post("/requests", object{"kind": "award", "title": "待审证明", "body": "证明说明", "file": 1})
	root.call("DELETE", "/admin/awards/1", nil, 404)
	root.post("/admin/awards", object{"uid": 2, "title": "历史获奖", "body": "后台说明", "awarded": 1704067200})
	if body := visitor.get("/users/2"); !strings.Contains(body, `"awardDetails":[{"id":2,"title":"历史获奖","awarded":1704067200}]`) ||
		strings.Contains(body, "后台说明") || strings.Contains(body, "待审证明") {
		t.Fatal(body)
	}
	if body := root.get("/admin/users/2/awards"); !strings.Contains(body, `"awarded":1704067200`) {
		t.Fatal(body)
	}
	alice.call("DELETE", "/admin/awards/2", nil, 403)
	root.call("DELETE", "/admin/awards/2", nil, 200)
	root.call("DELETE", "/admin/awards/2", nil, 404)
	if body := visitor.get("/users/2"); strings.Contains(body, "历史获奖") {
		t.Fatal(body)
	}
	if body := alice.get("/requests?kind=award&state=revoked"); !strings.Contains(body, "历史获奖") {
		t.Fatal(body)
	}
	if body := root.get("/admin/audit?q=award.revoke"); !strings.Contains(body, "award.revoke") {
		t.Fatal(body)
	}
}
