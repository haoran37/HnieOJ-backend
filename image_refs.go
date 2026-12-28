package main

import (
	"database/sql"
	"fmt"
	"regexp"
)

// Only explicit local Markdown image destinations can grant read access.
// A pasted resource number must never publish another user's private upload.
var localImageURL = regexp.MustCompile(`!\[[^\]\n]*\]\(\s*<?/api/resources/([1-9][0-9]*)(?:[)>\s?#])`)

func (q *request) bindImages(tx *sql.Tx, kind string, target any, fields ...string) error {
	key := fmt.Sprint(target)
	seen := map[int64]bool{}
	for _, field := range fields {
		for _, m := range localImageURL.FindAllStringSubmatch(field, -1) {
			id := number(m[1])
			if seen[id] {
				continue
			}
			if len(seen) >= 100 {
				return bad("单篇最多引用 100 张图片")
			}
			var allowed bool
			err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM resources r WHERE id=? AND kind='image' AND
 (owner=? OR EXISTS(SELECT 1 FROM image_refs WHERE resource=r.id AND (kind=? AND target=? OR kind='problems' AND ?))))`, id, q.user.ID, kind, key, kind == "problems" && q.user.level() >= teacher).Scan(&allowed)
			if err != nil {
				return err
			}
			if !allowed {
				return bad("图片不存在或无权引用，请重新上传")
			}
			seen[id] = true
		}
	}
	if _, err := tx.Exec("DELETE FROM image_refs WHERE kind=? AND target=?", kind, key); err != nil {
		return err
	}
	for id := range seen {
		if _, err := tx.Exec("INSERT INTO image_refs VALUES(?,?,?)", id, kind, key); err != nil {
			return err
		}
	}
	return nil
}
func (q *request) bindProblemImages(tx *sql.Tx, p *problem) error {
	return q.bindImages(tx, "problems", p.ID, p.Body, p.Input, p.Output, p.Hint)
}

type imageRef struct{ kind, target string }

func (q *request) authorizeImage(scope int64) error {
	refs, err := list(q.db, func(s scanner) (imageRef, error) { var r imageRef; err := s.Scan(&r.kind, &r.target); return r, err },
		`SELECT kind,target FROM image_refs WHERE resource=? UNION ALL SELECT 'problems',problem FROM resources WHERE id=? AND kind='image' AND problem IS NOT NULL`, q.id(), q.id())
	if err != nil {
		return err
	}
	aid := number(q.param("activity"))
	if scope > 0 {
		aid = scope
	}
	var result error = missing
	for _, r := range refs {
		switch r.kind {
		case "problems":
			var pub bool
			if err = q.db.QueryRow("SELECT public FROM problems WHERE id=?", r.target).Scan(&pub); err == nil {
				err = q.canAccess(problem{ID: r.target, Public: pub}, aid, false)
				if err == nil {
					q.publicImage = pub && aid == 0 && q.contestMode == 0 && q.user.ContestID == 0
					return nil
				}
				if err == denied {
					result = denied
				}
			}
		case "welcome":
			if scope == 0 && aid == 0 && q.user.ID > 0 {
				if q.user.level() >= admin {
					return nil
				}
				if pending, e := q.pendingWelcome(); e == nil && pending && q.siteConfig().WelcomeEnabled {
					return nil
				}
			}
		case "posts":
			if scope != 0 || aid != 0 {
				continue
			}
			p, e := q.getPost(number(r.target))
			if e == nil && (!isDiscussKind(p.Kind) || q.siteConfig().DiscussEnabled || q.user.level() >= admin) {
				return nil
			}
		case "activities", "contest_announcements":
			id := number(r.target)
			published := true
			if r.kind == "contest_announcements" {
				if err = q.db.QueryRow("SELECT activity,published FROM contest_announcements WHERE id=?", id).Scan(&id, &published); err != nil {
					continue
				}
			}
			if aid != 0 && aid != id {
				continue
			}
			v, e := q.activity(id)
			if e != nil {
				continue
			}
			staff, e := q.canPreviewActivity(v)
			if e != nil {
				continue
			}
			if staff {
				return nil
			}
			if v.Public && published && v.allowed(q.user) && q.checkActivityIP(v) == nil {
				return nil
			}
		}
	}
	if scope == 0 && aid == 0 && len(refs) == 0 {
		var owner int64
		if err = q.db.QueryRow("SELECT owner FROM resources WHERE id=? AND kind='image'", q.id()).Scan(&owner); err == nil && owner == q.user.ID {
			return nil
		}
	}
	return result
}

func resource(q *request) (any, error) {
	var f attachment
	var kind, key string
	var owner int64
	err := q.db.QueryRow(`SELECT r.kind,r.owner,r.mime,r.data,coalesce(i.key,'') FROM resources r LEFT JOIN image_files i ON i.id=r.id WHERE r.id=?`, q.id()).Scan(&kind, &owner, &f.mime, &f.data, &key)
	if err != nil {
		return nil, err
	}
	if kind != "image" {
		if owner != q.user.ID && q.user.level() < admin {
			return nil, missing
		}
		return f, nil
	}
	scope := int64(0)
	if q.user.level() < admin {
		scope = max(q.contestMode, q.user.ContestID)
	}
	if err = q.authorizeImage(scope); err != nil {
		return nil, err
	}
	if key != "" {
		f.data, err = q.images.Get(key)
	}
	return f, err
}

func (q *request) saveWithImages(p *problem, stmt string, args ...any) error {
	return transaction(q.db, func(tx *sql.Tx) error {
		if err := changed(tx.Exec(stmt, args...)); err != nil {
			return err
		}
		return q.bindProblemImages(tx, p)
	})
}
