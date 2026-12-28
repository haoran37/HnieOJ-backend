package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
)

const imageSchema = `
CREATE TABLE IF NOT EXISTS image_state(last_id INTEGER NOT NULL, collected INTEGER NOT NULL);
INSERT INTO image_state SELECT coalesce((SELECT max(id) FROM resources),0),0 WHERE NOT EXISTS(SELECT 1 FROM image_state);
CREATE TABLE IF NOT EXISTS image_files(
 id INTEGER PRIMARY KEY,key TEXT NOT NULL,width INTEGER NOT NULL,height INTEGER NOT NULL,
 original_bytes INTEGER NOT NULL,stored_bytes INTEGER NOT NULL, unused_since INTEGER NOT NULL DEFAULT(unixepoch()));
CREATE TABLE IF NOT EXISTS image_refs(
 resource INTEGER NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
 kind TEXT NOT NULL,target TEXT NOT NULL,PRIMARY KEY(kind,target,resource));
CREATE INDEX IF NOT EXISTS image_refs_by_resource ON image_refs(resource);
CREATE TRIGGER IF NOT EXISTS image_unused AFTER DELETE ON image_refs BEGIN
 UPDATE image_files SET unused_since=unixepoch() WHERE id=old.resource;
END;
CREATE TRIGGER IF NOT EXISTS image_deleted AFTER DELETE ON resources BEGIN
 DELETE FROM image_files WHERE id=old.id;
END;
CREATE TRIGGER IF NOT EXISTS avatar_deleted AFTER DELETE ON avatars BEGIN
 DELETE FROM image_files WHERE id=-old.uid;
END;
`

func (a *app) initImages(dir string) error {
	root := filepath.Join(dir, "images")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	a.images = localImages(root)
	return transaction(a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(imageSchema); err != nil {
			return err
		}
		for _, table := range []string{"problems", "posts", "activities", "contest_announcements"} {
			if _, err := tx.Exec(fmt.Sprintf("CREATE TRIGGER IF NOT EXISTS image_delete_%s AFTER DELETE ON %s BEGIN DELETE FROM image_refs WHERE kind='%s' AND target=CAST(old.id AS TEXT); END", table, table, table)); err != nil {
				return err
			}
		}
		ids, err := list(tx, func(s scanner) (int64, error) { var id int64; err := s.Scan(&id); return id, err },
			"SELECT id FROM resources WHERE kind='image' AND length(data)>0 UNION ALL SELECT -uid FROM avatars WHERE length(data)>0")
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err = a.migrateImage(tx, id); err != nil {
				return fmt.Errorf("迁移图片 %d: %w", id, err)
			}
		}
		var missingCount int
		if err = tx.QueryRow(`SELECT count(*) FROM (SELECT id FROM resources WHERE kind='image' UNION ALL SELECT -uid FROM avatars) r LEFT JOIN image_files f ON f.id=r.id WHERE f.id IS NULL`).Scan(&missingCount); err != nil {
			return err
		}
		if missingCount != 0 {
			return fmt.Errorf("缺失 %d 条图片记录", missingCount)
		}
		keys, err := list(tx, func(s scanner) (string, error) { var key string; err := s.Scan(&key); return key, err }, "SELECT DISTINCT key FROM image_files")
		if err != nil {
			return err
		}
		for _, key := range keys {
			if _, err = a.images.Get(key); err != nil {
				return err
			}
		}
		return nil
	})
}
func (a *app) migrateImage(tx *sql.Tx, id int64) error {
	var raw []byte
	var pid string
	var err error
	if id < 0 {
		err = tx.QueryRow("SELECT data FROM avatars WHERE uid=?", -id).Scan(&raw)
	} else {
		err = tx.QueryRow("SELECT data,coalesce(problem,'') FROM resources WHERE id=?", id).Scan(&raw, &pid)
	}
	if err != nil {
		return err
	}
	img, err := processImage(raw, id < 0)
	if err != nil {
		return err
	}
	if err = a.recordImage(tx, id, img); err != nil {
		return err
	}
	if id < 0 {
		_, err = tx.Exec("UPDATE avatars SET mime=?,data=x'' WHERE uid=?", img.mime, -id)
	} else {
		if pid != "" {
			if _, err = tx.Exec("INSERT OR IGNORE INTO image_refs VALUES(?,'problems',?)", id, pid); err != nil {
				return err
			}
		}
		_, err = tx.Exec("UPDATE resources SET mime=?,problem=NULL,data=x'' WHERE id=?", img.mime, id)
	}
	return err
}

// Only sweep files unreferenced before the transaction, so a rollback is safe.
func (a *app) collectImages(tx *sql.Tx) error {
	r, err := tx.Exec("UPDATE image_state SET collected=unixepoch() WHERE collected<unixepoch()-3600")
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil
	}
	live := map[string]bool{}
	rows, err := tx.Query("SELECT DISTINCT key FROM image_files")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			return err
		}
		live[key] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = a.images.Sweep(live); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM resources WHERE kind='image' AND id IN (SELECT id FROM image_files WHERE id>0 AND unused_since<unixepoch()-86400) AND NOT EXISTS(SELECT 1 FROM image_refs WHERE resource=resources.id)`)
	return err
}
