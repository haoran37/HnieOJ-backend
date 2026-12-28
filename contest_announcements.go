package main

import (
	"database/sql"
	"strings"
)

type contestAnnouncement struct {
	ID        int64  `json:"id,omitempty"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Published bool   `json:"published"`
	Created   int64  `json:"created,omitempty"`
}

func contestAnnouncementRoutes(add registrar) {
	add("GET /api/activities/{id}/announcements", guest, listContestAnnouncements)
	add("GET /api/admin/activities/{id}/announcements", teacher, listContestAnnouncements)
	add("POST /api/admin/activities/{id}/announcements", teacher, saveContestAnnouncement)
	add("PUT /api/admin/activities/{id}/announcements/{notice}", teacher, saveContestAnnouncement)
	add("DELETE /api/admin/activities/{id}/announcements/{notice}", teacher, func(q *request) (any, error) {
		return nil, changed(q.db.Exec("DELETE FROM contest_announcements WHERE activity=? AND id=?", q.id(), number(q.PathValue("notice"))))
	})
}

func listContestAnnouncements(q *request) (any, error) {
	contest, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	if contest.Kind != "contest" {
		return nil, missing
	}
	manage := strings.HasPrefix(q.URL.Path, "/api/admin/")
	if !manage && (!contest.Public || (contest.Locked || contest.Restricted) && !contest.allowed(q.user)) {
		return nil, missing
	}
	size, offset := q.page()
	return listPage(q, func(s scanner) (contestAnnouncement, error) {
		var item contestAnnouncement
		err := s.Scan(&item.ID, &item.Title, &item.Body, &item.Published, &item.Created)
		return item, err
	}, "SELECT id,title,body,published,created FROM contest_announcements WHERE activity=? AND (published OR ?) ORDER BY id DESC LIMIT ? OFFSET ?", contest.ID, manage, size, offset)
}

func saveContestAnnouncement(q *request) (any, error) {
	contest, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	if contest.Kind != "contest" {
		return nil, missing
	}
	var input contestAnnouncement
	if err = q.read(&input); err != nil {
		return nil, err
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Body = strings.TrimSpace(input.Body)
	if input.Body == "" || len(input.Title) > 240 || len(input.Body) > 32768 {
		return nil, bad("请填写比赛公告正文（最多 32768 字节）")
	}
	id := number(q.PathValue("notice"))
	err = transaction(q.db, func(tx *sql.Tx) error {
		if q.Method == "POST" {
			if err := tx.QueryRow("INSERT INTO contest_announcements(activity,title,body,published) VALUES(?,?,?,?) RETURNING id", contest.ID, input.Title, input.Body, input.Published).Scan(&id); err != nil {
				return err
			}
		} else if err := changed(tx.Exec("UPDATE contest_announcements SET title=?,body=?,published=? WHERE activity=? AND id=?", input.Title, input.Body, input.Published, contest.ID, id)); err != nil {
			return err
		}
		return q.bindImages(tx, "contest_announcements", id, input.Body)
	})
	return object{"id": id}, err
}
