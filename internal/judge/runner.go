package judge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/shlex"
)

const (
	stdoutFile = "stdout"
	stderrFile = "stderr"
	resultFile = "result.json"
)

type Client struct {
	endpoint   string
	authToken  string
	httpClient *http.Client
}

type CompileResult struct {
	ArtifactFileID string
	Status         int
	Message        string
}

type RunResult struct {
	Status            int
	TimeMS            int64
	MemoryKB          int64
	UserOutput        string
	Message           string
	DiagnosticMessage string
	Score             *int
}

type languageSpec struct {
	SourceName  string
	Artifact    string
	CompileArgs []string
	RunArgs     []string
	CompileEnv  []string
	RunEnv      []string
	Interpreted bool
}

type runRequest struct {
	RequestID   string    `json:"requestId"`
	Cmd         []runCmd  `json:"cmd"`
	PipeMapping []pipeMap `json:"pipeMapping,omitempty"`
}

type runCmd struct {
	Args          []string           `json:"args"`
	Env           []string           `json:"env,omitempty"`
	Files         []*runCmdFile      `json:"files,omitempty"`
	CPULimit      uint64             `json:"cpuLimit"`
	ClockLimit    uint64             `json:"clockLimit"`
	MemoryLimit   uint64             `json:"memoryLimit"`
	StackLimit    uint64             `json:"stackLimit"`
	ProcLimit     uint64             `json:"procLimit"`
	CopyIn        map[string]runFile `json:"copyIn,omitempty"`
	CopyOut       []string           `json:"copyOut,omitempty"`
	CopyOutCached []string           `json:"copyOutCached,omitempty"`
	CopyOutMax    uint64             `json:"copyOutMax,omitempty"`
}

type runCmdFile struct {
	Content *string `json:"content,omitempty"`
	Name    *string `json:"name,omitempty"`
	Max     *int64  `json:"max,omitempty"`
}

type runFile struct {
	Content *string `json:"content,omitempty"`
	FileID  *string `json:"fileId,omitempty"`
}

type pipeIndex struct {
	Index int `json:"index"`
	Fd    int `json:"fd"`
}

type pipeMap struct {
	In              pipeIndex `json:"in"`
	Out             pipeIndex `json:"out"`
	Name            string    `json:"name,omitempty"`
	Max             int64     `json:"max,omitempty"`
	Proxy           bool      `json:"proxy,omitempty"`
	DisableZeroCopy bool      `json:"disableZeroCopy,omitempty"`
}

type runResult struct {
	Status     string            `json:"status"`
	ExitStatus int               `json:"exitStatus"`
	Time       uint64            `json:"time"`
	Memory     uint64            `json:"memory"`
	Files      map[string]string `json:"files,omitempty"`
	FileIDs    map[string]string `json:"fileIds,omitempty"`
}

type programLimits struct {
	TimeMS      int64
	MemoryMB    int64
	StackMB     int64
	OutputBytes int64
	ProcLimit   uint64
}

type resultJSON struct {
	Status            string `json:"status"`
	Score             *int   `json:"score,omitempty"`
	Message           string `json:"message,omitempty"`
	DiagnosticMessage string `json:"diagnosticMessage,omitempty"`
}

func New(endpoint, authToken string, httpClient *http.Client) *Client {
	return &Client{
		endpoint:   strings.TrimRight(endpoint, "/"),
		authToken:  authToken,
		httpClient: httpClient,
	}
}

func (c *Client) Compile(ctx context.Context, task Task) (CompileResult, error) {
	return c.CompileProgram(ctx, task.SubmissionID+":compile", task.Language, task.Code)
}

