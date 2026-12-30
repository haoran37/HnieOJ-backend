package main

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

type simContest struct {
	ID, Start, End, Generation int64
	Rule                       string
	Auto                       bool
}

func simReadContest(db rowQuerier, id int64) (c simContest, err error) {
	c.ID = id
	err = db.QueryRow("SELECT start,end,similarity_generation,rule,auto_similarity FROM activities WHERE kind='contest' AND id=?", id).Scan(&c.Start, &c.End, &c.Generation, &c.Rule, &c.Auto)
	return
}

func simLanguage(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "cpp", "cpp17", "c++", "c++17":
		return "cpp"
	case "c", "c11":
		return "c"
	case "java", "java17":
		return "java"
	case "go":
		return "go"
	case "python3", "py", "python":
		return "python3"
	}
	return ""
}

type simSample struct {
	ID, Revision, Size          int64
	Subject, Label, Hash, Token string
	Identity                    string
}
type simGroup struct {
	Problem, Language, Template string
	Version                     int64
	Samples                     []simSample
}
type simSnapshot struct {
	Start, End int64
	Groups     []*simGroup
	Omissions  []object
}

func simHash(v string) string { return fmt.Sprintf("%x", digest(v)) }

// Preserve the original board identity even after a transfer. Shared owners
// or overlapping team rosters make both identities unsafe to compare.
func simSnapshotFor(db rowQuerier, c simContest, scope string) (simSnapshot, error) {
	snap := simSnapshot{Start: c.Start, End: c.End, Groups: []*simGroup{}, Omissions: []object{}}
	type candidate struct {
		simSample
		Problem, Language, Status string
		Score                     int
	}
	roster, err := list(db, func(s scanner) ([2]int64, error) { var v [2]int64; err := s.Scan(&v[0], &v[1]); return v, err }, `SELECT team_uid,member_uid FROM team_account_members JOIN users ON users.id=team_uid WHERE contest_id=?1 UNION SELECT account,person FROM contest_rating_binding WHERE activity=?1 ORDER BY 1,2`, c.ID)
	if err != nil {
		return snap, err
	}
	members := map[int64][]int64{}
	for _, r := range roster {
		members[r[0]] = append(members[r[0]], r[1])
	}
	owner := map[int64]string{}
	conflict := map[string]bool{}
	best := map[[2]string]candidate{}
	reasons := map[[2]string]string{}
	keys := [][2]string{}
	rows, err := db.Query(`SELECT s.id,s.revision,s.problem,s.language,s.status,s.score,s.uid,u.id,u.username,u.name,u.account_type,u.contest_id,coalesce(s.contest_team,'')
 FROM submissions s JOIN users u ON u.id=coalesce(s.contest_uid,s.uid)
 JOIN items i ON i.activity=s.activity AND i.problem=s.problem
 WHERE s.activity=? AND s.created>=? AND s.created<? ORDER BY s.created,s.id`, c.ID, c.Start, c.End)
	if err != nil {
		return snap, err
	}
	defer rows.Close()
	for rows.Next() {
		var x candidate
		var uid, original, cid int64
		var username, name, kind, team string
		if err = rows.Scan(&x.ID, &x.Revision, &x.Problem, &x.Language, &x.Status, &x.Score, &uid, &original, &username, &name, &kind, &cid, &team); err != nil {
			return snap, err
		}
		x.Subject = fmt.Sprint("U", original)
		x.Label = username + " · " + name
		if team != "" {
			x.Subject = "T" + team
			x.Label = "队伍 · " + team
		}
		if cid != 0 && cid != c.ID || kind == "team" && cid != c.ID {
			conflict[x.Subject] = true
		}
		ids := append([]int64{uid, original}, members[original]...)
		x.Identity = simHash(encode(ids))
		for _, id := range ids {
			if prev := owner[id]; prev != "" && prev != x.Subject {
				conflict[prev] = true
				conflict[x.Subject] = true
			}
			owner[id] = x.Subject
		}
		if scope != "" && scope != x.Problem {
			continue
		}
		k := [2]string{x.Problem, x.Subject}
		if _, ok := best[k]; !ok {
			keys = append(keys, k)
			best[k] = x
			reasons[k] = "无有效正分或通过记录"
		}
		switch x.Status {
		case "Accepted", "Wrong Answer", "Runtime Error", "Memory Limit Exceeded", "Time Limit Exceeded", "Output Limit Exceeded":
			if c.Rule == "OI" && x.Score > 0 && (reasons[k] != "" || x.Score > best[k].Score) || c.Rule != "OI" && x.Status == "Accepted" && reasons[k] != "" {
				best[k] = x
				reasons[k] = ""
			}
		case "System Error", "Judge Error":
			if reasons[k] != "" {
				reasons[k] = "评测系统错误"
			}
		}
	}
	if err = rows.Err(); err != nil {
		return snap, err
	}
	groups := map[[2]string]*simGroup{}
	for _, k := range keys {
		x := best[k]
		lang := simLanguage(x.Language)
		reason := reasons[k]
		if reason == "" && lang == "" {
			reason = "不支持该语言"
		}
		if conflict[x.Subject] {
			reason = "参赛身份或队员归属冲突"
		}
		if reason != "" {
			snap.Omissions = append(snap.Omissions, object{"problem": x.Problem, "name": x.Label, "reason": reason})
			continue
		}
		key := [2]string{x.Problem, lang}
		g := groups[key]
		if g == nil {
			g = &simGroup{Problem: x.Problem, Language: lang}
			if err = db.QueryRow(`SELECT updated,coalesce((SELECT template FROM similarity_templates WHERE activity=? AND problem=p.id AND language=?),'') FROM problems p WHERE id=?`, c.ID, lang, x.Problem).Scan(&g.Version, &g.Template); err != nil {
				return snap, err
			}
			groups[key] = g
			snap.Groups = append(snap.Groups, g)
		}
		var code string
		if err = db.QueryRow("SELECT code FROM submissions WHERE id=?", x.ID).Scan(&code); err != nil {
			return snap, err
		}
		x.Size = int64(len(code))
		x.Hash = simHash(code)
		x.Token = fmt.Sprint("s", x.ID)
		g.Samples = append(g.Samples, x.simSample)
	}
	return snap, nil
}

