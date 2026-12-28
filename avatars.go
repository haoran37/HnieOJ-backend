package main

import "database/sql"

const avatarURL = `coalesce((SELECT '/api/users/'||u.id||'/avatar?v='||revision FROM avatars WHERE uid=u.id AND u.state='active'),'')`

func avatarRoutes(add registrar) {
	add("PUT /api/me/avatar", student, putAvatar)
	add("DELETE /api/me/avatar", student, func(q *request) (any, error) {
		_, err := q.db.Exec("DELETE FROM avatars WHERE uid=?", q.user.ID)
		return nil, err
	})
	add("GET /api/users/{id}/avatar", guest, func(q *request) (any, error) {
		var file attachment
		var key string
		err := q.db.QueryRow("SELECT a.mime,i.key FROM avatars a JOIN users u ON u.id=a.uid JOIN image_files i ON i.id=-a.uid WHERE a.uid=? AND u.state='active'", q.id()).Scan(&file.mime, &key)
		if err == nil {
			q.publicImage = true
			file.data, err = q.images.Get(key)
		}
		return file, err
	})
}
func putAvatar(q *request) (any, error) {
	if err := q.limit("avatar", 6); err != nil {
		return nil, err
	}
	img, err := readUpload(q)
	if err != nil {
		return nil, err
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		if err := q.collectImages(tx); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO avatars(uid,mime,data) VALUES(?,?,x'') ON CONFLICT(uid) DO UPDATE SET mime=excluded.mime,data=x'',revision=avatars.revision+1", q.user.ID, img.mime); err != nil {
			return err
		}
		return q.recordImage(tx, -q.user.ID, img)
	})
}
