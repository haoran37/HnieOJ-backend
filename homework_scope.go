package main

import (
	"database/sql"
	"errors"
	"strings"
)

// 使用 a 作为活动别名。旧作业未关联班级时由创建教师维护。
const homeworkScope = `(
 (NOT EXISTS(SELECT 1 FROM activity_classes WHERE activity=a.id) AND a.author=?)
 OR (
   EXISTS(SELECT 1 FROM activity_classes WHERE activity=a.id)
   AND NOT EXISTS(SELECT 1 FROM activity_classes x WHERE x.activity=a.id
     AND NOT EXISTS(SELECT 1 FROM class_staff s WHERE s.class_id=x.class_id AND s.uid=?))
 )
)`

func replaceAllowedUsers(tx *sql.Tx, id int64, users []int64, keepRestricted ...bool) error {
	if _, err := tx.Exec("DELETE FROM allowed_users WHERE activity=?", id); err != nil {
		return err
	}
	for _, uid := range users {
		if _, err := tx.Exec("INSERT INTO allowed_users VALUES(?,?)", id, uid); err != nil {
			return bad("限定账号不存在或重复")
		}
	}
	restricted := len(users) > 0
	if len(keepRestricted) > 0 && keepRestricted[0] {
		restricted = true
	}
	_, err := tx.Exec("UPDATE activities SET restricted=? WHERE id=?", restricted, id)
	return err
}

