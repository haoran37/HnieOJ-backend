package main

import (
	"database/sql"
	_ "embed"
)

//go:embed migrations/027_phase1b1_perf.sql
var migrationV27SQL string

const latestSchemaVersion = 27

func applyV27Migration(tx *sql.Tx) error {
	_, err := tx.Exec(migrationV27SQL)
	return err
}

// rebuildAllDerivedStats reconciles both v26 practice stats and v27 per-user
// total submission counts directly from submissions inside one transaction.
func rebuildAllDerivedStats(tx *sql.Tx) error {
	if err := rebuildPracticeStats(tx); err != nil {
		return err
	}
	stmts := []string{
		`DELETE FROM user_submission_stats`,
		`INSERT INTO user_submission_stats(uid, total)
		 SELECT uid, count(*) FROM submissions GROUP BY uid`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return nil
}
