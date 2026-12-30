package main

import "time"

const finishedRuns = ` FROM submissions
 WHERE status NOT IN ('Pending','Compiling','Running') `

func dashboard(q *request) (any, error) {
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if q.param("view") == "status" {
		if q.user.level() < admin {
			return nil, denied
		}
		return dashboardStatus(q, today.Unix())
	}
	days := 7
	if q.param("days") == "30" {
		days = 30
	}
	var users, dau, problems, trainings, total, todayCount int
	err := q.rdb().QueryRow(`SELECT (SELECT count(*) FROM users WHERE state='active'),
 (SELECT count(*) FROM users WHERE state='active' AND last_login>=?1),
 (SELECT count(*) FROM problems),(SELECT count(*) FROM activities WHERE kind='training'),
 (SELECT count(*) FROM submissions),(SELECT count(*) FROM submissions WHERE created>=?1)`, today.Unix()).
		Scan(&users, &dau, &problems, &trainings, &total, &todayCount)
	if err != nil {
		return nil, err
	}
	var dayAvg, weekAvg, rate float64
	var completedToday, measured24h int
	err = q.rdb().QueryRow(`WITH results AS (
 SELECT status,time,coalesce(nullif(judged,0),created) AS finished`+finishedRuns+`)
 SELECT count(*) FILTER(WHERE finished>=?1),
 coalesce(avg(status<>'System Error') FILTER(WHERE finished>=?1),0),
 count(*) FILTER(WHERE finished>=?2 AND time>0),
 coalesce(avg(time) FILTER(WHERE finished>=?2 AND time>0),0),
 coalesce(avg(time) FILTER(WHERE finished>=?3 AND time>0),0)
 FROM results`, today.Unix(), now.Add(-24*time.Hour).Unix(), now.Add(-7*24*time.Hour).Unix()).
		Scan(&completedToday, &rate, &measured24h, &dayAvg, &weekAvg)
	if err != nil {
		return nil, err
	}
	distribution, err := list(q.rdb(), func(s scanner) (object, error) {
		var name string
		var n int
		err := s.Scan(&name, &n)
		return object{"name": name, "value": n}, err
	}, `SELECT CASE status WHEN 'Accepted' THEN 'AC' WHEN 'Wrong Answer' THEN 'WA'
 WHEN 'Time Limit Exceeded' THEN 'TLE' WHEN 'Memory Limit Exceeded' THEN 'MLE'
 WHEN 'Compile Error' THEN 'CE' WHEN 'System Error' THEN 'SE' WHEN 'Output Limit Exceeded' THEN 'OLE'
 WHEN 'Runtime Error' THEN 'RE' ELSE status END AS label,count(*)`+finishedRuns+`
 AND coalesce(nullif(judged,0),created)>=? GROUP BY label ORDER BY label`, today.Unix())
	if err != nil {
		return nil, err
	}
	start := today.AddDate(0, 0, 1-days)
	trend, err := list(q.rdb(), func(s scanner) (object, error) {
		var i, u, n int
		err := s.Scan(&i, &u, &n)
		return object{"date": start.AddDate(0, 0, i).Format("01/02"), "users": u, "submissions": n}, err
	}, `WITH RECURSIVE days(day) AS (VALUES(0) UNION ALL SELECT day+1 FROM days WHERE day+1<?3),
 registrations AS (SELECT (created-?1)/86400 day,count(*) n FROM users WHERE created>=?1 AND created<?2 GROUP BY 1),
 runs AS (SELECT (created-?1)/86400 day,count(*) n FROM submissions WHERE created>=?1 AND created<?2 GROUP BY 1)
 SELECT days.day,coalesce(registrations.n,0),coalesce(runs.n,0)
 FROM days LEFT JOIN registrations USING(day) LEFT JOIN runs USING(day) ORDER BY days.day`,
		start.Unix(), today.AddDate(0, 0, 1).Unix(), days)
	if err != nil {
		return nil, err
	}
	items := func(sql, key string) ([]object, error) {
		return list(q.rdb(), func(s scanner) (object, error) {
			var id, title string
			var n int
			err := s.Scan(&id, &title, &n)
			return object{"id": id, "title": title, key: n}, err
		}, sql)
	}
	hot, err := items("SELECT p.id,p.title,t.n FROM (SELECT problem,count(*) n FROM submissions INDEXED BY idx_p1b_sub_created_problem WHERE created>=unixepoch()-604800 GROUP BY problem ORDER BY n DESC,problem LIMIT 5) t JOIN problems p ON p.id=t.problem ORDER BY t.n DESC,p.id", "count")
	if err != nil {
		return nil, err
	}
	cold, err := items("SELECT id,title,max(0,(unixepoch()-updated)/86400) FROM problems p WHERE NOT EXISTS(SELECT 1 FROM submissions WHERE problem=p.id) ORDER BY updated,id LIMIT 5", "daysSinceUpdate")
	if err != nil {
		return nil, err
	}
	active, err := items("SELECT a.id,title,count(DISTINCT uid) n FROM activities a JOIN submissions ON a.id=activity WHERE a.kind='training' AND submissions.created>=unixepoch()-604800 GROUP BY a.id ORDER BY n DESC,a.id LIMIT 5", "activeUsers")
	if err != nil {
		return nil, err
	}
	result := object{
		"trend":   trend,
		"core":    object{"totalUsers": users, "dau": dau, "totalProblems": problems, "totalTrainings": trainings, "totalSubmissions": total, "todaySubmissions": todayCount},
		"health":  object{"completedToday": completedToday, "measured24h": measured24h, "judgeSuccessRate": rate, "avgJudgeTime24h": int(dayAvg), "avgJudgeTime7d": int(weekAvg), "distribution": distribution},
		"content": object{"hotProblems": hot, "coldProblems": cold, "activeTrainings": active},
	}
	if q.user.level() >= admin {
		result["operations"], err = dashboardOperations(q)
	}
	result["updatedAt"] = time.Now().Unix()
	return result, err
}
