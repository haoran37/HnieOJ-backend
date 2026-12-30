package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

type activityItem struct {
	Problem   string `json:"problem"`
	DisplayID string `json:"displayId"`
	Title     string `json:"displayTitle"`
	Color     string `json:"color"`
}

type activity struct {
	AutoSimilarityCheck bool           `json:"autoSimilarityCheck"`
	RatingEnabled       bool           `json:"ratingEnabled"`
	RatingLocked        bool           `json:"ratingLocked"`
	RatingMaterials     string         `json:"ratingMaterials"`
	TrainingOrder       int            `json:"trainingOrder"`
	ClassIDs            []string       `json:"classIds"`
	ClassNames          []string       `json:"classNames,omitempty"`
	ClassAllowed        bool           `json:"classAllowed"`
	RankPrivate         bool           `json:"rankPrivate"`
	RankName            string         `json:"rankName"`
	ItemSettings        []activityItem `json:"itemSettings,omitempty"`
	Scope               string         `json:"scope"`
	Source              string         `json:"source"`
	Tags                []string       `json:"tags"`
	Link                string         `json:"link"`
	Author              string         `json:"author"`
	Created             int64          `json:"created"`
	Restricted          bool           `json:"restricted"`
	Eligible            bool           `json:"eligible,omitempty"`
	Participants        int            `json:"participants"`
	Count               int            `json:"count"`
	Solved              int            `json:"solved"`
	Favorites           int            `json:"favorites"`
	Favorite            bool           `json:"favorite"`
	Rating              float64        `json:"rating"`
	RatingCount         int            `json:"ratingCount"`
	MyRating            float64        `json:"myRating"`
	ID                  int64          `json:"id"`
	Kind                string         `json:"kind"`
	Title               string         `json:"title"`
	Body                string         `json:"body"`
	Rule                string         `json:"rule"`
	Start               int64          `json:"start"`
	End                 int64          `json:"end"`
	Public              bool           `json:"public"`
	AccessMode          string         `json:"accessMode"`
	IPRestricted        bool           `json:"ipRestricted"`
	IPWhitelist         []string       `json:"ipWhitelist,omitempty"`
	ipWhitelistRaw      []string
	Password            string `json:"-"`
	Locked              bool   `json:"locked"`
	Class               string `json:"class"`
	TeamSize            int    `json:"teamSize"`
	legacyTeam          string
	Freeze              int64    `json:"freeze"`
	Items               []string `json:"items"`
	Joined              bool     `json:"joined"`
}

const activitySQL = `SELECT a.id,kind,title,body,rule,start,end,public,password,class,teamSize,freeze,scope,source,tags,link,author,created,restricted,a.access_mode,a.ip_restricted,a.ip_whitelist,EXISTS(SELECT 1 FROM allowed_users WHERE activity=a.id AND uid=?1),
 (SELECT json_group_array(problem ORDER BY position) FROM items WHERE activity=a.id),
 EXISTS(SELECT 1 FROM members WHERE uid=?1 AND activity=a.id), (SELECT count(*) FROM members WHERE activity=a.id),(SELECT count(*) FROM items WHERE activity=a.id),(SELECT count(DISTINCT s.problem) FROM submissions s WHERE s.activity=a.id AND s.status='Accepted' AND (coalesce(s.contest_uid,s.uid)=?1 OR (s.contest_team<>'' AND s.contest_team=(SELECT team FROM members WHERE activity=a.id AND uid=?1)))),(SELECT count(*) FROM favorites WHERE activity=a.id),EXISTS(SELECT 1 FROM favorites WHERE uid=?1 AND activity=a.id),a.rank_private,a.rank_name,a.training_order,
 (SELECT json_group_array(class_id ORDER BY class_id) FROM activity_classes WHERE activity=a.id),
 (SELECT json_group_array(c.name ORDER BY ac.class_id) FROM activity_classes ac JOIN class_catalog c ON c.id=ac.class_id WHERE ac.activity=a.id),
 EXISTS(SELECT 1 FROM activity_classes ac JOIN account_details d ON d.uid=?1 AND ac.class_id=json_extract(d.profile,'$.classId') WHERE ac.activity=a.id),
 coalesce((SELECT round(avg(score), 1) FROM activity_ratings WHERE activity=a.id), 0),
 (SELECT count(*) FROM activity_ratings WHERE activity=a.id),
 coalesce((SELECT score FROM activity_ratings WHERE activity=a.id AND uid=?1), 0),coalesce((SELECT team FROM members WHERE activity=a.id AND uid=?1),'')
 ,a.auto_similarity,coalesce(cr.enabled,0),a.kind='contest' AND (cr.activity IS NULL OR cr.locked_at<=unixepoch()),coalesce(cr.materials,'')
 FROM activities a LEFT JOIN contest_rating_policy cr ON cr.activity=a.id `

func scanActivity(s scanner) (v activity, err error) {
	var items, tags, classes, classNames, whitelist string
	err = s.Scan(&v.ID, &v.Kind, &v.Title, &v.Body, &v.Rule, &v.Start, &v.End, &v.Public, &v.Password, &v.Class, &v.TeamSize, &v.Freeze, &v.Scope, &v.Source, &tags, &v.Link, &v.Author, &v.Created, &v.Restricted, &v.AccessMode, &v.IPRestricted, &whitelist, &v.Eligible, &items, &v.Joined, &v.Participants, &v.Count, &v.Solved, &v.Favorites, &v.Favorite, &v.RankPrivate, &v.RankName, &v.TrainingOrder, &classes, &classNames, &v.ClassAllowed, &v.Rating, &v.RatingCount, &v.MyRating, &v.legacyTeam, &v.AutoSimilarityCheck, &v.RatingEnabled, &v.RatingLocked, &v.RatingMaterials)
	if err == nil {
		err = json.Unmarshal([]byte(items), &v.Items)
	}
	if err == nil {
		err = json.Unmarshal([]byte(tags), &v.Tags)
	}
	if err == nil {
		err = json.Unmarshal([]byte(classes), &v.ClassIDs)
	}
	if err == nil {
		err = json.Unmarshal([]byte(classNames), &v.ClassNames)
	}
	if err == nil && strings.TrimSpace(whitelist) != "" {
		err = json.Unmarshal([]byte(whitelist), &v.ipWhitelistRaw)
	}
	if len(v.ClassIDs) == 0 {
		v.ClassAllowed = true
	}
	v.Locked = v.Password != ""
	if v.Kind == "contest" && (v.AccessMode == "" || v.AccessMode == "open") {
		switch {
		case v.Restricted:
			v.AccessMode = "private"
		case v.Locked:
			v.AccessMode = "password"
		default:
			v.AccessMode = "register"
		}
	}
	return
}

