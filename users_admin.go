package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

type personal struct {
	RealName   string `json:"realName,omitempty"`
	Grade      string `json:"grade,omitempty"`
	CollegeID  string `json:"collegeId,omitempty"`
	ClassID    string `json:"classId,omitempty"`
	Phone      string `json:"phone,omitempty"`
	Avatar     string `json:"avatar,omitempty"`
	QQ         string `json:"qq,omitempty"`
	CFUsername string `json:"cfUsername,omitempty"`
	Github     string `json:"github,omitempty"`
	Blog       string `json:"blog,omitempty"`
}
type attachment struct {
	mime, name string
	data       []byte
}

var qqPattern = regexp.MustCompile("^[0-9]{5,11}$")

func (p personal) validate() error {
	if p.QQ != "" && !qqPattern.MatchString(p.QQ) {
		return bad("QQ 号码应为 5 至 11 位数字")
	}
	if len(p.Grade) > 30 || len(p.Phone) > 32 || len(p.RealName) > 80 || len(p.CFUsername) > 100 || len(p.Avatar) > 500 || len(p.Github) > 300 || len(p.Blog) > 300 || len(p.CollegeID) > 60 || len(p.ClassID) > 60 {
		return bad("用户资料过长")
	}
	return nil
}

type group struct {
	ID        string `json:"id"`
	CollegeID string `json:"collegeId"`
	Name      string `json:"name"`
	Grade     string `json:"grade"`
	College   string `json:"college"`
}

func catalog(q *request) (any, error) {
	return queryClassCascade(q, "1=1")
}
func saveGroups(q *request) (any, error) {
	var groups []group
	if err := q.read(&groups); err != nil {
		return nil, err
	}
	if len(groups) > 5000 {
		return nil, bad("一次最多写入 5000 个班级")
	}
	if len(groups) == 0 {
		return nil, nil
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		ids := make([]string, 0, len(groups))
		seen := make(map[string]bool, len(groups))
		for _, g := range groups {
			g.Name, g.Grade, g.College = strings.TrimSpace(g.Name), strings.TrimSpace(g.Grade), strings.TrimSpace(g.College)
			if number(g.CollegeID) <= 0 || g.Name == "" || g.Grade == "" || len(g.Name) > 100 || len(g.College) > 100 || len(g.Grade) > 30 || strings.Contains(g.Name, ",") {
				return bad("请选择学院并填写有效的年级和班级名称，班级名称不能含英文逗号")
			}
			// Interactive edits use the stored college name and must not recreate
			// deleted records. Imports can still supply explicit IDs and names.
			var existingName string
			err := tx.QueryRow("SELECT name FROM colleges WHERE id=?", g.CollegeID).Scan(&existingName)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				if g.College == "" {
					return bad("所属学院不存在，请刷新后重试")
				}
				if _, err := tx.Exec("INSERT INTO colleges(id,name) VALUES(?,?)", g.CollegeID, g.College); err != nil {
					return err
				}
			case err != nil:
				return err
			case g.College == "":
				g.College = existingName
				if g.ID != "" {
					var exists bool
					if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM class_catalog WHERE id=?)", g.ID).Scan(&exists); err != nil {
						return err
					}
					if !exists {
						return bad("班级已删除，请刷新后重试")
					}
				}
			case existingName != g.College:
				return bad("学院编号与名称不一致")
			}
			if g.ID == "" {
				id, err := newOrganizationID(tx)
				if err != nil {
					return err
				}
				g.ID = id
			} else if number(g.ID) <= 0 {
				return bad("班级编号无效")
			}
			if seen[g.ID] {
				return bad("班级编号重复")
			}
			seen[g.ID] = true
			ids = append(ids, g.ID)
			if _, err := tx.Exec("INSERT OR IGNORE INTO college_grades(college_id,grade) VALUES(?,?)", g.CollegeID, g.Grade); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO class_catalog(id,college_id,name,grade,college) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET college_id=excluded.college_id,name=excluded.name,grade=excluded.grade,college=excluded.college", g.ID, g.CollegeID, g.Name, g.Grade, g.College); err != nil {
				return err
			}
			// 班级编号不变时同步已绑定账号显示的学院、年级和班级。
			if _, err := tx.Exec(`UPDATE users SET college=?,class=? WHERE id IN (
 SELECT uid FROM account_details WHERE json_extract(profile,'$.classId')=?)`, g.College, g.Name, g.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE account_details SET profile=json_set(profile,'$.collegeId',?,'$.grade',?)
 WHERE json_extract(profile,'$.classId')=?`, g.CollegeID, g.Grade, g.ID); err != nil {
				return err
			}
		}
		return audit(tx, q.user, "classes.save", object{"ids": ids})
	})
}

func renameCollege(q *request) (any, error) {
	var in struct{ Name string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, bad("请填写有效的学院名称")
	}
	id := q.PathValue("id")
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var oldName string
		if err := tx.QueryRow("SELECT name FROM colleges WHERE id=?", id).Scan(&oldName); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				if err := tx.QueryRow("SELECT college FROM class_catalog WHERE college_id=? ORDER BY id LIMIT 1", id).Scan(&oldName); err != nil {
					return err
				}
			} else {
				return err
			}
		}
		if oldName == in.Name {
			return nil
		}
		if _, err := tx.Exec("INSERT INTO colleges(id,name) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name", id, in.Name); err != nil {
			return err
		}
		if err := syncCollegeName(tx, id, in.Name); err != nil {
			return err
		}
		return audit(tx, q.user, "college.rename", object{"id": id, "before": oldName, "name": in.Name})
	})
}

func syncCollegeName(tx *sql.Tx, id, name string) error {
	if _, err := tx.Exec("UPDATE class_catalog SET college=? WHERE college_id=?", name, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET college=? WHERE id IN (
 SELECT d.uid FROM account_details d
 WHERE EXISTS(SELECT 1 FROM class_catalog c WHERE c.college_id=? AND c.id=json_extract(d.profile,'$.classId'))
    OR (coalesce(json_extract(d.profile,'$.classId'),'')='' AND json_extract(d.profile,'$.collegeId')=?))`,
		name, id, id); err != nil {
		return err
	}
	return nil
}

