package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

func fixturePairs(t *testing.T, a *app, p problem) []judge.Case {
	t.Helper()
	var cases []judge.Case
	for _, pair := range p.TestData.Pairs {
		c, err := a.readPair(p.ID, p.TestData.Version, pair)
		if err != nil {
			t.Fatal(err)
		}
		cases = append(cases, c)
	}
	return cases
}
func TestPinnedTestFiles(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	seen := make(chan string, 12)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"buildVersion":"test"}`)
			return
		}
		var in struct {
			Cmd []struct{ Files []struct{ Content string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Cmd) == 0 || len(in.Cmd[0].Files) == 0 {
			w.WriteHeader(400)
			return
		}
		input := in.Cmd[0].Files[0].Content
		seen <- input
		if len(seen) == 1 {
			close(entered)
			<-release
		}
		fmt.Fprint(w, `[{"status":"Accepted","files":{"stdout":"ok"}}]`)
	}))
	defer srv.Close()
	var once sync.Once
	resume := func() { once.Do(func() { close(release) }) }
	defer resume()
	t.Setenv("OJ_JUDGE_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	a, root, u := testSite(t)
	publish := func(prefix string) {
		root.binary("PUT", "/admin/problems/P1001/testdata", makeProblemArchive(t, map[string]string{"1.in": prefix + "1", "1.out": "ok", "2.in": prefix + "2", "2.out": "ok"}), 200)
	}
	publish("old")
	for range 2 {
		u.post("/submissions", object{"problem": "P1001", "language": "python", "code": "print('ok')"})
	}
	done := make(chan error, 1)
	go func() { _, err := a.processOne(context.Background()); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("A did not start: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("timeout")
	}
	publish("new")
	resume()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := a.processOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	root.post("/admin/rejudge", object{"id": 1})
	if _, err := a.processOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 6 {
		t.Fatalf("runs: %d", len(seen))
	}
	for _, want := range []string{"old1", "old2", "new1", "new2", "new1", "new2"} {
		if got := <-seen; got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
}

func TestTestFileDraftAndRecovery(t *testing.T) {
	a, root, user := testSite(t)
	const path = "/admin/problems/P1001"
	var p problem
	if err := json.Unmarshal([]byte(root.get(path)), &p); err != nil {
		t.Fatal(err)
	}
	original := p.TestData.Version
	p.Title = "new title"
	root.call("PUT", path, p, 200)
	if after, err := a.problem(p.ID, true); err != nil || after.TestData.Version != original {
		t.Fatal("statement save rewrote tests")
	}
	for _, files := range []map[string]string{
		{"a.in": "x"}, {"../a.in": "x", "../a.out": "y"}, {"a.in": "x", "b.out": "y"}, {"a.in": "x", "a.out": "", "A.in": "y", "A.out": ""},
	} {
		root.binary("PUT", path+"/testdata", makeProblemArchive(t, files), 400)
	}
	data := makeProblemArchive(t, map[string]string{"a.in": "private", "a.out": "answer"})
	root.binary("PUT", path+"/testdata", data[:len(data)/2], 400)
	user.binary("POST", "/admin/testdata/preview", data, 403)
	var pairs []testPair
	raw := root.binary("POST", "/admin/testdata/preview", data, 200)
	if strings.Contains(raw, "private") || json.Unmarshal([]byte(raw), &pairs) != nil || len(pairs) != 1 {
		t.Fatal(raw)
	}
	p.TestData.Pairs = []testPair{pairs[0], p.TestData.Pairs[1]}
	root.call("PUT", path, p, 200)
	root.call("PUT", path, p, 409)
	current, err := a.problem(p.ID, true)
	if err != nil || fixturePairs(t, a, current)[0].Input != "private" {
		t.Fatal(err)
	}
	p.ID = "DraftTest"
	p.TestData = &testManifest{Pairs: pairs}
	root.post("/admin/problems", p)
	if err := a.initTestData(filepath.Dir(a.testRoot)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.testDir("P1001", original)); !os.IsNotExist(err) {
		t.Fatal("old version retained after restart")
	}
	if _, err := a.db.Exec("UPDATE problems SET tests=? WHERE id='P1001'", `[{"input":"x","output":"y"}]`); err != nil {
		t.Fatal(err)
	}
	if err := a.initTestData(filepath.Dir(a.testRoot)); err != nil {
		t.Fatal(err)
	}
	after, err := a.problem("P1001", true)
	if err != nil || fixturePairs(t, a, after)[0].Input != "x" {
		t.Fatal(err)
	}
	if err := a.initTestData(filepath.Dir(a.testRoot)); err != nil {
		t.Fatal(err)
	}
	if saved, err := a.problem("P1001", true); err != nil || saved.TestData.Version != after.TestData.Version {
		t.Fatal("migration not idempotent")
	}
}

func TestLargeFilePackage(t *testing.T) {
	if testing.Short() {
		t.Skip("large archive")
	}
	a, root, _ := testSite(t)
	data := make([]byte, 20<<20)
	rng := rand.New(rand.NewSource(73))
	if _, err := rng.Read(data); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for i := range 4 {
		name := strconv.Itoa(i + 1)
		files[name+".in"] = base64.StdEncoding.EncodeToString(data[i*(5<<20) : (i+1)*(5<<20)])
		files[name+".out"] = "ok"
	}
	raw := makeProblemArchive(t, files)
	runtime.GC()
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		var high uint64
		var mem runtime.MemStats
		for {
			runtime.ReadMemStats(&mem)
			high = max(high, mem.HeapAlloc)
			select {
			case <-stop:
				peak <- high
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	defer func() {
		close(stop)
		t.Logf("sampled peak heap including test fixtures and HTTP recorders: %.1f MiB", float64(<-peak)/(1<<20))
	}()
	start := time.Now()
	const endpoint = "/admin/problems/P1001/testdata"
	root.binary("PUT", endpoint, raw, 200)
	first, err := a.problem("P1001", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(root.get(endpoint+"?case=2")) < 4<<20 {
		t.Fatal("short single download")
	}
	pkg := root.post("/admin/problems/export", object{"ids": []string{"P1001"}})
	if len(pkg) <= 16<<20 {
		t.Fatalf("compressed package too small: %d", len(pkg))
	}
	root.call("DELETE", "/admin/problems/P1001", nil, 200)
	root.binary("POST", "/admin/problems/import", []byte(pkg), 200)
	saved, err := a.problem("P1001", true)
	if err != nil || !slices.Equal(saved.TestData.Pairs, first.TestData.Pairs) {
		t.Fatal("round trip mismatch", err)
	}
	t.Logf("upload %d, package %d, elapsed %s", len(raw), len(pkg), time.Since(start))
}
