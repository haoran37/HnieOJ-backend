package main

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
)

func loadStaffClassesMap(db rowQuerier, uids []int64) (map[int64][]group, error) {
	out := make(map[int64][]group, len(uids))
	if len(uids) == 0 {
		return out, nil
	}
	rows, err := db.Query(`SELECT cs.uid, c.id, c.college_id, c.name, c.grade, c.college
 FROM class_staff cs JOIN class_catalog c ON c.id=cs.class_id
 WHERE cs.uid IN (SELECT value FROM json_each(?))
 ORDER BY c.college, c.grade, c.name, c.id`, encode(uids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		var g group
		if err := rows.Scan(&uid, &g.ID, &g.CollegeID, &g.Name, &g.Grade, &g.College); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], g)
	}
	return out, rows.Err()
}

func validateClassIDsTx(tx *sql.Tx, raw []string) ([]string, error) {
	if len(raw) > 200 {
		return nil, bad("单账号最多绑定 200 个班级")
	}
	seen := make(map[string]struct{}, len(raw))
	ids := make([]string, 0, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return ids, nil
	}
	found, err := list(tx, func(s scanner) (string, error) {
		var id string
		err := s.Scan(&id)
		return id, err
	}, "SELECT id FROM class_catalog WHERE id IN (SELECT value FROM json_each(?))", encode(ids))
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		return nil, bad("包含不存在的班级编号，请刷新后重试")
	}
	return ids, nil
}

func replaceUserClassesTx(tx *sql.Tx, uid int64, classIDs []string) error {
	if _, err := tx.Exec("DELETE FROM class_staff WHERE uid=?", uid); err != nil {
		return err
	}
	if len(classIDs) == 0 {
		return nil
	}
	stmt, err := tx.Prepare("INSERT OR IGNORE INTO class_staff(class_id,uid) VALUES(?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, cid := range classIDs {
		if _, err := stmt.Exec(cid, uid); err != nil {
			return err
		}
	}
	return nil
}

func listColleges(q *request) (any, error) {
	kw := strings.TrimSpace(q.param("q"))
	return list(q.db, func(s scanner) (object, error) {
		var id, name string
		var gradeCount, classCount, studentCount int
		err := s.Scan(&id, &name, &gradeCount, &classCount, &studentCount)
		return object{
			"id":           id,
			"name":         name,
			"gradeCount":   gradeCount,
			"classCount":   classCount,
			"studentCount": studentCount,
		}, err
	}, `SELECT col.id, col.name,
 (SELECT count(*) FROM college_grades cg WHERE cg.college_id=col.id),
 (SELECT count(*) FROM class_catalog c WHERE c.college_id=col.id),
 (SELECT count(*) FROM account_details d JOIN users u ON u.id=d.uid
  WHERE json_extract(d.profile,'$.collegeId')=col.id
     OR EXISTS(SELECT 1 FROM class_catalog c WHERE c.college_id=col.id AND c.id=json_extract(d.profile,'$.classId')))
 FROM colleges col
 WHERE (?='' OR instr(lower(col.id||' '||col.name), lower(?))>0)
 ORDER BY col.name, col.id`, kw, kw)
}

// Organization IDs are opaque numeric strings for compatibility with existing imports.
// Allocate in the write transaction and never reuse an existing key for an upsert.
func newOrganizationID(tx *sql.Tx) (string, error) {
	for range 10 {
		id := strconv.Itoa(100000000 + rand.IntN(900000000))
		var used bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM colleges WHERE id=? UNION ALL SELECT 1 FROM class_catalog WHERE id=?)", id, id).Scan(&used); err != nil {
			return "", err
		}
		if !used {
			return id, nil
		}
	}
	return "", fmt.Errorf("无法分配组织编号，请重试")
}

