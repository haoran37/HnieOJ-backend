package main

import (
	"database/sql"
	"strconv"
	"time"
)

const rankFilterCTE = `filters(keyword,class_id,college_id,class_name,college_name,grade) AS (VALUES(?,?,?,?,?,?))`

const rankFilterJoin = ` LEFT JOIN account_details d ON d.uid=u.id
 LEFT JOIN class_catalog c ON c.id=json_extract(d.profile,'$.classId')
 CROSS JOIN filters f
`

const rankFilterWhere = ` AND u.state='active'
   AND instr(lower(u.username||' '||u.name),lower(f.keyword))>0
   AND (f.class_id='' OR c.id=f.class_id)
   AND (f.college_id='' OR coalesce(c.college_id,json_extract(d.profile,'$.collegeId'))=f.college_id)
   AND (f.class_name='' OR coalesce(c.name,u.class)=f.class_name)
   AND (f.college_name='' OR coalesce(c.college,u.college)=f.college_name)
   AND (f.grade='' OR coalesce(c.grade,nullif(json_extract(d.profile,'$.grade'),''))=f.grade
       OR coalesce(c.grade,nullif(json_extract(d.profile,'$.grade'),'')) IS NULL AND instr(u.class,f.grade)>0)`

// 个人主页与贡献榜只统计访客可查阅的内容。
const publicVotes = `FROM votes v JOIN posts p ON v.post=p.id
 LEFT JOIN posts parent ON parent.id=p.parent
 LEFT JOIN posts topic ON topic.id=parent.parent
 WHERE p.published AND p.kind<>'notice'
   AND (p.kind<>'announcement'
        OR (p.starts<=unixepoch() AND (p.ends=0 OR p.ends>unixepoch())))
   AND (
      (p.parent IS NULL AND (p.kind<>'discuss' OR p.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=p.problem AND public)))
      OR (p.kind='answer' AND parent.kind='discuss' AND parent.published
          AND (parent.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=parent.problem AND public)))
      OR (p.kind='comment' AND parent.kind='answer' AND parent.published AND topic.kind='discuss' AND topic.published
          AND (topic.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=topic.problem AND public))))`

// Include users without ranked submissions.
func searchUsers(q *request) (any, error) {
	name, account, class := q.param("name"), q.param("studentId"), q.param("class")
	if name == "" && account == "" && class == "" {
		return nil, bad("请至少填写一项查询条件")
	}
	size, offset := q.page()
	return listPageRead(q, func(s scanner) (object, error) {
		var id int64
		var name, class string
		err := s.Scan(&id, &name, &class)
		return object{"id": id, "name": name, "class": class}, err
	}, `SELECT u.id,u.name,coalesce(c.name,u.class) FROM users u
 LEFT JOIN account_details d ON d.uid=u.id
 LEFT JOIN class_catalog c ON c.id=json_extract(d.profile,'$.classId')
 WHERE u.state='active' AND u.contest_id=0
 AND (?='' OR u.username=? COLLATE NOCASE)
 AND instr(lower(u.name),lower(?))>0 AND instr(lower(coalesce(c.name,u.class)),lower(?))>0
 ORDER BY (u.name=? COLLATE NOCASE) DESC,u.id LIMIT ? OFFSET ?`, account, account, name, class, name, size, offset)
}

