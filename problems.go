package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

type statement struct {
	Type      int          `json:"type"`
	Points    int          `json:"points"`
	HideCases bool         `json:"hideCases"`
	Body      string       `json:"body"`
	Input     string       `json:"input"`
	Output    string       `json:"output"`
	Hint      string       `json:"hint"`
	Examples  []judge.Case `json:"examples"`
	Languages []string     `json:"languages"`
	Time      int64        `json:"time"`
	Memory    int64        `json:"memory"`
	Strict    bool         `json:"strict"`
	Mode      string       `json:"mode"`
}

type problem struct {
	Total            int      `json:"total"`
	Accepted         int      `json:"accepted"`
	Uploader         string   `json:"uploader,omitempty"`
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Difficulty       int      `json:"difficulty"`
	DifficultyRating int      `json:"difficultyRating,omitempty"`
	Tags             []string `json:"tags"`
	Source           string   `json:"source"`
	Public           bool     `json:"public"`
	statement
	TestData *testManifest  `json:"testData,omitempty"`
	Tests    []judge.Case   `json:"tests,omitempty"`
	Checker  *judge.Program `json:"checker,omitempty"`
}

const problemDifficultyRatingSQL = `COALESCE(
	(SELECT j.value FROM difficulty_release d, json_each(d.snapshot) j
	 WHERE j.key = (SELECT family FROM problem_family WHERE problem = p.id)
	 ORDER BY d.id DESC LIMIT 1),
	(SELECT difficulty FROM problem_family WHERE problem = p.id),
	CASE p.difficulty WHEN 1 THEN 800 WHEN 2 THEN 1200 WHEN 3 THEN 1600 WHEN 4 THEN 2000 WHEN 5 THEN 2600 ELSE 0 END
)`

// Scope local image links only in the response, never in the stored statement.
var activityImage = regexp.MustCompile(`(!\[[^\]\n]*\]\(\s*<?|src=["'])/api/resources/[0-9]+([)>\s"'])`)

var problemPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

const splitProblemSources = `UNION ALL
 SELECT trim(substr(rest,1,instr(rest,',')-1)),substr(rest,instr(rest,',')+1)
 FROM source_parts WHERE rest<>''`

func (p *problem) validate() error {
	p.Title = strings.TrimSpace(p.Title)
	if !problemPattern.MatchString(p.ID) || p.Title == "" || len(p.Title) > 240 || strings.TrimSpace(p.Body) == "" {
		return bad("请填写合法编号、标题和题面")
	}
	if p.Difficulty < 1 || p.Difficulty > 5 || p.Time < 50 || p.Time > 30000 || p.Memory < 16 || p.Memory > 1024 {
		return bad("难度须为 1–5，时间 50–30000 ms，内存 16–1024 MiB")
	}
	if p.Type < 0 || p.Type > 1 || p.Points < 0 || p.Points > 10000 {
		return bad("题目类型或分数无效")
	}
	if (len(p.Tests) < 1 && p.TestData == nil) || len(p.Tests) > 200 || len(p.Languages) == 0 {
		return bad("需要 1–200 组测试数据和至少一种语言")
	}
	for _, c := range p.Tests {
		if len(c.Input) > testFileLimit || len(c.Expected) > testFileLimit {
			return bad("单个输入或答案不能超过 16 MiB")
		}
	}
	for _, l := range p.Languages {
		if !slices.Contains([]string{"c", "cpp", "python", "go", "java"}, l) {
			return bad("不支持的语言")
		}
	}
	if p.Tags == nil {
		p.Tags = []string{}
	}
	if len(p.Tags) > 20 || len(p.Source) > 200 {
		return bad("标签或来源过长")
	}
	cleanTags := make([]string, 0, len(p.Tags))
	for _, t := range p.Tags {
		t = strings.TrimSpace(t)
		if t == "" || len(t) > 60 {
			return bad("标签格式错误")
		}
		if !slices.Contains(cleanTags, t) {
			cleanTags = append(cleanTags, t)
		}
	}
	p.Tags = cleanTags
	if p.Mode == "default" {
		p.Checker = nil
	} else if (p.Mode != "spj" && p.Mode != "interactive") || p.Checker == nil || strings.TrimSpace(p.Checker.Source) == "" || !slices.Contains(judge.Languages(), p.Checker.Language) {
		return bad("请检查判题模式和校验程序")
	} else {
		p.Checker = &judge.Program{Source: p.Checker.Source, Language: p.Checker.Language, TimeLimit: 5000, MemoryLimit: 512}
	}
	return nil
}

const insertProblem = `INSERT INTO problems(id,title,difficulty,tags,source,public,statement,tests,checker,uploader) VALUES(?,?,?,?,?,?,?,?,?,?)`