func createCollege(q *request) (any, error) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, bad("请填写有效的学院名称")
	}
	if in.ID != "" && (number(in.ID) <= 0 || len(in.ID) > 60) {
		return nil, bad("学院编号无效")
	}
	err := transaction(q.db, func(tx *sql.Tx) error {
		if in.ID == "" {
			id, err := newOrganizationID(tx)
			if err != nil {
				return err
			}
			in.ID = id
		}
		if _, err := tx.Exec("INSERT INTO colleges(id,name) VALUES(?,?)", in.ID, in.Name); err != nil {
			return err
		}
		return audit(tx, q.user, "college.create", object{"id": in.ID, "name": in.Name})
	})
	return object{"id": in.ID, "name": in.Name}, err
}

func deleteCollege(q *request) (any, error) {
	id := strings.TrimSpace(q.PathValue("id"))
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRow("SELECT name FROM colleges WHERE id=?", id).Scan(&name); err != nil {
			return err
		}
		var classCount, userCount int
		if err := tx.QueryRow("SELECT count(*) FROM class_catalog WHERE college_id=?", id).Scan(&classCount); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT count(*) FROM account_details WHERE json_extract(profile,'$.collegeId')=?`, id).Scan(&userCount); err != nil {
			return err
		}
		if classCount > 0 || userCount > 0 {
			return problemError{409, fmt.Sprintf("学院「%s」仍有关联数据（%d 个班级、%d 名账号），请先迁移或清理", name, classCount, userCount)}
		}
		if _, err := tx.Exec("DELETE FROM college_grades WHERE college_id=?", id); err != nil {
			return err
		}
		if err := changed(tx.Exec("DELETE FROM colleges WHERE id=?", id)); err != nil {
			return err
		}
		return audit(tx, q.user, "college.delete", object{"id": id, "name": name})
	})
}

func listGrades(q *request) (any, error) {
	collegeID := strings.TrimSpace(q.param("collegeId"))
	return list(q.db, func(s scanner) (object, error) {
		var cid, cname, grade string
		var classCount, studentCount int
		err := s.Scan(&cid, &cname, &grade, &classCount, &studentCount)
		return object{
			"collegeId":    cid,
			"college":      cname,
			"grade":        grade,
			"classCount":   classCount,
			"studentCount": studentCount,
		}, err
	}, `SELECT cg.college_id, col.name, cg.grade,
 (SELECT count(*) FROM class_catalog c WHERE c.college_id=cg.college_id AND c.grade=cg.grade),
 (SELECT count(*) FROM account_details d
  WHERE (json_extract(d.profile,'$.collegeId')=cg.college_id AND json_extract(d.profile,'$.grade')=cg.grade)
     OR EXISTS(SELECT 1 FROM class_catalog c WHERE c.college_id=cg.college_id AND c.grade=cg.grade AND c.id=json_extract(d.profile,'$.classId')))
 FROM college_grades cg JOIN colleges col ON col.id=cg.college_id
 WHERE (?='' OR cg.college_id=?)
 ORDER BY col.name, cg.grade DESC`, collegeID, collegeID)
}

func createGrade(q *request) (any, error) {
	var in struct {
		CollegeID string `json:"collegeId"`
		Grade     string `json:"grade"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.CollegeID = strings.TrimSpace(in.CollegeID)
	in.Grade = strings.TrimSpace(in.Grade)
	if in.CollegeID == "" || in.Grade == "" || len(in.Grade) > 30 {
		return nil, bad("请选择学院并填写年级（最多 30 字）")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM colleges WHERE id=?)", in.CollegeID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return bad("所属学院不存在")
		}
		if _, err := tx.Exec("INSERT INTO college_grades(college_id,grade) VALUES(?,?)", in.CollegeID, in.Grade); err != nil {
			return err
		}
		return audit(tx, q.user, "grade.create", object{"collegeId": in.CollegeID, "grade": in.Grade})
	})
}

