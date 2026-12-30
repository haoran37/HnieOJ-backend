package main

import (
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed schema.sql
var schema string

const schemaVersion = 25

func migrate(db *sql.DB) error {
	return transaction(db, func(tx *sql.Tx) error {
		var current int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
			return err
		}
		if current < 0 || current > schemaVersion {
			return fmt.Errorf("unsupported database version %d (expected at most %d)", current, schemaVersion)
		}
		if current == schemaVersion {
			return nil
		}
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='users')").Scan(&exists); err != nil {
			return err
		}
		if exists {
			return upgradeDevelopmentDB(tx, current)
		}
		if current != 0 {
			return fmt.Errorf("database v%d has no users table", current)
		}
		_, err := tx.Exec(schema)
		return err
	})
}

func audit(tx *sql.Tx, user User, action string, detail any) error {
	_, err := tx.Exec("INSERT INTO admin_audit(actor,action,detail) VALUES(?,?,?)", user.Username, action, encode(detail))
	return err
}
