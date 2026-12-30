package main

import (
	"database/sql"
	_ "embed"
)

//go:embed migrations/026_phase1b_perf.sql
var migrationV26SQL string

func applyV26Migration(tx *sql.Tx) error {
	_, err := tx.Exec(migrationV26SQL)
	return err
}

// rebuildPracticeStats reconciles all v26 derived practice statistics tables
// directly from submissions and problems inside a single transaction.
func rebuildPracticeStats(tx *sql.Tx) error {
	stmts := []string{
		`DELETE FROM problem_practice_stats`,
		`INSERT INTO problem_practice_stats(problem, total, accepted)
		 SELECT problem, count(*), count(*) FILTER (WHERE status='Accepted')
		 FROM submissions WHERE activity IS NULL GROUP BY problem`,
		`DELETE FROM practice_user_problem_stats`,
		`INSERT INTO practice_user_problem_stats(uid, problem, total, accepted)
		 SELECT uid, problem, count(*), count(*) FILTER (WHERE status='Accepted')
		 FROM submissions WHERE activity IS NULL GROUP BY uid, problem`,
		`DELETE FROM practice_user_stats`,
		`INSERT INTO practice_user_stats(uid, solved, accepted, total, distinct_problems)
		 SELECT s.uid, count(*) FILTER (WHERE s.accepted > 0), sum(s.accepted), sum(s.total), count(*)
		 FROM practice_user_problem_stats s
		 JOIN problems p ON p.id = s.problem
		 WHERE p.public = 1
		 GROUP BY s.uid`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return nil
}
