package main

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

type contestAttempt struct {
	ID, Revision, Account, Person, Created int64
	Problem, Status, Team                  string
	Score                                  int
	InFlight                               bool
}

type contestFacts struct {
	Contest                   ratingContest
	Start                     int64
	Declared, Personal        bool
	Rule, Materials, Families string
	RuleVersion               int
	Attempts                  []contestAttempt
}

type contestPreview struct {
	Status       string   `json:"status"`
	Message      string   `json:"message"`
	Revision     int      `json:"revision"`
	Token        string   `json:"token"`
	Participants int      `json:"participants"`
	Families     int      `json:"families"`
	ACCount      int      `json:"acCount"`
	Rated        bool     `json:"rated"`
	CanConfirm   bool     `json:"canConfirm"`
	Rows         []object `json:"rows"`
	facts        contestFacts
	prior        string
}

// Group by resolved person, never by name. Preserve original attempts for
// auditing without reading source code, messages or judge details.
func (f *contestFacts) calculate(families int) (string, string) {
	c := &f.Contest
	c.Rows = nil
	c.AC = nil
	c.Rated = false
	c.OI = f.Rule == "OI"
	if !f.Personal {
		return "unrated", "团队或站外比赛不计个人成绩"
	}
	if f.Rule != "ACM" && !c.OI {
		return "pending", "赛制待核实"
	}
	index := map[int64]int{}
	accounts := map[int64]int64{}
	results := map[int64]map[string]int{}
	for _, s := range f.Attempts {
		if s.Team != "" {
			continue
		}
		if s.InFlight {
			return "pending", "等待重判完成"
		}
		switch s.Status {
		case "Accepted", "Wrong Answer", "Runtime Error", "Memory Limit Exceeded", "Time Limit Exceeded", "Output Limit Exceeded":
		case "Compile Error":
			continue
		default:
			return "pending", "等待评测完成或系统异常复核"
		}
		if s.Person == 0 {
			continue
		}
		if last, ok := accounts[s.Person]; ok && last != s.Account {
			return "pending", "同一人使用多个账号，请核实参赛身份"
		}
		accounts[s.Person] = s.Account
		if _, ok := index[s.Person]; !ok {
			index[s.Person] = len(c.Rows)
			c.Rows = append(c.Rows, ratingRow{UID: s.Person})
			results[s.Person] = map[string]int{}
		}
		row := &c.Rows[index[s.Person]]
		scores := results[s.Person]
		prev := scores[s.Problem]
		if s.Status == "Accepted" {
			c.AC = append(c.AC, ratingAC{UID: s.Person, Submission: s.ID, Created: s.Created, Problem: s.Problem})
		}
		if c.OI {
			row.Score += max(0, s.Score-prev)
			scores[s.Problem] = max(prev, s.Score)
		} else if prev <= 0 {
			if s.Status == "Accepted" {
				row.Score++
				row.Penalty += int((s.Created-f.Start)/60) - prev*20
				scores[s.Problem] = 1
			} else {
				scores[s.Problem]--
			}
		}
	}
	slices.SortFunc(c.Rows, func(a, b ratingRow) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		if a.Penalty != b.Penalty {
			return a.Penalty - b.Penalty
		}
		return int(a.UID - b.UID)
	})
	switch {
	case !f.Declared:
		return "unrated", "赛前未声明计分，仅认领可公开的个人练习"
	case families < 2:
		return "unrated", "有效独立题族不足两个"
	case len(c.Rows) < 2:
		return "no_evidence", "有效个人不足两人"
	case c.Rows[0].Score == c.Rows[len(c.Rows)-1].Score:
		return "no_evidence", "主成绩相同，罚时不单独产生计分"
	default:
		c.Rated = true
		return "rated", "最终个人榜满足计分条件"
	}
}