func (c *Client) CompileProgram(ctx context.Context, requestID, language, source string) (CompileResult, error) {
	spec, err := specFor(language)
	if err != nil {
		return CompileResult{Status: StatusSystemError, Message: err.Error()}, nil
	}
	if spec.Interpreted {
		return CompileResult{Status: StatusAccepted}, nil
	}
	if strings.TrimSpace(source) == "" {
		return CompileResult{Status: StatusSystemError, Message: "program source is required"}, nil
	}

	cpu, wall := 10*time.Second, 20*time.Second
	if language == "go" {
		cpu, wall = 40*time.Second, 60*time.Second
	}
	max := int64(1 << 20)
	req := runRequest{
		RequestID: requestID,
		Cmd: []runCmd{{
			Args: spec.CompileArgs,
			Env:  spec.CompileEnv,
			Files: []*runCmdFile{
				{Content: strPtr("")},
				{Name: strPtr(stdoutFile), Max: &max},
				{Name: strPtr(stderrFile), Max: &max},
			},
			CPULimit:    uint64(cpu),
			ClockLimit:  uint64(wall),
			MemoryLimit: uint64(512 * 1024 * 1024),
			StackLimit:  uint64(256 * 1024 * 1024),
			ProcLimit:   128,
			CopyIn: map[string]runFile{
				spec.SourceName: {Content: &source},
			},
			CopyOut:       []string{stdoutFile, stderrFile},
			CopyOutCached: []string{spec.Artifact},
			CopyOutMax:    1 << 24,
		}},
	}
	results, err := c.run(ctx, req)
	if err != nil {
		return CompileResult{}, err
	}
	if len(results) != 1 {
		return CompileResult{}, fmt.Errorf("unexpected compile result count %d", len(results))
	}
	res := results[0]
	if res.Status == "Internal Error" {
		return CompileResult{Status: StatusSystemError, Message: "编译环境不可用"}, nil
	}
	if res.Status != "Accepted" {
		msg := strings.TrimSpace(res.Files[stderrFile])
		if msg == "" {
			msg = res.Status
		}

		return CompileResult{Status: StatusCompileError, Message: msg}, nil
	}
	fileID := res.FileIDs[spec.Artifact]
	if fileID == "" {
		return CompileResult{Status: StatusSystemError, Message: "compile artifact missing"}, nil
	}
	return CompileResult{ArtifactFileID: fileID, Status: StatusAccepted}, nil
}

func (c *Client) DeleteFile(ctx context.Context, fileID string) error {
	if fileID == "" {
		return nil
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.endpoint+"/file/"+fileID, nil)
	if err != nil {
		return err
	}
	if c.authToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("go-judge DELETE /file/%s failed with status %d", fileID, resp.StatusCode)
	}
	return nil
}

func (c *Client) RunCase(ctx context.Context, task Task, tc Case, artifactFileID string) (RunResult, error) {
	runResult, err := c.runUserCase(ctx, task, tc, artifactFileID)
	if err != nil {
		return RunResult{}, err
	}
	if runResult.Status == StatusAccepted && !sameOutput(runResult.UserOutput, tc.Expected, task.IsRemoveEndBlank) {
		runResult.Status = StatusWrongAnswer
	}
	return runResult, nil
}

