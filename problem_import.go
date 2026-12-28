package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

type legacyProblem struct {
	Code                                                                                    string `json:"problemCode"`
	Title, Description, Input, Output, Hint, Source, JudgeMode                              string
	Type, Difficulty, Auth, IOScore                                                         int
	TimeLimit, MemoryLimit                                                                  int64
	IsRemote, OpenCaseResult, IsRemoveEndBlank                                              bool
	Examples                                                                                string
	SpjCode, SpjLanguage, SpjProtocol                                                       string
	InteractorCode, InteractorLanguage, InteractorProtocol                                  string
	SpjTimeLimit, SpjMemoryLimit, SpjStackLimit, SpjOutputLimit                             int64
	InteractorTimeLimit, InteractorMemoryLimit, InteractorStackLimit, InteractorOutputLimit int64
}

func importProblems(q *request) (any, error) {
	batch := &testImport{app: q.app}
	defer batch.cleanup()
	var problems []packageProblem
	reader := bufio.NewReader(q.Body)
	header, _ := reader.Peek(4)
	var err error
	if bytes.Equal(header, []byte{'P', 'K', 3, 4}) {
		err = q.withArchive(reader, packageUploadLimit, func(z *zip.Reader) error {
			var parseErr error
			problems, parseErr = batch.readProblemArchive(z)
			return parseErr
		})
	} else {
		raw, readErr := io.ReadAll(io.LimitReader(reader, problemPackageLimit+1))
		if readErr != nil || len(raw) > problemPackageLimit {
			return nil, bad("JSON 导入不能超过 16 MiB")
		}
		data := bytes.TrimSpace(raw)
		if bytes.HasPrefix(data, []byte("[")) {
			var plain []problem
			err = json.Unmarshal(data, &plain)
			for _, p := range plain {
				problems = append(problems, packageProblem{Problem: p})
			}
		} else {
			var p problem
			err = json.Unmarshal(data, &p)
			problems = []packageProblem{{Problem: p}}
		}
		for i := range problems {
			problems[i].Problem.TestData = nil
		}
	}
	if err != nil {
		var inputError problemError
		if errors.As(err, &inputError) {
			return nil, err
		}
		return nil, bad("无法解析题目文件")
	}
	if len(problems) == 0 || len(problems) > 100 {
		return nil, bad("一次可导入 1 至 100 道题")
	}
	seen := map[string]bool{}
	for i := range problems {
		p := &problems[i].Problem
		if err := problems[i].validateImages(); err != nil {
			return nil, err
		}
		if seen[p.ID] {
			return nil, bad("题号重复：" + p.ID)
		}
		seen[p.ID] = true
		if err := p.validate(); err != nil {
			return nil, bad(p.ID + "：" + err.Error())
		}
		if p.TestData == nil {
			if err := batch.prepare(p, nil); err != nil {
				return nil, err
			}
		}
		p.Uploader = q.user.Username
	}
	err = transaction(q.db, func(tx *sql.Tx) error {
		for _, item := range problems {
			p := item.Problem
			var exists bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM problems WHERE id=?)", p.ID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return problemError{409, "题号已存在：" + p.ID}
			}
			if _, err := tx.Exec(insertProblem, p.args()...); err != nil {
				return err
			}
			if err := item.importImages(tx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		batch.batches = nil
	}
	return object{"count": len(problems)}, err
}

func (batch *testImport) readProblemArchive(z *zip.Reader) ([]packageProblem, error) {
	if len(z.File) > 101 {
		return nil, bad("请上传 HNIEOJ 题目 ZIP")
	}
	entries := map[string]*zip.File{}
	for _, entry := range z.File {
		if !entry.Mode().IsRegular() || entries[entry.Name] != nil || strings.Contains(entry.Name, "\\") || path.Clean(entry.Name) != entry.Name ||
			(entry.Name != "manifest.json" && (!strings.HasPrefix(entry.Name, "testdata/") || path.Dir(entry.Name) != "testdata" || path.Ext(entry.Name) != ".zip")) {
			return nil, bad("旧版题包包含无效文件名或重复文件")
		}
		entries[entry.Name] = entry
	}
	data, err := readPackageEntry(entries["manifest.json"], problemPackageLimit)
	if err != nil {
		return nil, bad("题包缺少有效的 manifest.json")
	}
	var manifest struct {
		Format   string
		Items    []packageProblem
		Problems []struct {
			Problem      legacyProblem
			Tags         []string
			HasTestdata  bool
			TestdataPath string
		}
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return nil, bad("题包清单格式无效")
	}
	if manifest.Format == nativeProblemFormat || manifest.Format == "hnieoj-go-problem-export-v1" {
		if len(manifest.Items) > 100 {
			return nil, bad("一次最多导入 100 道题")
		}
		if manifest.Format == nativeProblemFormat && len(entries) != len(manifest.Items)+1 {
			return nil, bad("题包文件数量不符")
		}
		for i := range manifest.Items {
			p := &manifest.Items[i].Problem
			if manifest.Format != nativeProblemFormat {
				p.TestData = nil
				continue
			}
			entry := entries[packageTests(i)]
			if entry == nil || p.TestData.check() != nil || p.Tests != nil {
				return nil, bad("题包测试清单无效")
			}
			if err := batch.prepare(p, entry); err != nil {
				return nil, err
			}
		}
		return manifest.Items, nil
	}
	if manifest.Format != "hnieoj-problem-export-v1" || len(manifest.Problems) > 100 || len(data) > 2<<20 {
		return nil, bad("旧版题包清单格式不受支持")
	}
	out := make([]packageProblem, 0, len(manifest.Problems))
	for _, entry := range manifest.Problems {
		old := entry.Problem
		issue := func(reason string) error { return bad(fmt.Sprintf("%s：%s", old.Code, reason)) }
		if old.IsRemote {
			return nil, issue("远程评测题暂不支持导入")
		}
		mode := old.JudgeMode
		if mode == "" {
			mode = "default"
		}
		checker, err := legacyJudgeProgram(old, mode)
		if err != nil {
			return nil, issue(err.Error())
		}
		if !entry.HasTestdata {
			return nil, issue("导出包缺少测试数据")
		}
		nested := entries[entry.TestdataPath]
		if nested == nil {
			return nil, issue("测试数据 ZIP 不存在")
		}
		var examples []judge.Case
		if old.Examples != "" {
			var saved []struct{ Input, Output, In, Out string }
			if err := json.Unmarshal([]byte(old.Examples), &saved); err != nil {
				return nil, issue("无法读取题目样例")
			}
			for _, example := range saved {
				input, output := example.Input, example.Output
				if input == "" {
					input = example.In
				}
				if output == "" {
					output = example.Out
				}
				examples = append(examples, judge.Case{Input: input, Expected: output})
			}
		}
		if old.Difficulty < 0 || old.Difficulty > 2 {
			return nil, issue("旧版难度等级无效")
		}
		// 旧格式没有记录可选语言，使用当前后端支持的语言。
		p := problem{ID: old.Code, Title: old.Title, Difficulty: old.Difficulty + 2, Tags: entry.Tags, Source: old.Source, Public: old.Auth == 1, Checker: checker,
			statement: statement{Mode: mode, Type: old.Type, Points: old.IOScore, HideCases: !old.OpenCaseResult, Body: old.Description, Input: old.Input, Output: old.Output, Hint: old.Hint, Examples: examples, Languages: judge.Languages(), Time: old.TimeLimit, Memory: old.MemoryLimit, Strict: !old.IsRemoveEndBlank}}
		if err := batch.prepare(&p, nested); err != nil {
			return nil, issue(err.Error())
		}
		out = append(out, packageProblem{Problem: p})
	}
	return out, nil
}

func legacyJudgeProgram(old legacyProblem, mode string) (*judge.Program, error) {
	switch mode {
	case "default":
		return nil, nil
	case "spj", "interactive":
	default:
		return nil, bad("未知的旧版评测模式")
	}
	p := judge.Program{}
	if mode == "spj" {
		p = judge.Program{Language: old.SpjLanguage, Source: old.SpjCode, Protocol: old.SpjProtocol,
			TimeLimit: old.SpjTimeLimit, MemoryLimit: old.SpjMemoryLimit, StackLimit: old.SpjStackLimit, OutputLimit: old.SpjOutputLimit}
	} else {
		p = judge.Program{Language: old.InteractorLanguage, Source: old.InteractorCode, Protocol: old.InteractorProtocol,
			TimeLimit: old.InteractorTimeLimit, MemoryLimit: old.InteractorMemoryLimit, StackLimit: old.InteractorStackLimit, OutputLimit: old.InteractorOutputLimit}
	}
	if p.Protocol == "" {
		p.Protocol = "hnieoj-result-json-v1"
	}
	if p.Protocol != "hnieoj-result-json-v1" {
		return nil, bad("旧判题结果协议不受支持：" + p.Protocol)
	}
	p.Language = strings.ToLower(strings.TrimSpace(p.Language))
	switch p.Language {
	case "cpp17", "c++17":
		p.Language = "cpp"
	case "python3":
		p.Language = "python"
	}
	if !slices.Contains(judge.Languages(), p.Language) || strings.TrimSpace(p.Source) == "" || len(p.Source) > 256<<10 {
		return nil, bad("缺少可用的校验程序或编程语言不受支持")
	}
	if p.TimeLimit == 0 {
		p.TimeLimit = 2000
		if mode == "interactive" {
			p.TimeLimit = 5000
		}
	}
	if p.MemoryLimit == 0 {
		p.MemoryLimit = 256
	}
	if p.StackLimit == 0 {
		p.StackLimit = 128
	}
	if p.OutputLimit == 0 {
		p.OutputLimit = 16 << 20
	}
	if p.TimeLimit < 1 || p.TimeLimit > 30000 || p.MemoryLimit < 16 || p.MemoryLimit > 1024 || p.StackLimit < 1 || p.StackLimit > 1024 || p.OutputLimit < 1 || p.OutputLimit > 16<<20 {
		return nil, bad("校验程序资源限制超出允许范围")
	}
	return &p, nil
}

func readPackageEntry(entry *zip.File, limit int64) ([]byte, error) {
	if entry == nil || entry.UncompressedSize64 > uint64(limit) {
		return nil, bad("压缩包文件缺失或过大")
	}
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, bad("压缩包文件不可读或过大")
	}
	return data, nil
}
