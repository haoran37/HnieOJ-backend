package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestTeacherHomeworkClassScope(t *testing.T) {
	a, admin, student := testSite(t)
	admin.call("PUT", "/admin/classes", []group{{"1", "1", "软工01", "2025", "信息学院"}, {"2", "1", "软工02", "2025", "信息学院"}}, 200)
	for _, u := range []string{"teacher1", "teacher2"} {
		admin.post("/admin/users", object{"username": u, "password": "test-only-123"})
	}
	admin.call("PUT", "/admin/permissions", object{"ids": []int{3, 4}, "role": "TEACHER"}, 200)
	admin.call("PUT", "/admin/classes/1/staff", object{"teacher": "teacher1"}, 200)
	admin.call("PUT", "/admin/classes/2/staff", object{"teacher": "teacher2"}, 200)
	admin.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "2"}}, 200)
	student.login("alice")
	one, two := &client{t, student.h, ""}, &client{t, student.h, ""}
	one.login("teacher1")
	two.login("teacher2")
	if got := one.get("/admin/teaching-classes"); !strings.Contains(got, "软工01") || strings.Contains(got, "软工02") {
		t.Fatal(got)
	}
	now := time.Now().Unix()
	homework := object{"kind": "homework", "title": "二班作业", "rule": "OI", "start": now - 60, "end": now + 300, "public": true, "teamSize": 1, "items": []string{"P1001"}, "classIds": []string{"2"}}
	one.call("POST", "/admin/activities", homework, 403)
	two.post("/admin/activities", homework)
	guest := &client{t, admin.h, ""}
	guest.call("GET", "/activities?kind=homework", nil, 403)
	guest.call("GET", "/activities?kind=homework&collegeId=1&grade=2025&classId=2", nil, 403)
	for _, check := range []struct {
		filters string
		visible bool
	}{
		{"collegeId=1&grade=2025&classId=2", true},
		{"collegeId=1&grade=2025&classId=1", false},
		{"collegeId=1&grade=2024", false},
	} {
		if body := admin.get("/activities?kind=homework&" + check.filters); strings.Contains(body, "二班作业") != check.visible {
			t.Fatalf("%s: %s", check.filters, body)
		}
	}
	guest.call("GET", "/activities?kind=homework&teacherId=4", nil, 403)
	if body := student.get("/activities?kind=homework"); !strings.Contains(body, "二班作业") {
		t.Fatal(body)
	}
	if body := student.get("/activities?kind=homework&classId=1"); body != "[]\n" {
		t.Fatal(body)
	}
	for _, check := range []struct{ id, want string }{{"3", "[]\n"}, {"4", "二班作业"}} {
		if body := student.get("/activities?kind=homework&classId=2&teacherId=" + check.id); !strings.Contains(body, check.want) {
			t.Fatal(body)
		}
	}
	homework["accounts"] = []int{2}
	two.call("PUT", "/admin/activities/1", homework, 200)
	one.call("GET", "/admin/activities/1/accounts", nil, 403)
	if got := two.get("/admin/activities/1/accounts"); !strings.Contains(got, "alice") {
		t.Fatal(got)
	}
	two.call("GET", "/admin/activities/1/members", nil, 404)
	two.call("DELETE", "/admin/activities/1/members/2", nil, 404)
	one.call("PUT", "/admin/activities/1", homework, 403)
	one.call("DELETE", "/admin/activities/1", nil, 403)
	if got := one.get("/activities?kind=homework&manage=1"); strings.Contains(got, "二班作业") {
		t.Fatal(got)
	}
	if got := one.get("/activities/1"); strings.Contains(got, "P1001") || strings.Contains(got, "studentCount") {
		t.Fatal(got)
	}
	if got := two.get("/activities/1"); !strings.Contains(got, "P1001") || !strings.Contains(got, "studentCount") {
		t.Fatal(got)
	}
	one.call("GET", "/problems/P1001?activity=1", nil, 403)
	two.get("/problems/P1001?activity=1")
	student.post("/submissions", object{"activity": 1, "problem": "P1001", "language": "python", "code": "print('code-private')"})
	one.call("GET", "/submissions/1", nil, 404)
	one.call("POST", "/admin/rejudge", object{"id": 1}, 400)
	if got := one.get("/submissions?activity=1"); got != "[]\n" {
		t.Fatal(got)
	}
	if got := two.get("/submissions/1"); !strings.Contains(got, "code-private") {
		t.Fatal(got)
	}
	if _, err := a.db.Exec("UPDATE submissions SET status='Accepted',score=100 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	one.call("GET", "/activities/1/scoreboard/xlsx", nil, 403)
	student.call("GET", "/activities/1/scoreboard/xlsx", nil, 403)
	if got := student.get("/activities/1"); strings.Contains(got, `"studentName"`) || !strings.Contains(got, `"first":{"P1001":true}`) {
		t.Fatal(got)
	}
	data := two.get("/activities/1/scoreboard/xlsx")
	workbook, err := excelize.OpenReader(bytes.NewBufferString(data))
	if err != nil {
		t.Fatal(err)
	}
	defer workbook.Close()
	rows, err := workbook.GetRows("Sheet1")
	if err != nil || len(rows) != 2 || strings.Join(rows[1], ",") != "1,Alice,alice,1,100,100" {
		t.Fatalf("unexpected gradebook: %+v (%v)", rows, err)
	}
	publication := "/admin/activities/1/publication"
	one.call("PUT", publication, object{"public": false}, 403)
	two.call("PUT", publication, object{}, 400)
	for range 2 {
		two.call("PUT", publication, object{"public": false}, 200)
	}
	student.call("GET", "/activities/1", nil, 404)
	two.call("PUT", publication, object{"public": true}, 200)
	if got := student.get("/activities/1"); !strings.Contains(got, `"first":{"P1001":true}`) {
		t.Fatal(got)
	}
	if history := admin.get("/admin/audit"); strings.Count(history, "homework.publication") != 2 {
		t.Fatal(history)
	}
}