func renameGrade(q *request) (any, error) {
	var in struct {
		CollegeID string `json:"collegeId"`
		OldGrade  string `json:"oldGrade"`
		NewGrade  string `json:"newGrade"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.CollegeID = strings.TrimSpace(in.CollegeID)
	in.OldGrade = strings.TrimSpace(in.OldGrade)
	in.NewGrade = strings.TrimSpace(in.NewGrade)
	if in.CollegeID == "" || in.OldGrade == "" || in.NewGrade == "" || len(in.NewGrade) > 30 {
		return nil, bad("请填写有效的学院与年级名称")
	}
	if in.OldGrade == in.NewGrade {
		return nil, nil
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM college_grades WHERE college_id=? AND grade=?)", in.CollegeID, in.OldGrade).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return missing
		}
		var dup bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM college_grades WHERE college_id=? AND grade=?)", in.CollegeID, in.NewGrade).Scan(&dup); err != nil {
			return err
		}
		if dup {
			return problemError{409, "该学院下已存在同名年级"}
		}
		if _, err := tx.Exec("INSERT INTO college_grades(college_id,grade) VALUES(?,?)", in.CollegeID, in.NewGrade); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE class_catalog SET grade=? WHERE college_id=? AND grade=?", in.NewGrade, in.CollegeID, in.OldGrade); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE account_details SET profile=json_set(profile,'$.grade',?)
 WHERE json_extract(profile,'$.collegeId')=? AND json_extract(profile,'$.grade')=?`, in.NewGrade, in.CollegeID, in.OldGrade); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM college_grades WHERE college_id=? AND grade=?", in.CollegeID, in.OldGrade); err != nil {
			return err
		}
		return audit(tx, q.user, "grade.rename", object{"collegeId": in.CollegeID, "before": in.OldGrade, "after": in.NewGrade})
	})
}

func deleteGrade(q *request) (any, error) {
	collegeID := strings.TrimSpace(q.param("collegeId"))
	grade := strings.TrimSpace(q.param("grade"))
	if collegeID == "" || grade == "" {
		return nil, bad("请指定学院和年级")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var classCount, userCount int
		if err := tx.QueryRow("SELECT count(*) FROM class_catalog WHERE college_id=? AND grade=?", collegeID, grade).Scan(&classCount); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT count(*) FROM account_details WHERE json_extract(profile,'$.collegeId')=? AND json_extract(profile,'$.grade')=?", collegeID, grade).Scan(&userCount); err != nil {
			return err
		}
		if classCount > 0 || userCount > 0 {
			return problemError{409, fmt.Sprintf("该年级仍有关联数据（%d 个班级、%d 名账号），请先迁移或清理", classCount, userCount)}
		}
		if err := changed(tx.Exec("DELETE FROM college_grades WHERE college_id=? AND grade=?", collegeID, grade)); err != nil {
			return err
		}
		return audit(tx, q.user, "grade.delete", object{"collegeId": collegeID, "grade": grade})
	})
}

