package main

import "database/sql"

const supersededRejudge = "已被新任务替代"

// 记录原判结果与目标版本，重复重判时不会混入其他任务的结果。
func rejudge(q *request) (any, error) {
	var in struct {
		ID, Activity, Since, Until int64
		Problem                    string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if in.ID <= 0 && in.Activity <= 0 && in.Problem == "" {
		return nil, bad("请指定提交编号、活动或题号")
	}
	if in.ID < 0 || in.Activity < 0 || in.Since < 0 || in.Until < 0 || in.Until != 0 && in.Until < in.Since {
		return nil, bad("时间范围无效")
	}
	var count, task int64
	err := transaction(q.db, func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO rejudges(operator,problem,since,until) VALUES(?,?,?,?)", q.user.Username, in.Problem, in.Since, in.Until)
		if err != nil {
			return err
		}
		task, err = res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.Exec(`INSERT INTO rejudge_items(task,submission,revision,original)
 SELECT ?,s.id,s.revision+1,coalesce((
   SELECT prior.original FROM rejudge_items prior
   WHERE prior.submission=s.id AND prior.revision=s.revision AND prior.result IS NULL
   ORDER BY prior.task DESC LIMIT 1
 ),s.status) FROM submissions s
 WHERE (?=0 OR id=?) AND (?='' OR problem=?) AND (?=0 OR activity=?) AND created>=? AND (?=0 OR created<=?) AND (? OR `+staffSubmissionAccess+`)`, task, in.ID, in.ID, in.Problem, in.Problem, in.Activity, in.Activity, in.Since, in.Until, in.Until, q.user.level() >= admin, q.user.Username, q.user.ID)
		if err != nil {
			return err
		}
		count, err = res.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return bad("没有符合条件的提交")
		}
		if _, err = tx.Exec("UPDATE rejudge_items SET result=? WHERE result IS NULL AND task<>? AND submission IN (SELECT submission FROM rejudge_items WHERE task=?)", supersededRejudge, task, task); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE submissions SET status='Pending',judged=0,time=0,memory=0,score=0,message='',details='[]',revision=revision+1,attempts=0 WHERE id IN (SELECT submission FROM rejudge_items WHERE task=?)`, task); err != nil {
			return err
		}
		return audit(tx, q.user, "rejudge.create", object{"id": task, "count": count, "problem": in.Problem, "activity": in.Activity, "submission": in.ID})
	})
	if err == nil {
		q.notify()
	}
	return object{"id": task, "count": count}, err
}

func rejudgeList(q *request) (any, error) {
	size, off := q.page()
	return listPage(q, func(s scanner) (object, error) {
		var id, created, since, until, total, done, changed, replaced int64
		var name, pid, title string
		err := s.Scan(&id, &name, &created, &since, &until, &pid, &title, &total, &done, &changed, &replaced)
		return object{"id": id, "submitter": name, "created": created, "since": since, "until": until, "problemId": pid, "problemTitle": title, "totalCount": total, "processedCount": done, "changeCount": changed, "supersededCount": replaced}, err
	}, `SELECT r.id,r.operator,r.created,r.since,r.until,r.problem,coalesce(p.title,'指定提交或活动'),
 count(*),count(i.result),count(*) FILTER (WHERE i.result<>i.original AND i.result<>?),count(*) FILTER (WHERE i.result=?)
 FROM rejudges r JOIN rejudge_items i ON r.id=i.task JOIN submissions s ON s.id=i.submission
 LEFT JOIN problems p ON p.id=r.problem WHERE (? OR `+staffSubmissionAccess+`) GROUP BY r.id ORDER BY r.id DESC LIMIT ? OFFSET ?`,
		supersededRejudge, supersededRejudge, q.user.level() >= admin, q.user.Username, q.user.ID, size, off)
}

func rejudgeDetails(q *request) (any, error) {
	size, offset := q.page()
	return listPage(q, func(s scanner) (object, error) {
		var id, uid int64
		var name, lang, old, current string
		var changed, replaced, pending bool
		err := s.Scan(&id, &uid, &name, &lang, &old, &current, &changed, &replaced, &pending)
		return object{"runId": id, "uid": uid, "username": name, "language": lang, "originalStatus": old, "currentStatus": current, "changed": changed, "superseded": replaced, "pending": pending}, err
	}, `SELECT s.id,u.id,u.username,s.language,i.original,coalesce(i.result,''),
 coalesce(i.result<>i.original AND i.result<>?1,false),coalesce(i.result=?1,false),i.result IS NULL
 FROM rejudge_items i JOIN submissions s ON s.id=i.submission JOIN users u ON u.id=s.uid
 WHERE i.task=? AND (? OR i.result<>i.original AND i.result<>?1) AND (? OR `+staffSubmissionAccess+`)
 ORDER BY s.id LIMIT ? OFFSET ?`, supersededRejudge, q.id(), q.param("all") == "1", q.user.level() >= admin, q.user.Username, q.user.ID, size, offset)
}
