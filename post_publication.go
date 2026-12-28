package main

import "database/sql"

func editorialPost(kind string) bool {
	return kind == "announcement"
}

func updatePostPublication(q *request) (any, error) {
	var in struct{ Published *bool }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if in.Published == nil {
		return nil, bad("请选择发布状态")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var kind string
		var published bool
		if err := tx.QueryRow("SELECT kind,published FROM posts WHERE id=? AND kind='announcement'", q.id()).Scan(&kind, &published); err != nil {
			return err
		}
		if published == *in.Published {
			return nil
		}
		if err := changed(tx.Exec("UPDATE posts SET published=?,modified=unixepoch() WHERE id=?", *in.Published, q.id())); err != nil {
			return err
		}
		return audit(tx, q.user, kind+".publication", object{"id": q.id(), "published": *in.Published})
	})
}
