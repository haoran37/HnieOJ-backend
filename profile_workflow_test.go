package main

import (
	"strings"
	"testing"
)

func TestProfileReviewRollsBackConflictsAndSupportsWithdrawal(t *testing.T) {
	_, root, alice := testSite(t)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	bob := &client{t, root.h, ""}
	bob.login("bob")
	alice.post("/me/changes", object{"name": "Alice新名字", "reason": "资料更正"})
	bob.post("/me/changes", object{"name": "Bob新名字", "reason": "资料更正"})
	root.call("PUT", "/admin/users/3", object{"name": "Bob后台更正", "email": "bob@example.org", "role": "STUDENT", "state": "active"}, 200)
	bob.login("bob")
	root.call("PUT", "/admin/requests/batch", object{"ids": []int{1, 2}, "approve": true}, 409)
	if body := alice.get("/me"); strings.Contains(body, "Alice新名字") {
		t.Fatal(body)
	}
	if body := bob.get("/me"); !strings.Contains(body, "Bob后台更正") || !strings.Contains(body, "bob@example.org") {
		t.Fatal(body)
	}
	if body := root.get("/requests?all=1&kind=class&state=pending&paged=1"); !strings.Contains(body, `"total":2`) {
		t.Fatal(body)
	}
	alice.call("PUT", "/me/changes/2/withdraw", object{}, 404)
	bob.call("PUT", "/me/changes/2/withdraw", object{}, 200)
	if body := bob.get("/requests?kind=class&state=withdrawn"); !strings.Contains(body, `"state":"withdrawn"`) {
		t.Fatal(body)
	}
	bob.post("/me/changes", object{"name": "Bob重新申请", "reason": "资料更正"})
	root.call("PUT", "/admin/requests/batch", object{"ids": []int{1, 3}, "approve": true}, 200)
	if body := bob.get("/me"); !strings.Contains(body, "Bob重新申请") || !strings.Contains(body, "bob@example.org") {
		t.Fatal(body)
	}
	bob.call("PUT", "/me/changes/3/withdraw", object{}, 404)
}

func TestCatalogClassRenamesPreserveStableAssignment(t *testing.T) {
	a, root, alice := testSite(t)
	root.call("PUT", "/admin/classes", []group{{"1", "1", "软件01", "2025", "信息学院"}}, 200)
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "1"}}, 200)
	alice.login("alice")
	root.call("PUT", "/admin/classes", []group{{"1", "1", "软件试验班", "2026", "信息学院"}}, 200)
	if body := alice.get("/me"); !strings.Contains(body, "软件试验班") || !strings.Contains(body, `"grade":"2026"`) || !strings.Contains(body, `"classId":"1"`) {
		t.Fatal(body)
	}
	alice.post("/me/changes", object{"name": "Alice新名字", "reason": "更正姓名"})
	root.call("PUT", "/admin/requests/1", object{"approve": true}, 200)
	if body := alice.get("/me"); !strings.Contains(body, "Alice新名字") || !strings.Contains(body, "软件试验班") {
		t.Fatal(body)
	}
	if _, err := a.db.Exec(`UPDATE users SET college='旧学院',class='旧班级' WHERE id=2;
 UPDATE account_details SET profile=json_set(profile,'$.grade','2025') WHERE uid=2`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(classProfileBackfill); err != nil {
		t.Fatal(err)
	}
	if body := alice.get("/me"); !strings.Contains(body, "软件试验班") || !strings.Contains(body, `"grade":"2026"`) {
		t.Fatal(body)
	}
}