func (p problem) args() []any {
	tests := encode(p.Tests)
	if p.TestData != nil {
		tests = encode(p.TestData)
	}
	return []any{p.ID, p.Title, p.Difficulty, encode(p.Tags), p.Source, p.Public, encode(p.statement), tests, encode(p.Checker), p.Uploader}
}

func seed(tx *sql.Tx) error {
	p := problem{Uploader: "HNIEOJ", ID: "P1001", Title: "A + B Problem", Difficulty: 1, Tags: []string{"入门", "模拟"}, Source: "HNIEOJ", Public: true,
		statement: statement{Body: "读入两个整数 $a$ 和 $b$，计算它们的和。", Input: "一行两个以空格分隔的整数，范围均为 $[-10^9,10^9]$。", Output: "输出一个整数，表示两数之和。", Examples: []judge.Case{{Input: "1 2", Expected: "3"}}, Languages: []string{"cpp", "c", "python", "java", "go"}, Time: 1000, Memory: 256, Mode: "default"},
		Tests:     []judge.Case{{Input: "1 2\n", Expected: "3\n"}, {Input: "-12 8\n", Expected: "-4\n"}, {Input: "1000000000 1000000000\n", Expected: "2000000000\n"}}}
	if _, err := tx.Exec(insertProblem, p.args()...); err != nil {
		return err
	}
	p.ID = "P1002"
	p.Title = "相邻温差"
	p.Tags = []string{"数组", "遍历"}
	p.Body = "连续记录了 $n$ 天的气温。求相邻两天气温之差的绝对值的最大值。"
	p.Input = "第一行是天数 $2 \\le n \\le 10^5$。第二行给出 $n$ 个整数，依次表示每天的气温，取值范围为 $[-100,100]$。"
	p.Output = "输出最大的相邻温差。"
	p.Examples = []judge.Case{{Input: "5\n8 11 4 2 6", Expected: "7"}}
	p.Tests = []judge.Case{
		{Input: "2\n-100 100\n", Expected: "200"},
		{Input: "5\n8 11 4 2 6\n", Expected: "7"},
		{Input: "3\n3 3 3\n", Expected: "0"},
		{Input: "4\n-3 -2 -1 10\n", Expected: "11"},
	}
	if _, err := tx.Exec(insertProblem, p.args()...); err != nil {
		return err
	}
	p.ID = "P1003"
	p.Title = "区间总和"
	p.Difficulty = 2
	p.Tags = []string{"前缀和"}
	p.Body = "给定一个长度为 $n$ 的整数序列，回答 $q$ 次查询。每次查询给出两个下标 $l,r$，求从第 $l$ 个数到第 $r$ 个数的和，包含两个端点。"
	p.Input = "第一行包含 $n,q$，二者均在 $[1,10^5]$ 内。第二行有 $n$ 个绝对值不超过 $10^9$ 的整数。接下来每行给出 $1 \\le l \\le r \\le n$。"
	p.Output = "每次查询输出一行，一个整数。"
	p.Examples = []judge.Case{{Input: "5 3\n3 -1 4 1 5\n1 3\n3 3\n2 5", Expected: "6\n4\n9"}}
	p.Tests = []judge.Case{
		p.Examples[0],
		{Input: "1 1\n-1\n1 1\n", Expected: "-1"},
		{Input: "4 2\n1000000000 1000000000 1000000000 0\n1 4\n2 3\n", Expected: "3000000000\n2000000000"},
		{Input: "50000 50000\n" + strings.Repeat("1 ", 50000) + "\n" + strings.Repeat("1 50000\n", 50000), Expected: strings.Repeat("50000\n", 50000)},
	}
	_, err := tx.Exec(insertProblem, p.args()...)
	return err
}

func (a *app) problem(id string, private bool) (p problem, err error) {
	var tags, st, tests, checker string
	err = a.rdb().QueryRow("SELECT p.id,p.title,p.difficulty,"+problemDifficultyRatingSQL+",p.tags,p.source,p.public,p.uploader,p.statement,CASE WHEN ? THEN p.tests ELSE 'null' END,CASE WHEN ? THEN p.checker ELSE 'null' END FROM problems p WHERE p.id=?", private, private, id).Scan(&p.ID, &p.Title, &p.Difficulty, &p.DifficultyRating, &tags, &p.Source, &p.Public, &p.Uploader, &st, &tests, &checker)
	if err != nil {
		return
	}
	for _, part := range []struct {
		s   string
		dst any
	}{{tags, &p.Tags}, {st, &p.statement}, {tests, &p.TestData}, {checker, &p.Checker}} {
		if err = json.Unmarshal([]byte(part.s), part.dst); err != nil {
			return
		}
	}
	if private {
		err = p.TestData.check()
	}
	return
}

func saveProblem(q *request) (any, error) {
	var p problem
	if err := q.read(&p); err != nil {
		return nil, err
	}
	return q.persistProblem(&p)
}