func simGroupState(g *simGroup) (string, string) {
	n := len(g.Samples)
	size := int64(len(g.Template))
	for _, s := range g.Samples {
		if s.Size > 256<<10 {
			return "uncovered", "单份代码超出 256 KiB 预算"
		}
		size += s.Size
	}
	if n < 2 {
		return "uncovered", "不足两份有效提交"
	}
	if n > 100 || n*(n-1)/2 > 4950 || size > 8<<20 {
		return "uncovered", "超出预算（100 份、4950 对或 8 MiB）"
	}
	return "queued", ""
}

func simFreeze(tx *sql.Tx, id int64, version string, snap simSnapshot) error {
	var activity int64
	var forced bool
	if err := tx.QueryRow("SELECT activity,forced FROM similarity_runs WHERE id=? AND state='waiting'", id).Scan(&activity, &forced); err != nil {
		return err
	}
	for _, g := range snap.Groups {
		state, reason := simGroupState(g)
		hash := simHash(encode(g))
		var gid int64
		err := tx.QueryRow(`INSERT INTO similarity_groups(run,problem,problem_version,language,fingerprint,template,template_hash,state,reason,selected)
 VALUES(?,?,?,?,?,?,?,?,?,?) RETURNING id`, id, g.Problem, g.Version, g.Language, hash, g.Template, simHash(g.Template), state, reason, len(g.Samples)).Scan(&gid)
		if err != nil {
			return err
		}
		for _, s := range g.Samples {
			if _, err = tx.Exec("INSERT INTO similarity_samples(gid,token,subject,label,submission,revision,hash) VALUES(?,?,?,?,?,?,?)", gid, s.Token, s.Subject, s.Label, s.ID, s.Revision, s.Hash); err != nil {
				return err
			}
		}
		if forced || state != "queued" {
			continue
		}
		var old int64
		err = tx.QueryRow(`SELECT g.id FROM similarity_groups g JOIN similarity_runs r ON r.id=g.run WHERE r.activity=? AND r.version=? AND g.fingerprint=? AND g.state='completed' ORDER BY g.id DESC LIMIT 1`, activity, version, hash).Scan(&old)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO similarity_pairs(gid,a,b,avg,max,first,second,matches,detail_state)
 SELECT ?,a,b,avg,max,first,second,matches,CASE WHEN detail_state='ready' THEN 'ready' ELSE 'none' END FROM similarity_pairs WHERE gid=?`, gid, old); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE similarity_groups SET state='completed',parsed=selected,reason='复用相同输入' WHERE id=?", gid); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`UPDATE similarity_runs SET version=?,fingerprint=?,omissions=?,state='queued',reason='',updated=unixepoch() WHERE id=?`, version, simHash(encode(snap)), encode(snap.Omissions), id)
	return err
}

func simReadSources(db rowQuerier, gid, activity int64, tokens ...string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := db.Query(`SELECT x.token,x.hash,s.code FROM similarity_samples x JOIN similarity_groups g ON g.id=x.gid
 JOIN submissions s ON s.id=x.submission AND s.problem=g.problem AND s.activity=? WHERE x.gid=?`, activity, gid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var token, hash, code string
		if err = rows.Scan(&token, &hash, &code); err != nil {
			return nil, err
		}
		if len(tokens) > 0 && !slices.Contains(tokens, token) {
			continue
		}
		if simHash(code) != hash {
			return nil, bad("源码已变更，无法还原原始对照")
		}
		out[token] = code
	}
	if len(tokens) > 0 && len(out) != len(tokens) {
		return nil, missing
	}
	return out, rows.Err()
}
