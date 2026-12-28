package main

import (
	"strings"
	"testing"
)

func TestInboxPaginationAndMarkAllRespectRecipients(t *testing.T) {
	a, root, alice := testSite(t)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	bob := &client{t, root.h, ""}
	bob.login("bob")
	for _, notice := range []object{
		{"title": "Alice班级通知", "body": "内容一", "recipients": []int{2}},
		{"title": "Bob个人通知", "body": "仅Bob可见", "recipients": []int{3}},
		{"title": "Alice个人通知", "body": "内容二", "recipients": []int{2}},
	} {
		root.post("/admin/notices", notice)
	}
	inbox := "/me/notices?paged=1&size=1"
	for i, title := range []string{"Alice个人通知", "Alice班级通知"} {
		pages := []string{"&page=1", "&page=2"}
		if body := alice.get(inbox + "&state=unread" + pages[i]); !strings.Contains(body, title) || !strings.Contains(body, `"total":2`) {
			t.Fatal(body)
		}
	}
	if body := root.get(inbox + "&manage=1"); !strings.Contains(body, `"total":0`) {
		t.Fatal(body)
	}
	root.call("PUT", "/me/notices/2/read?manage=1", nil, 404)
	alice.call("PUT", "/me/notices/1/read", nil, 200)
	if _, err := a.db.Exec("UPDATE notice_reads SET read_at=1704067200 WHERE post=1 AND uid=2"); err != nil {
		t.Fatal(err)
	}
	alice.call("PUT", "/me/notices/read-all", nil, 200)
	alice.call("PUT", "/me/notices/read-all", nil, 200)
	if body := alice.get(inbox + "&state=read&page=2"); !strings.Contains(body, `"readAt":1704067200`) || !strings.Contains(body, `"total":2`) {
		t.Fatal(body)
	}
	if body := alice.get("/me/notices/unread"); !strings.Contains(body, `"unread":0`) {
		t.Fatal(body)
	}
	if body := bob.get(inbox + "&state=unread"); !strings.Contains(body, "Bob个人通知") || !strings.Contains(body, `"total":1`) {
		t.Fatal(body)
	}
}