func (q *request) activity(id int64) (activity, error) {
	v, err := scanActivity(q.db.QueryRow(activitySQL+"WHERE a.id=?", q.user.ID, id))
	if err == nil && v.Kind == "contest" && strings.HasPrefix(q.URL.Path, "/api/admin/") && !q.managesContest(v.Author) {
		return v, denied
	}
	if err == nil && v.Kind == "homework" && strings.HasPrefix(q.URL.Path, "/api/admin/") && q.user.level() == teacher {
		allowed, scopeErr := q.managesHomework(id)
		if scopeErr != nil {
			return v, scopeErr
		}
		if !allowed {
			return v, denied
		}
	}
	if err == nil && !v.Public && (q.user.level() < teacher || v.Kind == "contest" && !q.managesContest(v.Author)) {
		return v, missing
	}
	return v, err
}

func (v activity) allowed(u User) bool {
	if !v.Public || !v.ClassAllowed || (v.Class != "" && (u.Class == "" || !slices.Contains(strings.Split(v.Class, ","), u.Class))) {
		return false
	}
	if v.Kind == "contest" {
		if u.ID == 0 {
			return false
		}
		if u.ContestID > 0 && u.ContestID != v.ID {
			return false
		}
		accountType := u.AccountType
		if accountType == "" {
			accountType = "personal"
		}
		if v.TeamSize <= 1 && accountType == "team" {
			return false
		}
		if v.TeamSize > 1 && accountType != "team" && v.legacyTeam == "" {
			return false
		}
		if v.AccessMode == "private" {
			return v.Eligible
		}
		if v.AccessMode == "password" && !v.Locked {
			return false
		}
		return v.Joined
	}
	return (!v.Restricted || v.Eligible) && (!v.Locked || v.Joined)
}

func (q *request) checkActivityIP(v activity) error {
	if !v.IPRestricted || q.user.level() >= admin {
		return nil
	}
	if !matchIPRules(clientAddr(q), v.ipWhitelistRaw) {
		return problemError{status: 403, msg: "当前 IP 不在本场比赛允许访问范围内"}
	}
	return nil
}

func (q *request) canAccess(p problem, id int64, submit bool) error {
	if id == 0 {
		if p.Public || q.user.level() >= teacher {
			return nil
		}
		return missing
	}
	v, err := q.activity(id)
	if err != nil {
		return err
	}
	if !slices.Contains(v.Items, p.ID) {
		return missing
	}
	if !submit {
		staff, err := q.canPreviewActivity(v)
		if err != nil || staff {
			return err
		}
		if v.Kind == "homework" && v.Public {
			classStaff, err := q.viewsHomeworkAsStaff(v.ID)
			if err != nil || classStaff {
				return err
			}
		}
	}
	if err := q.checkActivityIP(v); err != nil {
		return err
	}
	now := time.Now().Unix()
	if !v.allowed(q.user) || now < v.Start {
		return denied
	}
	if submit && v.End > 0 && now >= v.End {
		return bad("活动已结束")
	}
	return nil
}

func activities(q *request) (any, error) {
	size, off := q.page()
	kind := q.param("kind")
	uid := number(q.param("user"))
	class := q.param("class")
	teacherID := number(q.param("teacherId"))
	if teacherID > 0 && q.user.ID == 0 {
		return nil, denied
	}
	status := q.param("status")
	if status != "" && status != "running" && status != "upcoming" && status != "ended" {
		return nil, bad("无效的状态参数")
	}
	if kind == "homework" && q.user.ID == 0 {
		return nil, problemError{status: 403, msg: "请登录后查看作业"}
	}
	now := time.Now().Unix()
	level := q.user.level()
	manage := q.param("manage") == "1"
	collegeID, grade, classID := q.param("collegeId"), q.param("grade"), q.param("classId")
	filterClasses := collegeID != "" || grade != "" || classID != "" || teacherID > 0

	args := []any{
		q.user.ID,
		level >= teacher,
		kind, kind,
		q.param("scope"), q.param("scope"),
		uid, uid, uid, q.user.ID > 0 && uid == q.user.ID, q.user.Username, q.user.Class,
		class, class,
		filterClasses, collegeID, collegeID, grade, grade, classID, classID, teacherID, teacherID,
	}
	const studentHomeworkEligible = `a.public=1
      AND (NOT a.restricted OR EXISTS(SELECT 1 FROM allowed_users WHERE activity=a.id AND uid=?1))
      AND (a.class='' OR (?<>'' AND instr(','||a.class||',',','||?||',')>0))
      AND (NOT EXISTS(SELECT 1 FROM activity_classes WHERE activity=a.id)
        OR EXISTS(SELECT 1 FROM activity_classes ac JOIN account_details d ON d.uid=?1 AND ac.class_id=json_extract(d.profile,'$.classId') WHERE ac.activity=a.id))`
	var hwClause string
	switch {
	case q.user.ID == 0:
		hwClause = "0"
	case level >= admin:
		hwClause = "1"
	case level == teacher && manage:
		hwClause = homeworkScope
		args = append(args, q.user.Username, q.user.ID)
	case level == teacher:
		hwClause = `(a.public=1 OR ` + homeworkScope + `) AND (a.author=? OR EXISTS(SELECT 1 FROM activity_classes ac JOIN class_staff cs ON cs.class_id=ac.class_id WHERE ac.activity=a.id AND cs.uid=?1))`
		args = append(args, q.user.Username, q.user.ID, q.user.Username)
	case level == assistant:
		hwClause = `a.public=1 AND (EXISTS(SELECT 1 FROM activity_classes ac JOIN class_staff cs ON cs.class_id=ac.class_id WHERE ac.activity=a.id AND cs.uid=?1) OR (` + studentHomeworkEligible + `))`
		args = append(args, q.user.Class, q.user.Class)
	default:
		hwClause = studentHomeworkEligible
		args = append(args, q.user.Class, q.user.Class)
	}
	args = append(args,
		level == teacher, manage, q.user.Username,
		q.param("q"), q.param("tag"), q.param("tag"),
		status, status, now, now, status, now, status, now,
		now, now, now, now, now, now, now,
		size, off,
	)

	filter := `WHERE (public OR ?) AND (?='' OR kind=?) AND (?='' OR scope=?)
    AND (?=0
      OR EXISTS(SELECT 1 FROM members WHERE activity=a.id AND uid=?)
      OR EXISTS(SELECT 1 FROM submissions WHERE activity=a.id AND uid=?)
      OR (?=1 AND (
          EXISTS(SELECT 1 FROM favorites WHERE activity=a.id AND uid=?1)
          OR author=?
          OR (kind='homework' AND (NOT a.restricted OR EXISTS(SELECT 1 FROM allowed_users WHERE activity=a.id AND uid=?1))
            AND (class='' OR instr(','||class||',',','||?||',')>0)
            AND (NOT EXISTS(SELECT 1 FROM activity_classes WHERE activity=a.id) OR EXISTS(SELECT 1 FROM activity_classes ac JOIN account_details d ON d.uid=?1 AND ac.class_id=json_extract(d.profile,'$.classId') WHERE ac.activity=a.id)))
      )))
    AND (?='' OR instr(','||class||',',','||?||',')>0)
    AND (NOT ? OR (a.kind='homework' AND EXISTS(
      SELECT 1 FROM class_catalog c
      WHERE (?='' OR c.college_id=?) AND (?='' OR c.grade=?) AND (?='' OR c.id=?)
        AND (EXISTS(SELECT 1 FROM activity_classes ac WHERE ac.activity=a.id AND ac.class_id=c.id)
          OR (NOT EXISTS(SELECT 1 FROM activity_classes ac WHERE ac.activity=a.id)
            AND a.class<>'' AND instr(','||a.class||',',','||c.name||',')>0))
        AND (?=0 OR EXISTS(SELECT 1 FROM class_staff s JOIN users u ON u.id=s.uid
          WHERE s.class_id=c.id AND u.id=? AND u.role='TEACHER' AND u.state='active')))))
    AND (a.kind<>'homework' OR (` + hwClause + `))
    AND (?=0 OR kind<>'contest' OR (public AND ?=0) OR author=?)
    AND instr(lower(title),lower(?))>0
    AND (?='' OR EXISTS(SELECT 1 FROM json_each(a.tags) WHERE value=? COLLATE NOCASE))
    AND (?=''
      OR (?='running' AND a.start<=? AND (a.end=0 OR a.end>?))
      OR (?='upcoming' AND a.start>?)
      OR (?='ended' AND a.end>0 AND a.end<=?))
    ORDER BY
      CASE WHEN kind='training' THEN training_order ELSE 0 END DESC,
      CASE WHEN kind='homework' THEN
        CASE
          WHEN a.start<=? AND (a.end=0 OR a.end>?) THEN 0
          WHEN a.start>? THEN 1
          ELSE 2
        END
      ELSE 0 END ASC,
      CASE
        WHEN kind='homework' AND a.start<=? AND (a.end=0 OR a.end>?) THEN
          CASE WHEN a.end=0 THEN 9223372036854775807 ELSE a.end END
        WHEN kind='homework' AND a.start>? THEN a.start
        ELSE 0
      END ASC,
      CASE WHEN kind='homework' AND a.end>0 AND a.end<=? THEN a.end ELSE 0 END DESC,
      id DESC LIMIT ? OFFSET ?`
	vs, err := listPage(q, scanActivity, activitySQL+filter, args...)
	for i := range vs {
		vs[i].Items = nil
		vs[i].Body = ""
	}
	return vs, err
}