func readContestFacts(tx *sql.Tx, id int64) (contestPreview, error) {
	p := contestPreview{Rows: []object{}}
	f := &p.facts
	c := &f.Contest
	c.ID = id
	var ended bool
	err := tx.QueryRow(`SELECT a.start,a.end,a.end>0 AND a.end<=unixepoch(),p.enabled,
 p.personal AND a.teamSize=1 AND a.scope<>'EXTERNAL',a.rule,p.materials,p.rule_version,p.families,p.revision,coalesce(r.token,''),
 (SELECT count(DISTINCT pf.family) FROM items i JOIN problem_family pf ON pf.problem=i.problem WHERE i.activity=a.id)
 FROM activities a JOIN contest_rating_policy p ON p.activity=a.id
 LEFT JOIN contest_rating_revision r ON r.activity=p.activity AND r.revision=p.revision WHERE a.id=? AND a.kind='contest'`, id).
		Scan(&f.Start, &c.End, &ended, &f.Declared, &f.Personal, &f.Rule, &f.Materials, &f.RuleVersion, &f.Families, &p.Revision, &p.prior, &p.Families)
	if err == sql.ErrNoRows {
		p.Status, p.Message = "legacy", "旧比赛不追溯计分"
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if !ended {
		p.Status, p.Message = "pending", "比赛尚未结束"
		return p, nil
	}
	if f.Personal {
		f.Attempts, err = list(tx, func(s scanner) (contestAttempt, error) {
			var v contestAttempt
			err := s.Scan(&v.ID, &v.Revision, &v.Account, &v.Person, &v.Created, &v.Problem, &v.Status, &v.Team, &v.Score, &v.InFlight)
			return v, err
		}, `SELECT s.id,s.revision,u.id,CASE
   WHEN u.account_type<>'personal' OR u.role NOT IN ('STUDENT','TEACHER','TA') THEN 0
   WHEN u.contest_id=0 THEN u.id
   WHEN u.contest_id=s.activity AND person.contest_id=0 AND person.account_type='personal' AND person.role IN ('STUDENT','TEACHER','TA') THEN person.id ELSE 0 END,
   s.created,s.problem,s.status,coalesce(s.contest_team,''),s.score,
   EXISTS(SELECT 1 FROM rejudge_items ri WHERE ri.submission=s.id AND ri.revision=s.revision AND ri.result IS NULL)
   FROM submissions s JOIN items i ON i.activity=s.activity AND i.problem=s.problem
   JOIN users u ON u.id=coalesce(s.contest_uid,s.uid)
   LEFT JOIN contest_rating_binding b ON b.activity=s.activity AND b.account=u.id
   LEFT JOIN users person ON person.id=b.person
   WHERE s.activity=? AND s.created>=? AND s.created<? ORDER BY s.created,s.id`, id, f.Start, c.End)
		if err != nil {
			return p, err
		}
	}
	p.Status, p.Message = f.calculate(p.Families)
	if p.Status == "pending" {
		return p, nil
	}
	p.Participants = len(c.Rows)
	p.Rated = c.Rated
	for _, row := range c.Rows {
		p.Rows = append(p.Rows, object{"uid": row.UID, "score": row.Score, "penalty": row.Penalty})
	}
	p.Token = hex.EncodeToString(digest(encode(f)))
	p.CanConfirm = f.Declared && p.Token != p.prior
	if p.Revision > 0 {
		if p.Token == p.prior {
			p.Status = "confirmed"
			p.Message = "已确认。" + p.Message
		} else {
			p.Status = "changed"
			p.Message = "赛果变化，请复核并说明修订原因。" + p.Message
		}
	}
	return p, nil
}

// Publication is independent of confirmation. Check the current visibility
// of each problem even when replaying an old immutable contest snapshot.
func publicContestAC(tx *sql.Tx, c *ratingContest) error {
	if len(c.AC) == 0 {
		return nil
	}
	rows, err := tx.Query(`SELECT i.problem,pf.visible_since FROM activities a JOIN items i ON i.activity=a.id
 JOIN problems p ON p.id=i.problem JOIN problem_family pf ON pf.problem=i.problem
 WHERE a.id=? AND a.public AND a.access_mode IN ('open','register') AND NOT a.restricted AND NOT a.rank_private AND p.public`, c.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	visible := map[string]int64{}
	for rows.Next() {
		var problem string
		var since int64
		if err := rows.Scan(&problem, &since); err != nil {
			return err
		}
		visible[problem] = since
	}
	if err := rows.Err(); err != nil {
		return err
	}
	ac := c.AC[:0]
	for _, v := range c.AC {
		if since, ok := visible[v.Problem]; ok {
			if since > c.End {
				v.Created = since
			}
			ac = append(ac, v)
		}
	}
	c.AC = ac
	return nil
}

func ratingContests(db *sql.DB) ([]ratingContest, error) {
	out := []ratingContest{}
	err := func() error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		type record struct {
			id       int64
			declared bool
			snapshot string
		}
		records, err := list(tx, func(s scanner) (record, error) {
			var v record
			err := s.Scan(&v.id, &v.declared, &v.snapshot)
			return v, err
		}, `SELECT a.id,p.enabled,coalesce(r.snapshot,'') FROM activities a JOIN contest_rating_policy p ON p.activity=a.id
   LEFT JOIN contest_rating_revision r ON r.activity=p.activity AND r.revision=p.revision
   WHERE a.kind='contest' AND p.personal AND a.end>0 AND a.end<=unixepoch() AND (NOT p.enabled OR p.revision>0)
   ORDER BY a.end,a.id`)
		if err != nil {
			return err
		}
		for _, rec := range records {
			var c ratingContest
			if rec.declared {
				var frozen struct{ Contest ratingContest }
				if err := json.Unmarshal([]byte(rec.snapshot), &frozen); err != nil {
					return err
				}
				c = frozen.Contest
			} else {
				p, err := readContestFacts(tx, rec.id)
				if err != nil {
					return err
				}
				if p.Status == "pending" {
					continue
				}
				c = p.facts.Contest
			}
			if err := publicContestAC(tx, &c); err != nil {
				return err
			}
			out = append(out, c)
		}
		return nil
	}()
	return out, err
}

func (a *app) contestRatingRoutes(add registrar) {
	add("GET /api/admin/activities/{id}/rating-preview", teacher, func(q *request) (any, error) {
		var p contestPreview
		err := transaction(q.db, func(tx *sql.Tx) error {
			if err := q.requireContestManager(tx, q.id()); err != nil {
				return err
			}
			var err error
			p, err = readContestFacts(tx, q.id())
			if err != nil {
				return err
			}
			if err := publicContestAC(tx, &p.facts.Contest); err != nil {
				return err
			}
			p.ACCount = len(p.facts.Contest.AC)
			return nil
		})
		return p, err
	})
	add("POST /api/admin/activities/{id}/rating-confirm", teacher, confirmContestRating)
	add("PUT /api/admin/activities/{id}/rating-binding", admin, bindContestRating)
}

func confirmContestRating(q *request) (any, error) {
	var in struct {
		Token, Reason string
		Revision      int
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Token == "" || len(in.Reason) > 1500 || (in.Revision > 0 && in.Reason == "") {
		return nil, bad("请先预览，修订须填写原因")
	}
	id := q.id()
	var revision int
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := q.requireContestManager(tx, id); err != nil {
			return err
		}
		p, err := readContestFacts(tx, id)
		if err != nil {
			return err
		}
		if p.Token != in.Token {
			return problemError{409, "赛果已变更，请重新预览"}
		}
		if p.prior == in.Token && p.Revision == in.Revision+1 {
			revision = p.Revision
			return nil
		}
		if !p.CanConfirm || p.Revision != in.Revision {
			return problemError{409, "当前赛果不可确认，请刷新预览"}
		}
		for _, s := range p.facts.Attempts {
			if s.Account == q.user.ID || s.Person == q.user.ID {
				return denied
			}
		}
		revision = p.Revision + 1
		if _, err := tx.Exec("INSERT INTO contest_rating_revision(activity,revision,token,actor,reason,snapshot) VALUES(?,?,?,?,?,?)", id, revision, p.Token, q.user.ID, in.Reason, encode(p.facts)); err != nil {
			return err
		}
		if err := changed(tx.Exec("UPDATE contest_rating_policy SET revision=? WHERE activity=? AND revision=?", revision, id, p.Revision)); err != nil {
			return err
		}
		if err := markContestRating(tx, id); err != nil {
			return err
		}
		return audit(tx, q.user, "contest.rating.confirm", object{"id": id, "revision": revision, "reason": in.Reason, "rated": p.Rated, "participants": p.Participants})
	})
	return object{"revision": revision}, err
}
