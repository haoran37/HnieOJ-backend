package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

const maxSourceBytes = 128 << 10

type submissionInput struct {
	Problem, Language, Code string
	Activity                int64
}

func readSubmission(q *request) (submissionInput, error) {
	var in submissionInput
	contentType, _, _ := mime.ParseMediaType(q.Header.Get("Content-Type"))
	if contentType != "multipart/form-data" {
		err := q.read(&in)
		return in, err
	}
	q.Body = http.MaxBytesReader(q.w, q.Body, maxSourceBytes+(64<<10))
	err := q.ParseMultipartForm(maxSourceBytes)
	if q.MultipartForm != nil {
		defer q.MultipartForm.RemoveAll()
	}
	if err != nil {
		return in, bad("无效的源码表单或文件过大")
	}
	in.Problem = q.PostForm.Get("problem")
	if in.Problem == "" {
		in.Problem = q.PostForm.Get("problemCode")
	}
	in.Language = q.PostForm.Get("language")
	activity := q.PostForm.Get("activity")
	if activity == "" {
		activity = q.PostForm.Get("contestId")
	}
	if activity != "" {
		id, err := strconv.ParseInt(activity, 10, 64)
		if err != nil || id < 0 {
			return in, bad("活动编号无效")
		}
		in.Activity = id
	}
	in.Code = q.PostForm.Get("code")
	if strings.TrimSpace(in.Code) == "" {
		file, _, err := q.FormFile("file")
		if errors.Is(err, http.ErrMissingFile) {
			return in, nil
		}
		if err != nil || len(q.MultipartForm.File["file"]) != 1 {
			if file != nil {
				file.Close()
			}
			return in, bad("请选择一个源码文件")
		}
		defer file.Close()
		source, err := io.ReadAll(io.LimitReader(file, maxSourceBytes+1))
		if err != nil || len(source) > maxSourceBytes || !utf8.Valid(source) {
			return in, bad("源码须为 UTF-8 且不能超过 128 KiB")
		}
		in.Code = strings.TrimPrefix(string(source), "\uFEFF")
	}
	return in, nil
}

func submit(q *request) (any, error) {
	if err := q.limit("submit", 15); err != nil {
		return nil, err
	}
	in, err := readSubmission(q)
	if err != nil {
		return nil, err
	}
	if q.contestMode > 0 && q.user.level() < admin && in.Activity != q.contestMode {
		return nil, denied
	}
	if q.user.ContestID > 0 && q.user.level() < admin && in.Activity != q.user.ContestID {
		return nil, problemError{status: 403, msg: "当前比赛账号仅允许提交关联比赛的题目"}
	}
	if len(in.Code) > maxSourceBytes || strings.TrimSpace(in.Code) == "" {
		return nil, bad("代码不能为空，且不能超过 128 KiB")
	}
	p, err := q.problem(in.Problem, false)
	if err != nil {
		return nil, err
	}
	if err = q.canAccess(p, in.Activity, true); err != nil {
		return nil, err
	}
	if !slices.Contains(p.Languages, in.Language) || !slices.Contains(judge.Languages(), in.Language) {
		return nil, bad("当前环境或题目不支持该语言")
	}
	cfg, err := q.config()
	if err != nil {
		return nil, err
	}
	var insertedID int64
	var rateLimited bool
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := q.recheckParticipant(tx, in.Activity); err != nil {
			return err
		}
		if in.Activity > 0 {
			v, err := scanActivity(tx.QueryRow(activitySQL+"WHERE a.id=?", q.user.ID, in.Activity))
			if err != nil {
				return err
			}
			if !slices.Contains(v.Items, p.ID) || !v.allowed(q.user) {
				return denied
			}
			if err := q.checkActivityIP(v); err != nil {
				return err
			}
			if v.Kind == "contest" && v.AccessMode == "private" {
				if _, err := tx.Exec("INSERT OR IGNORE INTO members(activity,uid,team) VALUES(?,?,'')", in.Activity, q.user.ID); err != nil {
					return err
				}
			}
		}
		res, err := tx.Exec(`INSERT INTO submissions(uid,problem,activity,language,code)
 SELECT ?,?,nullif(?,0),?,? WHERE (SELECT count(*) FROM submissions WHERE uid=? AND status IN ('Pending','Running','Compiling'))<5 AND NOT EXISTS(SELECT 1 FROM submissions WHERE uid=? AND created>unixepoch()-?)
 AND (?=0 OR EXISTS(SELECT 1 FROM activities WHERE id=? AND public AND start<=unixepoch() AND (end=0 OR end>unixepoch())))`, q.user.ID, p.ID, in.Activity, in.Language, in.Code, q.user.ID, q.user.ID, cfg.Interval, in.Activity, in.Activity)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			rateLimited = true
			return bad("提交过快或排队已达上限，请稍后再试")
		}
		insertedID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		if in.Activity > 0 && rateLimited {
			if accessErr := q.canAccess(p, in.Activity, true); accessErr != nil {
				return nil, accessErr
			}
		}
		return nil, err
	}
	q.notify()
	return object{"id": insertedID}, nil
}