func saveHomeworkAccounts(tx *sql.Tx, id int64, class string, users []int64, names []string) error {
	if users == nil && names == nil {
		return nil
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		var uid int64
		err := tx.QueryRow("SELECT id FROM users WHERE username=?", name).Scan(&uid)
		if errors.Is(err, sql.ErrNoRows) {
			return bad("限定名单中有不存在的账号：" + name)
		}
		if err != nil {
			return err
		}
		users = append(users, uid)
	}
	for _, uid := range users {
		var eligible bool
		if err := tx.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM users u LEFT JOIN account_details d ON d.uid=u.id
 WHERE u.id=? AND u.state='active' AND u.role='STUDENT' AND u.account_type='personal' AND u.contest_id=0
   AND (?='' OR instr(','||?||',',','||u.class||',')>0)
   AND (NOT EXISTS(SELECT 1 FROM activity_classes WHERE activity=?)
        OR EXISTS(SELECT 1 FROM activity_classes WHERE activity=? AND class_id=json_extract(d.profile,'$.classId'))))`,
			uid, class, class, id, id).Scan(&eligible); err != nil {
			return err
		}
		if !eligible {
			return bad("限定名单必须是目标班级内的启用学生账号")
		}
	}
	return replaceAllowedUsers(tx, id, users)
}

func (q *request) managesHomework(id int64) (bool, error) {
	if q.user.level() >= admin {
		return true, nil
	}
	if q.user.level() < teacher {
		return false, nil
	}
	var allowed bool
	err := q.db.QueryRow("SELECT "+homeworkScope+" FROM activities a WHERE a.id=? AND a.kind='homework'", q.user.Username, q.user.ID, id).Scan(&allowed)
	return allowed, err
}

func (q *request) requireHomeworkScope(tx *sql.Tx, id int64, classIDs []string, checkClasses bool) error {
	if q.user.level() >= admin {
		return nil
	}
	if id > 0 {
		var allowed bool
		if err := tx.QueryRow("SELECT "+homeworkScope+" FROM activities a WHERE a.id=? AND a.kind='homework'", q.user.Username, q.user.ID, id).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return denied
		}
	}
	if !checkClasses {
		return nil
	}
	if len(classIDs) == 0 {
		return bad("请至少选择一个你负责的班级")
	}
	for _, classID := range classIDs {
		var allowed bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM class_staff WHERE class_id=? AND uid=?)", classID, q.user.ID).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return denied
		}
	}
	return nil
}

func deleteActivity(q *request) (any, error) {
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var kind string
		var recorded bool
		if err := tx.QueryRow(`SELECT a.kind,EXISTS(SELECT 1 FROM submissions WHERE activity=a.id)
 OR EXISTS(SELECT 1 FROM contest_awards WHERE activity=a.id) FROM activities a WHERE a.id=?`,
			q.id()).Scan(&kind, &recorded); err != nil {
			return err
		}
		if kind == "homework" {
			if err := q.requireHomeworkScope(tx, q.id(), nil, false); err != nil {
				return err
			}
		}
		if kind == "contest" {
			if err := q.requireContestManager(tx, q.id()); err != nil {
				return err
			}
			if err := guardContestChange(tx, q.id(), false, true); err != nil {
				return err
			}
		}
		if recorded {
			return problemError{409, "活动已有提交或授予记录，可先撤下活动"}
		}
		if _, err := tx.Exec("DELETE FROM allowed_users WHERE activity=? OR uid IN (SELECT id FROM users WHERE contest_id=?)", q.id(), q.id()); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM members WHERE activity=? OR uid IN (SELECT id FROM users WHERE contest_id=?)", q.id(), q.id()); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM users WHERE contest_id=? AND NOT EXISTS(SELECT 1 FROM submissions WHERE uid=users.id OR contest_uid=users.id)", q.id()); err != nil {
			return err
		}
		if err := changed(tx.Exec("DELETE FROM activities WHERE id=?", q.id())); err != nil {
			return err
		}
		return audit(tx, q.user, kind+".delete", object{"id": q.id()})
	})
}

func queryClassCascade(q *request, whereClause string, whereArgs ...any) (any, error) {
	view := q.param("view")
	collegeID := q.param("collegeId")
	grade := q.param("grade")
	switch view {
	case "colleges":
		return list(q.db, func(s scanner) (object, error) {
			var id, name string
			err := s.Scan(&id, &name)
			return object{"id": id, "name": name}, err
		}, "SELECT DISTINCT c.college_id,c.college FROM class_catalog c WHERE ("+whereClause+") ORDER BY c.college,c.college_id", whereArgs...)
	case "grades":
		if collegeID == "" {
			return []string{}, nil
		}
		args := append(append([]any{}, whereArgs...), collegeID)
		return list(q.db, func(s scanner) (string, error) {
			var g string
			err := s.Scan(&g)
			return g, err
		}, "SELECT DISTINCT c.grade FROM class_catalog c WHERE ("+whereClause+") AND c.college_id=? ORDER BY c.grade", args...)
	case "classes":
		if collegeID == "" || grade == "" {
			return []group{}, nil
		}
		args := append(append([]any{}, whereArgs...), collegeID, grade)
		return list(q.db, func(s scanner) (group, error) {
			var g group
			err := s.Scan(&g.ID, &g.CollegeID, &g.Name, &g.Grade, &g.College)
			return g, err
		}, "SELECT c.id,c.college_id,c.name,c.grade,c.college FROM class_catalog c WHERE ("+whereClause+") AND c.college_id=? AND c.grade=? ORDER BY c.name,c.id", args...)
	case "":
		return list(q.db, func(s scanner) (group, error) {
			var g group
			err := s.Scan(&g.ID, &g.CollegeID, &g.Name, &g.Grade, &g.College)
			return g, err
		}, "SELECT c.id,c.college_id,c.name,c.grade,c.college FROM class_catalog c WHERE ("+whereClause+") ORDER BY c.college,c.grade,c.name", whereArgs...)
	default:
		return nil, bad("无效的查询视图")
	}
}

func teachingClasses(q *request) (any, error) {
	return queryClassCascade(q, "? OR EXISTS(SELECT 1 FROM class_staff s WHERE s.class_id=c.id AND s.uid=?)", q.user.level() >= admin, q.user.ID)
}

func myClasses(q *request) (any, error) {
	if q.param("view") != "" {
		return queryClassCascade(
			q,
			"EXISTS(SELECT 1 FROM class_staff s WHERE s.class_id=c.id AND s.uid=?) OR EXISTS(SELECT 1 FROM account_details d WHERE d.uid=? AND json_extract(d.profile,'$.classId')=c.id)",
			q.user.ID, q.user.ID,
		)
	}
	staffClasses, err := list(q.db, func(s scanner) (group, error) {
		var g group
		err := s.Scan(&g.ID, &g.CollegeID, &g.Name, &g.Grade, &g.College)
		return g, err
	}, `SELECT c.id,c.college_id,c.name,c.grade,c.college
 FROM class_catalog c
 JOIN class_staff s ON s.class_id=c.id
 WHERE s.uid=?
 ORDER BY c.college,c.grade,c.name`, q.user.ID)
	if err != nil {
		return nil, err
	}
	var studentClass *group
	var g group
	err = q.db.QueryRow(`SELECT c.id,c.college_id,c.name,c.grade,c.college
 FROM account_details d
 JOIN class_catalog c ON c.id=json_extract(d.profile,'$.classId')
 WHERE d.uid=?`, q.user.ID).Scan(&g.ID, &g.CollegeID, &g.Name, &g.Grade, &g.College)
	if err == nil {
		studentClass = &g
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return object{"staffClasses": staffClasses, "studentClass": studentClass}, nil
}

func (q *request) viewsHomeworkAsStaff(id int64) (bool, error) {
	if q.contestMode != 0 || (q.user.level() != assistant && q.user.level() != teacher) {
		return false, nil
	}
	var ok bool
	err := q.db.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM activity_classes ac
 JOIN class_staff cs ON cs.class_id=ac.class_id
 WHERE ac.activity=? AND cs.uid=?
)`, id, q.user.ID).Scan(&ok)
	return ok, err
}
