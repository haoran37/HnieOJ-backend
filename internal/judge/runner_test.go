package judge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNormalizeOutput(t *testing.T) {
	if !sameOutput("1 \r\n2\t\n\n", "1\n2\n", true) {
		t.Fatal("expected line-end blanks and final newline to be ignored")
	}
	if sameOutput("1  \n", "1\n", false) {
		t.Fatal("expected trailing spaces to matter when removeEndBlank is false")
	}
}

func TestMapGoJudgeStatus(t *testing.T) {
	cases := map[string]int{
		"Accepted":              StatusAccepted,
		"Memory Limit Exceeded": StatusMemoryLimitExceeded,
		"Time Limit Exceeded":   StatusTimeLimitExceeded,
		"Nonzero Exit Status":   StatusRuntimeError,
		"Internal Error":        StatusSystemError,
	}
	for status, want := range cases {
		if got := mapGoJudgeStatus(status); got != want {
			t.Fatalf("mapGoJudgeStatus(%q) = %d, want %d", status, got, want)
		}
	}
}

func TestSpecForLanguages(t *testing.T) {
	for _, language := range []string{"cpp", "c", "java17", "python3"} {
		if _, err := linuxSpec(language); err != nil {
			t.Fatalf("specFor(%q) error: %v", language, err)
		}
	}
}

func TestJavaSpecPackagesClassFilesAsJar(t *testing.T) {
	spec, err := linuxSpec("java17")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Artifact != "Main.jar" {
		t.Fatalf("java artifact = %q, want Main.jar", spec.Artifact)
	}
	if len(spec.RunArgs) < 4 || spec.RunArgs[2] != "Main.jar" {
		t.Fatalf("unexpected java run args: %#v", spec.RunArgs)
	}
}

func TestParseResultJSON(t *testing.T) {
	score := 7
	parsed, err := parseResultJSON(`{"status":"partially_correct","score":7,"message":"partial","diagnosticMessage":"detail"}`)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.status != StatusWrongAnswer || parsed.score == nil || *parsed.score != score || parsed.message != "partial" || parsed.diagnosticMessage != "detail" {
		t.Fatalf("unexpected parsed result: %+v", parsed)
	}
	if _, err := parseResultJSON(`{"status":"unknown"}`); err == nil {
		t.Fatal("expected unsupported status error")
	}
}

func TestRenderArguments(t *testing.T) {
	got, err := renderArguments(`"{input}" {expected} {actual} {result}`, "", map[string]string{
		"input":    "in file.txt",
		"expected": "expected.txt",
		"actual":   "actual.txt",
		"result":   "result.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"in file.txt", "expected.txt", "actual.txt", "result.json"}
	if len(got) != len(want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("args = %#v, want %#v", got, want)
		}
	}
}

func TestSpecialResultFromInvalidJSONIsJudgementFailed(t *testing.T) {
	got, err := specialResultFromRun(runResult{
		Status: "Accepted",
		Files: map[string]string{
			resultFile: "{",
			stderrFile: "checker stderr",
		},
	}, "checker")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusJudgementFailed || got.DiagnosticMessage == "" {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestCheckerProcessStatusPrecedesResultFile(t *testing.T) {
	for _, tc := range []struct {
		status     string
		exit, want int
	}{
		{"Nonzero Exit Status", 1, StatusWrongAnswer},
		{"Nonzero Exit Status", 2, StatusWrongAnswer},
		{"Nonzero Exit Status", 3, StatusJudgementFailed},
		{"Internal Error", 1, StatusJudgementFailed},
		{"Time Limit Exceeded", 0, StatusJudgementFailed},
		{"Memory Limit Exceeded", 0, StatusJudgementFailed},
	} {
		r, err := specialResultFromRun(runResult{Status: tc.status, ExitStatus: tc.exit, Files: map[string]string{resultFile: `{"status":"accepted","score":100}`}}, "checker")
		if err != nil || r.Status != tc.want || r.Score != nil {
			t.Errorf("%+v: %+v %v", tc, r, err)
		}
	}
}

func TestSpecialJudgeScoresAndMetrics(t *testing.T) {
	t.Setenv("OJ_JUDGE_LINUX", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req runRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		user := runResult{Status: "Accepted", Time: 12000000, Memory: 32 << 20}
		check := runResult{Status: "Accepted", Time: 25000000, Memory: 64 << 20, Files: map[string]string{resultFile: `{"status":"partially_correct","score":35}`}}
		results := []runResult{user}
		switch req.RequestID {
		case "x:case:1:checker":
			results = []runResult{check}
		case "x:case:1:interactive":
			user.Status = "Nonzero Exit Status"
			check.Files[resultFile] = `{"status":"accepted","score":100}`
			results = []runResult{user, check}
		}
		json.NewEncoder(w).Encode(results)
	}))
	defer srv.Close()
	c := New(srv.URL, "", srv.Client())
	p := &Program{Language: "python", Source: "pass"}
	task := Task{SubmissionID: "x", Language: "python", Code: "pass", Checker: p, Interactor: p}
	tc := Case{ID: "1"}
	r, err := c.RunSPJCase(context.Background(), task, tc, "", "")
	if err != nil || r.Status != StatusWrongAnswer || r.Score == nil || *r.Score != 35 || r.TimeMS != 12 || r.MemoryKB != 32768 {
		t.Fatalf("SPJ %+v %v", r, err)
	}
	r, err = c.RunInteractiveCase(context.Background(), task, tc, "", "")
	if err != nil || r.Status != StatusRuntimeError || r.Score != nil || r.TimeMS != 12 || r.MemoryKB != 32768 {
		t.Fatalf("interactive %+v %v", r, err)
	}
}