type queryRower interface {
	QueryRow(string, ...any) *sql.Row
}

func resolveClass(db queryRower, p *personal, u *User) error {
	if p.ClassID == "" && p.CollegeID == "" {
		return nil
	}
	if p.ClassID == "" {
		if err := db.QueryRow("SELECT name FROM colleges c WHERE c.id=? AND (?='' OR EXISTS(SELECT 1 FROM college_grades g WHERE g.college_id=c.id AND g.grade=?))", p.CollegeID, p.Grade, p.Grade).Scan(&u.College); err != nil {
			return bad("学院或年级不存在")
		}
		return nil
	}
	var college, grade string
	err := db.QueryRow("SELECT college_id,grade,college,name FROM class_catalog WHERE id=?", p.ClassID).Scan(&college, &grade, &u.College, &u.Class)
	if err != nil {
		return bad("班级不存在，请先建立班级目录")
	}
	if p.CollegeID != "" && p.CollegeID != college || p.Grade != "" && p.Grade != grade {
		return bad("班级与学院或年级不一致")
	}
	p.CollegeID = college
	p.Grade = grade
	return nil
}

func details(q *request, u User, adminView bool) (User, error) {
	return userDetails(q.rdb(), u, adminView)
}

func userDetails(db queryRower, u User, adminView bool) (User, error) {
	var data, ips string
	var restricted bool
	err := db.QueryRow("SELECT profile,restricted,ips FROM account_details WHERE uid=?", u.ID).Scan(&data, &restricted, &ips)
	if errors.Is(err, sql.ErrNoRows) {
		return u, nil
	}
	if err != nil {
		return u, err
	}
	if err = json.Unmarshal([]byte(data), &u.Extra); err != nil {
		return u, err
	}
	if adminView {
		u.Restricted = restricted
		err = json.Unmarshal([]byte(ips), &u.IPs)
	}
	return u, err
}