func (c *Client) RunSPJCase(ctx context.Context, task Task, tc Case, userArtifactID, checkerArtifactID string) (RunResult, error) {
	if task.Checker == nil {
		return RunResult{Status: StatusJudgementFailed, Message: "checker is required"}, nil
	}
	userResult, err := c.runUserCase(ctx, task, tc, userArtifactID)
	if err != nil {
		return RunResult{}, err
	}
	if userResult.Status != StatusAccepted {
		return userResult, nil
	}

	checkerCmd, err := c.programCmd(*task.Checker, checkerArtifactID, programLimitsFromProgram(*task.Checker), map[string]runFile{
		"input.txt":    {Content: &tc.Input},
		"expected.txt": {Content: &tc.Expected},
		"actual.txt":   {Content: &userResult.UserOutput},
	}, []string{stdoutFile, stderrFile, resultFile + "?"}, resultFile)
	if err != nil {
		return RunResult{Status: StatusJudgementFailed, Message: err.Error()}, nil
	}
	args, err := renderArguments(task.Checker.ArgumentTemplate, "{input} {expected} {actual} {result}", map[string]string{
		"input":    "input.txt",
		"expected": "expected.txt",
		"actual":   "actual.txt",
		"result":   resultFile,
	})
	if err != nil {
		return RunResult{Status: StatusJudgementFailed, Message: "invalid checker argumentTemplate", DiagnosticMessage: err.Error()}, nil
	}
	checkerCmd.Args = append(checkerCmd.Args, args...)

	results, err := c.run(ctx, runRequest{
		RequestID: fmt.Sprintf("%s:case:%s:checker", task.SubmissionID, tc.ID),
		Cmd:       []runCmd{checkerCmd},
	})
	if err != nil {
		return RunResult{}, err
	}
	if len(results) != 1 {
		return RunResult{}, fmt.Errorf("unexpected checker result count %d", len(results))
	}
	checked, err := specialResultFromRun(results[0], "checker")
	checked.TimeMS, checked.MemoryKB = userResult.TimeMS, userResult.MemoryKB
	return checked, err
}

func (c *Client) RunInteractiveCase(ctx context.Context, task Task, tc Case, userArtifactID, interactorArtifactID string) (RunResult, error) {
	if task.Interactor == nil {
		return RunResult{Status: StatusInvalidInteraction, Message: "interactor is required"}, nil
	}

	userCmd, err := c.userCmd(task, userArtifactID, programLimitsFromTask(task), []*runCmdFile{
		nil,
		nil,
		{Name: strPtr("user_stderr"), Max: int64Ptr(4 << 20)},
	}, []string{"user_stderr"})
	if err != nil {
		return RunResult{Status: StatusSystemError, Message: err.Error()}, nil
	}
	interactorCmd, err := c.programCmd(*task.Interactor, interactorArtifactID, programLimitsFromProgram(*task.Interactor), map[string]runFile{
		"input.txt":    {Content: &tc.Input},
		"expected.txt": {Content: &tc.Expected},
	}, []string{"interactor_stderr", resultFile + "?"}, resultFile,
		nil,
		nil,
		&runCmdFile{Name: strPtr("interactor_stderr"), Max: int64Ptr(4 << 20)},
	)
	if err != nil {
		return RunResult{Status: StatusInvalidInteraction, Message: err.Error()}, nil
	}
	args, err := renderArguments(task.Interactor.ArgumentTemplate, "{input} {expected} {result}", map[string]string{
		"input":    "input.txt",
		"expected": "expected.txt",
		"result":   resultFile,
	})
	if err != nil {
		return RunResult{Status: StatusInvalidInteraction, Message: "invalid interactor argumentTemplate", DiagnosticMessage: err.Error()}, nil
	}
	interactorCmd.Args = append(interactorCmd.Args, args...)

	results, err := c.run(ctx, runRequest{
		RequestID: fmt.Sprintf("%s:case:%s:interactive", task.SubmissionID, tc.ID),
		Cmd:       []runCmd{userCmd, interactorCmd},
		PipeMapping: []pipeMap{
			{In: pipeIndex{Index: 0, Fd: 1}, Out: pipeIndex{Index: 1, Fd: 0}},
			{In: pipeIndex{Index: 1, Fd: 1}, Out: pipeIndex{Index: 0, Fd: 0}},
		},
	})
	if err != nil {
		return RunResult{}, err
	}
	if len(results) != 2 {
		return RunResult{}, fmt.Errorf("unexpected interactive result count %d", len(results))
	}
	userStatus := mapGoJudgeStatus(results[0].Status)
	interactorResult, err := specialResultFromRun(results[1], "interactor")
	if err != nil {
		return RunResult{}, err
	}
	interactorResult.TimeMS = nsToMS(results[0].Time)
	interactorResult.MemoryKB = bytesToKB(results[0].Memory)
	interactorResult.UserOutput = ""
	if userStatus != StatusAccepted {
		interactorResult.Score = nil
	}
	if interactorResult.Status != StatusAccepted {
		return interactorResult, nil
	}
	if userStatus != StatusAccepted {
		interactorResult.Status = userStatus
		interactorResult.Message = strings.TrimSpace(results[0].Files["user_stderr"])
		if interactorResult.Message == "" {
			interactorResult.Message = results[0].Status
		}
	}
	return interactorResult, nil
}

