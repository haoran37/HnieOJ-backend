package main

import "database/sql"

func readActivityForEdit(q *request) (any, error) {
	var result object
	err := transaction(q.db, func(tx *sql.Tx) error {
		v, err := scanActivity(tx.QueryRow(activitySQL+"WHERE a.id=?", q.user.ID, q.id()))
		if err != nil {
			return err
		}
		if v.Kind == "contest" && !q.managesContest(v.Author) {
			return denied
		}
		if v.Kind == "homework" {
			if err := q.requireHomeworkScope(tx, v.ID, nil, false); err != nil {
				return err
			}
		}
		problems, err := list(tx, func(s scanner) (object, error) {
			var id, title, displayID, displayTitle, color string
			var difficulty int
			err := s.Scan(&id, &title, &difficulty, &displayID, &displayTitle, &color)
			return object{"id": id, "title": title, "difficulty": difficulty, "displayId": displayID,
				"displayTitle": displayTitle, "color": color}, err
		}, `SELECT p.id,p.title,p.difficulty,i.display_id,i.display_title,i.color
 FROM items i JOIN problems p ON p.id=i.problem WHERE i.activity=? ORDER BY i.position`, v.ID)
		if err != nil {
			return err
		}
		accounts, err := list(tx, scanAllowed, `SELECT u.id,u.username,u.name,u.account_type,u.contest_id,u.state,u.contest_batch FROM allowed_users a
 JOIN users u ON u.id=a.uid WHERE a.activity=? ORDER BY u.id`, v.ID)
		if err != nil {
			return err
		}
		teamUIDs := []int64{}
		for _, acc := range accounts {
			if acc["accountType"] == "team" {
				teamUIDs = append(teamUIDs, acc["uid"].(int64))
			}
		}
		if len(teamUIDs) > 0 {
			membersMap, err := loadTeamMembers(tx, teamUIDs)
			if err != nil {
				return err
			}
			for _, acc := range accounts {
				if m, ok := membersMap[acc["uid"].(int64)]; ok {
					acc["teamMembers"] = m
				}
			}
		}
		v.IPWhitelist = v.ipWhitelistRaw
		result = object{"activity": v, "problems": problems, "accounts": accounts}
		return nil
	})
	return result, err
}
