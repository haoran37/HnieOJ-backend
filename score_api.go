package main

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

func difficultyChanges(db *sql.DB) ([]difficultyChange, error) {
	return list(db, func(s scanner) (difficultyChange, error) {
		var v difficultyChange
		var raw string
		if err := s.Scan(&v.At, &raw); err != nil {
			return v, err
		}
		return v, json.Unmarshal([]byte(raw), &v.Values)
	}, "SELECT at,snapshot FROM difficulty_release ORDER BY id")
}
func scoreMonth() string { return time.Now().UTC().Add(8 * time.Hour).Format("2006-01") }

const visibleScoreStep = ` AND (h.activity=0 OR h.uid=? OR EXISTS(
 SELECT 1 FROM activities a WHERE a.id=h.activity AND a.public AND a.access_mode IN ('open','register')
 AND NOT a.restricted AND NOT a.rank_private AND a.end>0 AND a.end<=unixepoch())) `

func (a *app) scoreRoutes(add registrar) {
	add("GET /api/users/{id}/rating-history", guest, func(q *request) (any, error) {
		size, offset := q.page()
		return listPage(q, func(s scanner) (object, error) {
			var at, rev, created int64
			var reason, rule string
			var before, after *int
			err := s.Scan(&at, &rev, &created, &reason, &rule, &before, &after)
			return object{"at": at, "release": rev, "updated": created, "reason": reason, "rule": rule, "before": before, "after": after}, err
		}, `SELECT h.at,h.release,r.created,h.reason,r.rule,h.before,h.after FROM rating_history h
 JOIN rating_current c USING(uid,release) JOIN users u ON u.id=c.uid
 JOIN score_job j JOIN score_release r ON r.id=h.release
 WHERE j.enabled AND u.state='active' AND u.contest_id=0 AND h.uid=?`+visibleScoreStep+`ORDER BY h.seq DESC LIMIT ? OFFSET ?`, q.id(), q.user.ID, size, offset)
	})
	add("GET /api/admin/scores", admin, func(q *request) (any, error) {
		var current, watermark, pending, attempts, base, excluded int64
		var enabled bool
		var failure string
		err := q.db.QueryRow(`SELECT current,enabled,error,attempts,(SELECT max(id) FROM score_event),(SELECT count(*) FROM score_event WHERE id>current),
 (SELECT count(*) FROM submissions s JOIN problems p ON p.id=s.problem JOIN users u ON u.id=s.uid WHERE s.id<=opening AND s.activity IS NULL AND s.contest_uid IS NULL AND s.status='Accepted' AND p.public AND u.contest_id=0 AND u.account_type='personal'),
 (SELECT count(*) FROM submissions WHERE id<=opening AND status='Accepted') FROM score_job`).Scan(&current, &enabled, &failure, &attempts, &watermark, &pending, &base, &excluded)
		if err != nil {
			return nil, err
		}
		releases, err := list(q.db, func(s scanner) (object, error) {
			var id, at, n int64
			var reason string
			err := s.Scan(&id, &at, &n, &reason)
			return object{"id": id, "at": at, "people": n, "reason": reason}, err
		}, "SELECT id,created,people,reason FROM score_release ORDER BY id DESC LIMIT 20")
		return object{"enabled": enabled, "current": current, "error": failure, "attempts": attempts, "watermark": watermark, "pending": pending, "opening": base, "excluded": excluded - base, "releases": releases, "rule": "v1"}, err
	})
	add("POST /api/admin/scores", admin, scoreAction)
}
func scoreAction(q *request) (any, error) {
	var input struct {
		Action, Problem, Target, Reason, Evidence string
		Watermark                                 int64
	}
	if err := q.read(&input); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Reason) == "" || len(input.Reason) > 2000 {
		return nil, bad("请填写操作原因")
	}
	result := object{}
	err := transaction(q.db, func(tx *sql.Tx) error {
		var mark int64
		if err := tx.QueryRow("SELECT max(id) FROM score_event").Scan(&mark); err != nil {
			return err
		}
		if mark != input.Watermark {
			return problemError{409, "输入已变更，请刷新后重新预览"}
		}
		switch input.Action {
		case "enable", "disable":
			if input.Action == "enable" {
				var ready bool
				if err := tx.QueryRow("SELECT current=? AND error='' FROM score_job", mark).Scan(&ready); err != nil {
					return err
				}
				if !ready {
					return bad("请等待当前输入发布完成后再切换")
				}
			}
			if _, err := tx.Exec("UPDATE score_job SET enabled=?", input.Action == "enable"); err != nil {
				return err
			}
		case "retry":
			if _, err := tx.Exec("INSERT INTO score_event(kind) VALUES('rebuild')"); err != nil {
				return err
			}
		case "preview", "publish", "merge":
			var family string
			var base, grade int
			if err := tx.QueryRow("SELECT f.family,f.difficulty,p.difficulty FROM problem_family f JOIN problems p ON p.id=f.problem WHERE f.problem=?", input.Problem).Scan(&family, &base, &grade); err != nil {
				return err
			}
			if input.Action == "merge" {
				var other string
				var d int
				if err := tx.QueryRow("SELECT family,difficulty FROM problem_family WHERE problem=?", input.Target).Scan(&other, &d); err != nil {
					return err
				}
				if other == family || d != base {
					return bad("仅可合并同难度的不同题族")
				}
				var locked bool
				if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM items i JOIN contest_rating_policy c ON i.activity=c.activity JOIN problem_family f ON f.problem=i.problem WHERE f.family IN (?,?) AND c.enabled)`, family, other).Scan(&locked); err != nil {
					return err
				}
				if locked {
					return bad("题族已用于声明计分的比赛")
				}
				if _, err := tx.Exec("UPDATE problem_family SET family=? WHERE family=?", other, family); err != nil {
					return err
				}
			} else {
				if grade < 1 || grade > 5 {
					return bad("无效档位")
				}
				term := scoreMonth()[:4] + "-1"
				if scoreMonth()[5:] >= "07" {
					term = scoreMonth()[:4] + "-2"
				}
				var count int
				if err := tx.QueryRow(`SELECT count(*) FROM difficulty_release,json_each(snapshot) j WHERE term=? AND j.key=?`, term, family).Scan(&count); err != nil {
					return err
				}
				if count != 0 {
					return bad("本学期已发布过该题族")
				}
				var old int
				if err := tx.QueryRow(`SELECT coalesce((SELECT j.value FROM difficulty_release d,json_each(d.snapshot) j WHERE j.key=? ORDER BY d.id DESC LIMIT 1),?)`, family, base).Scan(&old); err != nil {
					return err
				}
				next := max(600, min(2800, old+max(-30, min(30, []int{0, 800, 1200, 1600, 2000, 2600}[grade]-old))))
				result = object{"before": old, "after": next, "term": term, "family": family}
				if input.Action == "preview" {
					return nil
				}
				var used bool
				if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM difficulty_release WHERE evidence=?)", strings.TrimSpace(input.Evidence)).Scan(&used); err != nil {
					return err
				}
				if used || strings.TrimSpace(input.Evidence) == "" || next == old {
					return bad("需要唯一证据且档位应发生变化")
				}
				if _, err := tx.Exec("INSERT INTO difficulty_release(actor,term,evidence,reason,snapshot) VALUES(?,?,?,?,?)", q.user.ID, term, strings.TrimSpace(input.Evidence), input.Reason, encode(map[string]int{family: next})); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("INSERT INTO score_event(kind,facts) VALUES('difficulty',?)", encode(input)); err != nil {
				return err
			}
		default:
			return bad("未知操作")
		}
		return audit(tx, q.user, "scores."+input.Action, input)
	})
	return result, err
}

func scoreProfile(q *request, uid int64, out object) error {
	return transaction(q.rdb(), func(tx *sql.Tx) error {
		var rev, updated int64
		var rating, peak, confirmed *int
		var contribution, month, legacy, likes, practice, hold, contests, families int
		var enabled bool
		err := tx.QueryRow(`SELECT j.enabled,j.current,coalesce(r.created,0),s.points,cast(nullif(s.peak,0) AS INTEGER),
 CASE WHEN s.contests>0 THEN cast(s.confirmed AS INTEGER) END,cast(coalesce(s.practice,0) AS INTEGER),cast(coalesce(s.hold,0) AS INTEGER),
 coalesce(s.contests,0),coalesce(s.families,0),coalesce(t.points,0),coalesce(t.legacy,0),coalesce(t.likes,0),coalesce(m.points,0)
 FROM score_job j LEFT JOIN score_release r ON r.id=j.current LEFT JOIN rating_current c ON c.uid=?1
 LEFT JOIN rating_state s ON s.uid=c.uid AND s.release=c.release LEFT JOIN contribution_total t ON t.uid=?1
 LEFT JOIN contribution_month m ON m.uid=?1 AND m.month=?2`, uid, scoreMonth()).Scan(&enabled, &rev, &updated, &rating, &peak, &confirmed, &practice, &hold, &contests, &families, &contribution, &legacy, &likes, &month)
		if err != nil {
			return err
		}
		if !enabled || rev == 0 {
			out["legacy"] = true
			return txLegacyProfile(tx, uid, out)
		}
		out["release"] = rev
		out["updated"] = updated
		out["rating"] = rating
		out["score"] = rating
		out["peak"] = peak
		out["confirmed"] = confirmed
		out["practice"] = practice
		out["hold"] = hold
		out["contests"] = contests
		out["families"] = families
		out["contribution"] = contribution
		out["monthContribution"] = month
		out["legacyVotes"] = legacy
		out["likes"] = likes
		scan := func(s scanner) (object, error) {
			var day, reason string
			var n int
			err := s.Scan(&day, &n, &reason)
			return object{"day": day, "points": n, "reason": reason}, err
		}
		out["points"], err = list(tx, scan, `SELECT date(at,'unixepoch','+8 hours'),after,reason FROM rating_history h JOIN rating_current USING(uid,release) WHERE uid=?`+visibleScoreStep+`ORDER BY seq`, uid, q.user.ID)
		if err != nil {
			return err
		}
		out["votes"], err = list(tx, scan, "SELECT day,points,'贡献' FROM contribution_author_day WHERE uid=? ORDER BY day", uid)
		return err
	})
}
func txLegacyProfile(tx *sql.Tx, uid int64, out object) error {
	var contribution, rating int
	err := tx.QueryRow(`SELECT (SELECT coalesce(sum(direction),0) `+publicVotes+` AND p.uid=?),(SELECT coalesce(sum(best),0) FROM (SELECT max(score) best FROM submissions JOIN problems p ON problem=p.id WHERE uid=? AND p.public AND activity IS NULL GROUP BY problem))`, uid, uid).Scan(&contribution, &rating)
	out["rating"] = rating
	out["contribution"] = contribution
	out["points"] = []object{}
	out["votes"] = []object{}
	return err
}
