package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"
)

type scoreFamily struct {
	Family     string
	Difficulty int
	Since      int64
}
type scoreStep struct {
	Activity      int64
	At            int64
	Reason        string
	Before, After any
	P, H, E       float64
}
type scoreBook struct {
	*ratingState
	Steps   []scoreStep
	Results map[int64]performance
}

func (b *scoreBook) record(at int64, reason string, before any) {
	b.Peak = max(b.Peak, b.value())
	step := scoreStep{0, at, reason, before, b.display(), b.P, b.H, b.E}
	if reason == "期初成果" && len(b.Steps) > 0 && b.Steps[len(b.Steps)-1].Reason == reason {
		step.Before = nil
		b.Steps[len(b.Steps)-1] = step
	} else {
		b.Steps = append(b.Steps, step)
	}
}

type scoreInput struct {
	Families    map[string]scoreFamily
	AC          []ratingAC
	Contests    []ratingContest
	Opening     int64
	Adjustments []difficultyChange
}
type difficultyChange struct {
	At     int64
	Values map[string]int
}

func replayRating(data scoreInput) map[int64]*scoreBook {
	books := map[int64]*scoreBook{}
	states := map[int64]*ratingState{}
	get := func(uid int64) *scoreBook {
		if books[uid] == nil {
			states[uid] = initialRating()
			books[uid] = &scoreBook{ratingState: states[uid], Results: map[int64]performance{}}
		}
		return books[uid]
	}
	type action struct {
		at, id int64
		kind   int
		index  int
	}
	var events []action
	for i, c := range data.Contests {
		events = append(events, action{c.End, c.ID, 0, i})
		for _, v := range c.AC {
			if f, ok := data.Families[v.Problem]; ok && f.Since > c.End {
				data.AC = append(data.AC, v)
			}
		}
	}
	for i, v := range data.AC {
		events = append(events, action{max(v.Created, data.Families[v.Problem].Since), v.Submission, 1, i})
	}
	for i, v := range data.Adjustments {
		events = append(events, action{v.At, int64(i), 2, i})
	}
	sort.Slice(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.at != b.at {
			return a.at < b.at
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		return a.id < b.id
	})
	levels := map[string]int{}
	solve := func(v ratingAC, at int64) bool {
		f, ok := data.Families[v.Problem]
		if !ok || f.Since > at || f.Difficulty == 0 {
			return false
		}
		d := f.Difficulty
		if x := levels[f.Family]; x > 0 {
			d = x
		}
		v.Created = at
		return get(v.UID).solve(f.Family, d, v)
	}
	for _, e := range events {
		switch e.kind {
		case 0:
			c := data.Contests[e.index]
			before := map[int64]any{}
			for _, r := range c.Rows {
				before[r.UID] = get(r.UID).display()
			}
			for _, v := range c.AC {
				before[v.UID] = get(v.UID).display()
			}
			changed := map[int64]bool{}
			if c.Rated {
				for uid, r := range settle(c.Rows, c.OI, states) {
					get(uid).Results[c.ID] = r
					changed[uid] = true
				}
			}
			sort.Slice(c.AC, func(i, j int) bool {
				a, b := c.AC[i], c.AC[j]
				return a.Created < b.Created || a.Created == b.Created && a.Submission < b.Submission
			})
			for _, v := range c.AC {
				if solve(v, e.at) {
					changed[v.UID] = true
				}
			}
			for uid := range changed {
				b := get(uid)
				b.record(e.at, "比赛结算", before[uid])
				b.Steps[len(b.Steps)-1].Activity = c.ID
			}
		case 1:
			v := data.AC[e.index]
			b := get(v.UID)
			before := b.display()
			if solve(v, e.at) {
				reason := "解题"
				if v.Submission <= data.Opening && data.Families[v.Problem].Since == 0 {
					reason = "期初成果"
				}
				b.record(e.at, reason, before)
			}
		case 2:
			for family, d := range data.Adjustments[e.index].Values {
				levels[family] = d
			}
			for _, b := range books {
				before := b.display()
				counts := map[int]int{}
				for family, v := range b.Solved {
					d := levels[family]
					if d == 0 {
						d = data.Families[v.Problem].Difficulty
					}
					counts[d]++
				}
				b.Counts = counts
				if p := practice(counts); p != b.P {
					b.P = p
					b.record(e.at, "题难校准", before)
				}
			}
		}
	}
	return books
}

type scorePlan struct {
	Current, Watermark, Previous, Opening int64
	Users, Authors                        map[int64]bool
	Full, AllVotes                        bool
	Books                                 map[int64]*scoreBook
	Sizes                                 map[int64]int
	Reason                                string
}