func (q *request) canPreviewActivity(v activity) (bool, error) {
	if !q.canPreviewContest() {
		return false, nil
	}
	if v.Kind == "homework" {
		return q.managesHomework(v.ID)
	}
	if v.Kind == "contest" {
		return q.managesContest(v.Author), nil
	}
	return true, nil
}

func activityDetail(q *request) (any, error) {
	v, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	staffView, err := q.canPreviewActivity(v)
	if err != nil {
		return nil, err
	}
	if !staffView && !v.Public {
		return nil, missing
	}
	classStaffRead := false
	if !staffView && v.Kind == "homework" && v.Public {
		classStaffRead, err = q.viewsHomeworkAsStaff(v.ID)
		if err != nil {
			return nil, err
		}
	}
	myRankKey := v.rankKey(q.user.ID)
	now := time.Now().Unix()
	if !staffView && !classStaffRead && (!v.allowed(q.user) || now < v.Start) {
		v.Items = nil
		return object{"activity": v, "myRankKey": myRankKey}, nil
	}
	if !staffView {
		if err := q.checkActivityIP(v); err != nil {
			v.Items = nil
			return object{"activity": v, "myRankKey": myRankKey, "ipDenied": true}, nil
		}
	}
	cutoff := v.resultCutoff(staffView, now)
	items, err := list(q.db, func(s scanner) (object, error) {
		var id, title, displayID, color string
		var score, difficulty, difficultyRating, submitted, accepted int
		var solved bool
		var tags string
		err := s.Scan(&id, &title, &score, &difficulty, &difficultyRating, &tags, &submitted, &accepted, &solved, &displayID, &color)
		return object{"id": id, "title": title, "score": score, "difficulty": difficulty, "difficultyRating": difficultyRating, "tags": json.RawMessage(tags), "submitted": submitted, "accepted": accepted, "solved": solved, "displayId": displayID, "color": color}, err
	}, `SELECT p.id,coalesce(nullif(i.display_title,''),p.title),coalesce((SELECT max(score) FROM submissions WHERE problem=p.id AND activity=i.activity AND (coalesce(contest_uid,uid)=? OR (contest_team<>'' AND contest_team=?))),-1),p.difficulty,`+problemDifficultyRatingSQL+`,p.tags,(SELECT count(*) FROM submissions WHERE problem=p.id AND activity=i.activity AND created>=? AND created<?),(SELECT count(*) FROM submissions WHERE created>=? AND created<? AND status='Accepted' AND problem=p.id AND activity=i.activity),EXISTS(SELECT 1 FROM submissions WHERE problem=p.id AND activity=i.activity AND (coalesce(contest_uid,uid)=? OR (contest_team<>'' AND contest_team=?)) AND status='Accepted'),coalesce(nullif(i.display_id,''),p.id),i.color
 FROM items i JOIN problems p ON p.id=i.problem WHERE i.activity=? ORDER BY position`, q.user.ID, v.legacyTeam, v.Start, cutoff, v.Start, cutoff, q.user.ID, v.legacyTeam, v.ID)
	if err != nil {
		return nil, err
	}
	if staffView {
		v.ItemSettings, err = list(q.db, func(s scanner) (activityItem, error) {
			var i activityItem
			err := s.Scan(&i.Problem, &i.DisplayID, &i.Title, &i.Color)
			return i, err
		}, "SELECT problem,display_id,display_title,color FROM items WHERE activity=? ORDER BY position", v.ID)
		if err != nil {
			return nil, err
		}
	}
	if v.RankPrivate && !staffView {
		return object{"activity": v, "problems": items, "myRankKey": myRankKey}, nil
	}
	board, err := q.scoreboard(v, now, staffView)
	if err != nil {
		return nil, err
	}
	result := object{"activity": v, "problems": items, "board": board, "myRankKey": myRankKey}
	if v.Kind == "homework" && staffView {
		stats, err := q.homeworkStats(v)
		if err != nil {
			return nil, err
		}
		result["stats"] = stats
	}
	return result, nil
}

