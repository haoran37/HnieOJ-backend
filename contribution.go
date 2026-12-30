package main

import "database/sql"

// One book per author and Beijing calendar month. Replay in first-event
// order, including withdrawn votes. Only current validity can change.
type contributionBook struct {
	used map[int64]int
	days map[recognitionDay]recognitionCount
}

type recognitionDay struct {
	reader int64
	date   string
}

type recognitionCount struct {
	reserved, active int
}

func (b *contributionBook) add(key recognitionDay, active bool) {
	if b.used == nil {
		b.used = make(map[int64]int)
		b.days = make(map[recognitionDay]recognitionCount)
	}
	d := b.days[key]
	if d.reserved < 2 && b.used[key.reader] < 3 {
		d.reserved++
		b.used[key.reader]++
	}
	if active {
		d.active++
	}
	b.days[key] = d
}

func (b *contributionBook) scores() map[string]int {
	scores := make(map[string]int)
	for key, d := range b.days {
		scores[key.date] = min(20, scores[key.date]+min(d.active, d.reserved))
	}
	return scores
}

// The caller owns the release pointer and the transaction. A dirty month is
// replayed from its first events, never from the current count of votes.
func publishContribution(tx *sql.Tx, release int64, authors map[int64]bool) error {
	full := authors == nil || authors[0]
	if full {
		authors = make(map[int64]bool)
		rows, err := tx.Query("SELECT uid FROM contribution_recognition UNION SELECT uid FROM contribution_legacy UNION SELECT uid FROM contribution_total")
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			authors[id] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for uid := range authors {
		query := "SELECT month FROM contribution_dirty WHERE uid=? AND month<>''"
		if full {
			query = "SELECT DISTINCT month FROM contribution_recognition WHERE uid=?1 AND month IS NOT NULL UNION SELECT month FROM contribution_month WHERE uid=?1"
		}
		months, err := list(tx, func(s scanner) (string, error) {
			var m string
			err := s.Scan(&m)
			return m, err
		}, query, uid)
		if err != nil {
			return err
		}
		for _, m := range months {
			if err := publishContributionMonth(tx, release, uid, m); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO contribution_total(uid,points,legacy,likes)
 SELECT ?1,
   (SELECT coalesce(sum(points),0) FROM contribution_month WHERE uid=?1),
   (SELECT coalesce(sum(l.direction),0) FROM contribution_legacy l JOIN contribution_chain c ON c.post=l.post
     WHERE l.uid=?1 AND c.visible),
   (SELECT coalesce(sum(active),0) FROM contribution_day WHERE uid=?1) +
   (SELECT count(*) FROM contribution_recognition r JOIN contribution_chain c ON c.post=r.post
    JOIN votes v ON v.post=r.post AND v.uid=r.reader
    WHERE r.uid=?1 AND r.day IS NULL AND r.reader<>r.uid AND v.direction=1 AND c.visible AND NOT r.invalid)
 ON CONFLICT(uid) DO UPDATE SET points=excluded.points,legacy=excluded.legacy,likes=excluded.likes`, uid)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO contribution_history(uid,release,points,legacy,likes,watermark)
 SELECT uid,?2,points,legacy,likes,(SELECT coalesce(max(id),0) FROM contribution_event WHERE uid=?1)
 FROM contribution_total WHERE uid=?1 ON CONFLICT(uid,release) DO NOTHING`, uid, release); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM contribution_dirty WHERE uid=?", uid); err != nil {
			return err
		}
	}
	return nil
}

func publishContributionMonth(tx *sql.Tx, release, uid int64, month string) error {
	rows, err := tx.Query(`SELECT r.reader,r.day,coalesce(v.direction=1 AND c.visible AND NOT r.invalid,0)
 FROM contribution_recognition r LEFT JOIN contribution_chain c ON c.post=r.post
 LEFT JOIN votes v ON v.post=r.post AND v.uid=r.reader
 WHERE r.uid=? AND r.month=? ORDER BY r.first_event`, uid, month)
	if err != nil {
		return err
	}
	defer rows.Close()
	var b contributionBook
	for rows.Next() {
		var k recognitionDay
		var active bool
		if err := rows.Scan(&k.reader, &k.date, &active); err != nil {
			return err
		}
		b.add(k, active)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, table := range []string{"contribution_day", "contribution_author_day"} {
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE uid=? AND day BETWEEN ? AND ?", uid, month+"-01", month+"-31"); err != nil {
			return err
		}
	}
	for k, d := range b.days {
		if _, err = tx.Exec("INSERT INTO contribution_day VALUES(?,?,?,?,?)", uid, k.date, k.reader, d.reserved, d.active); err != nil {
			return err
		}
	}
	points := 0
	for day, n := range b.scores() {
		points += n
		if _, err = tx.Exec("INSERT INTO contribution_author_day VALUES(?,?,?)", uid, day, n); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO contribution_month VALUES(?,?,?) ON CONFLICT(uid,month) DO UPDATE SET points=excluded.points", uid, month, points); err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO contribution_month_history VALUES(?,?,?,?) ON CONFLICT DO NOTHING", uid, month, release, points)
	return err
}