func (c *Client) runUserCase(ctx context.Context, task Task, tc Case, artifactFileID string) (RunResult, error) {
	cmd, err := c.userCmd(task, artifactFileID, programLimitsFromTask(task), []*runCmdFile{
		{Content: &tc.Input},
		{Name: strPtr(stdoutFile), Max: int64Ptr(4 << 20)},
		{Name: strPtr(stderrFile), Max: int64Ptr(4 << 20)},
	}, []string{stdoutFile, stderrFile})
	if err != nil {
		return RunResult{Status: StatusSystemError, Message: err.Error()}, nil
	}
	results, err := c.run(ctx, runRequest{
		RequestID: fmt.Sprintf("%s:case:%s", task.SubmissionID, tc.ID),
		Cmd:       []runCmd{cmd},
	})
	if err != nil {
		return RunResult{}, err
	}
	if len(results) != 1 {
		return RunResult{}, fmt.Errorf("unexpected run result count %d", len(results))
	}
	res := results[0]
	status := mapGoJudgeStatus(res.Status)
	message := strings.TrimSpace(res.Files[stderrFile])
	if message == "" && status != StatusAccepted {
		message = res.Status
	}
	return RunResult{
		Status:     status,
		TimeMS:     nsToMS(res.Time),
		MemoryKB:   bytesToKB(res.Memory),
		UserOutput: res.Files[stdoutFile],
		Message:    message,
	}, nil
}

func (c *Client) userCmd(task Task, artifactFileID string, limits programLimits, files []*runCmdFile, copyOut []string) (runCmd, error) {
	prog := Program{
		Language:    task.Language,
		Source:      task.Code,
		TimeLimit:   task.TimeLimit,
		MemoryLimit: task.MemoryLimit,
		StackLimit:  task.StackLimit,
	}
	return c.programCmd(prog, artifactFileID, limits, nil, copyOut, "", files...)
}

func (c *Client) programCmd(program Program, artifactFileID string, limits programLimits, copyIn map[string]runFile, copyOut []string, resultFileName string, filesOverride ...*runCmdFile) (runCmd, error) {
	spec, err := specFor(program.Language)
	if err != nil {
		return runCmd{}, err
	}
	if copyIn == nil {
		copyIn = map[string]runFile{}
	}
	if spec.Interpreted {
		copyIn[spec.SourceName] = runFile{Content: &program.Source}
	} else {
		copyIn[spec.Artifact] = runFile{FileID: &artifactFileID}
	}
	files := filesOverride
	if len(files) == 0 {
		files = []*runCmdFile{
			{Content: strPtr("")},
			{Name: strPtr(stdoutFile), Max: int64Ptr(limitOrDefault(limits.OutputBytes, 4<<20))},
			{Name: strPtr(stderrFile), Max: int64Ptr(4 << 20)},
		}
	}
	return runCmd{
		Args:        append([]string{}, spec.RunArgs...),
		Env:         spec.RunEnv,
		Files:       files,
		CPULimit:    uint64(time.Duration(limitOrDefault(limits.TimeMS, 2000)) * time.Millisecond),
		ClockLimit:  uint64(time.Duration(limitOrDefault(limits.TimeMS, 2000)*2+1000) * time.Millisecond),
		MemoryLimit: uint64(limitOrDefault(limits.MemoryMB, 512) * 1024 * 1024),
		StackLimit:  uint64(limitOrDefault(limits.StackMB, 256) * 1024 * 1024),
		ProcLimit:   limitProc(limits.ProcLimit),
		CopyIn:      copyIn,
		CopyOut:     copyOut,
		CopyOutMax:  uint64(limitOrDefault(limits.OutputBytes, 4<<20)),
	}, nil
}