const submissionCols = `SELECT s.id,s.uid,u.username,s.problem,p.title,coalesce(s.activity,0),s.created,s.language,length(cast(s.code AS blob)),s.status,s.time,s.memory,s.score,s.revision,s.judged,u.account_type`
const submissionTables = ` FROM submissions s JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem `

func scanSubmission(s scanner, detail bool) (object, error) {
	var id, uid, aid, created, size, ms, kb, score, revision, judged int64
	var username, pid, title, lang, status, accountType, code, msg, cases string
	args := []any{&id, &uid, &username, &pid, &title, &aid, &created, &lang, &size, &status, &ms, &kb, &score, &revision, &judged, &accountType}
	if detail {
		args = append(args, &code, &msg, &cases)
	}
	if err := s.Scan(args...); err != nil {
		return nil, err
	}
	data := object{"id": id, "userId": uid, "username": username, "problem": pid, "title": title, "activity": aid, "created": created, "language": lang, "size": size, "status": status, "time": ms, "memory": kb, "score": score, "revision": revision, "judged": judged, "accountType": accountType}
	if detail {
		data["code"] = code
		data["message"] = msg
		data["cases"] = json.RawMessage(cases)
	}
	return data, nil
}

// Shared by submission and rejudge queries. Only homework delegates access to class staff.
const staffSubmissionAccess = `NOT EXISTS(SELECT 1 FROM activities a WHERE a.id=s.activity
 AND a.kind IN ('homework','contest') AND NOT (
  (a.author=? AND (a.kind='contest' OR NOT EXISTS(SELECT 1 FROM activity_classes WHERE activity=a.id)))
  OR (a.kind='homework' AND EXISTS(SELECT 1 FROM activity_classes WHERE activity=a.id)
      AND NOT EXISTS(SELECT 1 FROM activity_classes x WHERE x.activity=a.id
          AND NOT EXISTS(SELECT 1 FROM class_staff cs WHERE cs.class_id=x.class_id AND cs.uid=?)))
 ))`

