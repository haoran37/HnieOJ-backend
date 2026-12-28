package main

import (
	"database/sql"
	"strconv"
	"strings"
	"time"
)

type award struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Awarded int64  `json:"awarded"`
}

func scanAward(s scanner) (award, error) {
	var v award
	err := s.Scan(&v.ID, &v.Title, &v.Awarded)
	return v, err
}

const userAwardsQuery = `SELECT id,title,coalesce(nullif(awarded_at,0),created) AS date
 FROM requests WHERE uid=? AND kind='award' AND state='approved' ORDER BY date DESC,id DESC`

func grantAward(q *request) (any, error) {
	var in struct {
		Username, Title, Body string
		UID, Awarded          int64
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Username = strings.TrimSpace(in.Username)
	in.Title = strings.TrimSpace(in.Title)
	now := time.Now().Unix()
	if in.Awarded == 0 {
		in.Awarded = now
	}
	if (in.Username == "" && in.UID <= 0) || in.Title == "" || len(in.Title) > 240 ||
		len(in.Body) > 32768 || in.Awarded < 0 || in.Awarded > now {
		return nil, bad("请检查获奖账号、成就标题、说明和日期")
	}
	var pending *PendingNotification
	err := transaction(q.db, func(tx *sql.Tx) error {
		var uid int64
		if err := tx.QueryRow(`SELECT id FROM users WHERE state='active'
 AND (?1<=0 OR id=?1) AND (?2='' OR username=?2)`, in.UID, in.Username).Scan(&uid); err != nil {
			return err
		}
		if err := manageable(tx, q, uid); err != nil {
			return err
		}
		if err := changed(tx.Exec(`INSERT INTO requests(uid,kind,title,body,state,awarded_at)
 VALUES(?,'award',?,?,'approved',?)`, uid, in.Title, in.Body, in.Awarded)); err != nil {
			return err
		}
		var nErr error
		pending, nErr = q.CreateNoticeTx(tx, NoticeInput{
			SenderUID:    q.user.ID,
			Category:     NoticeActivity,
			Title:        noticeTitleWith("获得新成就：", in.Title, ""),
			Body:         "管理员已为你授予成就「" + in.Title + "」。",
			Link:         "/user/" + strconv.FormatInt(uid, 10),
			RecipientIDs: []int64{uid},
		})
		if nErr != nil {
			return nErr
		}
		return audit(tx, q.user, "award.grant", object{"uid": uid, "title": in.Title, "awarded": in.Awarded})
	})
	if err == nil {
		q.PublishPending(pending)
	}
	return nil, err
}

func revokeAward(q *request) (any, error) {
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var uid int64
		if err := tx.QueryRow("SELECT uid FROM requests WHERE id=? AND kind='award' AND state='approved'", q.id()).Scan(&uid); err != nil {
			return err
		}
		if err := manageable(tx, q, uid); err != nil {
			return err
		}
		if err := changed(tx.Exec("UPDATE requests SET state='revoked' WHERE id=?", q.id())); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM contest_awards WHERE request=?", q.id()); err != nil {
			return err
		}
		return audit(tx, q.user, "award.revoke", object{"uid": uid, "award": q.id()})
	})
}

func userAwards(q *request) (any, error) {
	size, offset := q.page()
	return listPage(q, scanAward, userAwardsQuery+" LIMIT ? OFFSET ?", q.id(), size, offset)
}