func TestHomeworkImplicitScopeAndMyClasses(t *testing.T) {
	_, admin, stu := testSite(t)
	admin.call("PUT", "/admin/classes", []group{
		{"101", "11", "计科01", "2024", "信息学院"},
		{"102", "11", "软工01", "2024", "信息学院"},
		{"201", "12", "数科01", "2025", "理学院"},
	}, 200)
	for _, u := range []string{"t_multi", "ta1", "other_stu", "peer_stu"} {
		admin.post("/admin/users", object{"username": u, "password": "test-only-123"})
	}
	// IDs: 1=admin, 2=alice(stu), 3=t_multi, 4=ta1, 5=other_stu, 6=peer_stu
	admin.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TEACHER"}, 200)
	admin.call("PUT", "/admin/permissions", object{"ids": []int{4}, "role": "TA"}, 200)
	admin.call("PUT", "/admin/users/2", object{"name": "Alice", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	admin.call("PUT", "/admin/users/4", object{"name": "TAZhou", "role": "TA", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	admin.call("PUT", "/admin/users/5", object{"name": "OtherStu", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "102"}}, 200)
	admin.call("PUT", "/admin/users/6", object{"name": "PeerStu", "role": "STUDENT", "state": "active", "extra": personal{ClassID: "101"}}, 200)
	admin.call("PUT", "/admin/classes/101/staff", object{"teacher": "t_multi"}, 200)
	admin.call("PUT", "/admin/classes/102/staff", object{"assistants": []string{"ta1"}}, 200)
	admin.call("PUT", "/admin/classes/201/staff", object{"teacher": "t_multi"}, 200)

	stu.login("alice")
	tMulti := &client{t, admin.h, ""}
	tMulti.login("t_multi")
	ta1 := &client{t, admin.h, ""}
	ta1.login("ta1")
	guest := &client{t, admin.h, ""}

	// 1. /api/me/classes checks
	guest.call("GET", "/me/classes", nil, 401)
	if got := stu.get("/me/classes"); !strings.Contains(got, `"staffClasses":[]`) || !strings.Contains(got, `"id":"101"`) {
		t.Fatalf("student /me/classes: %s", got)
	}
	if got := tMulti.get("/me/classes"); !strings.Contains(got, `"id":"101"`) || !strings.Contains(got, `"id":"201"`) || strings.Contains(got, `"id":"102"`) {
		t.Fatalf("teacher /me/classes: %s", got)
	}
	if got := ta1.get("/me/classes"); !strings.Contains(got, `"id":"102"`) || !strings.Contains(got, `"id":"101"`) {
		t.Fatalf("ta /me/classes: %s", got)
	}

	now := time.Now().Unix()
	postHW := func(title, classID string, start, end int64, accounts ...int) int {
		payload := object{
			"kind": "homework", "title": title, "rule": "OI", "start": start, "end": end,
			"public": true, "teamSize": 1, "items": []string{"P1001"}, "classIds": []string{classID},
		}
		if len(accounts) > 0 {
			payload["accounts"] = accounts
		}
		raw := admin.post("/admin/activities", payload)
		var out struct{ ID int }
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("decode activity id: %v (%s)", err, raw)
		}
		return out.ID
	}
	postHW("进行中晚截止", "101", now-300, now+3600)          // #1
	hwC2 := postHW("未开始二班", "102", now+600, now+7200)     // #2
	postHW("已截止跨学院", "201", now-7200, now-600)           // #3
	postHW("进行中早截止", "101", now-300, now+900)           // #4
	postHW("限定名单排除Alice", "101", now-300, now+1800, 6) // #5

	// 2. Guest blocked and no homework leak in unfiltered /activities
	guest.call("GET", "/activities?kind=homework", nil, 403)
	if got := guest.get("/activities"); strings.Contains(got, "进行中晚截止") || strings.Contains(got, "未开始二班") {
		t.Fatalf("guest leaked homework: %s", got)
	}

	// 3. Student sees only own open class homeworks in 3-tier order
	stuList := stu.get("/activities?kind=homework")
	if !strings.Contains(stuList, "进行中早截止") || !strings.Contains(stuList, "进行中晚截止") ||
		strings.Contains(stuList, "未开始二班") || strings.Contains(stuList, "已截止跨学院") ||
		strings.Contains(stuList, "限定名单排除Alice") {
		t.Fatalf("student implicit scope wrong: %s", stuList)
	}
	if strings.Index(stuList, "进行中早截止") > strings.Index(stuList, "进行中晚截止") {
		t.Fatalf("running homework not sorted by earliest deadline: %s", stuList)
	}
	if got := stu.get("/activities?kind=homework&classId=102"); got != "[]\n" {
		t.Fatalf("student foreign classId leaked: %s", got)
	}
	if got := stu.get("/activities?kind=homework&collegeId=12"); got != "[]\n" {
		t.Fatalf("student foreign collegeId leaked: %s", got)
	}

	// 4. Multi-college teacher sees 101 and 201 (not 102) and can narrow by classId
	tList := tMulti.get("/activities?kind=homework")
	if !strings.Contains(tList, "进行中早截止") || !strings.Contains(tList, "已截止跨学院") || strings.Contains(tList, "未开始二班") {
		t.Fatalf("teacher multi-college scope wrong: %s", tList)
	}
	if got := tMulti.get("/activities?kind=homework&classId=201"); !strings.Contains(got, "已截止跨学院") || strings.Contains(got, "进行中早截止") {
		t.Fatalf("teacher classId narrow failed: %s", got)
	}
	if got := tMulti.get("/activities?kind=homework&classId=102"); got != "[]\n" {
		t.Fatalf("teacher foreign classId leaked: %s", got)
	}

	// 5. TA sees union of assisted class (102) and student class (101, respecting allowed_users), not 201
	taList := ta1.get("/activities?kind=homework")
	if !strings.Contains(taList, "未开始二班") || !strings.Contains(taList, "进行中早截止") ||
		strings.Contains(taList, "已截止跨学院") || strings.Contains(taList, "限定名单排除Alice") {
		t.Fatalf("ta union scope wrong: %s", taList)
	}
	// TA has read-only access to assisted class homework problems, not export or admin write
	if got := ta1.get("/activities/" + itoa(hwC2)); !strings.Contains(got, "P1001") || strings.Contains(got, "studentCount") {
		t.Fatalf("ta assisted detail access wrong: %s", got)
	}
	ta1.get("/problems/P1001?activity=" + itoa(hwC2))
	ta1.call("GET", "/activities/"+itoa(hwC2)+"/scoreboard/xlsx", nil, 403)
	ta1.call("POST", "/admin/activities", object{"kind": "homework"}, 403)

	// 6. Admin sees all & status filter + 3-tier sort order
	adminAll := admin.get("/activities?kind=homework")
	iEarly := strings.Index(adminAll, "进行中早截止")
	iLate := strings.Index(adminAll, "进行中晚截止")
	iUp := strings.Index(adminAll, "未开始二班")
	iEnd := strings.Index(adminAll, "已截止跨学院")
	if !(iEarly >= 0 && iEarly < iLate && iLate < iUp && iUp < iEnd) {
		t.Fatalf("admin 3-tier sort order wrong: early=%d late=%d up=%d end=%d body=%s", iEarly, iLate, iUp, iEnd, adminAll)
	}
	if got := admin.get("/activities?kind=homework&status=upcoming"); !strings.Contains(got, "未开始二班") || strings.Contains(got, "进行中早截止") || strings.Contains(got, "已截止跨学院") {
		t.Fatalf("status=upcoming wrong: %s", got)
	}
	if got := admin.get("/activities?kind=homework&status=ended"); !strings.Contains(got, "已截止跨学院") || strings.Contains(got, "进行中早截止") || strings.Contains(got, "未开始二班") {
		t.Fatalf("status=ended wrong: %s", got)
	}
	if got := admin.get("/activities?kind=homework&status=running"); !strings.Contains(got, "进行中早截止") || strings.Contains(got, "未开始二班") || strings.Contains(got, "已截止跨学院") {
		t.Fatalf("status=running wrong: %s", got)
	}
	admin.call("GET", "/activities?kind=homework&status=invalid", nil, 400)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestClassCascadeLazyEndpoints(t *testing.T) {
	_, admin, _ := testSite(t)
	admin.call("PUT", "/admin/classes", []group{
		{"101", "11", "计科2401", "2024", "信息学院"},
		{"102", "11", "软工2401", "2024", "信息学院"},
		{"103", "11", "计科2501", "2025", "信息学院"},
		{"201", "12", "数科2401", "2024", "理学院"},
	}, 200)
	for _, u := range []string{"t_one", "ta_one"} {
		admin.post("/admin/users", object{"username": u, "password": "test-only-123"})
	}
	// IDs: 1=admin, 2=alice, 3=t_one, 4=ta_one
	admin.call("PUT", "/admin/permissions", object{"ids": []int{3}, "role": "TEACHER"}, 200)
	admin.call("PUT", "/admin/permissions", object{"ids": []int{4}, "role": "TA"}, 200)
	admin.call("PUT", "/admin/users/4", object{"name": "TA", "role": "TA", "state": "active", "extra": personal{ClassID: "201"}}, 200)
	admin.call("PUT", "/admin/classes/101/staff", object{"teacher": "t_one"}, 200)
	admin.call("PUT", "/admin/classes/102/staff", object{"assistants": []string{"ta_one"}}, 200)

	tOne := &client{t, admin.h, ""}
	tOne.login("t_one")
	taOne := &client{t, admin.h, ""}
	taOne.login("ta_one")

	// 1. /api/classes lazy cascade
	if got := admin.get("/classes?view=colleges"); !strings.Contains(got, `"id":"11"`) || !strings.Contains(got, `"id":"12"`) {
		t.Fatalf("classes colleges: %s", got)
	}
	if got := admin.get("/classes?view=grades"); got != "[]\n" {
		t.Fatalf("grades without collegeId should be empty: %s", got)
	}
	if got := admin.get("/classes?view=grades&collegeId=11"); !strings.Contains(got, `"2024"`) || !strings.Contains(got, `"2025"`) {
		t.Fatalf("classes grades 11: %s", got)
	}
	if got := admin.get("/classes?view=classes&collegeId=11"); got != "[]\n" {
		t.Fatalf("classes without grade should be empty: %s", got)
	}
	if got := admin.get("/classes?view=classes&collegeId=11&grade=2024"); !strings.Contains(got, "计科2401") || !strings.Contains(got, "软工2401") || strings.Contains(got, "计科2501") {
		t.Fatalf("classes 11/2024: %s", got)
	}
	admin.call("GET", "/classes?view=bad", nil, 400)

	// 2. /api/admin/teaching-classes scoped lazy cascade
	if got := tOne.get("/admin/teaching-classes?view=colleges"); !strings.Contains(got, `"id":"11"`) || strings.Contains(got, `"id":"12"`) {
		t.Fatalf("teacher teaching colleges: %s", got)
	}
	if got := tOne.get("/admin/teaching-classes?view=grades&collegeId=11"); !strings.Contains(got, `"2024"`) || strings.Contains(got, `"2025"`) {
		t.Fatalf("teacher teaching grades: %s", got)
	}
	if got := tOne.get("/admin/teaching-classes?view=classes&collegeId=11&grade=2024"); !strings.Contains(got, "计科2401") || strings.Contains(got, "软工2401") {
		t.Fatalf("teacher teaching classes: %s", got)
	}

	// 3. /api/me/classes lazy cascade (TA union: 102 assisted + 201 studentClass)
	if got := taOne.get("/me/classes?view=colleges"); !strings.Contains(got, `"id":"11"`) || !strings.Contains(got, `"id":"12"`) {
		t.Fatalf("ta my-classes colleges: %s", got)
	}
	if got := taOne.get("/me/classes?view=classes&collegeId=11&grade=2024"); !strings.Contains(got, "软工2401") || strings.Contains(got, "计科2401") {
		t.Fatalf("ta my-classes classes 11/2024: %s", got)
	}
	if got := taOne.get("/me/classes"); !strings.Contains(got, `"staffClasses"`) || !strings.Contains(got, `"studentClass"`) {
		t.Fatalf("default /me/classes format broken: %s", got)
	}

	// 4. Activity rows include classNames
	now := time.Now().Unix()
	admin.post("/admin/activities", object{
		"kind": "homework", "title": "带班级名作业", "rule": "OI", "start": now - 60, "end": now + 3600,
		"public": true, "teamSize": 1, "items": []string{"P1001"}, "classIds": []string{"101", "102"},
	})
	if got := admin.get("/activities?kind=homework"); !strings.Contains(got, `"classNames":["计科2401","软工2401"]`) {
		t.Fatalf("expected classNames in activities list: %s", got)
	}
}