func submissions(q *request) (any, error) {
	size, off := q.page()
	isAdmin := q.user.level() >= admin
	isTeacher := q.user.level() == teacher && q.contestMode == 0
	probF := q.param("problem")
	userF := q.param("username")
	statF := q.param("status")
	langF := q.param("language")
	actF := q.param("activity")
	paged := q.param("paged") == "1"
	noFilters := probF == "" && userF == "" && statF == "" && langF == "" && actF == ""

	// When paged=1, execute count and rows inside one read-only WAL transaction
	// so total and rows observe the exact same MVCC snapshot without acquiring a write lock.
	var reader rowQuerier = q.rdb()
	if paged {
		tx, err := q.rdb().Begin()
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		reader = tx
	}

	scanRow := func(s scanner) (object, error) { return scanSubmission(s, false) }

	// Case 1: Unfiltered student or guest listing (hot path).
	if !isAdmin && !isTeacher && noFilters {
		if paged {
			var publicPractice, ownTotal, ownPublicPractice int64
			if err := reader.QueryRow(`SELECT coalesce(sum(ps.total), 0)
 FROM problem_practice_stats ps JOIN problems p ON p.id=ps.problem
 WHERE p.public=1`).Scan(&publicPractice); err != nil {
				return nil, err
			}
			total := publicPractice
			if q.user.ID > 0 {
				if err := reader.QueryRow(`SELECT total FROM user_submission_stats WHERE uid=?`, q.user.ID).Scan(&ownTotal); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				if err := reader.QueryRow(`SELECT total FROM practice_user_stats WHERE uid=?`, q.user.ID).Scan(&ownPublicPractice); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				// Exact inclusion-exclusion: |A ∪ B| = |A| + |B| - |A ∩ B|.
				total = publicPractice + ownTotal - ownPublicPractice
			}
			q.total = &total
			if off >= total {
				return []object{}, nil
			}
		}

		if q.user.ID == 0 {
			guestSQL := `WITH picked AS (
 SELECT s.id FROM submissions s JOIN problems p ON p.id=s.problem
 WHERE s.activity IS NULL AND p.public=1
 ORDER BY s.id DESC LIMIT ? OFFSET ?
)
` + submissionCols + ` FROM picked pk JOIN submissions s ON s.id=pk.id JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem ORDER BY s.id DESC`
			return list(reader, scanRow, guestSQL, size, off)
		}

		if off <= 1000 {
			want := size + off
			fastSQL := `WITH cand AS (
 SELECT id FROM (
   SELECT s.id FROM submissions s JOIN problems p ON p.id=s.problem
   WHERE s.activity IS NULL AND p.public=1 ORDER BY s.id DESC LIMIT ?
 )
 UNION
 SELECT id FROM (
   SELECT s.id FROM submissions s WHERE s.uid=? ORDER BY s.id DESC LIMIT ?
 )
), picked AS (
 SELECT id FROM cand ORDER BY id DESC LIMIT ? OFFSET ?
)
` + submissionCols + ` FROM picked pk JOIN submissions s ON s.id=pk.id JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem ORDER BY s.id DESC`
			return list(reader, scanRow, fastSQL, want, q.user.ID, want, size, off)
		}

		deepSQL := `WITH picked AS (
 SELECT s.id FROM submissions s JOIN problems p ON p.id=s.problem
 WHERE (s.uid=? OR (s.activity IS NULL AND p.public=1))
 ORDER BY s.id DESC LIMIT ? OFFSET ?
)
` + submissionCols + ` FROM picked pk JOIN submissions s ON s.id=pk.id JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem ORDER BY s.id DESC`
		return list(reader, scanRow, deepSQL, q.user.ID, size, off)
	}

	// Case 2: Unfiltered admin listing.
	if isAdmin && noFilters {
		if paged {
			var total int64
			if err := reader.QueryRow(`SELECT coalesce(sum(total), 0) FROM user_submission_stats`).Scan(&total); err != nil {
				return nil, err
			}
			q.total = &total
			if off >= total {
				return []object{}, nil
			}
		}
		adminSQL := `WITH picked AS (
 SELECT s.id FROM submissions s ORDER BY s.id DESC LIMIT ? OFFSET ?
)
` + submissionCols + ` FROM picked pk JOIN submissions s ON s.id=pk.id JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem ORDER BY s.id DESC`
		return list(reader, scanRow, adminSQL, size, off)
	}

	// Case 3: Filtered or teacher listing with role-specialized predicates.
	// Avoid bound-parameter "? OR (? AND ...)" so SQLite can choose optimal indexes.
	var joins string
	var needUsers, needProblems bool
	var where []string
	var args []any

	switch {
	case isAdmin:
		// Admin sees all submissions matching filters.
	case isTeacher:
		needProblems = true
		where = append(where, "(s.uid=? OR ("+staffSubmissionAccess+") OR (s.activity IS NULL AND p.public=1))")
		args = append(args, q.user.ID, q.user.Username, q.user.ID)
	case actF != "":
		// When filtering by activity, s.activity IS NULL is always false; only own submissions are visible.
		if q.user.ID == 0 {
			if paged {
				var zero int64
				q.total = &zero
			}
			return []object{}, nil
		}
		where = append(where, "s.uid=?")
		args = append(args, q.user.ID)
	case q.user.ID == 0:
		needProblems = true
		where = append(where, "s.activity IS NULL AND p.public=1")
	default:
		needProblems = true
		where = append(where, "(s.uid=? OR (s.activity IS NULL AND p.public=1))")
		args = append(args, q.user.ID)
	}

	if userF != "" {
		needUsers = true
	}
	for _, kv := range []struct{ col, v string }{
		{"s.problem", probF},
		{"u.username", userF},
		{"s.status", statF},
		{"s.language", langF},
		{"s.activity", actF},
	} {
		if kv.v != "" {
			where = append(where, kv.col+"=?")
			args = append(args, kv.v)
		}
	}

	if needUsers {
		joins += " JOIN users u ON u.id=s.uid"
	}
	if needProblems {
		joins += " JOIN problems p ON p.id=s.problem"
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	if paged {
		var total int64
		if err := reader.QueryRow("SELECT count(*) FROM submissions s"+joins+whereSQL, args...).Scan(&total); err != nil {
			return nil, err
		}
		q.total = &total
		if off >= total {
			return []object{}, nil
		}
	}

	rowSQL := `WITH picked AS (
 SELECT s.id FROM submissions s` + joins + whereSQL + `
 ORDER BY s.id DESC LIMIT ? OFFSET ?
)
` + submissionCols + ` FROM picked pk JOIN submissions s ON s.id=pk.id JOIN users u ON u.id=s.uid JOIN problems p ON p.id=s.problem ORDER BY s.id DESC`
	return list(reader, scanRow, rowSQL, append(append([]any{}, args...), size, off)...)
}

func submissionDetail(q *request) (any, error) {
	var uid int64
	var staff bool
	err := q.rdb().QueryRow("SELECT s.uid,(? OR (? AND "+staffSubmissionAccess+")) FROM submissions s WHERE s.id=?", q.user.level() >= admin, q.user.level() == teacher && q.contestMode == 0, q.user.Username, q.user.ID, q.id()).Scan(&uid, &staff)
	if err != nil {
		return nil, err
	}
	own := q.user.ID == uid || staff
	sql := submissionCols
	if own {
		sql += ",s.code,s.message,s.details"
		if !staff {
			sql = submissionCols + ",s.code,s.message,CASE WHEN json_extract(p.statement,'$.hideCases') THEN '[]' ELSE s.details END"
		}
	}
	sql += submissionTables + " WHERE s.id=? AND (? OR (p.public AND s.activity IS NULL))"
	return scanSubmission(q.rdb().QueryRow(sql, q.id(), own), own)
}

type verdict struct {
	Status string `json:"status"`
	Time   int64  `json:"time"`
	Memory int64  `json:"memory"`
	Score  int    `json:"score"`
}

type outcome struct {
	verdict
	cases   []verdict
	message string
}

type job struct {
	id, revision    int64
	pid, lang, code string
	attempts        int
}

func (a *app) notify() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// 数据库是队列的唯一来源，通知只用于缩短空闲时延。
func (a *app) worker(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		more, err := a.processOne(ctx)
		if err != nil {
			log.Print("judge: ", err)
		}
		if !more || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-a.wake:
			}
		}
	}
}

