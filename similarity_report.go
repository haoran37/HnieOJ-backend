package main

import (
	"database/sql"
	"github.com/haoran37/HnieOJ-backend/internal/similarity"
	"math"
)

func simMatches(p similarity.Pair) string {
	spans := make([]object, 0, len(p.Matches))
	for _, m := range p.Matches {
		spans = append(spans, object{"startA": m.StartA, "endA": m.EndA, "startB": m.StartB, "endB": m.EndB})
	}
	return encode(spans)
}

func simValidate(sources map[string]string, report similarity.Report) error {
	invalid := bad("配对数量、顺序或主体有误")
	n := len(sources) - len(report.Failed)
	if n < 2 || n > 100 || len(report.Pairs) != n*(n-1)/2 {
		return invalid
	}
	for token, reason := range report.Failed {
		if _, ok := sources[token]; !ok || reason == "" {
			return invalid
		}
	}
	seen := map[[2]string]bool{}
	for _, p := range report.Pairs {
		_, okA := sources[p.A]
		_, okB := sources[p.B]
		key := [2]string{p.A, p.B}
		if !okA || !okB || p.A >= p.B || seen[key] || report.Failed[p.A] != "" || report.Failed[p.B] != "" || !(p.Avg >= 0 && p.Avg <= p.Max+1e-12 && p.Max <= 1) {
			return invalid
		}
		seen[key] = true
	}
	return nil
}

func (j simJob) publish(db *sql.DB, sources map[string]string, report similarity.Report) error {
	if err := simValidate(sources, report); err != nil {
		return err
	}
	if j.pair != 0 {
		p := report.Pairs[0]
		if p.Matches == nil || p.A != j.x || p.B != j.y {
			return bad("对照信息缺失")
		}
		return transaction(db, func(tx *sql.Tx) error {
			var avg, mx float64
			if err := tx.QueryRow("SELECT avg,max FROM similarity_pairs WHERE id=? AND gid=? AND detail_state='running'", j.pair, j.gid).Scan(&avg, &mx); err != nil {
				return err
			}
			if math.Abs(avg-p.Avg) > 1e-10 || math.Abs(mx-p.Max) > 1e-10 {
				_, err := tx.Exec("UPDATE similarity_pairs SET detail_state='mismatch' WHERE id=?", j.pair)
				return err
			}
			_, err := tx.Exec("UPDATE similarity_pairs SET detail_state='ready',first=?,second=?,matches=? WHERE id=?", p.First, p.Second, simMatches(p), j.pair)
			return err
		})
	}
	// Keep imports invisible until the complete group has passed validation.
	// Yield the single SQLite connection between chunks for ordinary judging.
	for start := 0; start < len(report.Pairs); start += 100 {
		err := transaction(db, func(tx *sql.Tx) error {
			var active int
			if err := tx.QueryRow(`SELECT 1 FROM similarity_groups g JOIN similarity_runs r ON r.id=g.run
 WHERE g.id=? AND r.id=? AND r.state='running' AND g.state='running'`, j.gid, j.run).Scan(&active); err != nil {
				return err
			}
			stmt, err := tx.Prepare("INSERT INTO similarity_pairs(gid,a,b,avg,max,first,second,matches,detail_state) VALUES(?,?,?,?,?,?,?,?,?)")
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, p := range report.Pairs[start:min(start+100, len(report.Pairs))] {
				detail := "none"
				if p.Matches != nil {
					detail = "ready"
				}
				if _, err = stmt.Exec(j.gid, p.A, p.B, p.Avg, p.Max, p.First, p.Second, simMatches(p), detail); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return transaction(db, func(tx *sql.Tx) error {
		state, reason := "completed", ""
		for token, failure := range report.Failed {
			state, reason = "partial", "存在过短或解析失败的提交"
			if err := changed(tx.Exec("UPDATE similarity_samples SET failure=? WHERE gid=? AND token=?", failure, j.gid, token)); err != nil {
				return err
			}
		}
		if err := changed(tx.Exec(`UPDATE similarity_groups SET state=?,reason=?,parsed=? WHERE id=? AND state='running'
 AND run IN (SELECT id FROM similarity_runs WHERE id=? AND state='running')`, state, reason, len(sources)-len(report.Failed), j.gid, j.run)); err != nil {
			return err
		}
		return simFinish(tx, j.run)
	})
}