func (q *request) homeworkStats(v activity) (object, error) {
	var assigned, submitted, average int
	err := q.db.QueryRow(`WITH eligible AS (
 SELECT u.id FROM users u LEFT JOIN account_details d ON d.uid=u.id
 WHERE u.state='active' AND u.role='STUDENT' AND u.account_type='personal' AND u.contest_id=0
 AND (?='' OR instr(','||?||',',','||u.class||',')>0)
	 AND (NOT ? OR EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=u.id))
 AND (NOT EXISTS(SELECT 1 FROM activity_classes WHERE activity=?)
      OR EXISTS(SELECT 1 FROM activity_classes WHERE activity=? AND class_id=json_extract(d.profile,'$.classId')))
 ), best AS (
 SELECT s.uid,s.problem,max(s.score) AS score FROM submissions s JOIN eligible e ON e.id=s.uid
 JOIN items i ON i.activity=s.activity AND i.problem=s.problem
 WHERE s.activity=? AND s.created>=? AND (?=0 OR s.created<?) GROUP BY s.uid,s.problem
 )
 SELECT (SELECT count(*) FROM eligible),count(DISTINCT uid),coalesce(round(sum(score)*1.0/nullif(count(DISTINCT uid),0)),0) FROM best`,
		v.Class, v.Class, v.Restricted, v.ID, v.ID, v.ID, v.ID, v.Start, v.End, v.End).Scan(&assigned, &submitted, &average)
	return object{"studentCount": assigned, "submittedCount": submitted, "averageScore": average}, err
}

