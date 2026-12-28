package main

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

func TestSeedAndMultiPlatformDisplayIDs(t *testing.T) {
	_, root, user := testSite(t)
	for _, id := range []string{"P1001", "P1002", "P1003"} {
		body := user.get("/problems/" + id)
		if !strings.Contains(body, `"id":"`+id+`"`) {
			t.Fatalf("expected seeded problem %s, got: %s", id, body)
		}
	}
	user.call("GET", "/problems/1001", nil, 404)

	for _, id := range []string{"H1000", "CF1A", "AT_abc001_a"} {
		payload := object{
			"id":         id,
			"title":      "External " + id,
			"difficulty": 2,
			"tags":       []string{"外部题"},
			"source":     "External",
			"public":     true,
			"body":       "Statement for " + id,
			"input":      "in",
			"output":     "out",
			"hint":       "",
			"examples":   []judge.Case{{Input: "1", Expected: "1"}},
			"languages":  []string{"python"},
			"time":       1000,
			"memory":     256,
			"strict":     false,
			"mode":       "default",
			"tests":      []judge.Case{{Input: "1\n", Expected: "1\n"}},
		}
		res := root.post("/admin/problems", payload)
		if !strings.Contains(res, `"id":"`+id+`"`) {
			t.Fatalf("expected created id %s, got: %s", id, res)
		}
		if body := user.get("/problems/" + id); !strings.Contains(body, `"id":"`+id+`"`) {
			t.Fatalf("expected fetched id %s, got: %s", id, body)
		}
		// Duplicate Display ID must fail.
		root.call("POST", "/admin/problems", payload, 409)
	}
}

func TestMigration020ProblemDisplayIDPrefix(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "migrate020.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	prepareDevelopmentDB(t, db, 19)
	stmtJSON, _ := json.Marshal(statement{
		Body: "body", Input: "in", Output: "out", Examples: []judge.Case{},
		Languages: []string{"python"}, Time: 1000, Memory: 256, Mode: "default",
	})
	testsJSON, _ := json.Marshal([]judge.Case{{Input: "1\n", Expected: "1\n"}})

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO users(id, username, password, name, role, state) VALUES(1, 'admin', 'x', 'Admin', 'ROOT', 'active')`)
	mustExec(`INSERT INTO problems(id, title, difficulty, tags, source, public, statement, tests, checker, uploader) VALUES('1001', 'A+B', 1, '[]', 'HNIEOJ', 1, ?, ?, 'null', 'admin')`, string(stmtJSON), string(testsJSON))
	mustExec(`INSERT INTO problems(id, title, difficulty, tags, source, public, statement, tests, checker, uploader) VALUES('1002', 'Diff', 1, '[]', 'HNIEOJ', 1, ?, ?, 'null', 'admin')`, string(stmtJSON), string(testsJSON))
	mustExec(`INSERT INTO problems(id, title, difficulty, tags, source, public, statement, tests, checker, uploader) VALUES('H1000', 'HDU', 2, '[]', 'HDU', 1, ?, ?, 'null', 'admin')`, string(stmtJSON), string(testsJSON))
	mustExec(`INSERT INTO activities(id, kind, title, body, rule, start, end, public, password, class, teamSize, freeze) VALUES(1, 'contest', 'C', '', 'ACM', 100, 200, 1, '', '', 1, 0)`)
	mustExec(`INSERT INTO items(activity, problem, position) VALUES(1, '1001', 0), (1, '1002', 1), (1, 'H1000', 2)`)
	mustExec(`INSERT INTO submissions(id, uid, problem, activity, language, code, status) VALUES(1, 1, '1001', 1, 'python', 'print(1)', 'Accepted')`)
	mustExec(`INSERT INTO resources(id, owner, problem, kind, mime, data) VALUES(1, 1, '1001', 'image', 'image/png', X'89504E47')`)
	mustExec(`INSERT INTO posts(id, kind, uid, problem, title, body) VALUES(1, 'discuss', 1, '1002', 'Q', 'Body')`)
	mustExec(`INSERT INTO rejudges(id, operator, since, until, problem) VALUES(1, 'admin', 0, 999999, '1001')`)

	if err := migrate(db); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}

	// Verify problems table has P1001, P1002, H1000 and no bare 1001/1002.
	rows, err := db.Query(`SELECT id FROM problems ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if got := strings.Join(ids, ","); got != "H1000,P1001,P1002" {
		t.Fatalf("unexpected problem ids: %s", got)
	}

	// Verify every child table reparented cleanly without cascade deleting resources.
	checks := []struct {
		query string
		want  string
	}{
		{`SELECT group_concat(problem, ',') FROM (SELECT problem FROM items WHERE activity=1 ORDER BY position)`, "P1001,P1002,H1000"},
		{`SELECT problem FROM submissions WHERE id=1`, "P1001"},
		{`SELECT problem FROM resources WHERE id=1`, "P1001"},
		{`SELECT problem FROM posts WHERE id=1`, "P1002"},
		{`SELECT problem FROM rejudges WHERE id=1`, "P1001"},
	}
	for _, c := range checks {
		var got string
		if err := db.QueryRow(c.query).Scan(&got); err != nil {
			t.Fatalf("check %q: %v", c.query, err)
		}
		if got != c.want {
			t.Fatalf("check %q: got %q, want %q", c.query, got, c.want)
		}
	}

	fkRows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		t.Fatal("foreign_key_check returned violations after migration 020")
	}
}
