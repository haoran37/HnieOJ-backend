package main

import (
	"database/sql"
	"strconv"
	"strings"
	"time"
)

func contestAwardRoutes(add registrar) {
	add("GET /api/admin/activities/{id}/awards", admin, contestAwards)
	add("POST /api/admin/activities/{id}/awards", admin, grantContestAwards)
}

func contestAwards(q *request) (any, error) {
	v, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	if v.Kind != "contest" || v.Scope == "EXTERNAL" {
		return nil, missing
	}
	size, offset := q.page()
	return listPage(q, func(s scanner) (object, error) {
		var id, uid, created int64
		var username, name, title, body string
		err := s.Scan(&id, &uid, &username, &name, &title, &body, &created)
		return object{"id": id, "uid": uid, "username": username, "name": name, "title": title, "body": body, "created": created}, err
	}, "SELECT r.id,o.uid,u.username,u.name,r.title,r.body,r.created FROM contest_awards o JOIN requests r ON o.request=r.id JOIN users u ON o.uid=u.id WHERE o.activity=? ORDER BY r.id DESC LIMIT ? OFFSET ?", v.ID, size, offset)
}

func grantContestAwards(q *request) (any, error) {
	var in struct {
		IDs         []int64
		Title, Body string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
	if len(in.IDs) == 0 || len(in.IDs) > 1000 || in.Title == "" || len(in.Title) > 180 || len(in.Body) > 8192 {
		return nil, bad("请检查成就名称、说明与获奖成员")
	}
	created, skipped := 0, 0
	var notifications []*PendingNotification
	err := transaction(q.db, func(tx *sql.Tx) error {
		var kind, scope, contestTitle string
		var end int64
		err := tx.QueryRow("SELECT kind,scope,title,end FROM activities WHERE id=?", q.id()).Scan(&kind, &scope, &contestTitle, &end)
		if err != nil {
			return err
		}
		if kind != "contest" || scope == "EXTERNAL" {
			return missing
		}
		if end == 0 || end > time.Now().Unix() {
			return bad("比赛结束后才能授予成就")
		}
		var pending bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM submissions WHERE activity=? AND status IN ('Pending','Compiling','Running'))", q.id()).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return problemError{409, "还有待评测提交，请稍后再试"}
		}
		note := "比赛：" + contestTitle
		if in.Body != "" {
			note += "\n\n" + in.Body
		}
		seen := map[int64]bool{}
		for _, uid := range in.IDs {
			if seen[uid] {
				return bad("获奖名单包含重复用户")
			}
			seen[uid] = true
			var eligible, already bool
			if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM members m JOIN users u ON m.uid=u.id WHERE m.activity=? AND m.uid=? AND u.state='active'),
 EXISTS(SELECT 1 FROM contest_awards a WHERE a.activity=? AND a.uid=? AND a.title=?)`, q.id(), uid, q.id(), uid, in.Title).Scan(&eligible, &already); err != nil {
				return err
			}
			if !eligible {
				return bad("获奖用户必须为该比赛的有效参赛成员")
			}
			if already {
				skipped++
				continue
			}
			r, err := tx.Exec("INSERT INTO requests(uid,kind,title,body,state) VALUES(?,'award',?,?,'approved')", uid, in.Title, note)
			if err != nil {
				return err
			}
			id, err := r.LastInsertId()
			if err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO contest_awards VALUES(?,?,?,?)", q.id(), uid, in.Title, id); err != nil {
				return err
			}
			pending, nErr := q.CreateNoticeTx(tx, NoticeInput{
				SenderUID:    q.user.ID,
				Category:     NoticeActivity,
				Title:        "比赛成就授予：" + in.Title,
				Body:         "你在比赛「" + contestTitle + "」中获得了成就「" + in.Title + "」。",
				Link:         "/user/" + strconv.FormatInt(uid, 10),
				RecipientIDs: []int64{uid},
			})
			if nErr != nil {
				return nErr
			}
			notifications = append(notifications, pending)
			created++
		}
		if created == 0 {
			return nil
		}
		return audit(tx, q.user, "contest.award", object{"activity": q.id(), "title": in.Title, "users": in.IDs, "created": created})
	})
	if err == nil {
		q.PublishPending(notifications...)
	}
	return object{"created": created, "skipped": skipped}, err
}
