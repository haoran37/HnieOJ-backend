package main

import (
	"database/sql"
	"encoding/json"
	"time"
)

func (a *app) contestModeID(c config) (int64, error) {
	if !c.ContestMode || c.ContestID <= 0 {
		return 0, nil
	}
	var active bool
	err := a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM activities WHERE id=? AND kind='contest'
 AND scope<>'EXTERNAL' AND public)`, c.ContestID).Scan(&active)
	if err != nil || !active {
		return 0, err
	}
	return c.ContestID, nil
}

func (q *request) canPreviewContest() bool {
	return q.user.level() >= admin || (q.user.level() >= teacher && q.contestMode == 0)
}

func (q *request) contestModeAccess(pattern string, id int64) error {
	if id == 0 || q.user.level() >= admin {
		return nil
	}
	// Always-allowed baseline endpoints for bootstrap, clock sync, and login/logout.
	switch pattern {
	case "GET /api/config", "GET /api/health", "GET /api/system/time", "GET /api/system/contest-mode",
		"POST /api/auth/login", "POST /api/auth/logout", "POST /api/auth/activity", "GET /api/me":
		return nil
	case "PUT /api/me", "GET /api/classes":
		if q.user.ID > 0 && q.user.ResetRequired {
			return nil
		}
		return problemError{status: 403, msg: "比赛模式下仅开放指定比赛及相关功能"}
	case "GET /api/users/{id}", "GET /api/users/{id}/avatar":
		if q.user.ID > 0 && q.id() == q.user.ID {
			return nil
		}
		return problemError{status: 403, msg: "比赛模式下仅开放指定比赛及相关功能"}
	}

	var accessMode, whitelistRaw string
	var start, end int64
	var ipRestricted, rankPrivate bool
	if err := q.db.QueryRow(
		"SELECT access_mode,start,end,ip_restricted,ip_whitelist,rank_private FROM activities WHERE id=? AND public AND scope<>'EXTERNAL' AND kind='contest'",
		id,
	).Scan(&accessMode, &start, &end, &ipRestricted, &whitelistRaw, &rankPrivate); err != nil {
		return err
	}
	now := time.Now().Unix()
	started := now >= start
	ended := end > 0 && now >= end

	// Public scoreboard is accessible once started (both running & ended) for guests and logged-in users.
	if pattern == "GET /api/activities/{id}/scoreboard" {
		if q.id() != id {
			return denied
		}
		if !started || rankPrivate {
			return problemError{status: 403, msg: "榜单暂未开放"}
		}
		return nil
	}

	if ended {
		return problemError{status: 403, msg: "比赛已结束，当前仅开放榜单查看"}
	}

	if q.user.ID > 0 {
		if accessMode == "private" {
			var eligible bool
			if err := q.db.QueryRow("SELECT EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=?)", id, q.user.ID).Scan(&eligible); err != nil {
				return err
			}
			if !eligible {
				return problemError{status: 403, msg: "当前处于私有比赛模式，你的账号不在参赛白名单内"}
			}
		}
		if ipRestricted {
			var rules []string
			if err := json.Unmarshal([]byte(whitelistRaw), &rules); err != nil {
				return err
			}
			if !matchIPRules(clientAddr(q), rules) {
				return problemError{status: 403, msg: "当前 IP 不在本场比赛允许访问范围内"}
			}
		}
	}

	sameActivity := func() error {
		if q.id() != id {
			return denied
		}
		return nil
	}

	if !started {
		if pattern == "GET /api/activities/{id}" || pattern == "GET /api/activities/{id}/announcements" {
			return sameActivity()
		}
		return problemError{status: 403, msg: "比赛尚未开始，请等待开赛"}
	}

	switch pattern {
	case "GET /api/activities/{id}", "GET /api/activities/{id}/announcements",
		"POST /api/activities/{id}/join", "GET /api/activities/{id}/scoreboard/{format}":
		return sameActivity()
	case "GET /api/problems/{id}", "GET /api/submissions":
		if number(q.param("activity")) == id {
			return nil
		}
	case "POST /api/submissions":
		// 提交处理器在读取 JSON 后验证比赛编号。
		return nil
	case "GET /api/submissions/{id}":
		var activityID int64
		err := q.db.QueryRow("SELECT coalesce(activity,0) FROM submissions WHERE id=?", q.id()).Scan(&activityID)
		if err == sql.ErrNoRows {
			return missing
		}
		if err != nil {
			return err
		}
		if activityID == id {
			return nil
		}
	case "GET /api/resources/{id}":
		return q.authorizeImage(id)
	}
	return problemError{status: 403, msg: "比赛模式下仅开放指定比赛及相关功能"}
}

func (q *request) scopedContestAccess(pattern string, cid int64) error {
	if cid <= 0 || q.user.level() >= admin {
		return nil
	}
	switch pattern {
	case "GET /api/config", "GET /api/health", "GET /api/system/time", "GET /api/system/contest-mode",
		"POST /api/auth/login", "POST /api/auth/logout", "POST /api/auth/activity", "GET /api/me":
		return nil
	case "PUT /api/me":
		if q.user.ResetRequired && q.user.AccountType != "team" {
			return nil
		}
		return problemError{status: 403, msg: "当前为比赛专用账号，仅允许访问关联比赛"}
	case "GET /api/users/{id}", "GET /api/users/{id}/avatar":
		if q.id() == q.user.ID {
			return nil
		}
		return problemError{status: 403, msg: "当前为比赛专用账号，仅允许访问关联比赛"}
	}

	var start, end int64
	var isPublic, ipRestricted bool
	var whitelistRaw string
	err := q.db.QueryRow(
		"SELECT start,end,public,ip_restricted,ip_whitelist FROM activities WHERE id=? AND kind='contest' AND scope<>'EXTERNAL'",
		cid,
	).Scan(&start, &end, &isPublic, &ipRestricted, &whitelistRaw)
	if err != nil {
		return contestAccountExpired
	}
	now := time.Now().Unix()
	if !isPublic || (end > 0 && now >= end) {
		return contestAccountExpired
	}
	if ipRestricted {
		var rules []string
		if err := json.Unmarshal([]byte(whitelistRaw), &rules); err != nil {
			return err
		}
		if !matchIPRules(clientAddr(q), rules) {
			return problemError{status: 403, msg: "当前 IP 不在本场比赛允许访问范围内"}
		}
	}

	sameActivity := func() error {
		if q.id() != cid {
			return problemError{status: 403, msg: "当前为比赛专用账号，仅允许访问关联比赛"}
		}
		return nil
	}

	if now < start {
		switch pattern {
		case "GET /api/activities/{id}", "GET /api/activities/{id}/announcements":
			return sameActivity()
		default:
			return problemError{status: 403, msg: "比赛尚未开始，暂仅可查看当前比赛页面"}
		}
	}

	switch pattern {
	case "GET /api/activities/{id}", "GET /api/activities/{id}/announcements",
		"GET /api/activities/{id}/scoreboard", "GET /api/activities/{id}/scoreboard/{format}":
		return sameActivity()
	case "GET /api/problems/{id}", "GET /api/submissions":
		if number(q.param("activity")) == cid {
			return nil
		}
	case "POST /api/submissions":
		return nil
	case "GET /api/submissions/{id}":
		var activityID int64
		err := q.db.QueryRow("SELECT coalesce(activity,0) FROM submissions WHERE id=?", q.id()).Scan(&activityID)
		if err == sql.ErrNoRows {
			return missing
		}
		if err != nil {
			return err
		}
		if activityID == cid {
			return nil
		}
	case "GET /api/resources/{id}":
		return q.authorizeImage(cid)
	}
	return problemError{status: 403, msg: "当前为比赛专用账号，仅允许访问关联比赛"}
}

func contestModeRoutes(add registrar) {
	add("GET /api/system/contest-mode", guest, func(q *request) (any, error) {
		if q.contestMode == 0 {
			return nil, missing
		}
		var title, source, accessMode string
		var start, end int64
		var teamSize int
		var rankPrivate, ipRestricted bool
		err := q.db.QueryRow(
			"SELECT title,source,start,end,access_mode,rank_private,teamSize,ip_restricted FROM activities WHERE id=? AND public AND kind='contest' AND scope<>'EXTERNAL'",
			q.contestMode,
		).Scan(&title, &source, &start, &end, &accessMode, &rankPrivate, &teamSize, &ipRestricted)
		return object{
			"id":           q.contestMode,
			"title":        title,
			"source":       source,
			"start":        start,
			"end":          end,
			"accessMode":   accessMode,
			"rankPrivate":  rankPrivate,
			"teamSize":     teamSize,
			"ipRestricted": ipRestricted,
			"serverTime":   time.Now().Unix(),
		}, err
	})
	add("GET /api/admin/contest-mode/check", admin, func(q *request) (any, error) {
		cid := number(q.param("id"))
		id, err := q.contestModeID(config{ContestMode: true, ContestID: cid})
		if err != nil {
			return nil, err
		}
		if id == 0 {
			return nil, bad("请选择已公开的站内比赛")
		}
		var title, accessMode string
		var start, end int64
		var ipRestricted bool
		var whitelistCount int
		err = q.db.QueryRow(
			"SELECT title,access_mode,start,end,ip_restricted,(SELECT count(*) FROM allowed_users WHERE activity=activities.id) FROM activities WHERE id=?",
			id,
		).Scan(&title, &accessMode, &start, &end, &ipRestricted, &whitelistCount)
		if err != nil {
			return nil, err
		}
		return object{
			"id":             id,
			"title":          title,
			"accessMode":     accessMode,
			"start":          start,
			"end":            end,
			"ended":          end > 0 && time.Now().Unix() >= end,
			"ipRestricted":   ipRestricted,
			"whitelistCount": whitelistCount,
		}, nil
	})
}
