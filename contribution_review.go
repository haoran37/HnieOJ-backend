package main

import (
	"database/sql"
	"strings"
)

// id identifies a recognition's original event, never a mutable point balance.
func reviewContribution(q *request) (any, error) {
	var in struct {
		Invalid  *bool
		Revision *int64
		Reason   string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Invalid == nil || in.Revision == nil || in.Reason == "" || len(in.Reason) > 1500 {
		return nil, bad("请填写复核结论、版本和理由")
	}
	err := transaction(q.db, func(tx *sql.Tx) error {
		var uid, reader, post, revision int64
		var invalid bool
		if err := tx.QueryRow("SELECT uid,reader,post,revision,invalid FROM contribution_recognition WHERE first_event=? AND day IS NOT NULL", q.id()).Scan(&uid, &reader, &post, &revision, &invalid); err != nil {
			return err
		}
		if q.user.ID == uid || q.user.ID == reader {
			return denied
		}
		if revision != *in.Revision || invalid == *in.Invalid {
			return problemError{409, "复核记录已变更或结论相同"}
		}
		if err := changed(tx.Exec("UPDATE contribution_recognition SET revision=revision+1,invalid=? WHERE first_event=? AND revision=?", *in.Invalid, q.id(), revision)); err != nil {
			return err
		}
		kind := "restore"
		if *in.Invalid {
			kind = "invalidate"
		}
		if err := changed(tx.Exec(`INSERT INTO contribution_event(kind,reader,uid,post,root,problem,before_vote,after_vote,visible,actor,reason,revision)
 SELECT ?,e.reader,e.uid,e.post,e.root,e.problem,coalesce(v.direction,0),coalesce(v.direction,0),coalesce(c.visible,0),?,?,?
 FROM contribution_event e LEFT JOIN contribution_chain c ON c.post=e.post
 LEFT JOIN votes v ON v.post=e.post AND v.uid=e.reader WHERE e.id=?`, kind, q.user.ID, in.Reason, revision+1, q.id())); err != nil {
			return err
		}
		return audit(tx, q.user, "contribution."+kind, object{"event": q.id(), "post": post, "reason": in.Reason, "revision": revision + 1})
	})
	return object{"revision": *in.Revision + 1}, err
}
