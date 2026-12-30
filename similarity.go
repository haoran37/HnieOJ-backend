package main

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

const simRunQuery = `SELECT r.id,r.problem,r.version,r.state,r.reason,r.created,r.updated,r.stale,
 (SELECT count(*) FROM similarity_groups WHERE run=r.id),
 (SELECT count(*) FROM similarity_groups WHERE run=r.id AND state NOT IN ('queued','running')),
 coalesce((SELECT sum(selected) FROM similarity_groups WHERE run=r.id),0),
 coalesce((SELECT sum(parsed) FROM similarity_groups WHERE run=r.id),0),
 json_array_length(r.omissions)+coalesce((SELECT sum(selected-parsed) FROM similarity_groups WHERE run=r.id AND state NOT IN ('queued','running')),0),
 (SELECT count(*) FROM similarity_pairs p JOIN similarity_groups g ON g.id=p.gid WHERE g.run=r.id AND g.state IN ('completed','partial')),
 (SELECT count(*) FROM similarity_pairs p JOIN similarity_groups g ON g.id=p.gid WHERE g.run=r.id AND g.state IN ('completed','partial') AND p.detail_state='ready'),
 (SELECT count(*) FROM similarity_pairs p JOIN similarity_groups g ON g.id=p.gid WHERE g.run=r.id AND g.state IN ('completed','partial') AND p.status='pending')
 FROM similarity_runs r WHERE r.activity=? AND r.end<=unixepoch()`

func simScan(fields string) func(scanner) (object, error) {
	keys := strings.Fields(fields)
	return func(s scanner) (object, error) {
		values := make([]any, len(keys))
		ptrs := make([]any, len(keys))
		for i := range keys {
			ptrs[i] = &values[i]
		}
		if err := s.Scan(ptrs...); err != nil {
			return nil, err
		}
		out := object{}
		for i, k := range keys {
			out[k] = values[i]
			if k == "stale" || k == "detail" {
				out[k] = values[i] == int64(1)
			}
		}
		return out, nil
	}
}

var simRunScan = simScan("id problem version state reason created updated stale total done selected parsed omitted pairs details pending")

const simPairFrom = ` FROM similarity_pairs p JOIN similarity_groups g ON g.id=p.gid
 JOIN similarity_samples x ON x.gid=g.id AND x.token=p.a
 JOIN similarity_samples y ON y.gid=g.id AND y.token=p.b
 WHERE g.run=? AND g.state IN ('completed','partial')`
const simPairSelect = `SELECT p.id,g.problem,g.language,x.label,y.label,p.avg,p.max,p.detail_state='ready',p.detail_state,p.status,p.note,p.reviewer,p.reviewed`

var simPairScan = simScan("id problem language a b avg max detail detailState status note reviewer reviewed")

func (a *app) similarityRoutes(add registrar) {
	add("POST /api/admin/contests/{id}/similarity/template", teacher, saveSimilarityTemplate)
	const base = "/api/admin/contests/{id}/similarity/runs"
	for _, suffix := range []string{"", "/{run}", "/{run}/pairs", "/{run}/pairs/{pair}"} {
		add("GET "+base+suffix, teacher, simRoute(suffix))
	}
	for _, suffix := range []string{"", "/{run}/retry", "/{run}/cancel", "/{run}/pairs/{pair}/review", "/{run}/pairs/{pair}/generate"} {
		add("POST "+base+suffix, teacher, simRoute(suffix))
	}
}

