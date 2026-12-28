package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func resources(add registrar) {
	add("POST /api/me/changes", student, profileChange)
	add("PUT /api/me/changes/{id}/withdraw", student, withdrawChange)
	add("POST /api/me/evidence", student, upload)
	add("POST /api/admin/problems/{id}/images", teacher, uploadMarkdownImage)
	add("POST /api/images", student, uploadMarkdownImage)
	add("GET /api/resources/{id}", guest, resource)
	add("DELETE /api/admin/images/{id}", teacher, func(q *request) (any, error) {
		return nil, changed(q.db.Exec("DELETE FROM resources WHERE id=? AND kind='image' AND owner=? AND NOT EXISTS(SELECT 1 FROM image_refs WHERE resource=resources.id)", q.id(), q.user.ID))
	})
	add("POST /api/admin/testdata/preview", teacher, replaceCases)
	add("GET /api/admin/problems/{id}/testdata", teacher, downloadCases)
	add("PUT /api/admin/problems/{id}/testdata", teacher, replaceCases)
}

func loadChangeProfile(tx *sql.Tx, uid int64) (User, error) {
	u, err := scanUser(tx.QueryRow("SELECT "+userCols+" FROM users u WHERE id=?", uid))
	if err != nil {
		return u, err
	}
	return userDetails(tx, u, false)
}

func equalProfile(a, b User) bool {
	var aExtra, bExtra personal
	if a.Extra != nil {
		aExtra = *a.Extra
	}
	if b.Extra != nil {
		bExtra = *b.Extra
	}
	return a.Name == b.Name && a.Email == b.Email && a.College == b.College && a.Class == b.Class && aExtra == bExtra
}

func profileChange(q *request) (any, error) {
	var in struct {
		Name, Email, College, Class, Reason string
		Extra                               *personal
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" || len(in.Reason) > 500 {
		return nil, bad("请填写变更原因")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		before, err := loadChangeProfile(tx, q.user.ID)
		if err != nil {
			return err
		}
		if before.State != "active" {
			return denied
		}
		after := before
		if in.Name != "" {
			after.Name = in.Name
		}
		if in.Email != "" {
			after.Email = in.Email
		}
		if in.College != "" {
			after.College = in.College
		}
		if in.Class != "" {
			after.Class = in.Class
		}
		if in.Extra != nil {
			after.Extra = in.Extra
		} else if before.Extra != nil {
			copy := *before.Extra
			after.Extra = &copy
		}
		if after.Extra != nil {
			if err := after.Extra.validate(); err != nil {
				return err
			}
			if err := resolveClass(tx, after.Extra, &after); err != nil {
				return err
			}
		}
		if err := after.valid(); err != nil {
			return err
		}
		if equalProfile(before, after) {
			return bad("资料没有变化")
		}
		var pending bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM requests WHERE uid=? AND kind='class' AND state='pending')", before.ID).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return bad("已存在待审核的修改申请")
		}
		r, err := tx.Exec("INSERT INTO requests(uid,kind,title,body) VALUES(?,'class',?,?)", before.ID, after.Class, after.College)
		if err != nil {
			return err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO profile_changes VALUES(?,?,?,?)", id, encode(before), encode(after), in.Reason)
		return err
	})
}

func approveChange(tx *sql.Tx, id, uid int64) error {
	var previous, proposed string
	if err := tx.QueryRow("SELECT previous,proposed FROM profile_changes WHERE request=?", id).Scan(&previous, &proposed); err != nil {
		return err
	}
	var before, after User
	if err := json.Unmarshal([]byte(previous), &before); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(proposed), &after); err != nil {
		return err
	}
	current, err := loadChangeProfile(tx, uid)
	if err != nil {
		return err
	}
	if !equalProfile(current, before) {
		return problemError{409, "账号资料在提交后已变更，请打回该申请并告知申请人重新提交"}
	}
	if after.Extra != nil {
		if err := resolveClass(tx, after.Extra, &after); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE users SET name=?,email=?,college=?,class=? WHERE id=?", after.Name, after.Email, after.College, after.Class, uid); err != nil {
		return err
	}
	if after.Extra != nil {
		_, err := tx.Exec("INSERT INTO account_details(uid,profile) VALUES(?,?) ON CONFLICT(uid) DO UPDATE SET profile=excluded.profile", uid, encode(after.Extra))
		return err
	}
	return nil
}

func withdrawChange(q *request) (any, error) {
	return nil, changed(q.db.Exec("UPDATE requests SET state='withdrawn' WHERE id=? AND uid=? AND kind='class' AND state='pending'", q.id(), q.user.ID))
}

func upload(q *request) (any, error) {
	kind, pid := "evidence", q.PathValue("id")
	if pid != "" {
		kind = "image"
	}
	if err := q.limit("uploads", 10); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(q.Body, (10<<20)+1))
	if err != nil || len(data) == 0 || len(data) > 10<<20 {
		return nil, bad("文件不能超过 10 MiB")
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" && !(kind == "evidence" && mime == "application/pdf") {
		return nil, bad("文件类型不支持")
	}
	return inserted(q.db.Exec("INSERT INTO resources(owner,problem,kind,mime,data) VALUES(?,nullif(?,''),?,?,?)", q.user.ID, pid, kind, mime, data))
}