func scorePlanFor(db *sql.DB) (p scorePlan, err error) {
	p.Users = map[int64]bool{}
	p.Authors = map[int64]bool{}
	p.Sizes = map[int64]int{}
	err = db.QueryRow(`SELECT current,opening,coalesce((SELECT watermark FROM score_release WHERE id=current),0),coalesce((SELECT max(id) FROM score_event),0) FROM score_job`).Scan(&p.Current, &p.Opening, &p.Previous, &p.Watermark)
	if err != nil || p.Previous == p.Watermark {
		return
	}
	rows, err := db.Query(`SELECT DISTINCT kind,uid,activity FROM score_event e WHERE id>? AND id<=? AND
 (activity=0 OR kind NOT IN ('submit','revision','delete') OR EXISTS(
 SELECT 1 FROM contest_rating_policy p JOIN activities a ON a.id=p.activity
 WHERE p.activity=e.activity AND NOT p.enabled AND p.personal AND a.end<=unixepoch()))`, p.Previous, p.Watermark)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	p.Reason = "成果更新"
	for rows.Next() {
		var kind string
		var uid, activity int64
		if err = rows.Scan(&kind, &uid, &activity); err != nil {
			return
		}
		switch kind {
		case "grade":
			continue
		case "vote":
			if uid == 0 {
				p.AllVotes = true
			} else {
				p.Authors[uid] = true
			}
		case "difficulty":
			p.Full = true
			p.Reason = "题难或题族调整"
		case "contest", "withdraw":
			p.Full = true
			p.Reason = "赛果确认或修订"
		case "rebuild":
			p.Full = true
			p.AllVotes = true
			p.Reason = "重新计算"
		case "opening":
			p.Full = true
			p.AllVotes = true
			p.Reason = "期初成果"
		case "submit", "revision", "delete":
			if activity != 0 {
				p.Full = true
			} else {
				p.Users[uid] = true
			}
		default:
			p.Full = true
		}
	}
	if err = rows.Err(); err != nil {
		return
	}
	if p.AllVotes {
		p.Authors = nil
	}
	if !p.Full && len(p.Users) == 0 {
		return
	}
	data := scoreInput{Opening: p.Opening}
	data.Contests, err = ratingContests(db)
	if err != nil {
		return
	}
	// Include the whole connected personal field, even when a correction changes only internal state.
	if !p.Full {
		for again := true; again; {
			again = false
			for _, c := range data.Contests {
				if !c.Rated || !slices.ContainsFunc(c.Rows, func(v ratingRow) bool { return p.Users[v.UID] }) {
					continue
				}
				for _, r := range c.Rows {
					if !p.Users[r.UID] {
						p.Users[r.UID] = true
						again = true
					}
				}
			}
		}
		for i, c := range data.Contests {
			data.Contests[i].Rows = slices.DeleteFunc(c.Rows, func(r ratingRow) bool { return !p.Users[r.UID] })
			data.Contests[i].AC = slices.DeleteFunc(c.AC, func(v ratingAC) bool { return !p.Users[v.UID] })
		}
	}
	for _, c := range data.Contests {
		p.Sizes[c.ID] = len(c.Rows)
	}
	data.Families = map[string]scoreFamily{}
	_, err = list(db, func(s scanner) (int, error) {
		var id string
		var f scoreFamily
		e := s.Scan(&id, &f.Family, &f.Difficulty, &f.Since)
		data.Families[id] = f
		return 0, e
	}, `SELECT f.problem,f.family,f.difficulty,f.visible_since FROM problem_family f JOIN problems p ON f.problem=p.id WHERE p.public`)
	if err != nil {
		return
	}
	data.Adjustments, err = difficultyChanges(db)
	if err != nil {
		return
	}
	stmt := `SELECT s.uid,s.id,s.created,s.problem FROM submissions s JOIN users u ON u.id=s.uid JOIN problems pr ON pr.id=s.problem
 WHERE s.activity IS NULL AND s.contest_uid IS NULL AND s.status='Accepted' AND u.contest_id=0 AND u.account_type='personal' AND pr.public`
	var args []any
	if !p.Full {
		stmt += " AND s.uid IN (SELECT key FROM json_each(?))"
		args = append(args, encode(p.Users))
	}
	data.AC, err = list(db, func(s scanner) (ratingAC, error) {
		var v ratingAC
		e := s.Scan(&v.UID, &v.Submission, &v.Created, &v.Problem)
		return v, e
	}, stmt, args...)
	if err != nil {
		return
	}
	p.Books = replayRating(data)
	if p.Full {
		ids, e := list(db, func(s scanner) (int64, error) { var id int64; e := s.Scan(&id); return id, e }, "SELECT uid FROM rating_current")
		if e != nil {
			return p, e
		}
		for _, id := range ids {
			p.Users[id] = true
		}
	}
	for id := range p.Books {
		p.Users[id] = true
	}
	return
}