func specialResultFromRun(res runResult, role string) (RunResult, error) {
	stderr := strings.TrimSpace(res.Files[stderrFile])
	if role == "interactor" {
		stderr = strings.TrimSpace(res.Files["interactor_stderr"])
	}
	// A stale result file cannot turn a failed checker into an accepted run.
	if res.Status != "Accepted" || res.ExitStatus != 0 {
		status := StatusJudgementFailed
		if res.Status == "Nonzero Exit Status" && (res.ExitStatus == 1 || res.ExitStatus == 2) {
			status = StatusWrongAnswer
		}
		return RunResult{Status: status, Message: StatusText(status), DiagnosticMessage: joinDiagnostic(res.Status, stderr)}, nil
	}
	if raw, ok := res.Files[resultFile]; ok && strings.TrimSpace(raw) != "" {
		parsed, err := parseResultJSON(raw)
		if err != nil {
			return RunResult{
				Status:            StatusJudgementFailed,
				TimeMS:            nsToMS(res.Time),
				MemoryKB:          bytesToKB(res.Memory),
				Message:           role + " returned invalid result.json",
				DiagnosticMessage: joinDiagnostic(err.Error(), stderr),
			}, nil
		}
		return RunResult{
			Status:            parsed.status,
			TimeMS:            nsToMS(res.Time),
			MemoryKB:          bytesToKB(res.Memory),
			Message:           parsed.message,
			DiagnosticMessage: joinDiagnostic(parsed.diagnosticMessage, stderr),
			Score:             parsed.score,
		}, nil
	}

	return RunResult{Status: StatusAccepted, Message: "Accepted", DiagnosticMessage: stderr}, nil
}

type parsedResult struct {
	status            int
	score             *int
	message           string
	diagnosticMessage string
}

func parseResultJSON(raw string) (parsedResult, error) {
	var r resultJSON
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return parsedResult{}, err
	}
	status := strings.ToLower(strings.TrimSpace(r.Status))
	if status == "" {
		return parsedResult{}, fmt.Errorf("status is required")
	}
	out := parsedResult{
		score:             r.Score,
		message:           strings.TrimSpace(r.Message),
		diagnosticMessage: strings.TrimSpace(r.DiagnosticMessage),
	}
	switch status {
	case "accepted":
		out.status = StatusAccepted
	case "wrong_answer":
		out.status = StatusWrongAnswer
	case "partially_correct":
		out.status = StatusWrongAnswer
		if out.message == "" {
			out.message = "Partially Correct"
		}
	case "judgement_failed":
		out.status = StatusJudgementFailed
	case "invalid_interaction":
		out.status = StatusInvalidInteraction
	default:
		return parsedResult{}, fmt.Errorf("unsupported status %q", r.Status)
	}
	if out.message == "" {
		out.message = StatusText(out.status)
	}
	return out, nil
}

func renderArguments(template, fallback string, values map[string]string) ([]string, error) {
	if strings.TrimSpace(template) == "" {
		template = fallback
	}
	for key, value := range values {
		template = strings.ReplaceAll(template, "{"+key+"}", value)
	}
	if strings.TrimSpace(template) == "" {
		return nil, nil
	}
	return shlex.Split(template)
}

func (c *Client) run(ctx context.Context, req runRequest) ([]runResult, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/run", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.authToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("go-judge /run failed with status %d", resp.StatusCode)
	}
	var results []runResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&results); err != nil {
		return nil, err
	}
	return results, nil
}

