package main

import (
	"strings"
	"testing"
)

func TestProblemTagManagementAndPublicFilters(t *testing.T) {
	a, root, student := testSite(t)
	if _, err := a.db.Exec(`UPDATE problems SET tags='["入门","模拟","复杂度,边界"]' WHERE id='P1001';
 UPDATE problems SET tags='["入门","仅后台"]',source='内测来源',public=0 WHERE id='P1002'`); err != nil {
		t.Fatal(err)
	}
	path := "/admin/tag-groups"
	groups := []tagGroup{{" 题库示例 ", []string{" 入门 ", "仅后台", "预留标签", "复杂度,边界"}}}
	root.call("PUT", path, groups, 200)
	student.call("GET", path, nil, 403)
	student.call("PUT", path+"/rename", object{"from": "入门", "to": "题型入门"}, 403)
	if body := student.get("/tag-groups"); !strings.Contains(body, "题库示例") ||
		strings.Contains(body, "仅后台") || strings.Contains(body, "预留标签") {
		t.Fatal(body)
	}
	if body := root.get(path); !strings.Contains(body, "仅后台") || !strings.Contains(body, "前缀和") {
		t.Fatal(body)
	}
	if body := root.get("/admin/sources"); !strings.Contains(body, "内测来源") {
		t.Fatal(body)
	}
	if body := student.get("/sources"); strings.Contains(body, "内测来源") {
		t.Fatal(body)
	}
	root.call("PUT", path, []tagGroup{{"重复", []string{"入门", " 入门 "}}}, 400)
	root.call("PUT", path, []tagGroup{{"遗漏", []string{"入门"}}}, 400)
	root.call("PUT", path+"/rename", object{"from": "入门", "to": "模拟"}, 400)
	root.call("PUT", path+"/rename", object{"from": "入门", "to": "题型入门"}, 200)
	for _, id := range []string{"P1001", "P1002"} {
		if body := root.get("/admin/problems/" + id); !strings.Contains(body, `"题型入门"`) || strings.Contains(body, `"入门"`) {
			t.Fatal(body)
		}
	}
	for _, query := range []string{"tag=题型入门,前缀和", "tagName=复杂度%2C边界&tagName=前缀和"} {
		body := student.get("/problems?paged=1&" + query)
		if !strings.Contains(body, `"total":2`) || strings.Contains(body, `"id":"P1002"`) {
			t.Fatal(body)
		}
	}
	if body := student.get("/problems?paged=1&q=题型入门"); !strings.Contains(body, `"total":1`) || strings.Contains(body, `"id":"P1002"`) {
		t.Fatal(body)
	}
	if body := root.get("/admin/audit?q=problem.tags.rename"); !strings.Contains(body, `"problems":2`) {
		t.Fatal(body)
	}
}

func TestProblemDeletionRollsBackWhenReferenced(t *testing.T) {
	_, root, student := testSite(t)
	student.post("/posts", object{"title": "关联讨论", "body": "测试", "kind": "discuss", "problem": "P1002"})
	batch := "/admin/problems"
	root.call("DELETE", batch, object{"ids": []string{"P1003", "P1002"}}, 409)
	root.call("DELETE", batch, object{"ids": []string{"P1003", "missing"}}, 404)
	root.call("DELETE", batch, object{"ids": []string{"P1003", "P1003"}}, 400)
	root.get(batch + "/P1003")
	student.call("DELETE", batch, object{"ids": []string{"P1003"}}, 403)
	if body := root.call("DELETE", batch, object{"ids": []string{"P1003", "P1001"}}, 200); !strings.Contains(body, `"count":2`) {
		t.Fatal(body)
	}
	student.call("GET", "/problems/P1003", nil, 404)
	student.get("/problems/P1002")
	if body := root.get("/admin/audit?q=problem.delete"); !strings.Contains(body, `"ids":["P1003","P1001"]`) {
		t.Fatal(body)
	}
}