func (a *app) processOne(ctx context.Context) (bool, error) {
	var j job
	err := a.db.QueryRow("SELECT id,revision,problem,language,code,attempts FROM submissions WHERE status='Pending' ORDER BY id LIMIT 1").Scan(&j.id, &j.revision, &j.pid, &j.lang, &j.code, &j.attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !a.judge.Ready(ctx) {
		return false, nil
	}
	if err = changed(a.db.Exec("UPDATE submissions SET status='Compiling',attempts=attempts+1 WHERE id=? AND revision=? AND status='Pending'", j.id, j.revision)); err != nil {
		return false, err
	}
	task, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	out, err := a.evaluate(task, j)
	if err != nil {
		log.Printf("submission %d: %v", j.id, err)
		out = outcome{verdict: verdict{Status: "System Error"}, message: "判题服务异常，请联系管理员重判"}
		if j.attempts < 2 || ctx.Err() != nil {
			out.Status = "Pending"
			out.message = ""
		}
	}
	// 重判时 revision 递增，过期任务不得覆盖新结果。
	for {
		_, err = a.db.Exec("UPDATE submissions SET judged=CASE WHEN ?='Pending' THEN 0 ELSE unixepoch() END,status=?,time=?,memory=?,score=?,message=?,details=? WHERE id=? AND revision=?", out.Status, out.Status, out.Time, out.Memory, out.Score, out.message, encode(out.cases), j.id, j.revision)
		if err == nil || ctx.Err() != nil {
			break
		}
		log.Printf("保存提交 %d 失败，等待重试: %v", j.id, err)
		time.Sleep(time.Second)
	}
	return out.Status != "Pending", err
}

func (a *app) cleanup(file string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.judge.DeleteFile(ctx, file); err != nil {
		log.Print(err)
	}
}

func (a *app) evaluate(ctx context.Context, j job) (out outcome, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("judge panic: %v", r)
		}
	}()
	p, err := a.problem(j.pid, true)
	if err != nil {
		return out, err
	}
	task := judge.Task{SubmissionID: fmt.Sprint(j.id), Language: j.lang, Code: j.code, TimeLimit: p.Time, MemoryLimit: p.Memory, StackLimit: p.Memory, IsRemoveEndBlank: !p.Strict}
	c, err := a.judge.Compile(ctx, task)
	if err != nil {
		return out, err
	}
	defer a.cleanup(c.ArtifactFileID)
	if c.Status != judge.StatusAccepted {
		out.Status = judge.StatusText(c.Status)
		out.message = c.Message[:min(len(c.Message), 8192)]
		return out, nil
	}
	var checker string
	if p.Checker != nil {
		ch, err := a.judge.CompileProgram(ctx, task.SubmissionID+":checker", p.Checker.Language, p.Checker.Source)
		if err != nil {
			return out, err
		}
		defer a.cleanup(ch.ArtifactFileID)
		if ch.Status != judge.StatusAccepted {
			out.Status = "Judgement Failed"
			out.message = "校验程序编译失败"
			return out, nil
		}
		checker = ch.ArtifactFileID
		task.Checker = p.Checker
		task.Interactor = p.Checker
	}
	out.Status = "Accepted"
	var points int
	// Capture before compilation and use the same manifest throughout this run.
	for i, pair := range p.TestData.Pairs {
		tc, err := a.readPair(p.ID, p.TestData.Version, pair)
		if err != nil {
			return out, err
		}
		if err = changed(a.db.Exec("UPDATE submissions SET status='Running' WHERE id=? AND revision=?", j.id, j.revision)); err != nil {
			return out, err
		}
		tc.ID = fmt.Sprint(i + 1)
		var r judge.RunResult
		switch p.Mode {
		case "spj":
			r, err = a.judge.RunSPJCase(ctx, task, tc, c.ArtifactFileID, checker)
		case "interactive":
			r, err = a.judge.RunInteractiveCase(ctx, task, tc, c.ArtifactFileID, checker)
		default:
			r, err = a.judge.RunCase(ctx, task, tc, c.ArtifactFileID)
		}
		if err != nil {
			return out, err
		}
		v := verdict{Status: judge.StatusText(r.Status), Time: r.TimeMS, Memory: r.MemoryKB}
		if r.Status == judge.StatusAccepted {
			v.Score = 100
		} else if out.Status == "Accepted" {
			out.Status = v.Status
		}
		if r.Score != nil && (r.Status == judge.StatusAccepted || r.Status == judge.StatusWrongAnswer) {
			v.Score = min(100, max(0, *r.Score))
		}
		out.Time = max(out.Time, v.Time)
		out.Memory = max(out.Memory, v.Memory)
		points += v.Score
		out.cases = append(out.cases, v)
		if r.Status == judge.StatusSystemError || r.Status == judge.StatusJudgementFailed || r.Status == judge.StatusInvalidInteraction {
			out.Status = v.Status
			return out, nil
		}
	}
	out.Score = points / len(p.TestData.Pairs)
	if p.Type == 1 && p.Points > 0 {
		out.Score = points * p.Points / (len(p.TestData.Pairs) * 100)
	}
	return out, nil
}
