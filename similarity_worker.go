package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/haoran37/HnieOJ-backend/internal/similarity"
)

func simEnqueue(tx *sql.Tx, c simContest, scope string, manual, force bool) (int64, bool, error) {
	var id int64
	var state string
	var gen int64
	err := tx.QueryRow(`SELECT id,state,generation FROM similarity_runs WHERE activity=? AND problem=? AND start=? AND end=? AND stale=0 ORDER BY id DESC LIMIT 1`, c.ID, scope, c.Start, c.End).Scan(&id, &state, &gen)
	if err != nil && err != sql.ErrNoRows {
		return 0, false, err
	}
	active := state == "waiting" || state == "queued" || state == "running"
	if active || err == nil && !force && (state != "cancelled" || !manual && gen == c.Generation) {
		if manual {
			_, err = tx.Exec("UPDATE similarity_runs SET manual=1 WHERE id=?", id)
		}
		return id, true, err
	}
	err = tx.QueryRow(`INSERT INTO similarity_runs(activity,start,end,generation,problem,manual,forced) VALUES(?,?,?,?,?,?,?) RETURNING id`, c.ID, c.Start, c.End, c.Generation, scope, manual, force).Scan(&id)
	return id, false, err
}

func simPending(db rowQuerier, c simContest) (bool, error) {
	var pending bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM submissions s JOIN items i ON i.activity=s.activity AND i.problem=s.problem
 WHERE s.activity=? AND s.created>=? AND s.created<? AND (s.status IN ('Pending','Running','Compiling')
 OR EXISTS(SELECT 1 FROM rejudge_items r WHERE r.submission=s.id AND r.revision=s.revision AND r.result IS NULL)))`, c.ID, c.Start, c.End).Scan(&pending)
	return pending, err
}

// Dirty markers coalesce a batch of rejudges. An unselected submission
// shouldn't invalidate an existing report.
func simRefresh(tx *sql.Tx, c simContest) error {
	var dirty bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM similarity_dirty WHERE activity=?)", c.ID).Scan(&dirty); err != nil || !dirty {
		return err
	}
	if pending, err := simPending(tx, c); err != nil || pending {
		return err
	}
	type old struct {
		id            int64
		problem, hash string
	}
	runs, err := list(tx, func(s scanner) (old, error) { var v old; err := s.Scan(&v.id, &v.problem, &v.hash); return v, err }, `SELECT id,problem,fingerprint FROM similarity_runs WHERE activity=? AND stale=0 AND fingerprint<>''`, c.ID)
	if err != nil {
		return err
	}
	hashes := map[string]string{}
	for _, r := range runs {
		if hashes[r.problem] == "" {
			snap, err := simSnapshotFor(tx, c, r.problem)
			if err != nil {
				return err
			}
			hashes[r.problem] = simHash(encode(snap))
		}
		if hashes[r.problem] != r.hash {
			if _, err = tx.Exec(`UPDATE similarity_runs SET stale=1,updated=unixepoch(),
 state=CASE WHEN state IN ('running','queued') THEN 'cancelled' ELSE state END,reason='输入已变更，请查看新报告或重新检测' WHERE id=?`, r.id); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec("DELETE FROM similarity_dirty WHERE activity=?", c.ID)
	return err
}

func simScanQueue(db *sql.DB) error {
	ids, err := list(db, func(s scanner) (int64, error) { var id int64; err := s.Scan(&id); return id, err }, `SELECT a.id FROM activities a
 WHERE a.kind='contest' AND a.end>0 AND a.end<=unixepoch() AND (
 EXISTS(SELECT 1 FROM similarity_dirty d WHERE d.activity=a.id AND d.changed<=unixepoch()-2)
 OR (a.auto_similarity=1 AND NOT EXISTS(SELECT 1 FROM similarity_runs r WHERE r.activity=a.id AND r.problem='' AND r.stale=0
 AND r.start=a.start AND r.end=a.end AND (r.state<>'cancelled' OR r.generation=a.similarity_generation))))`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		err = transaction(db, func(tx *sql.Tx) error {
			c, err := simReadContest(tx, id)
			if err != nil || c.End <= 0 || c.End > time.Now().Unix() {
				return err
			}
			if err = simRefresh(tx, c); err != nil {
				return err
			}
			if c.Auto {
				_, _, err = simEnqueue(tx, c, "", false, false)
			}
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func simReason(db *sql.DB, id int64, reason string) error {
	_, err := db.Exec("UPDATE similarity_runs SET reason=?,updated=unixepoch() WHERE id=? AND reason<>? AND state IN ('waiting','queued','running')", reason, id, reason)
	return err
}

func (a *app) simPrepare() error {
	type waiting struct {
		id, activity int64
		problem      string
	}
	entries, err := list(a.db, func(s scanner) (waiting, error) {
		var w waiting
		err := s.Scan(&w.id, &w.activity, &w.problem)
		return w, err
	}, `SELECT id,activity,problem FROM similarity_runs WHERE state='waiting' ORDER BY id`)
	if err != nil || len(entries) == 0 {
		return err
	}
	_, _, version, rtErr := a.jplagRuntime("")
	for _, w := range entries {
		c, err := simReadContest(a.db, w.activity)
		if err != nil {
			return err
		}
		pending, err := simPending(a.db, c)
		if err != nil {
			return err
		}
		switch {
		case pending:
			err = simReason(a.db, w.id, "等待评测或重判完成")
		case rtErr != nil:
			err = simReason(a.db, w.id, "等待查重程序安装、启用或自检通过")
		default:
			err = transaction(a.db, func(tx *sql.Tx) error {
				current, err := simReadContest(tx, w.activity)
				if err != nil || current != c || c.End <= 0 || c.End > time.Now().Unix() {
					return err
				}
				if pending, err := simPending(tx, c); err != nil || pending {
					return err
				}
				snap, err := simSnapshotFor(tx, c, w.problem)
				if err != nil {
					return err
				}
				if err = simFreeze(tx, w.id, version, snap); err != nil {
					return err
				}
				return simFinish(tx, w.id)
			})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func simFinish(tx *sql.Tx, id int64) error {
	var active, failed, partial, completed, omitted int
	if err := tx.QueryRow(`SELECT count(*) FILTER(WHERE state IN ('queued','running')),count(*) FILTER(WHERE state='failed'),
 count(*) FILTER(WHERE state IN ('partial','uncovered')),count(*) FILTER(WHERE state IN ('completed','partial')),
 (SELECT json_array_length(omissions) FROM similarity_runs WHERE id=?) FROM similarity_groups WHERE run=?`, id, id).Scan(&active, &failed, &partial, &completed, &omitted); err != nil {
		return err
	}
	state, reason := "completed", ""
	switch {
	case active > 0:
		return nil
	case completed == 0 && failed > 0:
		state, reason = "failed", "检测失败，请检查分组并重试"
	case completed == 0:
		state, reason = "uncovered", "无可比较分组，请查看未覆盖原因"
	case failed+partial+omitted > 0:
		state, reason = "partial", "存在未覆盖样本或失败分组"
	}
	_, err := tx.Exec("UPDATE similarity_runs SET state=?,reason=?,updated=unixepoch() WHERE id=? AND state IN ('running','queued')", state, reason, id)
	return err
}

type simJob struct {
	activity, run, gid, pair                    int64
	selected                                    int
	version, lang, template, templateHash, x, y string
}

func (a *app) simNext(ctx context.Context) error {
	var j simJob
	err := a.db.QueryRow(`SELECT r.activity,r.id,g.id,p.id,2,r.version,g.language,g.template,g.template_hash,p.a,p.b
 FROM similarity_pairs p JOIN similarity_groups g ON g.id=p.gid JOIN similarity_runs r ON r.id=g.run
 JOIN activities c ON c.id=r.activity WHERE p.detail_state='queued' AND c.end>0 AND c.end<=unixepoch() AND r.end<=unixepoch() ORDER BY p.id LIMIT 1`).Scan(&j.activity, &j.run, &j.gid, &j.pair, &j.selected, &j.version, &j.lang, &j.template, &j.templateHash, &j.x, &j.y)
	if err == sql.ErrNoRows {
		err = a.db.QueryRow(`SELECT r.activity,r.id,g.id,g.selected,r.version,g.language,g.template,g.template_hash
 FROM similarity_groups g JOIN similarity_runs r ON r.id=g.run
 WHERE r.state IN ('queued','running') AND g.state='queued' AND r.stale=0 AND NOT EXISTS(SELECT 1 FROM similarity_dirty WHERE activity=r.activity)
 ORDER BY r.id,g.id LIMIT 1`).Scan(&j.activity, &j.run, &j.gid, &j.selected, &j.version, &j.lang, &j.template, &j.templateHash)
	}
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var busy bool
	if err = a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM submissions WHERE status IN ('Pending','Running','Compiling'))").Scan(&busy); err != nil {
		return err
	}
	if busy {
		return simReason(a.db, j.run, "等待判题队列空闲")
	}
	if runtime.GOOS == "linux" {
		if jpFree(filepath.Dir(a.testRoot)) < 512<<20 {
			return simReason(a.db, j.run, "等待可用磁盘空间达到 512 MiB")
		}
		raw, err := os.ReadFile("/proc/meminfo")
		var available int64
		if err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "MemAvailable:") {
					_, _ = fmt.Sscanf(line, "MemAvailable: %d kB", &available)
					break
				}
			}
		}
		if available < 1<<20 {
			return simReason(a.db, j.run, "等待可用内存达到 1 GiB")
		}
	}
	jar, jdk, version, err := a.jplagRuntime(j.version)
	if err != nil || version != j.version {
		return simReason(a.db, j.run, "等待原版本就绪或恢复调度")
	}
	var tokens []string
	if j.pair != 0 {
		tokens = []string{j.x, j.y}
		err = changed(a.db.Exec("UPDATE similarity_pairs SET detail_state='running' WHERE id=? AND detail_state='queued'", j.pair))
	} else {
		err = transaction(a.db, func(tx *sql.Tx) error {
			if err := changed(tx.Exec("UPDATE similarity_runs SET state='running',reason='',updated=unixepoch() WHERE id=? AND state IN ('queued','running')", j.run)); err != nil {
				return err
			}
			return changed(tx.Exec("UPDATE similarity_groups SET state='running' WHERE id=? AND state='queued'", j.gid))
		})
	}
	if err != nil {
		return err
	}
	sources, err := simReadSources(a.db, j.gid, j.activity, tokens...)
	if err != nil || len(sources) != j.selected || simHash(j.template) != j.templateHash {
		return j.fail(a.db, "原始提交或模板缺失或已变更")
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	go j.watch(child, cancel, a.db)
	report, err := similarity.Run(child, jar, jdk, j.lang, sources, j.template)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		reason := "检测失败，可能超时、资源不足、样本过短或无法解析"
		if errors.Is(err, similarity.ErrIsolation) {
			reason = "运行隔离配置不可用"
		}
		return j.fail(a.db, reason)
	}
	if err = j.publish(a.db, sources, report); err != nil {
		return j.fail(a.db, "报告不完整、配对异常或导入失败")
	}
	return nil
}

func (j simJob) watch(ctx context.Context, cancel context.CancelFunc, db *sql.DB) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			var live bool
			err := db.QueryRowContext(ctx, `SELECT c.end>0 AND c.end<=unixepoch() AND (?<>0 OR r.state='running') FROM similarity_runs r JOIN activities c ON c.id=r.activity WHERE r.id=?`, j.pair, j.run).Scan(&live)
			if err != nil || !live {
				cancel()
				return
			}
		}
	}
}

func (j simJob) fail(db *sql.DB, reason string) error {
	return transaction(db, func(tx *sql.Tx) error {
		if j.pair > 0 {
			_, err := tx.Exec("UPDATE similarity_pairs SET detail_state='failed' WHERE id=? AND detail_state='running'", j.pair)
			return err
		}
		if _, err := tx.Exec("DELETE FROM similarity_pairs WHERE gid=?", j.gid); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE similarity_groups SET state='failed',reason=? WHERE id=? AND state='running'", reason, j.gid); err != nil {
			return err
		}
		return simFinish(tx, j.run)
	})
}

func simRecover(db *sql.DB) error {
	_, err := db.Exec(`DELETE FROM similarity_pairs WHERE gid IN (SELECT id FROM similarity_groups WHERE state IN ('running','cancelled'));
 UPDATE similarity_groups SET state='queued' WHERE state='running';
 UPDATE similarity_runs SET state='queued' WHERE state='running';
 UPDATE similarity_pairs SET detail_state='queued' WHERE detail_state='running';`)
	return err
}

func (a *app) similarityWorker(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		// Only this worker executes groups. Recover abandoned imports before dispatch.
		for _, step := range []func() error{func() error { return simRecover(a.db) }, func() error { return simScanQueue(a.db) }, a.simPrepare, func() error { return a.simNext(ctx) }} {
			if err := step(); err != nil {
				if ctx.Err() == nil {
					log.Print("查重调度暂时失败，将重试")
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
