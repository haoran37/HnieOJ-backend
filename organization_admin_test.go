package main

import (
	"strings"
	"testing"
	"time"
)

func TestOrganizationCRUDAndGuards(t *testing.T) {
	a, root, _ := testSite(t)
	defer a.hub.CloseAll()

	// 先建学院与年级（无需先有班级）
	root.post("/admin/colleges", object{"id": "10", "name": "计算机学院"})
	root.call("POST", "/admin/colleges", object{"id": "11", "name": "计算机学院"}, 409)
	root.post("/admin/grades", object{"collegeId": "10", "grade": "2024"})

	// 建两个班级并绑定学生
	root.call("PUT", "/admin/classes", []group{
		{ID: "101", CollegeID: "10", College: "计算机学院", Grade: "2024", Name: "计科2401"},
		{ID: "102", CollegeID: "10", College: "计算机学院", Grade: "2024", Name: "计科2402"},
	}, 200)
	root.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)

	// 有班级/学生引用时删除学院、年级、班级均返回 409
	root.call("DELETE", "/admin/colleges/10", nil, 409)
	root.call("DELETE", "/admin/grades?collegeId=10&grade=2024", nil, 409)
	root.call("DELETE", "/admin/classes/101", nil, 409)

	// 重命名学院与年级同步到用户
	root.call("PUT", "/admin/colleges/10/name", object{"name": "信息与计算学院"}, 200)
	root.call("PUT", "/admin/grades/rename", object{"collegeId": "10", "oldGrade": "2024", "newGrade": "2024级"}, 200)
	if body := root.get("/admin/users?q=alice"); !strings.Contains(body, "信息与计算学院") || !strings.Contains(body, "2024级") {
		t.Fatalf("rename did not sync user: %s", body)
	}

	// 关联作业时班级删除拦截
	now := time.Now().Unix()
	root.post("/admin/activities", object{
		"kind": "homework", "title": "作业1", "rule": "OI", "start": now - 10, "end": now + 3600,
		"public": true, "teamSize": 1, "classIds": []string{"102"}, "items": []string{"P1001"},
	})
	root.call("DELETE", "/admin/classes/102", nil, 409)

	// 迁移 101 学生到 102 后可删除空班级 101
	if res := root.post("/admin/classes/101/migrate", object{"targetClassId": "102"}); !strings.Contains(res, `"migrated":1`) {
		t.Fatalf("migrate failed: %s", res)
	}
	root.call("DELETE", "/admin/classes/101", nil, 200)

	// 权限管理绑班与降级自动清理 class_staff
	root.post("/admin/users", object{"username": "ta1", "password": "test-only-123"})
	root.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TA", "classIds": []string{"102"}}, 200)
	if body := root.get("/admin/users?staff=1"); !strings.Contains(body, `"计科2402"`) {
		t.Fatalf("missing boundClasses in staff list: %s", body)
	}
	if body := root.get("/admin/users/3/classes"); !strings.Contains(body, `"102"`) {
		t.Fatalf("missing user bound class: %s", body)
	}
	// 恢复学生角色后应自动清理 class_staff
	root.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "STUDENT"}, 200)
	var staffRows int
	if err := a.db.QueryRow("SELECT count(*) FROM class_staff WHERE uid=3").Scan(&staffRows); err != nil || staffRows != 0 {
		t.Fatalf("stale class_staff rows=%d err=%v", staffRows, err)
	}
}