func rank(q *request) (any, error) {
	size, offset := q.page()
	if by := q.param("by"); by == "score" || by == "contribution" {
		return metricRank(q, by, size, offset)
	}
	var since, until int64
	if span := map[string]int64{"week": 604800, "month": 2592000}[q.param("period")]; span > 0 {
		since = time.Now().Unix() - span
	}
	if month := number(q.param("month")); month >= 1 && month <= 12 {
		start := time.Date(time.Now().Year(), time.Month(month), 1, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
		since = start.Unix()
		until = start.AddDate(0, 1, 0).Unix()
	}
	scanRank := func(s scanner) (object, error) {
		var id, solved, accepted, total, duplicate int
		var name, username, class string
		err := s.Scan(&id, &username, &name, &class, &solved, &accepted, &total, &duplicate)
		return object{"id": id, "username": username, "name": name, "class": class, "solved": solved, "accepted": accepted, "total": total, "duplicate": duplicate}, err
	}
	if since == 0 && until == 0 {
		return listPageRead(q, scanRank, `WITH `+rankFilterCTE+`
 SELECT u.id,u.username,u.name,coalesce(c.name,u.class),
   s.solved, s.accepted, s.total, s.total - s.distinct_problems
 FROM practice_user_stats s JOIN users u ON u.id=s.uid`+rankFilterJoin+`
 WHERE s.total>0`+rankFilterWhere+`
 ORDER BY s.solved DESC, s.total ASC, u.id ASC LIMIT ? OFFSET ?`,
			q.param("q"), q.param("classId"), q.param("collegeId"), q.param("class"), q.param("college"), q.param("grade"), size, offset)
	}
	return listPageRead(q, scanRank, `WITH `+rankFilterCTE+`
 SELECT u.id,u.username,u.name,coalesce(c.name,u.class),
   count(DISTINCT s.problem) FILTER (WHERE s.status='Accepted') solved,
   count(*) FILTER (WHERE s.status='Accepted'),count(*),count(*)-count(DISTINCT s.problem)
 FROM submissions s INDEXED BY idx_p1b_sub_prac_created JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem
`+rankFilterJoin+`
 WHERE p.public=1 AND s.activity IS NULL
   AND s.created>=? AND (?=0 OR s.created<?)
`+rankFilterWhere+`
 GROUP BY u.id ORDER BY solved DESC,count(*),u.id LIMIT ? OFFSET ?`,
		q.param("q"), q.param("classId"), q.param("collegeId"), q.param("class"), q.param("college"), q.param("grade"), since, until, until, size, offset)
}

func leaders(q *request) (any, error) {
	return metricRank(q, q.param("by"), 10, 0)
}

func metricRank(q *request, by string, size, offset int64) (any, error) {
	metric := "score"
	points := `SELECT uid,sum(best) points FROM (
 SELECT s.uid,max(s.score) best FROM submissions s JOIN problems p ON p.id=s.problem
 WHERE p.public AND s.activity IS NULL GROUP BY s.uid,s.problem
 ) GROUP BY uid`
	if by == "contribution" {
		metric = "contribution"
		points = `SELECT p.uid,sum(v.direction) points ` + publicVotes + ` GROUP BY p.uid`
	}
	var result []object
	err := transaction(q.rdb(), func(tx *sql.Tx) error {
		var rev, at int64
		var enabled bool
		if err := tx.QueryRow("SELECT enabled,current,coalesce(created,0) FROM score_job LEFT JOIN score_release ON score_release.id=current").Scan(&enabled, &rev, &at); err != nil {
			return err
		}
		args := []any{q.param("q"), q.param("classId"), q.param("collegeId"), q.param("class"), q.param("college"), q.param("grade")}
		if enabled && rev > 0 {
			points = "SELECT uid,points FROM rating_current WHERE points IS NOT NULL"
			if metric == "contribution" {
				points = "SELECT uid,points FROM contribution_total WHERE points>0"
				if q.param("period") == "month" || q.param("month") != "" {
					month := q.param("month")
					if month == "" {
						month = scoreMonth()
					}
					if _, err := time.Parse("2006-01", month); err != nil {
						return bad("月份格式应为 YYYY-MM")
					}
					points = "SELECT uid,points FROM contribution_month WHERE month=? AND points>0"
					args = append(args, month)
				}
			}
		} else {
			rev = 0
			at = 0
		}
		q.w.Header().Set("X-Score-Release", strconv.FormatInt(rev, 10))
		base := `WITH ` + rankFilterCTE + `, scores AS (` + points + `)
 SELECT u.id,u.username,u.name,coalesce(c.name,u.class),scores.points,rank() OVER(ORDER BY scores.points DESC)
 FROM scores JOIN users u ON u.id=scores.uid` + rankFilterJoin + `
 WHERE u.contest_id=0 AND u.account_type='personal'` + rankFilterWhere
		if q.param("paged") == "1" {
			var total int64
			if err := tx.QueryRow("SELECT count(*) FROM ("+base+")", args...).Scan(&total); err != nil {
				return err
			}
			q.total = &total
		}
		var err error
		result, err = list(tx, func(s scanner) (object, error) {
			var id, value, rank int
			var class, name, username string
			err := s.Scan(&id, &username, &name, &class, &value, &rank)
			o := object{"id": id, "username": username, "name": name, "class": class, "major": class, "points": value, metric: value, "rank": rank, "release": rev, "updated": at}
			if metric == "score" && rev > 0 {
				o["rating"] = value
			}
			return o, err
		}, base+" ORDER BY scores.points DESC,u.id LIMIT ? OFFSET ?", append(args, size, offset)...)
		return err
	})
	return result, err
}