func updateProblemVisibility(q *request) (any, error) {
	var input struct {
		IDs    []string
		Public *bool
	}
	if err := q.read(&input); err != nil {
		return nil, err
	}
	if input.Public == nil || len(input.IDs) == 0 || len(input.IDs) > 200 {
		return nil, bad("请选择 1 至 200 道题目和公开状态")
	}
	seen := make(map[string]bool, len(input.IDs))
	for _, id := range input.IDs {
		if !problemPattern.MatchString(id) || seen[id] {
			return nil, bad("题号无效或重复")
		}
		seen[id] = true
	}
	updated := []string{}
	err := transaction(q.db, func(tx *sql.Tx) error {
		for _, id := range input.IDs {
			var visible bool
			if err := tx.QueryRow("SELECT public FROM problems WHERE id=?", id).Scan(&visible); err != nil {
				return err
			}
			if visible == *input.Public {
				continue
			}
			if _, err := tx.Exec("UPDATE problems SET public=?,updated=unixepoch() WHERE id=?", *input.Public, id); err != nil {
				return err
			}
			updated = append(updated, id)
		}
		if len(updated) == 0 {
			return nil
		}
		return audit(tx, q.user, "problem.visibility", object{"ids": updated, "public": *input.Public})
	})
	return object{"count": len(updated)}, err
}

