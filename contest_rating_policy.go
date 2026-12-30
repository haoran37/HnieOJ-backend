package main

import (
	"database/sql"
	"strings"
	"unicode/utf8"
)

// A missing policy identifies a pre-upgrade contest. Editing such a contest
// must never make its submissions eligible, even after a date change.
func saveContestPolicy(tx *sql.Tx, actor User, id int64, v activity, creating bool, auto, enabled *bool, materials *string) error {
	var wasAuto, wasEnabled, legacy, locked bool
	var oldRule, oldMaterials, oldFamilies string
	var now, oldStart, oldEnd, lockAt int64
	err := tx.QueryRow(`SELECT unixepoch(),a.auto_similarity,a.start,a.end,a.rule,
 p.activity IS NULL,coalesce(p.enabled,0),coalesce(p.materials,''),coalesce(p.families,''),coalesce(p.locked_at,0)
 FROM activities a LEFT JOIN contest_rating_policy p ON p.activity=a.id WHERE a.id=?`, id).
		Scan(&now, &wasAuto, &oldStart, &oldEnd, &oldRule, &legacy, &wasEnabled, &oldMaterials, &oldFamilies, &lockAt)
	if err != nil {
		return err
	}
	if auto != nil && *auto != wasAuto {
		if *auto && v.Scope == "EXTERNAL" {
			return bad("站外比赛无法自动查重")
		}
		if _, err := tx.Exec("UPDATE activities SET auto_similarity=?,similarity_generation=similarity_generation+1 WHERE id=?", *auto, id); err != nil {
			return err
		}
		if err := audit(tx, actor, "contest.similarity", object{"id": id, "enabled": *auto}); err != nil {
			return err
		}
	} else if auto == nil && wasAuto && v.Scope == "EXTERNAL" {
		return bad("请先关闭站内自动查重")
	}
	rated, scope := wasEnabled, oldMaterials
	if enabled != nil {
		rated = *enabled
	}
	if materials != nil {
		scope = strings.TrimSpace(*materials)
	}
	if utf8.RuneCountInString(scope) > 500 {
		return bad("资料范围最多 500 字")
	}
	if legacy && !creating {
		if rated || scope != "" {
			return bad("旧比赛不能追溯声明个人计分")
		}
		return nil
	}
	locked = !creating && (lockAt <= now || oldStart <= now)
	if locked && (rated != wasEnabled || scope != oldMaterials) {
		return bad("开赛后不能更改个人计分声明或资料范围")
	}
	if rated && (v.TeamSize != 1 || v.Scope == "EXTERNAL" || scope == "") {
		return bad("计分须为站内个人赛，且须声明允许资料范围")
	}
	if rated && !locked && v.Start <= now {
		return bad("须在比赛开始前声明计分")
	}
	if locked && rated {
		var same bool
		if err := tx.QueryRow(`SELECT (SELECT count(*) FROM items WHERE activity=?1)=json_array_length(?2)
 AND NOT EXISTS(SELECT problem FROM items WHERE activity=?1 EXCEPT SELECT value FROM json_each(?2))`, id, encode(v.Items)).Scan(&same); err != nil {
			return err
		}
		if !same || v.Rule != oldRule || v.Start != oldStart || (oldEnd <= now && v.End != oldEnd) {
			return bad("计分赛已锁定，不能更改赛制、开赛时间、已结束赛期或题目")
		}
	}
	if !locked {
		lockAt = v.Start
	}
	families := oldFamilies
	if !locked || !rated {
		var count int
		err = tx.QueryRow(`SELECT json_group_object(j.value,coalesce(f.family,j.value) ORDER BY j.value),
 count(DISTINCT coalesce(f.family,j.value)) FROM json_each(?) j LEFT JOIN problem_family f ON f.problem=j.value`, encode(v.Items)).Scan(&families, &count)
		if err != nil {
			return err
		}
		if rated && count < 2 {
			return bad("计分比赛至少需要两个独立题族")
		}
	}
	_, err = tx.Exec(`INSERT INTO contest_rating_policy(activity,enabled,materials,locked_at,contest_rule,personal,families)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(activity) DO UPDATE SET enabled=excluded.enabled,materials=excluded.materials,
 locked_at=excluded.locked_at,contest_rule=excluded.contest_rule,personal=excluded.personal,families=excluded.families`,
		id, rated, scope, lockAt, v.Rule, v.TeamSize == 1 && v.Scope != "EXTERNAL", families)
	if err != nil {
		return err
	}
	if !creating && oldEnd != v.End && (oldEnd <= now || v.End <= now) {
		if err := markContestRating(tx, id); err != nil {
			return err
		}
	}
	if creating || wasEnabled != rated || oldMaterials != scope || oldEnd != v.End || oldStart != v.Start || oldRule != v.Rule || families != oldFamilies {
		return audit(tx, actor, "contest.rating.policy", object{"id": id, "enabled": rated, "materials": scope, "start": v.Start, "end": v.End, "rule": v.Rule, "families": families})
	}
	return nil
}

func markContestRating(tx *sql.Tx, id int64) error {
	_, err := tx.Exec("INSERT INTO score_event(kind,activity) VALUES('contest',?)", id)
	return err
}

// Site administrators record verified one-to-one ownership. No matching on
// display name, class or account number. A correction requires a new preview.
func bindContestRating(q *request) (any, error) {
	var in struct {
		Account, Person int64
		Reason          string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Account <= 0 || in.Person < 0 || in.Reason == "" || len(in.Reason) > 1500 {
		return nil, bad("请填写专号、本人 UID 和核实依据")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		id := q.id()
		if err := q.requireContestManager(tx, id); err != nil {
			return err
		}
		if q.user.ID == in.Person || q.user.ID == in.Account {
			return denied
		}
		var valid bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users u JOIN contest_rating_policy p ON p.activity=u.contest_id
 WHERE u.id=?1 AND p.activity=?2 AND p.personal AND u.account_type='personal' AND u.role='STUDENT')
 AND (?3=0 OR (EXISTS(SELECT 1 FROM users WHERE id=?3 AND account_type='personal' AND contest_id=0 AND role IN ('STUDENT','TA','TEACHER'))
 AND NOT EXISTS(SELECT 1 FROM contest_rating_binding WHERE activity=?2 AND account<>?1 AND person=?3)))`, in.Account, id, in.Person).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return bad("专号或个人身份无效，或已有其他绑定")
		}
		if _, err := tx.Exec("DELETE FROM contest_rating_binding WHERE activity=? AND account=?", id, in.Account); err != nil {
			return err
		}
		if in.Person != 0 {
			if _, err := tx.Exec("INSERT INTO contest_rating_binding(activity,account,person) VALUES(?,?,?)", id, in.Account, in.Person); err != nil {
				return err
			}
		}
		if err := markContestRating(tx, id); err != nil {
			return err
		}
		return audit(tx, q.user, "contest.rating.binding", object{"id": id, "account": in.Account, "person": in.Person, "reason": in.Reason})
	})
}