func listAdminClasses(q *request) (any, error) {
	size, offset := q.page()
	collegeID := strings.TrimSpace(q.param("collegeId"))
	grade := strings.TrimSpace(q.param("grade"))
	kw := strings.TrimSpace(q.param("q"))
	rows, err := listPage(q, func(s scanner) (object, error) {
		var id, cid, college, gr, name string
		var studentCount, hwCount int
		err := s.Scan(&id, &cid, &college, &gr, &name, &studentCount, &hwCount)
		return object{
			"id":            id,
			"collegeId":     cid,
			"college":       college,
			"grade":         gr,
			"name":          name,
			"studentCount":  studentCount,
			"homeworkCount": hwCount,
			"teachers":      []object{},
			"assistants":    []object{},
		}, err
	}, `SELECT c.id, c.college_id, c.college, c.grade, c.name,
 (SELECT count(*) FROM account_details d JOIN users u ON u.id=d.uid WHERE json_extract(d.profile,'$.classId')=c.id),
 (SELECT count(*) FROM activity_classes ac WHERE ac.class_id=c.id)
 FROM class_catalog c
 WHERE (?='' OR c.college_id=?) AND (?='' OR c.grade=?)
   AND (?='' OR instr(lower(c.id||' '||c.name||' '||c.college||' '||c.grade), lower(?))>0)
 ORDER BY c.college, c.grade DESC, c.name, c.id LIMIT ? OFFSET ?`,
		collegeID, collegeID, grade, grade, kw, kw, size, offset)
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	classIDs := make([]string, 0, len(rows))
	idxMap := make(map[string]int, len(rows))
	for i, r := range rows {
		id := r["id"].(string)
		classIDs = append(classIDs, id)
		idxMap[id] = i
	}
	staffRows, err := q.db.Query(`SELECT cs.class_id, u.id, u.username, u.name, u.role
 FROM class_staff cs JOIN users u ON u.id=cs.uid
 WHERE cs.class_id IN (SELECT value FROM json_each(?)) AND u.state='active' AND u.role IN ('TA','TEACHER')
 ORDER BY u.role DESC, u.name, u.username`, encode(classIDs))
	if err != nil {
		return nil, err
	}
	defer staffRows.Close()
	for staffRows.Next() {
		var classID, username, name, role string
		var uid int64
		if err := staffRows.Scan(&classID, &uid, &username, &name, &role); err != nil {
			return nil, err
		}
		if idx, ok := idxMap[classID]; ok {
			item := object{"id": uid, "username": username, "name": name}
			if role == "TEACHER" {
				rows[idx]["teachers"] = append(rows[idx]["teachers"].([]object), item)
			} else {
				rows[idx]["assistants"] = append(rows[idx]["assistants"].([]object), item)
			}
		}
	}
	return rows, staffRows.Err()
}