var scoreConflict = errors.New("评分输入已变化，等待重新计算")

// Only grade (ignored by replay) and positive-author votes can follow
// the plan. Staging never reads contribution inputs. At publication,
// absorb the entire tail if any author would otherwise read past the cut.
func (p *scorePlan) validate(tx *sql.Tx, final bool) error {
	var ok bool
	if err := tx.QueryRow(`SELECT current=? AND opening=? AND ? > current
		AND NOT EXISTS(SELECT 1 FROM score_release WHERE id>current)
 AND EXISTS(SELECT 1 FROM score_event WHERE id=?)
		FROM score_job WHERE id=1`, p.Current, p.Opening, p.Watermark, p.Watermark).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return scoreConflict
	}
	rows, err := tx.Query("SELECT id,kind,uid FROM score_event WHERE id>? ORDER BY id", p.Watermark)
	if err != nil {
		return err
	}
	defer rows.Close()
	var end int64
	var absorb bool
	var tail map[int64]bool
	for rows.Next() {
		var kind string
		var uid int64
		if err := rows.Scan(&end, &kind, &uid); err != nil {
			return err
		}
		if kind == "grade" {
			continue
		}
		if kind != "vote" || uid <= 0 {
			return scoreConflict
		}
		if final {
			absorb = absorb || p.AllVotes || p.Authors[uid]
			if !p.AllVotes {
				if tail == nil {
					tail = make(map[int64]bool)
				}
				tail[uid] = true
			}
		}
	}
	if err := rows.Err(); err != nil || !absorb {
		return err
	}
	if !p.AllVotes {
		maps.Copy(tail, p.Authors)
		p.Authors = tail
	}
	// Verify each user's bundle before moving children and then state.
	if len(p.Users) > 0 {
		counts := make(map[int64][3]int, len(p.Users))
		var totals [3]int64
		for uid := range p.Users {
			b := p.book(uid)
			counts[uid] = [3]int{len(b.Solved), len(b.Steps), len(b.Results)}
			for i, n := range counts[uid] {
				totals[i] += int64(n)
			}
		}
		var valid bool
		if err := tx.QueryRow(`SELECT NOT EXISTS(
        SELECT 1 FROM json_each(?) j WHERE
        NOT EXISTS(SELECT 1 FROM rating_state WHERE uid=CAST(j.key AS INTEGER) AND release=?)
        OR (SELECT count(*) FROM practice_first WHERE uid=CAST(j.key AS INTEGER) AND release=?)<>json_extract(j.value,'$[0]')
        OR (SELECT count(*) FROM rating_history WHERE uid=CAST(j.key AS INTEGER) AND release=?)<>json_extract(j.value,'$[1]')
        OR (SELECT count(*) FROM contest_rating_result WHERE uid=CAST(j.key AS INTEGER) AND release=?)<>json_extract(j.value,'$[2]'))`,
			encode(counts), p.Watermark, p.Watermark, p.Watermark, p.Watermark).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return scoreConflict
		}
		for i, table := range scoreChildren {
			res, err := tx.Exec("UPDATE "+table+" SET release=? WHERE release=? AND uid IN (SELECT uid FROM rating_state WHERE release=?)", end, p.Watermark, p.Watermark)
			if err := scoreRows(totals[i], res, err); err != nil {
				return err
			}
		}
		res, err := tx.Exec("UPDATE rating_state SET release=? WHERE release=?", end, p.Watermark)
		if err := scoreRows(int64(len(p.Users)), res, err); err != nil {
			return err
		}
	}
	p.Watermark = end
	return nil
}

func scoreRows(want int64, res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != want {
		return scoreConflict
	}
	return nil
}

var scoreChildren = [...]string{"practice_first", "rating_history", "contest_rating_result"}

func (p scorePlan) book(uid int64) *scoreBook {
	if b := p.Books[uid]; b != nil {
		return b
	}
	return &scoreBook{ratingState: initialRating()}
}

// Serialize retries under M1's single-worker contract. Each committed stage
// writes state and children together. validate rejects any published id above
// current, so a future state key identifies an abandoned bundle before staging.
var scorePublisher sync.Mutex

