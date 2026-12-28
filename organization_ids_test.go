package main

import (
	"encoding/json"
	"testing"
)

func TestOrganizationGeneratedIDs(t *testing.T) {
	_, admin, alice := testSite(t)
	admin.call("PUT", "/admin/classes", []group{{"101", "21", "原班级", "2025", "信息学院"}}, 200)
	var college struct{ ID string }
	if err := json.Unmarshal([]byte(admin.post("/admin/colleges", object{"name": "文学院"})), &college); err != nil || number(college.ID) <= 0 || college.ID == "21" {
		t.Fatal(college, err)
	}
	create := func(name string) group {
		admin.call("PUT", "/admin/classes", []object{{"collegeId": college.ID, "grade": "2026", "name": name}}, 200)
		var rows []group
		if err := json.Unmarshal([]byte(admin.get("/classes")), &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Name == name && row.College == "文学院" && number(row.ID) > 0 && row.ID != "101" {
				return row
			}
		}
		t.Fatal(rows)
		return group{}
	}
	a, b := create("一班"), create("二班")
	if a.ID == b.ID {
		t.Fatal("reused class ID")
	}
	admin.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: a.ID}}, 200)
	admin.call("PUT", "/admin/classes", []object{{"id": a.ID, "collegeId": "21", "grade": "2025", "name": "新班级"}}, 200)
	alice.login("alice")
	var me struct {
		Extra personal
		Class string
	}
	if err := json.Unmarshal([]byte(alice.get("/me")), &me); err != nil || me.Extra.ClassID != a.ID || me.Extra.CollegeID != "21" || me.Class != "新班级" {
		t.Fatal(me, err)
	}
	admin.call("PUT", "/admin/classes", []object{{"collegeId": "-1", "grade": "2026", "name": "无效班级"}}, 400)
	admin.call("PUT", "/admin/classes", []object{{"id": "404", "collegeId": "21", "grade": "2026", "name": "已删除班级"}}, 400)
}