func deleteClass(q *request) (any, error) {
	id := strings.TrimSpace(q.PathValue("id"))
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRow("SELECT name FROM class_catalog WHERE id=?", id).Scan(&name); err != nil {
			return err
		}
		var userCount, hwCount, pendingCount int
		if err := tx.QueryRow("SELECT count(*) FROM account_details WHERE json_extract(profile,'$.classId')=?", id).Scan(&userCount); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT count(*) FROM activity_classes WHERE class_id=?", id).Scan(&hwCount); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT count(*) FROM requests r JOIN profile_changes pc ON pc.request=r.id
 WHERE r.kind='class' AND r.state='pending' AND json_extract(pc.proposed,'$.extra.classId')=?`, id).Scan(&pendingCount); err != nil {
			return err
		}
		if userCount > 0 || hwCount > 0 || pendingCount > 0 {
			return problemError{409, fmt.Sprintf("班级「%s」仍有关联数据（%d 名账号、%d 项作业、%d 条待审资料变动），请先迁移学生或调整作业范围", name, userCount, hwCount, pendingCount)}
		}
		if err := changed(tx.Exec("DELETE FROM class_catalog WHERE id=?", id)); err != nil {
			return err
		}
		return audit(tx, q.user, "classes.delete", object{"id": id, "name": name})
	})
}

func migrateClassStudents(q *request) (any, error) {
	sourceID := strings.TrimSpace(q.PathValue("id"))
	var in struct {
		TargetClassID string `json:"targetClassId"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	targetID := strings.TrimSpace(in.TargetClassID)
	if targetID == "" || targetID == sourceID {
		return nil, bad("请选择不同的目标班级")
	}
	var migrated int64
	err := transaction(q.db, func(tx *sql.Tx) error {
		var srcExists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM class_catalog WHERE id=?)", sourceID).Scan(&srcExists); err != nil {
			return err
		}
		if !srcExists {
			return missing
		}
		var tCollegeID, tCollege, tGrade, tName string
		if err := tx.QueryRow("SELECT college_id,college,grade,name FROM class_catalog WHERE id=?", targetID).Scan(&tCollegeID, &tCollege, &tGrade, &tName); err != nil {
			return bad("目标班级不存在")
		}
		if _, err := tx.Exec(`UPDATE users SET college=?,class=? WHERE id IN (
 SELECT uid FROM account_details WHERE json_extract(profile,'$.classId')=?)`, tCollege, tName, sourceID); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE account_details
 SET profile=json_set(profile,'$.classId',?,'$.collegeId',?,'$.grade',?)
 WHERE json_extract(profile,'$.classId')=?`, targetID, tCollegeID, tGrade, sourceID)
		if err != nil {
			return err
		}
		migrated, _ = res.RowsAffected()
		return audit(tx, q.user, "classes.migrate", object{"source": sourceID, "target": targetID, "count": migrated})
	})
	return object{"migrated": migrated}, err
}

func classStaffRole(db queryRower, uid int64) (string, error) {
	var role, state string
	if err := db.QueryRow("SELECT role,state FROM users WHERE id=?", uid).Scan(&role, &state); err != nil {
		return "", err
	}
	if state != "active" || (role != "TA" && role != "TEACHER") {
		return "", bad("仅启用状态的助教或教师账号可绑定负责班级")
	}
	return role, nil
}

func getUserClasses(q *request) (any, error) {
	uid := q.id()
	if _, err := classStaffRole(q.db, uid); err != nil {
		return nil, err
	}
	return list(q.db, func(s scanner) (group, error) {
		var g group
		err := s.Scan(&g.ID, &g.CollegeID, &g.Name, &g.Grade, &g.College)
		return g, err
	}, `SELECT c.id, c.college_id, c.name, c.grade, c.college
 FROM class_staff cs JOIN class_catalog c ON c.id=cs.class_id
 WHERE cs.uid=? ORDER BY c.college, c.grade DESC, c.name, c.id`, uid)
}

func saveUserClasses(q *request) (any, error) {
	uid := q.id()
	var in struct {
		ClassIDs []string `json:"classIds"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	var pending *PendingNotification
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := manageable(tx, q, uid); err != nil {
			return err
		}
		role, err := classStaffRole(tx, uid)
		if err != nil {
			return err
		}
		ids, err := validateClassIDsTx(tx, in.ClassIDs)
		if err != nil {
			return err
		}
		if err := replaceUserClassesTx(tx, uid, ids); err != nil {
			return err
		}
		link := "/admin/homework/list"
		if role == "TA" {
			link = fmt.Sprintf("/user/%d/homework", uid)
		}
		var nErr error
		pending, nErr = q.CreateNoticeTx(tx, NoticeInput{
			SenderUID:    q.user.ID,
			Category:     NoticeAcademic,
			Title:        "负责班级已更新",
			Body:         fmt.Sprintf("管理员已更新你的负责班级配置，当前共绑定 %d 个班级。", len(ids)),
			Link:         link,
			RecipientIDs: []int64{uid},
		})
		if nErr != nil {
			return nErr
		}
		return audit(tx, q.user, "permissions.bindClasses", object{"uid": uid, "classIds": ids})
	})
	if err == nil {
		q.PublishPending(pending)
	}
	return nil, err
}

func organizationAdminRoutes(add registrar) {
	add("GET /api/admin/colleges", admin, listColleges)
	add("POST /api/admin/colleges", admin, createCollege)
	add("DELETE /api/admin/colleges/{id}", admin, deleteCollege)
	add("GET /api/admin/grades", admin, listGrades)
	add("POST /api/admin/grades", admin, createGrade)
	add("PUT /api/admin/grades/rename", admin, renameGrade)
	add("DELETE /api/admin/grades", admin, deleteGrade)
	add("GET /api/admin/classes", admin, listAdminClasses)
	add("DELETE /api/admin/classes/{id}", admin, deleteClass)
	add("POST /api/admin/classes/{id}/migrate", admin, migrateClassStudents)
	add("GET /api/admin/users/{id}/classes", admin, getUserClasses)
	add("PUT /api/admin/users/{id}/classes", admin, saveUserClasses)
}