func saveActivity(q *request) (any, error) {
	var in struct {
		activity
		Auto            *bool                        `json:"autoSimilarityCheck"`
		Enabled         *bool                        `json:"ratingEnabled"`
		Materials       *string                      `json:"ratingMaterials"`
		Accounts        []int64                      `json:"accounts"`
		PendingAccounts []pendingContestAccountInput `json:"pendingAccounts"`
		AccountNames    []string                     `json:"accountNames"`
		Key             string                       `json:"key"`
		ClearKey        bool                         `json:"clearKey"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	v := in.activity
	if v.Kind != "contest" && ((in.Auto != nil && *in.Auto) || (in.Enabled != nil && *in.Enabled)) {
		return nil, bad("仅比赛支持赛后查重和个人竞赛计分")
	}
	if v.Scope == "" {
		if v.Kind == "contest" {
			v.Scope = "INTERNAL"
		} else {
			v.Scope = "OFFICIAL"
		}
	}
	if v.Kind == "contest" && v.Scope == "USER" {
		return nil, bad("自主创建赛暂未开放")
	}
	if !slices.Contains([]string{"INTERNAL", "OFFICIAL", "EXTERNAL", "USER"}, v.Scope) || len(v.Tags) > 30 || len(v.Link) > 1024 || len(v.Source) > 200 || len(in.Accounts) > 10000 {
		return nil, bad("请检查活动来源、标签与账号")
	}
	if v.Scope == "EXTERNAL" && (v.Kind != "contest" || (!strings.HasPrefix(v.Link, "https://") && !strings.HasPrefix(v.Link, "http://"))) {
		return nil, bad("校外比赛必须提供 http 或 https 链接")
	}
	for i, tag := range v.Tags {
		v.Tags[i] = strings.TrimSpace(tag)
		if v.Tags[i] == "" || len(v.Tags[i]) > 60 {
			return nil, bad("分类标签长度应为 1 至 60 字节")
		}
	}
	if v.Tags == nil {
		v.Tags = []string{}
	}
	if v.RankName == "" {
		v.RankName = "username"
	}
	if !slices.Contains([]string{"username", "name"}, v.RankName) || len(v.ClassIDs) > 500 || len(v.ItemSettings) > 200 || v.TrainingOrder < 0 || v.TrainingOrder > 100000 {
		return nil, bad("无效的榜单、班级或题目配置")
	}
	if len(v.ClassIDs) > 0 {
		v.Class = ""
	}
	if in.AccountNames != nil && (v.Kind != "homework" || in.Accounts != nil || len(in.AccountNames) > 2000) {
		return nil, bad("请检查作业限定名单")
	}
	if !slices.Contains([]string{"contest", "training", "homework"}, v.Kind) || !slices.Contains([]string{"ACM", "OI"}, v.Rule) || (len(v.Items) == 0 && v.Scope != "EXTERNAL") || len(v.Items) > 200 || len(v.Title) > 200 || strings.TrimSpace(v.Title) == "" || v.TeamSize < 1 || v.TeamSize > 10 || v.Freeze < 0 || v.Start < 0 || v.End < 0 {
		return nil, bad("请填写有效的活动信息和题目")
	}
	if v.Kind == "contest" && v.End == 0 || v.End > 0 && v.End <= v.Start || v.Freeze > 0 && (v.End-v.Start)/60 <= v.Freeze {
		return nil, bad("请检查活动时间与封榜时长")
	}
	id := q.id()
	if q.Method == "PUT" && id == 0 {
		return nil, missing
	}
	if v.IPRestricted {
		rules, err := validateIPRules(v.IPWhitelist, 200)
		if err != nil {
			return nil, err
		}
		if len(rules) == 0 {
			return nil, bad("启用 IP 范围限制时白名单不能为空")
		}
		v.IPWhitelist = rules
	} else if len(v.IPWhitelist) > 0 {
		rules, err := validateIPRules(v.IPWhitelist, 200)
		if err != nil {
			return nil, err
		}
		v.IPWhitelist = rules
	} else {
		v.IPWhitelist = []string{}
	}
	keepRestricted := false
	var oldKey string
	if id > 0 && v.Kind == "contest" {
		if err := q.requireContestManager(q.db, id); err != nil {
			return nil, err
		}
		if err := q.db.QueryRow("SELECT password FROM activities WHERE id=?", id).Scan(&oldKey); err != nil {
			return nil, err
		}
	}
	if v.Kind == "contest" && v.Scope != "EXTERNAL" {
		if v.AccessMode == "" {
			hasExistingKey := oldKey != ""
			switch {
			case len(in.Accounts) > 0 || v.Restricted:
				v.AccessMode = "private"
			case in.Key != "" || (hasExistingKey && !in.ClearKey):
				v.AccessMode = "password"
			default:
				v.AccessMode = "register"
			}
		}
		if !slices.Contains([]string{"register", "password", "private"}, v.AccessMode) {
			return nil, bad("参赛权限模式仅支持 register、password 或 private")
		}
		if v.TeamSize > 1 && v.AccessMode != "private" {
			return nil, bad("团队赛仅支持私有白名单模式")
		}
		switch v.AccessMode {
		case "register":
			in.Key = ""
			in.ClearKey = true
			in.Accounts = []int64{}
		case "password":
			in.Accounts = []int64{}
			hasExistingKey := oldKey != ""
			if in.Key == "" && (!hasExistingKey || in.ClearKey) {
				return nil, bad("口令报名模式必须设置报名口令")
			}
		case "private":
			in.Key = ""
			in.ClearKey = true
			keepRestricted = true
			if v.Public && len(in.Accounts) == 0 && len(in.PendingAccounts) == 0 {
				return nil, bad("发布私有白名单比赛前请至少添加一名白名单账号")
			}
			if len(in.Accounts) > 0 {
				wantType := "personal"
				if v.TeamSize > 1 {
					wantType = "team"
				}
				rows, err := q.db.Query(
					"SELECT id, username, account_type, contest_id FROM users WHERE role='STUDENT' AND id IN (SELECT value FROM json_each(?))",
					encode(in.Accounts),
				)
				if err != nil {
					return nil, err
				}
				seen := map[int64]bool{}
				for rows.Next() {
					var uid, acctCID int64
					var uname, acctType string
					if err := rows.Scan(&uid, &uname, &acctType, &acctCID); err != nil {
						rows.Close()
						return nil, err
					}
					seen[uid] = true
					if acctType != wantType {
						rows.Close()
						if wantType == "team" {
							return nil, bad("团队赛白名单仅允许添加团队账号：" + uname)
						}
						return nil, bad("个人赛白名单仅允许添加个人账号：" + uname)
					}
					if wantType == "team" && (id == 0 || acctCID != id) {
						rows.Close()
						return nil, bad("团队账号必须隶属于当前比赛：" + uname)
					}
					if wantType == "personal" && acctCID > 0 && acctCID != id {
						rows.Close()
						return nil, bad("该比赛专用账号已绑定其他比赛：" + uname)
					}
				}
				if err := rows.Close(); err != nil {
					return nil, err
				}
				for _, uid := range in.Accounts {
					if !seen[uid] {
						return nil, bad("白名单中包含不存在的账号 UID")
					}
				}
			}
		}
	} else if v.AccessMode == "" {
		v.AccessMode = "open"
	}
	var key string
	if in.Key != "" {
		key = hash(in.Key, rand.Text())
	}
	var preparedAccounts []preparedContestAccount
	pendingAccountType := "personal"
	if len(in.PendingAccounts) > 0 {
		if err := q.limit("contest-create", 10); err != nil {
			return nil, err
		}
		if id > 0 {
			return nil, bad("编辑比赛时请直接在白名单内管理账号，不支持通过 pendingAccounts 批量创建")
		}
		if v.Kind != "contest" || v.Scope == "EXTERNAL" || v.AccessMode != "private" {
			return nil, bad("仅私有白名单站内比赛支持随创建一并生成比赛账号")
		}
		if len(in.PendingAccounts) > 500 {
			return nil, bad("单次最多随比赛创建 500 个账号")
		}
		if v.TeamSize > 1 {
			pendingAccountType = "team"
		}
		var prepErr error
		preparedAccounts, prepErr = validateAndPreparePendingAccounts(q, 0, pendingAccountType, in.PendingAccounts, true)
		if prepErr != nil {
			return nil, prepErr
		}
	}
	var createdAccounts []generatedAccount
	var createdBatchTag string
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := q.Context().Err(); err != nil {
			return err
		}
		if v.Kind == "homework" {
			if err := q.requireHomeworkScope(tx, id, v.ClassIDs, true); err != nil {
				return err
			}
		}
		creating := id == 0
		if creating {
			r, err := tx.Exec("INSERT INTO activities(kind,title,body,rule,start,end,public,password,class,teamSize,freeze,author) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", v.Kind, v.Title, v.Body, v.Rule, v.Start, v.End, v.Public, key, v.Class, v.TeamSize, v.Freeze, q.user.Username)
			if err != nil {
				return err
			}
			id, err = r.LastInsertId()
			if err != nil {
				return err
			}
		} else {
			if v.Kind == "contest" {
				if err := q.requireContestManager(tx, id); err != nil {
					return err
				}
				var currentKey string
				if err := tx.QueryRow("SELECT password FROM activities WHERE id=?", id).Scan(&currentKey); err != nil {
					return err
				}
				if currentKey != oldKey {
					return problemError{409, "报名口令已变更，请刷新后重试"}
				}
				if err := guardContestChange(tx, id, v.Public && v.Scope != "EXTERNAL", false); err != nil {
					return err
				}
			}
			if err := validateActivityChanges(tx, id, v); err != nil {
				return err
			}
			if v.Kind == "contest" {
				if err := saveContestPolicy(tx, q.user, id, v, false, in.Auto, in.Enabled, in.Materials); err != nil {
					return err
				}
			}
			if err := changed(tx.Exec(`UPDATE activities SET title=?,body=?,rule=?,start=?,end=?,public=?,password=CASE WHEN ? THEN ? ELSE password END,class=?,teamSize=?,freeze=? WHERE id=? AND kind=?`, v.Title, v.Body, v.Rule, v.Start, v.End, v.Public, key != "" || in.ClearKey, key, v.Class, v.TeamSize, v.Freeze, id, v.Kind)); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM items WHERE activity=?", id); err != nil {
				return err
			}
		}
		if err := q.bindImages(tx, "activities", id, v.Body); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE activities SET scope=?,source=?,tags=?,link=?,rank_private=?,rank_name=?,training_order=?,access_mode=?,ip_restricted=?,ip_whitelist=? WHERE id=?", v.Scope, v.Source, encode(v.Tags), v.Link, v.RankPrivate, v.RankName, v.TrainingOrder, v.AccessMode, v.IPRestricted, encode(v.IPWhitelist), id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM activity_classes WHERE activity=?", id); err != nil {
			return err
		}
		for _, classID := range v.ClassIDs {
			if _, err := tx.Exec("INSERT INTO activity_classes VALUES(?,?)", id, classID); err != nil {
				return bad("目标班级不存在或重复")
			}
		}
		if v.Kind == "homework" {
			if err := saveHomeworkAccounts(tx, id, v.Class, in.Accounts, in.AccountNames); err != nil {
				return err
			}
		} else {
			if err := replaceAllowedUsers(tx, id, in.Accounts, keepRestricted); err != nil {
				return err
			}
		}
		metadata := map[string]activityItem{}
		for _, item := range v.ItemSettings {
			if _, ok := metadata[item.Problem]; ok || !slices.Contains(v.Items, item.Problem) || len(item.DisplayID) > 30 || len(item.Title) > 200 || len(item.Color) > 20 {
				return bad("请检查题目显示设置")
			}
			metadata[item.Problem] = item
		}
		labels := map[string]bool{}
		for i, p := range v.Items {
			settings := metadata[p]
			label := settings.DisplayID
			if label == "" {
				label = p
			}
			if labels[label] {
				return bad("活动题号不能重复")
			}
			labels[label] = true
			if _, err := tx.Exec("INSERT INTO items(activity,problem,position,display_id,display_title,color) VALUES(?,?,?,?,?,?)", id, p, i, settings.DisplayID, settings.Title, settings.Color); err != nil {
				return bad("题号不存在或重复：" + p)
			}
		}
		if len(preparedAccounts) > 0 {
			if err := q.recheckCreation(tx, id, pendingAccountType); err != nil {
				return err
			}
			createdBatchTag = fmt.Sprintf("contest-%d-%s", id, time.Now().Format("20060102-150405"))
			for _, item := range preparedAccounts {
				if item.batchTag != "" {
					createdBatchTag = item.batchTag
					break
				}
			}
			var createErr error
			createdAccounts, createErr = insertPreparedContestAccounts(tx, q.user, id, pendingAccountType, createdBatchTag, preparedAccounts)
			if createErr != nil {
				return createErr
			}
		}
		if v.Kind == "contest" {
			if creating {
				if err := saveContestPolicy(tx, q.user, id, v, true, in.Auto, in.Enabled, in.Materials); err != nil {
					return err
				}
			}
			if err := validateContestRoster(tx, id); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE sessions SET revoked_reason='kicked' WHERE revoked_reason='' AND uid IN (SELECT id FROM users WHERE contest_id=? AND NOT EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=users.id))", id, id); err != nil {
				return err
			}
		}
		return q.Context().Err()
	})
	if err != nil {
		return nil, err
	}
	if len(createdAccounts) > 0 {
		return object{"id": id, "batchTag": createdBatchTag, "createdAccounts": createdAccounts}, nil
	}
	return object{"id": id}, nil
}

func (v activity) joinable(class string, level int) error {
	if v.Kind == "homework" && !v.Locked || v.Scope == "EXTERNAL" || !v.Public && level < teacher {
		return missing
	}
	if !v.Public || !v.ClassAllowed || (v.Restricted && !v.Eligible) ||
		(v.Class != "" && (class == "" || !slices.Contains(strings.Split(v.Class, ","), class))) ||
		(v.End > 0 && v.End <= time.Now().Unix()) {
		return denied
	}
	return nil
}

func join(q *request) (any, error) {
	if err := q.limit("join", 12); err != nil {
		return nil, err
	}
	var in struct{ Key string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	snapshot, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	if err := snapshot.joinable(q.user.Class, q.user.level()); err != nil {
		return nil, err
	}
	if err := q.checkActivityIP(snapshot); err != nil {
		return nil, err
	}
	if snapshot.AccessMode == "password" && !snapshot.Locked {
		return nil, denied
	}
	if snapshot.Locked && !matches(in.Key, snapshot.Password) {
		return nil, bad("报名口令错误")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		if err := q.recheckParticipant(tx, q.id()); err != nil {
			return err
		}
		v, err := scanActivity(tx.QueryRow(activitySQL+"WHERE a.id=?", q.user.ID, q.id()))
		if err != nil {
			return err
		}
		var class, state, accountType string
		if err := tx.QueryRow("SELECT class,state,account_type FROM users WHERE id=?", q.user.ID).Scan(&class, &state, &accountType); err != nil {
			return err
		}
		if state != "active" {
			return denied
		}
		if err := q.checkActivityIP(v); err != nil {
			return err
		}
		if v.AccessMode == "password" && !v.Locked {
			return denied
		}
		if err := v.joinable(class, q.user.level()); err != nil {
			return err
		}
		if v.Kind == "contest" {
			if v.TeamSize <= 1 && accountType == "team" {
				return problemError{403, "本场为个人赛，请使用个人账号参赛"}
			}
			if v.TeamSize > 1 && accountType != "team" {
				return problemError{403, "本场为团队赛，请使用团队账号参赛"}
			}
		}
		if v.Password != snapshot.Password {
			return problemError{409, "活动口令已变更，请重新报名"}
		}
		_, err = tx.Exec("INSERT OR IGNORE INTO members(activity,uid,team) VALUES(?,?,'')", v.ID, q.user.ID)
		return err
	})
}

func cancelJoin(q *request) (any, error) {
	if q.contestMode > 0 && q.user.level() < admin {
		return nil, problemError{403, "比赛模式已开启，无法取消报名"}
	}
	if err := q.limit("cancel-join", 20); err != nil {
		return nil, err
	}
	err := transaction(q.db, func(tx *sql.Tx) error {
		var scope string
		var start int64
		err := tx.QueryRow(`SELECT a.scope, a.start
 FROM members m JOIN activities a ON a.id=m.activity
 WHERE m.activity=? AND m.uid=? AND a.kind='contest'`, q.id(), q.user.ID).Scan(&scope, &start)
		if err != nil {
			return err
		}
		if scope == "EXTERNAL" {
			return missing
		}
		if start <= time.Now().Unix() {
			return problemError{409, "比赛已开始，不能取消报名"}
		}
		var recorded bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM submissions WHERE activity=? AND coalesce(contest_uid,uid)=?)", q.id(), q.user.ID).Scan(&recorded); err != nil {
			return err
		}
		if recorded {
			return problemError{409, "已有提交记录，不能取消报名"}
		}
		return changed(tx.Exec("DELETE FROM members WHERE activity=? AND uid=?", q.id(), q.user.ID))
	})
	if err != nil {
		return nil, err
	}
	return object{"cancelled": true}, nil
}

func (v activity) rankKey(uid int64) string {
	if uid == 0 {
		return ""
	}
	if v.legacyTeam != "" {
		return "T" + v.legacyTeam
	}
	return "U" + strconv.FormatInt(uid, 10)
}

type standing struct {
	StudentName string           `json:"studentName,omitempty"`
	Username    string           `json:"username,omitempty"`
	Key         string           `json:"key"`
	IsTeam      bool             `json:"isTeam,omitempty"`
	Members     []string         `json:"members,omitempty"`
	Times       map[string]int64 `json:"times"`
	Wrong       map[string]int   `json:"wrong"`
	First       map[string]bool  `json:"first"`
	Solved      map[string]bool  `json:"solved"`
	Name        string           `json:"name"`
	Score       int              `json:"score"`
	Penalty     int              `json:"penalty"`
	Results     map[string]int   `json:"results"`
}

func (v activity) resultCutoff(staff bool, now int64) int64 {
	cutoff := now + 1
	if v.End > 0 {
		cutoff = min(cutoff, v.End)
	}
	if !staff && v.Freeze > 0 && now < v.End {
		cutoff = min(cutoff, v.End-60*v.Freeze)
	}
	return cutoff
}

func (q *request) scoreboard(v activity, now int64, staffView bool) ([]*standing, error) {
	cutoff := v.resultCutoff(staffView, now)
	rows, err := q.rdb().Query(`SELECT CASE WHEN s.contest_team<>'' THEN 'T'||s.contest_team ELSE 'U'||u.id END,u.id,
CASE WHEN s.contest_team<>'' THEN '队伍 · '||s.contest_team WHEN ?='name' THEN u.name ELSE u.username END,
coalesce(s.contest_team,'')<>'' OR u.account_type='team',
 u.username,u.name,s.problem,s.created,s.status,s.score
 FROM submissions s JOIN users u ON u.id=coalesce(s.contest_uid,s.uid)
 JOIN items i ON i.activity=s.activity AND i.problem=s.problem
 WHERE s.activity=? AND s.created>=? AND s.created<? AND s.status IN ('Accepted','Wrong Answer','Runtime Error','Memory Limit Exceeded','Time Limit Exceeded','Output Limit Exceeded') ORDER BY s.created,s.id`, v.RankName, v.ID, v.Start, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	first := map[string]bool{}
	table := map[string]*standing{}
	teamRowByUID := map[int64]*standing{}
	teamUIDs := []int64{}
	out := []*standing{}
	for rows.Next() {
		var key, name, username, studentName, pid, status string
		var isTeam bool
		var uid, at int64
		var score int
		if err := rows.Scan(&key, &uid, &name, &isTeam, &username, &studentName, &pid, &at, &status, &score); err != nil {
			return nil, err
		}
		row := table[key]
		if row == nil {
			row = &standing{Key: key, Name: name, IsTeam: isTeam, Results: map[string]int{}, Times: map[string]int64{}, Wrong: map[string]int{}, First: map[string]bool{}, Solved: map[string]bool{}}
			if v.Kind == "homework" && staffView {
				row.Username, row.StudentName = username, studentName
			}
			if isTeam && strings.HasPrefix(key, "U") {
				teamRowByUID[uid] = row
				teamUIDs = append(teamUIDs, uid)
			}
			table[key] = row
			out = append(out, row)
		}
		if !row.Solved[pid] {
			if status == "Accepted" {
				row.Times[pid] = max(0, at-v.Start)
				row.First[pid] = !first[pid]
				row.Solved[pid] = true
				first[pid] = true
			} else {
				row.Wrong[pid]++
			}
		}
		prev := row.Results[pid]
		if v.Rule == "OI" {
			row.Score += max(0, score-prev)
			row.Results[pid] = max(prev, score)
		} else if prev <= 0 {
			if status == "Accepted" {
				row.Score++
				row.Results[pid] = 1
				row.Penalty += int(max(0, at-v.Start)/60) - prev*20
			} else {
				row.Results[pid]--
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(teamUIDs) > 0 {
		membersMap, err := loadTeamMembers(q.db, teamUIDs)
		if err != nil {
			return nil, err
		}
		for uid, members := range membersMap {
			row := teamRowByUID[uid]
			if row == nil {
				continue
			}
			labels := make([]string, 0, len(members))
			for _, m := range members {
				if v.RankName == "name" && m.Name != "" {
					labels = append(labels, m.Name)
				} else {
					labels = append(labels, m.Username)
				}
			}
			row.Members = labels
		}
	}
	slices.SortFunc(out, func(a, b *standing) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		if a.Penalty != b.Penalty {
			return a.Penalty - b.Penalty
		}
		if compare := strings.Compare(a.Name, b.Name); compare != 0 {
			return compare
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out, nil
}

func (a *app) activityRoutes(add registrar) {
	contestAnnouncementRoutes(add)
	contestAwardRoutes(add)
	add("GET /api/activities", guest, activities)
	add("POST /api/activities/{id}/favorite", student, func(q *request) (any, error) {
		if _, err := q.activity(q.id()); err != nil {
			return nil, err
		}
		var input struct{ Favorite bool }
		if err := q.read(&input); err != nil {
			return nil, err
		}
		stmt := "DELETE FROM favorites WHERE activity=? AND uid=?"
		if input.Favorite {
			stmt = "INSERT OR IGNORE INTO favorites VALUES(?,?)"
		}
		_, err := q.db.Exec(stmt, q.id(), q.user.ID)
		return nil, err
	})
	add("POST /api/activities/{id}/rating", student, func(q *request) (any, error) {
		v, err := q.activity(q.id())
		if err != nil {
			return nil, err
		}
		if v.Kind != "training" {
			return nil, bad("仅支持对题单评分")
		}
		staffView, err := q.canPreviewActivity(v)
		if err != nil {
			return nil, err
		}
		if !staffView && !v.allowed(q.user) {
			return nil, denied
		}
		var input struct{ Rating float64 }
		if err := q.read(&input); err != nil {
			return nil, err
		}
		if input.Rating == 0 {
			if _, err := q.db.Exec("DELETE FROM activity_ratings WHERE activity=? AND uid=?", v.ID, q.user.ID); err != nil {
				return nil, err
			}
		} else {
			if math.IsNaN(input.Rating) || math.IsInf(input.Rating, 0) || input.Rating < 0.5 || input.Rating > 5 || math.Abs(input.Rating*2-math.Round(input.Rating*2)) >= 1e-9 {
				return nil, bad("评分应为 0.5 至 5 分")
			}
			if _, err := q.db.Exec(
				"INSERT INTO activity_ratings(activity,uid,score,updated) VALUES(?,?,?,unixepoch()) ON CONFLICT(activity,uid) DO UPDATE SET score=excluded.score, updated=excluded.updated",
				v.ID, q.user.ID, input.Rating,
			); err != nil {
				return nil, err
			}
		}
		var rating, myRating float64
		var ratingCount int
		err = q.db.QueryRow(
			`SELECT coalesce((SELECT round(avg(score), 1) FROM activity_ratings WHERE activity=?), 0),
			 (SELECT count(*) FROM activity_ratings WHERE activity=?),
			 coalesce((SELECT score FROM activity_ratings WHERE activity=? AND uid=?), 0)`,
			v.ID, v.ID, v.ID, q.user.ID,
		).Scan(&rating, &ratingCount, &myRating)
		if err != nil {
			return nil, err
		}
		return object{"rating": rating, "ratingCount": ratingCount, "myRating": myRating}, nil
	})
	add("GET /api/activities/{id}", guest, activityDetail)
	add("GET /api/activities/{id}/scoreboard", guest, publicScoreboard)
	add("GET /api/activities/{id}/scoreboard/{format}", guest, exportScoreboard)
	add("POST /api/activities/{id}/join", student, join)
	add("DELETE /api/activities/{id}/join", student, cancelJoin)
	add("POST /api/admin/activities", teacher, saveActivity)
	add("GET /api/admin/activities/{id}", teacher, readActivityForEdit)
	add("PUT /api/admin/activities/{id}", teacher, saveActivity)
	add("DELETE /api/admin/activities/{id}", teacher, deleteActivity)
	add("PUT /api/admin/activities/{id}/publication", teacher, updateActivityPublication)
	add("PUT /api/admin/activities/publication", teacher, updateActivityPublication)
	add("GET /api/me/classes", student, myClasses)
	add("GET /api/admin/teaching-classes", teacher, teachingClasses)
	add("GET /api/admin/activities/{id}/accounts", teacher, func(q *request) (any, error) {
		v, err := q.activity(q.id())
		if err != nil {
			return nil, err
		}
		return list(q.db, scanAllowed, "SELECT u.id,u.username,u.name,u.account_type,u.contest_id,u.state,u.contest_batch FROM users u JOIN allowed_users a ON a.uid=u.id WHERE a.activity=? ORDER BY u.id", v.ID)
	})
	add("GET /api/admin/participant", teacher, func(q *request) (any, error) {
		rawQ := q.param("q")
		wantType := strings.ToLower(strings.TrimSpace(q.param("accountType")))
		cid := number(q.param("contestId"))
		if cid > 0 {
			if err := q.requireContestManager(q.db, cid); err != nil {
				return nil, err
			}
		}
		if err := unambiguousStudent(q.db, rawQ); err != nil {
			return nil, err
		}
		var id, acctCID int64
		var username, name, acctType, state, batch string
		err := q.db.QueryRow(
			"SELECT id,username,name,account_type,contest_id,state,contest_batch FROM users WHERE role='STUDENT' AND state='active' AND (lower(username)=lower(?) OR id=?) ORDER BY lower(username)=lower(?) DESC LIMIT 1",
			rawQ, number(rawQ), rawQ,
		).Scan(&id, &username, &name, &acctType, &acctCID, &state, &batch)
		if err != nil {
			return nil, err
		}
		if wantType != "" && acctType != wantType {
			if wantType == "team" {
				return nil, bad("团队赛仅允许添加团队账号")
			}
			return nil, bad("个人赛仅允许添加个人账号")
		}
		if cid > 0 && acctCID > 0 && acctCID != cid {
			return nil, bad("该比赛专用账号已绑定其他比赛")
		}
		if cid == 0 && acctCID > 0 {
			return nil, bad("请勿将其他比赛的专用账号加入新建比赛")
		}
		if wantType == "team" && (cid == 0 || acctCID != cid) {
			return nil, bad("团队账号仅可在所属比赛内管理")
		}
		return object{
			"uid":          id,
			"username":     username,
			"name":         name,
			"accountType":  acctType,
			"type":         accountTypeLabel(acctType),
			"contestId":    acctCID,
			"state":        state,
			"contestBatch": batch,
		}, nil
	})
	add("GET /api/admin/activities/{id}/members", teacher, contestMembers)
	add("DELETE /api/admin/activities/{id}/members/{uid}", teacher, removeActivityMember)
}

func contestMembers(q *request) (any, error) {
	v, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	if v.Kind != "contest" || v.Scope == "EXTERNAL" {
		return nil, missing
	}
	return list(q.db, func(s scanner) (object, error) {
		var username, name, accountType string
		var uid int64
		err := s.Scan(&uid, &username, &name, &accountType)
		return object{"id": uid, "username": username, "name": name, "accountType": accountType}, err
	}, `SELECT m.uid,u.username,u.name,u.account_type
 FROM members m JOIN users u ON u.id=m.uid
 WHERE m.activity=? ORDER BY m.uid`, v.ID)
}

func removeActivityMember(q *request) (any, error) {
	id := number(q.PathValue("uid"))
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		if err := q.requireContestManager(tx, q.id()); err != nil {
			return err
		}
		var contestID int64
		if err := tx.QueryRow("SELECT id FROM activities WHERE id=? AND kind='contest' AND scope<>'EXTERNAL'", q.id()).Scan(&contestID); err != nil {
			return err
		}
		var recorded bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM submissions WHERE activity=? AND coalesce(contest_uid,uid)=?)", contestID, id).Scan(&recorded); err != nil {
			return err
		}
		if recorded {
			return problemError{409, "该成员已有提交，移除会改变历史榜单"}
		}
		return changed(tx.Exec("DELETE FROM members WHERE activity=? AND uid=?", contestID, id))
	})
}

func publicScoreboard(q *request) (any, error) {
	v, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	if v.Kind != "contest" || v.Scope == "EXTERNAL" {
		return nil, missing
	}
	staffView, err := q.canPreviewActivity(v)
	if err != nil {
		return nil, err
	}
	if !staffView && !v.Public {
		return nil, missing
	}
	now := time.Now().Unix()
	if !staffView && (v.RankPrivate || now < v.Start) {
		return nil, problemError{status: 403, msg: "榜单暂未开放"}
	}
	cutoff := v.resultCutoff(staffView, now)
	items, err := list(q.db, func(s scanner) (object, error) {
		var id, displayID, color string
		var submitted, accepted int
		err := s.Scan(&id, &displayID, &color, &submitted, &accepted)
		return object{"id": id, "displayId": displayID, "color": color, "submitted": submitted, "accepted": accepted}, err
	}, `SELECT p.id,coalesce(nullif(i.display_id,''),p.id),i.color,
 (SELECT count(*) FROM submissions WHERE problem=p.id AND activity=i.activity AND created>=? AND created<?),
 (SELECT count(*) FROM submissions WHERE problem=p.id AND activity=i.activity AND created>=? AND created<? AND status='Accepted')
 FROM items i JOIN problems p ON p.id=i.problem WHERE i.activity=? ORDER BY i.position`, v.Start, cutoff, v.Start, cutoff, v.ID)
	if err != nil {
		return nil, err
	}
	board, err := q.scoreboard(v, now, staffView)
	if err != nil {
		return nil, err
	}
	myRankKey := v.rankKey(q.user.ID)
	safeActivity := object{
		"id":           v.ID,
		"title":        v.Title,
		"rule":         v.Rule,
		"start":        v.Start,
		"end":          v.End,
		"freeze":       v.Freeze,
		"teamSize":     v.TeamSize,
		"accessMode":   v.AccessMode,
		"rankPrivate":  v.RankPrivate,
		"participants": v.Participants,
		"items":        v.Items,
	}
	return object{"activity": safeActivity, "problems": items, "board": board, "myRankKey": myRankKey}, nil
}

func scanAllowed(s scanner) (object, error) {
	var id, contestID int64
	var username, name, accountType, state, batch string
	err := s.Scan(&id, &username, &name, &accountType, &contestID, &state, &batch)
	return object{
		"uid":          id,
		"username":     username,
		"name":         name,
		"accountType":  accountType,
		"type":         accountTypeLabel(accountType),
		"contestId":    contestID,
		"state":        state,
		"contestBatch": batch,
		"teamMembers":  []teamMemberBrief{},
	}, err
}

func updateActivityPublication(q *request) (any, error) {
	var input struct {
		IDs    []int64 `json:"ids"`
		Public *bool   `json:"public"`
	}
	if err := q.read(&input); err != nil {
		return nil, err
	}
	if q.PathValue("id") != "" {
		input.IDs = []int64{q.id()}
	}
	if input.Public == nil || len(input.IDs) == 0 || len(input.IDs) > 100 {
		return nil, bad("请选择 1 至 100 个活动和发布状态")
	}
	seen := make(map[int64]bool, len(input.IDs))
	for _, id := range input.IDs {
		if id <= 0 || seen[id] {
			return nil, bad("活动编号无效或重复")
		}
		seen[id] = true
	}
	count := 0
	err := transaction(q.db, func(tx *sql.Tx) error {
		for _, id := range input.IDs {
			var current bool
			var kind string
			if err := tx.QueryRow("SELECT kind,public FROM activities WHERE id=?", id).Scan(&kind, &current); err != nil {
				return err
			}
			if kind == "homework" {
				if err := q.requireHomeworkScope(tx, id, nil, false); err != nil {
					return err
				}
			}
			if kind == "contest" {
				if err := q.requireContestManager(tx, id); err != nil {
					return err
				}
				if err := guardContestChange(tx, id, *input.Public, false); err != nil {
					return err
				}
			}
			if current == *input.Public {
				continue
			}
			if _, err := tx.Exec("UPDATE activities SET public=? WHERE id=?", *input.Public, id); err != nil {
				return err
			}
			if kind == "contest" && *input.Public {
				if err := validateContestRoster(tx, id); err != nil {
					return err
				}
			}
			if err := audit(tx, q.user, kind+".publication", object{"id": id, "public": *input.Public}); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	return object{"count": count}, err
}