func linuxSpec(language string) (languageSpec, error) {
	switch strings.ToLower(language) {
	case "cpp", "cpp17", "c++", "c++17":
		return languageSpec{
			SourceName:  "main.cpp",
			Artifact:    "main",
			CompileArgs: []string{"/usr/bin/g++", "-O2", "-std=c++17", "main.cpp", "-o", "main", "-lm"},
			RunArgs:     []string{"./main"},
			CompileEnv:  defaultEnv(),
			RunEnv:      defaultEnv(),
		}, nil
	case "c", "c11":
		return languageSpec{
			SourceName:  "main.c",
			Artifact:    "main",
			CompileArgs: []string{"/usr/bin/gcc", "-O2", "-std=c11", "main.c", "-o", "main", "-lm"},
			RunArgs:     []string{"./main"},
			CompileEnv:  defaultEnv(),
			RunEnv:      defaultEnv(),
		}, nil
	case "go":
		return languageSpec{SourceName: "main.go", Artifact: "main", CompileArgs: []string{"/usr/bin/env", "go", "build", "-o", "main", "main.go"}, RunArgs: []string{"./main"}, CompileEnv: append(defaultEnv(), "GOCACHE=/tmp/cache", "GOMAXPROCS=2", "CGO_ENABLED=0"), RunEnv: defaultEnv()}, nil
	case "java", "java17":
		return languageSpec{
			SourceName:  "Main.java",
			Artifact:    "Main.jar",
			CompileArgs: []string{"/bin/sh", "-c", "javac -encoding UTF-8 Main.java && jar c *.class > Main.jar"},
			RunArgs:     []string{"/usr/bin/java", "-cp", "Main.jar", "Main"},
			CompileEnv:  defaultEnv(),
			RunEnv:      defaultEnv(),
		}, nil
	case "python", "python3", "py":
		return languageSpec{
			SourceName:  "main.py",
			RunArgs:     []string{"/usr/bin/python3", "main.py"},
			RunEnv:      defaultEnv(),
			Interpreted: true,
		}, nil
	default:
		return languageSpec{}, fmt.Errorf("unsupported language %q", language)
	}
}

func mapGoJudgeStatus(status string) int {
	switch status {
	case "Accepted":
		return StatusAccepted
	case "Wrong Answer", "Partially Correct":
		return StatusWrongAnswer
	case "Memory Limit Exceeded":
		return StatusMemoryLimitExceeded
	case "Time Limit Exceeded":
		return StatusTimeLimitExceeded
	case "Output Limit Exceeded":
		return StatusOutputLimitExceeded
	case "Nonzero Exit Status", "Signalled", "Dangerous Syscall":
		return StatusRuntimeError
	default:
		return StatusSystemError
	}
}

func sameOutput(actual, expected string, removeEndBlank bool) bool {
	return normalizeOutput(actual, removeEndBlank) == normalizeOutput(expected, removeEndBlank)
}

func normalizeOutput(s string, removeEndBlank bool) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	if !removeEndBlank {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.Join(lines, "\n")
}

func defaultEnv() []string {
	return []string{"PATH=/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "HOME=/tmp"}
}

func strPtr(s string) *string {
	return &s
}

func int64Ptr(v int64) *int64 {
	return &v
}

func nsToMS(ns uint64) int64 {
	return int64(ns / uint64(time.Millisecond))
}

func bytesToKB(b uint64) int64 {
	return int64((b + 1023) / 1024)
}

func programLimitsFromTask(task Task) programLimits {
	return programLimits{
		TimeMS:      task.TimeLimit,
		MemoryMB:    task.MemoryLimit,
		StackMB:     task.StackLimit,
		OutputBytes: 4 << 20,
		ProcLimit:   128,
	}
}

func programLimitsFromProgram(program Program) programLimits {
	return programLimits{
		TimeMS:      program.TimeLimit,
		MemoryMB:    program.MemoryLimit,
		StackMB:     program.StackLimit,
		OutputBytes: program.OutputLimit,
		ProcLimit:   128,
	}
}

func limitOrDefault(value, fallback int64) int64 {
	if value > 0 {
		return value
	}
	return fallback
}

func limitProc(value uint64) uint64 {
	if value > 0 {
		return value
	}
	return 128
}

func joinDiagnostic(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, "\n")
}