func clientIP(q *request) string {
	addr := q.network.client(q.Request)
	if !addr.IsValid() {
		return ""
	}
	return addr.String()
}
func checkIP(tx *sql.Tx, uid int64, addr netip.Addr) error {
	var raw string
	err := tx.QueryRow("SELECT ips FROM account_details WHERE uid=? AND restricted=1", uid).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var ips []string
	if err = json.Unmarshal([]byte(raw), &ips); err != nil {
		return err
	}
	if !matchIPRules(addr, ips) {
		return problemError{status: 403, msg: "当前 IP 不允许登录"}
	}
	return nil
}
func siteAccountOnly(tx *sql.Tx, id int64) error {
	var site bool
	if err := tx.QueryRow("SELECT contest_id=0 AND account_type='personal' FROM users WHERE id=?", id).Scan(&site); err != nil {
		return err
	}
	if !site {
		return bad("请在所属比赛中管理专属账号")
	}
	return nil
}
func manageable(tx *sql.Tx, q *request, id int64) error {
	var u User
	if err := tx.QueryRow("SELECT role FROM users WHERE id=?", id).Scan(&u.Role); err != nil {
		return err
	}
	if u.level() >= q.user.level() {
		return denied
	}
	return nil
}

func restrictIP(q *request) (any, error) {
	var in struct {
		Restricted bool
		IPs        []string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	ips, err := validateIPRules(in.IPs, 200)
	if err != nil {
		return nil, err
	}
	if in.Restricted && len(ips) == 0 {
		return nil, bad("限制登录时白名单不能为空")
	}
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := manageable(tx, q, q.id()); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO account_details(uid,restricted,ips) VALUES(?,?,?) ON CONFLICT(uid) DO UPDATE SET restricted=excluded.restricted,ips=excluded.ips", q.id(), in.Restricted, encode(ips)); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE sessions SET revoked_reason='kicked' WHERE uid=? AND revoked_reason=''", q.id()); err != nil {
			return err
		}
		return audit(tx, q.user, "users.ipRestriction", object{"uid": q.id(), "restricted": in.Restricted, "addressCount": len(ips)})
	})
	if err == nil && q.hub != nil {
		q.hub.DisconnectUser(q.id(), "SESSION_KICKED")
	}
	return nil, err
}

func kickUserSessions(q *request) (any, error) {
	var kicked int64
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := manageable(tx, q, q.id()); err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE sessions SET revoked_reason='kicked' WHERE uid=? AND revoked_reason=''", q.id())
		if err != nil {
			return err
		}
		kicked, _ = res.RowsAffected()
		return audit(tx, q.user, "users.kickSessions", object{"uid": q.id(), "kicked": kicked})
	})
	if err != nil {
		return nil, err
	}
	if kicked > 0 && q.hub != nil {
		q.hub.DisconnectUser(q.id(), "SESSION_KICKED")
	}
	return object{"kicked": kicked}, nil
}

func transfer(q *request) (any, error) {
	var in struct {
		Target         int64
		DeleteOriginal bool
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if in.Target <= 0 || in.Target == q.id() || in.DeleteOriginal {
		return nil, bad("请选择不同的用户，仅支持转移归属并保留原记录")
	}
	var n int64
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := manageable(tx, q, q.id()); err != nil {
			return err
		}
		if err := manageable(tx, q, in.Target); err != nil {
			return err
		}
		if err := siteAccountOnly(tx, q.id()); err != nil {
			return err
		}
		if err := siteAccountOnly(tx, in.Target); err != nil {
			return err
		}
		res, err := tx.Exec("UPDATE submissions SET uid=? WHERE uid=?", in.Target, q.id())
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		return audit(tx, q.user, "users.transferSubmissions", object{"source": q.id(), "target": in.Target, "count": n})
	})
	return object{"count": n}, err
}

func registrations(q *request) (any, error) {
	size, offset := q.page()
	return listPage(q, func(s scanner) (object, error) {
		var id, created, reviewed int64
		var login, name, email, college, group, ip, raw, state, reason string
		err := s.Scan(&id, &login, &name, &email, &college, &group, &created, &ip, &reviewed, &raw, &state, &reason)
		return object{"id": id, "username": login, "name": name, "email": email, "college": college, "class": group, "created": created, "ip": ip, "reviewed": reviewed, "extra": json.RawMessage(raw), "state": state, "reason": reason}, err
	}, `SELECT u.id,u.username,u.name,u.email,u.college,u.class,u.created,r.ip,r.reviewed,d.profile,r.state,r.reason
 FROM registrations r JOIN users u ON u.id=r.uid JOIN account_details d ON d.uid=r.uid
 WHERE (?='' OR r.state=?)
 AND instr(lower(u.username||' '||u.name||' '||u.email||' '||u.college||' '||u.class||' '||u.id),lower(?))>0
 ORDER BY r.state='pending' DESC,u.id DESC LIMIT ? OFFSET ?`, q.param("state"), q.param("state"), strings.TrimSpace(q.param("q")), size, offset)
}

