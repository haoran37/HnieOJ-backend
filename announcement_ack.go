package main

import "database/sql"

const pendingAnnouncement = ` kind='announcement' AND parent IS NULL AND require_read AND published
 AND starts<=unixepoch() AND (ends=0 OR ends>unixepoch())
 AND NOT EXISTS(SELECT 1 FROM notice_reads WHERE post=posts.id AND uid=?)`

func announcementAckRoutes(add registrar) {
	welcomeRoutes(add)
	add("GET /api/me/announcements/required", student, func(q *request) (any, error) {
		if q.user.level() >= admin || q.contestMode > 0 {
			return []object{}, nil
		}
		return list(q.db, func(s scanner) (object, error) {
			var id int64
			var title, body string
			err := s.Scan(&id, &title, &body)
			return object{"id": id, "title": title, "body": body}, err
		}, "SELECT id,title,body FROM posts WHERE "+pendingAnnouncement+" ORDER BY starts,id LIMIT 1", q.user.ID)
	})
	add("PUT /api/me/announcements/{id}/read", student, func(q *request) (any, error) {
		return nil, transaction(q.db, func(tx *sql.Tx) error {
			var visible bool
			err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM posts WHERE id=? AND kind='announcement'
   AND require_read AND published AND starts<=unixepoch() AND (ends=0 OR ends>unixepoch()))`, q.id()).Scan(&visible)
			if err != nil {
				return err
			}
			if !visible {
				return missing
			}
			_, err = tx.Exec("INSERT OR IGNORE INTO notice_reads(post,uid,read_at) VALUES(?,?,unixepoch())", q.id(), q.user.ID)
			return err
		})
	})
}

func (q *request) requireAcknowledgement(pattern string) error {
	if q.user.ID == 0 || q.user.level() >= admin || q.contestMode > 0 {
		return nil
	}
	switch pattern {
	case "POST /api/submissions", "POST /api/posts", "POST /api/activities/{id}/join":
		var pending bool
		if err := q.requireWelcome(); err != nil {
			return err
		}
		err := q.db.QueryRow("SELECT EXISTS(SELECT 1 FROM posts WHERE "+pendingAnnouncement+")", q.user.ID).Scan(&pending)
		if err != nil {
			return err
		}
		if pending {
			return problemError{409, "请先阅读并确认站点公告"}
		}
	}
	return nil
}