func simRoute(path string) handler {
	return func(q *request) (any, error) {
		var out any
		var input struct {
			RequestID, Problem, Status, Note string
			Force                            bool
		}
		if q.Method == "POST" && (path == "" || strings.HasSuffix(path, "/review")) {
			if err := q.read(&input); err != nil {
				return nil, err
			}
		}
		err := transaction(q.db, func(tx *sql.Tx) error {
			if err := q.requireContestManager(tx, q.id()); err != nil {
				return err
			}
			c, err := simReadContest(tx, q.id())
			if err != nil {
				return err
			}
			if c.End <= 0 || c.End > time.Now().Unix() {
				return bad("比赛尚未结束")
			}
			id, pair := number(q.PathValue("run")), number(q.PathValue("pair"))
			if path == "" && q.Method == "GET" {
				out, err = list(tx, simRunScan, simRunQuery+" ORDER BY r.id DESC", c.ID)
				return err
			}
			if path == "" {
				request := strings.TrimSpace(input.RequestID)
				if request == "" || len(request) > 128 {
					return bad("请提供有效请求号")
				}
				var merged bool
				err = tx.QueryRow("SELECT run FROM similarity_requests WHERE activity=? AND request=?", c.ID, request).Scan(&id)
				if err == nil {
					out = object{"id": id, "merged": true}
					return nil
				}
				if err != sql.ErrNoRows {
					return err
				}
				if input.Problem != "" {
					var n int
					if err = tx.QueryRow("SELECT 1 FROM items WHERE activity=? AND problem=?", c.ID, input.Problem).Scan(&n); err != nil {
						return err
					}
				}
				if err = simRefresh(tx, c); err != nil {
					return err
				}
				id, merged, err = simEnqueue(tx, c, input.Problem, true, input.Force)
				if err != nil {
					return err
				}
				if _, err = tx.Exec("INSERT INTO similarity_requests VALUES(?,?,?)", c.ID, request, id); err != nil {
					return err
				}
				out = object{"id": id, "merged": merged}
				return audit(tx, q.user, "similarity.request", object{"activity": c.ID, "run": id, "force": input.Force, "merged": merged})
			}
			var state, omissions string
			if err = tx.QueryRow("SELECT state,omissions FROM similarity_runs WHERE id=? AND activity=? AND end<=unixepoch()", id, c.ID).Scan(&state, &omissions); err != nil {
				return err
			}
			event := object{"activity": c.ID, "run": id, "pair": pair}
			switch path {
			case "/{run}":
				run, err := simRunScan(tx.QueryRow(simRunQuery+" AND r.id=?", c.ID, id))
				if err != nil {
					return err
				}
				groups, err := list(tx, simScan("id problem language state reason selected parsed pairs details"), `SELECT g.id,g.problem,g.language,g.state,g.reason,g.selected,g.parsed,count(p.id),coalesce(sum(p.detail_state='ready'),0)
 FROM similarity_groups g LEFT JOIN similarity_pairs p ON p.gid=g.id AND g.state IN ('completed','partial') WHERE g.run=? GROUP BY g.id ORDER BY g.id`, id)
				if err != nil {
					return err
				}
				var omitted []object
				if err = json.Unmarshal([]byte(omissions), &omitted); err != nil {
					return err
				}
				failed, err := list(tx, simScan("problem name reason"), `SELECT g.problem,s.label,coalesce(nullif(s.failure,''),g.reason) FROM similarity_samples s JOIN similarity_groups g ON g.id=s.gid
 WHERE g.run=? AND (s.failure<>'' OR g.state IN ('failed','uncovered'))`, id)
				out = object{"run": run, "groups": groups, "omissions": append(omitted, failed...)}
				return err
			case "/{run}/pairs":
				where := simPairFrom
				args := []any{id}
				for k, col := range map[string]string{"problem": "g.problem", "language": "g.language", "status": "p.status"} {
					if v := q.param(k); v != "" {
						where += " AND " + col + "=?"
						args = append(args, v)
					}
				}
				if v := q.param("keyword"); v != "" {
					where += " AND (instr(lower(x.label),lower(?)) OR instr(lower(y.label),lower(?)))"
					args = append(args, v, v)
				}
				var total int
				if err = tx.QueryRow("SELECT count(*)"+where, args...).Scan(&total); err != nil {
					return err
				}
				size, offset := q.page()
				items, err := list(tx, simPairScan, simPairSelect+where+" ORDER BY p.avg DESC,p.id LIMIT ? OFFSET ?", append(args, size, offset)...)
				out = object{"items": items, "total": total}
				return err
			case "/{run}/cancel":
				if state == "cancelled" {
					return nil
				}
				if state != "waiting" && state != "queued" && state != "running" {
					return bad("任务已结束")
				}
				if _, err = tx.Exec("UPDATE similarity_runs SET state='cancelled',reason='已手动取消',updated=unixepoch() WHERE id=?", id); err != nil {
					return err
				}
				if _, err = tx.Exec("UPDATE similarity_groups SET state='cancelled',reason='已手动取消' WHERE run=? AND state IN ('queued','running')", id); err != nil {
					return err
				}
				return audit(tx, q.user, "similarity.cancel", event)
			case "/{run}/retry":
				if state == "queued" || state == "running" {
					return nil
				}
				if state != "failed" && state != "partial" {
					return bad("没有可重试的失败分组")
				}
				if err = changed(tx.Exec("UPDATE similarity_groups SET state='queued',reason='' WHERE run=? AND state='failed'", id)); err != nil {
					return err
				}
				if err = changed(tx.Exec(`UPDATE similarity_runs SET state='queued',manual=1,updated=unixepoch(),reason='' WHERE id=? AND stale=0
 AND NOT EXISTS(SELECT 1 FROM similarity_runs n WHERE n.activity=similarity_runs.activity AND n.problem=similarity_runs.problem AND n.state IN ('waiting','queued','running'))`, id)); err != nil {
					return err
				}
				return audit(tx, q.user, "similarity.retry", event)
			}
			p, err := simPairScan(tx.QueryRow(simPairSelect+simPairFrom+" AND p.id=?", id, pair))
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, "/review") {
				status, note := input.Status, strings.TrimSpace(input.Note)
				if status != "pending" && status != "excluded" && status != "investigate" || len(note) > 4000 || status != "pending" && note == "" {
					return bad("请核对复核状态及备注")
				}
				if p["status"] == status && p["note"] == note {
					return nil
				}
				if _, err = tx.Exec("INSERT INTO similarity_reviews(pair,actor,status,note) VALUES(?,?,?,?)", pair, q.user.Username, status, note); err != nil {
					return err
				}
				if _, err = tx.Exec("UPDATE similarity_pairs SET status=?,note=?,reviewer=?,reviewed=unixepoch() WHERE id=?", status, note, q.user.Username, pair); err != nil {
					return err
				}
				event["status"] = status
				return audit(tx, q.user, "similarity.review", event)
			}
			var gid int64
			var x, y, m string
			var first, second float64
			if err = tx.QueryRow("SELECT gid,a,b,matches,first,second FROM similarity_pairs WHERE id=?", pair).Scan(&gid, &x, &y, &m, &first, &second); err != nil {
				return err
			}
			if q.user.level() < admin {
				if q.contestMode != 0 {
					return denied
				}
				var count int
				if err = tx.QueryRow("SELECT count(*) FROM similarity_samples z JOIN submissions s ON s.id=z.submission WHERE z.gid=? AND z.token IN (?,?) AND s.activity=? AND "+staffSubmissionAccess, gid, x, y, c.ID, q.user.Username, q.user.ID).Scan(&count); err != nil {
					return err
				}
				if count != 2 {
					return denied
				}
			}
			sources, err := simReadSources(tx, gid, c.ID, x, y)
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, "/generate") {
				if p["detailState"] != "none" && p["detailState"] != "failed" {
					return nil
				}
				if _, err = tx.Exec("UPDATE similarity_pairs SET detail_state='queued' WHERE id=?", pair); err != nil {
					return err
				}
				return audit(tx, q.user, "similarity.generate", event)
			}
			if p["detail"] != true {
				return bad("请先生成对照")
			}
			out = object{"pair": p, "codeA": sources[x], "codeB": sources[y], "first": first, "second": second, "matches": json.RawMessage(m)}
			return audit(tx, q.user, "similarity.detail", event)
		})
		if err != nil {
			return nil, err
		}
		return out, nil
	}
}

func saveSimilarityTemplate(q *request) (any, error) {
	var in struct {
		Problem, Language string
		Template          *string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	lang := simLanguage(in.Language)
	if in.Template == nil || lang == "" || len(*in.Template) > 256<<10 || strings.ContainsRune(*in.Template, 0) {
		return nil, bad("请选择语言并提供不超过 256 KiB 的公共起始模板")
	}
	body := *in.Template
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := q.requireContestManager(tx, q.id()); err != nil {
			return err
		}
		var ok bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE activity=? AND problem=?)", q.id(), in.Problem).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return missing
		}
		if body == "" {
			if _, err := tx.Exec("DELETE FROM similarity_templates WHERE activity=? AND problem=? AND language=?", q.id(), in.Problem, lang); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec("INSERT INTO similarity_templates(activity,problem,language,template) VALUES(?,?,?,?) ON CONFLICT(activity,problem,language) DO UPDATE SET template=excluded.template WHERE template<>excluded.template", q.id(), in.Problem, lang, body); err != nil {
				return err
			}
		}
		return audit(tx, q.user, "similarity.template", object{"activity": q.id(), "problem": in.Problem, "language": lang, "digest": simHash(body), "deleted": body == ""})
	})
	return object{"digest": simHash(body)}, err
}