func decideRegistrations(q *request) (any, error) {
	var in struct {
		IDs     []int64
		Approve bool
		Reason  string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.IDs) == 0 || len(in.IDs) > 1000 || !in.Approve && (in.Reason == "" || len(in.Reason) > 1000) {
		return nil, bad("请检查申请编号和驳回原因")
	}
	state, account := "rejected", "disabled"
	if in.Approve {
		state, account, in.Reason = "approved", "active", ""
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		for _, uid := range in.IDs {
			if err := changed(tx.Exec("UPDATE registrations SET state=?,reason=?,reviewed=unixepoch() WHERE uid=? AND state='pending'", state, in.Reason, uid)); err != nil {
				return bad("申请不存在或已经审核")
			}
			if err := changed(tx.Exec("UPDATE users SET state=? WHERE id=? AND state='pending'", account, uid)); err != nil {
				return err
			}
		}
		return audit(tx, q.user, "registration."+state, object{"ids": in.IDs})
	})
}
func classStaff(q *request) (any, error) {
	return list(q.db, func(s scanner) (object, error) {
		var id int64
		var username, name, role string
		err := s.Scan(&id, &username, &name, &role)
		return object{"id": id, "username": username, "name": name, "role": role}, err
	}, "SELECT u.id,u.username,u.name,u.role FROM class_staff c JOIN users u ON u.id=c.uid WHERE c.class_id=? AND u.state='active' AND u.role IN ('TA','TEACHER') ORDER BY u.role DESC,u.name", q.PathValue("id"))
}

func saveClassStaff(q *request) (any, error) {
	var in struct {
		Teacher    string
		Assistants []string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.Assistants) > 100 {
		return nil, bad("最多分配 100 名助教")
	}
	id := q.PathValue("id")
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var existing string
		if err := tx.QueryRow("SELECT id FROM class_catalog WHERE id=?", id).Scan(&existing); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM class_staff WHERE class_id=?", id); err != nil {
			return err
		}
		insert := func(username, role string) error {
			result, err := tx.Exec("INSERT OR IGNORE INTO class_staff(class_id,uid) SELECT ?,id FROM users WHERE username=? AND role=? AND state='active'", id, strings.TrimSpace(username), role)
			if err = changed(result, err); errors.Is(err, missing) {
				return bad("账号不存在、已停用或角色不匹配：" + username)
			}
			return err
		}
		if strings.TrimSpace(in.Teacher) != "" {
			if err := insert(in.Teacher, "TEACHER"); err != nil {
				return err
			}
		}
		for _, username := range in.Assistants {
			if err := insert(username, "TA"); err != nil {
				return err
			}
		}
		return nil
	})
}

