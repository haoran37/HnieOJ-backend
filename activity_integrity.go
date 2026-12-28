package main

import "database/sql"

func validateActivityChanges(tx *sql.Tx, id int64, next activity) error {
	var rule, scope string
	var teamSize int
	var start, end int64
	if err := tx.QueryRow("SELECT rule,scope,teamSize,start,end FROM activities WHERE id=? AND kind=?",
		id, next.Kind).Scan(&rule, &scope, &teamSize, &start, &end); err != nil {
		return err
	}
	var hasSubmissions, removedProblem bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM submissions WHERE activity=?1),
 EXISTS(SELECT 1 FROM submissions s WHERE activity=?1 AND NOT EXISTS(SELECT 1 FROM json_each(?2) WHERE value=s.problem))`,
		id, encode(next.Items)).Scan(&hasSubmissions, &removedProblem); err != nil {
		return err
	}
	if removedProblem {
		return bad("已有提交的题目不能从活动移除")
	}
	if next.Kind == "contest" {
		if hasSubmissions && (rule != next.Rule || teamSize != next.TeamSize || start != next.Start) {
			return bad("比赛已有提交，不能修改赛制、队伍人数或开始时间")
		}
		if (scope == "EXTERNAL") != (next.Scope == "EXTERNAL") || teamSize != next.TeamSize {
			var registered bool
			var largestTeam int
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM members WHERE activity=?1),
 coalesce((SELECT max(size) FROM (SELECT count(*) AS size FROM members WHERE activity=?1 AND team<>'' GROUP BY team)),0)`,
				id).Scan(&registered, &largestTeam); err != nil {
				return err
			}
			if (registered || hasSubmissions) && ((scope == "EXTERNAL") != (next.Scope == "EXTERNAL") ||
				(teamSize == 1) != (next.TeamSize == 1)) {
				return bad("比赛已有报名或提交，不能切换个人赛、团队赛或站外比赛")
			}
			if largestTeam > next.TeamSize {
				return bad("每队人数上限不能低于现有队伍人数")
			}
		}
	}
	if hasSubmissions && (start != next.Start || end != next.End) {
		var outside bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM submissions WHERE activity=?
 AND created>=? AND (?=0 OR created<?) AND (created<? OR (?<>0 AND created>=?)))`,
			id, start, end, end, next.Start, next.End, next.End).Scan(&outside); err != nil {
			return err
		}
		if outside {
			return bad("新活动时段会排除已有提交")
		}
	}
	return nil
}