func deleteProblems(q *request) (any, error) {
	var in struct{ IDs []string }
	if q.PathValue("id") != "" {
		in.IDs = []string{q.PathValue("id")}
	} else if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.IDs) < 1 || len(in.IDs) > 200 {
		return nil, bad("请选择 1 至 200 道题目")
	}
	seen := make(map[string]bool, len(in.IDs))
	for _, id := range in.IDs {
		if !problemPattern.MatchString(id) || seen[id] {
			return nil, bad("题号无效或重复")
		}
		seen[id] = true
	}
	err := transaction(q.db, func(tx *sql.Tx) error {
		for _, id := range in.IDs {
			var linked bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM submissions WHERE problem=p.id)
 OR EXISTS(SELECT 1 FROM items WHERE problem=p.id)
 OR EXISTS(SELECT 1 FROM posts WHERE problem=p.id)
 FROM problems p WHERE p.id=?`, id).Scan(&linked); err != nil {
				if err == sql.ErrNoRows {
					return problemError{404, "题目不存在：" + id}
				}
				return err
			}
			if linked {
				return problemError{409, "题目已有提交或关联活动、讨论，请设为私有：" + id}
			}
			if err := changed(tx.Exec("DELETE FROM problems WHERE id=?", id)); err != nil {
				return err
			}
		}
		return audit(tx, q.user, "problem.delete", object{"ids": in.IDs})
	})
	return object{"count": len(in.IDs)}, err
}

func problemList(q *request) (any, error) {
	private := q.URL.Path == "/api/admin/problems"
	size, offset := q.page()
	search := strings.TrimSpace(q.param("q"))
	tags := q.URL.Query()["tagName"]
	if len(tags) == 0 && q.param("tag") != "" {
		tags = strings.Split(q.param("tag"), ",")
	}
	sources := []string{}
	for _, value := range strings.Split(q.param("source"), ",") {
		if name := strings.TrimSpace(value); name != "" {
			sources = append(sources, name)
		}
	}
	diff := number(q.param("difficulty"))
	visibility := -1
	if private {
		switch q.param("visibility") {
		case "public":
			visibility = 1
		case "private":
			visibility = 0
		}
	}
	whereClause := ` WHERE (public=1 OR ?) AND (?=0 OR difficulty=?) AND (? OR EXISTS (SELECT 1 FROM json_each(p.tags) WHERE value IN (SELECT value FROM json_each(?))))
 AND (? OR EXISTS (
   WITH RECURSIVE source_parts(name,rest) AS (VALUES('',p.source||',') ` + splitProblemSources + `)
   SELECT 1 FROM source_parts WHERE name<>'' AND name IN (SELECT value FROM json_each(?))
 ))
 AND (?=-1 OR public=?) AND (
   instr(lower(id||' '||title||' '||source||CASE WHEN ? THEN
     ' '||coalesce(json_extract(statement,'$.body'),'')||' '||coalesce(json_extract(statement,'$.input'),'')||
     ' '||coalesce(json_extract(statement,'$.output'),'')||' '||coalesce(json_extract(statement,'$.hint'),'')
   ELSE '' END),lower(?))>0
   OR EXISTS(SELECT 1 FROM json_each(p.tags) WHERE instr(lower(value),lower(?))>0)
 )`
	filterArgs := []any{private, diff, diff, len(tags) == 0, encode(tags), len(sources) == 0, encode(sources), visibility, visibility, q.param("full") == "1", search, search}
	if q.param("paged") == "1" {
		var n int64
		if err := q.rdb().QueryRow("SELECT count(*) FROM problems p"+whereClause, filterArgs...).Scan(&n); err != nil {
			return nil, err
		}
		q.total = &n
	}
	pageSQL := `WITH page_ids AS (
 SELECT p.id FROM problems p` + whereClause + `
 ORDER BY length(p.id), p.id LIMIT ? OFFSET ?
)
SELECT p.id, p.title, p.difficulty, ` + problemDifficultyRatingSQL + `, p.tags, p.source, p.public,
 coalesce(ps.total, 0), coalesce(ps.accepted, 0),
 CASE WHEN up.uid IS NULL THEN '' WHEN up.accepted > 0 THEN 'AC' ELSE 'TRY' END,
 json_extract(p.statement, '$.mode'), p.updated, p.uploader
FROM page_ids pg
JOIN problems p ON p.id = pg.id
LEFT JOIN problem_practice_stats ps ON ps.problem = p.id
LEFT JOIN practice_user_problem_stats up ON up.uid = ? AND up.problem = p.id
ORDER BY length(p.id), p.id`
	queryArgs := append(append([]any{}, filterArgs...), size, offset, q.user.ID)
	return list(q.rdb(), func(s scanner) (object, error) {
		var id, title, tags, source, status, mode, uploader string
		var updated int64
		var diff, diffRating, total, accepted int
		var public bool
		err := s.Scan(&id, &title, &diff, &diffRating, &tags, &source, &public, &total, &accepted, &status, &mode, &updated, &uploader)
		return object{"id": id, "title": title, "tags": json.RawMessage(tags), "difficulty": diff, "difficultyRating": diffRating, "source": source, "public": public, "total": total, "accepted": accepted, "status": status, "mode": mode, "updated": updated, "uploader": uploader}, err
	}, pageSQL, queryArgs...)
}

func problemSources(q *request, manage bool) (any, error) {
	return list(q.rdb(), func(s scanner) (string, error) {
		var name string
		err := s.Scan(&name)
		return name, err
	}, `WITH RECURSIVE source_parts(name,rest) AS (
 SELECT DISTINCT '',source||',' FROM problems WHERE (public OR ?) AND source<>''
 `+splitProblemSources+`)
 SELECT DISTINCT name FROM source_parts WHERE name<>'' ORDER BY name`, manage)
}

func (a *app) problemRoutes(add registrar) {
	problemTagRoutes(add)
	add("POST /api/admin/problems/import", teacher, importProblems)
	add("POST /api/admin/problems/export", teacher, exportProblemPackage)
	add("GET /api/problems", guest, problemList)
	add("GET /api/problems/{id}", guest, func(q *request) (any, error) {
		p, err := a.problem(q.PathValue("id"), false)
		if err != nil {
			return nil, err
		}
		aid := number(q.param("activity"))
		if err = q.canAccess(p, aid, false); err != nil {
			return nil, err
		}
		if aid > 0 && !p.Public {
			for _, field := range []*string{&p.Body, &p.Input, &p.Output, &p.Hint} {
				*field = activityImage.ReplaceAllStringFunc(*field, func(link string) string {
					return link[:len(link)-1] + "?activity=" + strconv.FormatInt(aid, 10) + link[len(link)-1:]
				})
			}
		}
		langs := judge.Languages()
		p.Languages = slices.DeleteFunc(p.Languages, func(l string) bool { return !slices.Contains(langs, l) })

		err = q.rdb().QueryRow("SELECT coalesce(total,0),coalesce(accepted,0) FROM problem_practice_stats WHERE problem=?", p.ID).Scan(&p.Total, &p.Accepted)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return p, err
	})
	add("GET /api/sources", guest, func(q *request) (any, error) { return problemSources(q, false) })
	add("GET /api/admin/sources", teacher, func(q *request) (any, error) { return problemSources(q, true) })
	add("GET /api/admin/problems", teacher, problemList)
	add("GET /api/admin/problems/{id}", teacher, func(q *request) (any, error) { return a.problem(q.PathValue("id"), true) })
	add("POST /api/admin/problems", teacher, saveProblem)
	add("PUT /api/admin/problem-visibility", teacher, updateProblemVisibility)
	add("PUT /api/admin/problems/{id}", teacher, saveProblem)
	add("DELETE /api/admin/problems/{id}", admin, deleteProblems)
	add("DELETE /api/admin/problems", admin, deleteProblems)
	add("POST /api/submissions", student, submit)
	add("GET /api/submissions", guest, submissions)
	add("GET /api/submissions/{id}", guest, submissionDetail)
	add("POST /api/admin/rejudge", assistant, rejudge)
	add("GET /api/admin/rejudge", assistant, rejudgeList)
	add("GET /api/admin/rejudge/{id}", assistant, rejudgeDetails)
}
