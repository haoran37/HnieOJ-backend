package main

import "testing"

func TestTeachingRoles(t *testing.T) {
	_, root, user := testSite(t)
	root.call("PUT", "/admin/permissions", object{"ids": []int{2}, "role": "TA"}, 200)
	user.login("alice")
	user.get("/admin/rejudge")
	user.call("GET", "/admin/problems/P1001", nil, 403)
	user.call("POST", "/admin/activities", object{}, 403)
	user.call("POST", "/posts", object{"kind": "announcement", "title": "forbidden", "body": "text"}, 403)
	root.call("PUT", "/admin/permissions", object{"ids": []int{2}, "role": "TEACHER"}, 200)
	user.login("alice")
	user.get("/admin/problems/P1001")
	user.call("POST", "/posts", object{"kind": "announcement", "title": "forbidden", "body": "text"}, 403)
	user.post("/posts", object{"kind": "discuss", "title": "Question", "body": "text"})
}