func (p scorePlan) discardStaging(db *sql.DB) error {
	for {
		var n int
		err := transaction(db, func(tx *sql.Tx) error {
			if err := p.validate(tx, false); err != nil {
				return err
			}
			keys, err := list(tx, func(s scanner) ([2]int64, error) {
				var k [2]int64
				err := s.Scan(&k[0], &k[1])
				return k, err
			}, `SELECT uid,release FROM rating_state WHERE release>? AND release<=(SELECT max(id) FROM score_event)
               ORDER BY release,uid LIMIT 40`, p.Current)
			if err != nil {
				return err
			}
			n = len(keys)
			for _, k := range keys {
				for _, table := range scoreChildren {
					if _, err := tx.Exec("DELETE FROM "+table+" WHERE uid=? AND release=?", k[0], k[1]); err != nil {
						return err
					}
				}
				res, err := tx.Exec("DELETE FROM rating_state WHERE uid=? AND release=?", k[0], k[1])
				if err := scoreRows(1, res, err); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil || n < 40 {
			return err
		}
	}
}

func (p scorePlan) stage(tx *sql.Tx, uid int64) error {
	b := p.book(uid)
	rev := p.Watermark
	for _, table := range scoreChildren {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE uid=? AND release=?", uid, rev); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("INSERT OR REPLACE INTO rating_state VALUES(?,?,?,?,?,?,?,?,?,?)", uid, rev, b.display(), b.P, b.H, b.E, b.K, b.Peak, len(b.Solved), encode([]float64{b.C, b.M, b.W})); err != nil {
		return err
	}
	for family, v := range b.Solved {
		if _, err := tx.Exec("INSERT INTO practice_first VALUES(?,?,?,?,?)", uid, rev, family, v.Submission, v.Created); err != nil {
			return err
		}
	}
	for i, v := range b.Steps {
		if _, err := tx.Exec("INSERT INTO rating_history VALUES(?,?,?,?,?,?,?,?,?,?,?)", uid, rev, i, v.At, v.Reason, v.Before, v.After, v.H, v.P, v.E, v.Activity); err != nil {
			return err
		}
	}
	for id, r := range b.Results {
		if _, err := tx.Exec("INSERT INTO contest_rating_result VALUES(?,?,?,?,?)", id, rev, uid, p.Sizes[id], encode(r)); err != nil {
			return err
		}
	}
	return nil
}
func (p scorePlan) publish(db *sql.DB) error {
	if p.Watermark == p.Previous {
		return nil
	}
	scorePublisher.Lock()
	defer scorePublisher.Unlock()
	if err := p.discardStaging(db); err != nil {
		return err
	}
	ids := make([]int64, 0, len(p.Users))
	for uid := range p.Users {
		ids = append(ids, uid)
	}
	for chunk := range slices.Chunk(ids, 40) {
		if err := transaction(db, func(tx *sql.Tx) error {
			if err := p.validate(tx, false); err != nil {
				return err
			}
			for _, id := range chunk {
				if err := p.stage(tx, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return transaction(db, func(tx *sql.Tx) error {
		if err := p.validate(tx, true); err != nil {
			return err
		}
		rev := p.Watermark
		res, err := tx.Exec("INSERT INTO score_release(id,watermark,people,reason) VALUES(?,?,?,?)", rev, rev, len(ids), p.Reason)
		if err = scoreRows(1, res, err); err != nil {
			return err
		}
		res, err = tx.Exec("INSERT OR REPLACE INTO rating_current SELECT uid,release,points FROM rating_state WHERE release=?", rev)
		if err = scoreRows(int64(len(ids)), res, err); err != nil {
			return err
		}
		if p.AllVotes || len(p.Authors) > 0 {
			if err = publishContribution(tx, rev, p.Authors); err != nil {
				return err
			}
		}
		res, err = tx.Exec("UPDATE score_job SET current=?,error='',attempts=0,lease=0 WHERE id=1 AND current=?", rev, p.Current)
		return scoreRows(1, res, err)
	})
}
func (a *app) scoreTick() error {
	_, err := a.db.Exec(`INSERT INTO score_event(kind,activity)
 SELECT 'ended',a.id FROM activities a JOIN contest_rating_policy c ON c.activity=a.id
 WHERE a.end>0 AND a.end<=unixepoch() AND NOT EXISTS(SELECT 1 FROM score_event e WHERE e.kind='ended' AND e.activity=a.id AND e.at>=a.end)`)
	if err != nil {
		return err
	}
	p, err := scorePlanFor(a.rdb())
	if err != nil {
		return err
	}
	return p.publish(a.db)
}
func (a *app) scoreWorker(ctx context.Context) {
	for {
		delay := 2 * time.Second
		if err := a.scoreTick(); err != nil && !errors.Is(err, scoreConflict) {
			if _, recordErr := a.db.Exec("UPDATE score_job SET attempts=attempts+1,error=?", err.Error()); recordErr != nil {
				log.Printf("score tick: %v; recording failure: %v", err, recordErr)
			}
			delay = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