func assignRoles(q *request) (any, error) {
	var in struct {
		IDs      []int64   `json:"ids"`
		Role     string    `json:"role"`
		ClassIDs *[]string `json:"classIds"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	level := (User{Role: in.Role}).level()
	if len(in.IDs) == 0 || len(in.IDs) > 1000 || level == guest {
		return nil, bad("请选择用户和有效角色")
	}
	if level >= q.user.level() {
		return nil, denied
	}
	var notifications []*PendingNotification
	err := transaction(q.db, func(tx *sql.Tx) error {
		var validClasses []string
		if in.ClassIDs != nil && (in.Role == "TA" || in.Role == "TEACHER") {
			var err error
			validClasses, err = validateClassIDsTx(tx, *in.ClassIDs)
			if err != nil {
				return err
			}
		}
		for _, id := range in.IDs {
			if err := manageable(tx, q, id); err != nil {
				return err
			}
			if err := siteAccountOnly(tx, id); err != nil {
				return err
			}
			if err := changed(tx.Exec("UPDATE users SET role=? WHERE id=? AND state='active'", in.Role, id)); err != nil {
				return err
			}
			if in.Role != "TA" && in.Role != "TEACHER" {
				if _, err := tx.Exec("DELETE FROM class_staff WHERE uid=?", id); err != nil {
					return err
				}
			} else if in.ClassIDs != nil {
				if err := replaceUserClassesTx(tx, id, validClasses); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("DELETE FROM sessions WHERE uid=?", id); err != nil {
				return err
			}
		}
		roleLabel := map[string]string{"STUDENT": "学生", "TA": "助教", "TEACHER": "教师", "ADMIN": "管理员", "ROOT": "超级管理员"}[in.Role]
		if pending, nErr := q.CreateNoticeTx(tx, NoticeInput{
			SenderUID:    q.user.ID,
			Category:     NoticeSystem,
			Title:        "账号角色权限已变更",
			Body:         "管理员已将你的账号角色调整为「" + roleLabel + "」，请重新登录后生效。",
			Link:         "/login",
			RecipientIDs: in.IDs,
		}); nErr != nil {
			return nErr
		} else if pending != nil {
			notifications = append(notifications, pending)
		}
		detail := object{"ids": in.IDs, "role": in.Role}
		if in.ClassIDs != nil && (in.Role == "TA" || in.Role == "TEACHER") {
			detail["classIds"] = validClasses
		}
		return audit(tx, q.user, "permissions.assign", detail)
	})
	if err == nil {
		q.PublishPending(notifications...)
		if q.hub != nil {
			for _, id := range in.IDs {
				q.hub.DisconnectUser(id, "SESSION_KICKED")
			}
		}
	}
	return nil, err
}

func batchUsers(q *request) (any, error) {
	var in struct {
		IDs    []int64
		Action string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 1000 || !slices.Contains([]string{"active", "disabled", "delete"}, in.Action) {
		return nil, bad("无效的批量操作")
	}
	err := transaction(q.db, func(tx *sql.Tx) error {
		seen := map[int64]bool{}
		for _, id := range in.IDs {
			if seen[id] {
				return bad("账号重复")
			}
			seen[id] = true
			if err := manageable(tx, q, id); err != nil {
				return err
			}
			if err := siteAccountOnly(tx, id); err != nil {
				return err
			}
			if in.Action == "delete" {
				if err := changed(tx.Exec("DELETE FROM users WHERE id=?", id)); err != nil {
					return err
				}
				continue
			}
			if err := changed(tx.Exec("UPDATE users SET state=? WHERE id=? AND state<>'pending' AND NOT EXISTS(SELECT 1 FROM registrations WHERE uid=? AND state<>'approved')", in.Action, id, id)); err != nil {
				return err
			}
			if in.Action == "disabled" {
				if _, err := tx.Exec("DELETE FROM class_staff WHERE uid=?", id); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("DELETE FROM sessions WHERE uid=?", id); err != nil {
				return err
			}
		}
		return audit(tx, q.user, "users."+in.Action, in.IDs)
	})
	if err == nil && q.hub != nil {
		for _, id := range in.IDs {
			q.hub.DisconnectUser(id, "SESSION_KICKED")
		}
	}
	return nil, err
}

func userAdminRoutes(add registrar) {
	organizationAdminRoutes(add)
	add("POST /api/admin/users/batch", admin, batchUsers)
	add("PUT /api/admin/permissions", admin, assignRoles)
	add("GET /api/classes", guest, catalog)
	add("GET /api/classes/{id}/staff", student, classStaff)
	add("PUT /api/admin/classes/{id}/staff", admin, saveClassStaff)
	add("PUT /api/admin/classes", admin, saveGroups)
	add("PUT /api/admin/colleges/{id}/name", admin, renameCollege)
	add("GET /api/admin/registrations", admin, registrations)
	add("PUT /api/admin/registrations", admin, decideRegistrations)
	add("PUT /api/admin/users/{id}/ip", admin, restrictIP)
	add("POST /api/admin/users/{id}/kick-sessions", admin, kickUserSessions)
	add("POST /api/admin/users/{id}/transfer", admin, transfer)
	add("GET /api/admin/import/{kind}", admin, templateWorkbook)
	add("POST /api/admin/import/{kind}", admin, importWorkbook)
}
