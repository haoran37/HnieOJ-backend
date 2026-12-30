package main

import (
	"database/sql"
	"slices"
	"strings"
	"time"
)

func noticeRoutes(add registrar) {
	add("POST /api/admin/notices", admin, sendNotice)
	add("GET /api/me/notices", student, inboxNotices)
	add("GET /api/me/notices/unread", student, func(q *request) (any, error) {
		unread, err := q.unreadNoticeCount(q.user.ID)
		return object{"unread": unread}, err
	})
	add("PUT /api/me/notices/read-all", student, func(q *request) (any, error) {
		return nil, markInboxRead(q, 0)
	})
	add("PUT /api/me/notices/{id}/read", student, func(q *request) (any, error) {
		if q.id() <= 0 {
			return nil, missing
		}
		return nil, markInboxRead(q, q.id())
	})
}

func (q *request) unreadNoticeCount(uid int64) (int, error) {
	var unread int
	err := q.rdb().QueryRow("SELECT count(*) FROM posts p WHERE "+inboxVisibilitySQL+" AND NOT "+noticeReadSQL, uid, uid, uid).Scan(&unread)
	return unread, err
}

const inboxVisibilitySQL = "p.kind='notice' AND p.published AND " + noticeRecipientSQL
const noticeReadSQL = "EXISTS(SELECT 1 FROM notice_reads WHERE post=p.id AND uid=?)"

func inboxNotices(q *request) (any, error) {
	uid := q.user.ID
	args := []any{uid, uid, false, uid, uid, uid, false}
	stmt := postSQL + " AND p.kind='notice'"
	switch q.param("state") {
	case "read":
		stmt += " AND " + noticeReadSQL
		args = append(args, uid)
	case "unread":
		stmt += " AND NOT " + noticeReadSQL
		args = append(args, uid)
	}
	size, offset := q.page()
	return listPageRead(q, func(s scanner) (post, error) {
		p, err := scanPost(s)
		p.ReadCount = 0
		p.AckCount = 0
		return p, err
	}, stmt+" ORDER BY p.pinned DESC,p.id DESC LIMIT ? OFFSET ?", append(args, size, offset)...)
}

func markInboxRead(q *request, postID int64) error {
	uid := q.user.ID
	err := transaction(q.db, func(tx *sql.Tx) error {
		if postID != 0 {
			var exists bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM posts p WHERE "+inboxVisibilitySQL+" AND p.id=?)",
				uid, uid, postID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return missing
			}
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO notice_reads(post,uid,read_at) "+
			"SELECT p.id,?,unixepoch() FROM posts p WHERE "+inboxVisibilitySQL+" AND (?=0 OR p.id=?) AND NOT "+noticeReadSQL,
			uid, uid, uid, postID, postID, uid)
		return err
	})
	if err != nil {
		return err
	}
	if q.hub != nil && q.hub.HasClient(uid) {
		if unread, uErr := q.unreadNoticeCount(uid); uErr == nil {
			q.hub.BroadcastUnread(uid, unread)
		}
	}
	return nil
}

func sendNotice(q *request) (any, error) {
	var in struct {
		Title, Body, Category, Link, CollegeID string
		Recipients                             []int64
		Roles, CollegeIDs, Grades, ClassIDs    []string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
	if in.Title == "" || len(in.Title) > 240 || in.Body == "" || len(in.Body) > 32768 || len(in.Category) > 40 {
		return nil, bad("请检查通知标题和内容")
	}
	link, err := validateNoticeLink(in.Link)
	if err != nil {
		return nil, err
	}
	totals := len(in.Recipients) + len(in.Roles) + len(in.CollegeIDs) + len(in.Grades) + len(in.ClassIDs)
	if totals == 0 || totals > 20000 || len(in.Grades) > 0 && in.CollegeID == "" {
		return nil, bad("请检查接收范围")
	}
	for _, role := range in.Roles {
		if !slices.Contains([]string{"STUDENT", "TA", "TEACHER", "ADMIN", "ROOT"}, role) {
			return nil, bad("接收角色无效")
		}
	}
	cat := normalizeNoticeCategory(in.Category)
	now := time.Now().Unix()
	var pending *PendingNotification
	count := int64(0)
	err = transaction(q.db, func(tx *sql.Tx) error {
		r, err := tx.Exec(
			"INSERT INTO posts(kind,uid,title,body,category,link,targeted,created) VALUES('notice',?,?,?,?,?,1,?)",
			q.user.ID, in.Title, in.Body, string(cat), link, now,
		)
		if err != nil {
			return err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return err
		}
		if err := q.bindImages(tx, "posts", id, in.Body); err != nil {
			return err
		}
		recipients, err := list(tx, func(s scanner) (int64, error) {
			var uid int64
			err := s.Scan(&uid)
			return uid, err
		}, `INSERT INTO deliveries(post,uid)
   SELECT ?,u.id FROM users u LEFT JOIN account_details d ON u.id=d.uid
   LEFT JOIN class_catalog c ON c.id=json_extract(d.profile,'$.classId')
   WHERE u.state='active' AND (
    u.id IN (SELECT value FROM json_each(?)) OR u.role IN (SELECT value FROM json_each(?)) OR
    coalesce(c.college_id,json_extract(d.profile,'$.collegeId')) IN (SELECT value FROM json_each(?)) OR
    c.id IN (SELECT value FROM json_each(?)) OR (c.college_id=? AND c.grade IN (SELECT value FROM json_each(?))))
   RETURNING uid`,
			id, encode(in.Recipients), encode(in.Roles), encode(in.CollegeIDs), encode(in.ClassIDs), in.CollegeID, encode(in.Grades))
		if err != nil {
			return err
		}
		count = int64(len(recipients))
		if count == 0 {
			return bad("没有符合条件的启用账号")
		}
		pending = &PendingNotification{
			Event: NotificationEvent{
				ID:            id,
				Category:      cat,
				CategoryLabel: noticeCategoryLabel(cat),
				Title:         in.Title,
				Summary:       plainSummary(in.Body, 120),
				Link:          link,
				Created:       now,
			},
			Recipients: recipients,
		}
		return audit(tx, q.user, "notice.send", object{"id": id, "recipients": count, "category": string(cat)})
	})
	if err != nil {
		return nil, err
	}
	q.PublishPending(pending)
	var noticeID int64
	if pending != nil {
		noticeID = pending.Event.ID
	}
	return object{"count": count, "id": noticeID}, nil
}
