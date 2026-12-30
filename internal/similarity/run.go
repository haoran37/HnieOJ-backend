// Package similarity runs the pinned JPlag adapter independently of judging.
package similarity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

type Report struct {
	Pairs  []Pair
	Failed map[string]string
}

// Scores are fractions. Nil Matches means no detail was generated.
// A non-nil empty slice is a checked comparison with no matching lines.
type Pair struct {
	A, B                    string
	Avg, Max, First, Second float64
	Matches                 []Match
}
type Match struct {
	StartA int `json:"startA"`
	EndA   int `json:"endA"`
	StartB int `json:"startB"`
	EndB   int `json:"endB"`
}

const (
	maxSources = 100
	maxSource  = 256 << 10
	maxInput   = 8 << 20
	maxArchive = 24 << 20
	maxCSV     = 1 << 20
)

var (
	idPattern    = regexp.MustCompile("^s[0-9]{1,20}$")
	extensions   = map[string]string{"cpp": ".cpp", "java": ".java", "c": ".c", "go": ".go", "python3": ".py"}
	slot         = make(chan struct{}, 1)
	ErrIsolation = errors.New("查重隔离不可用，请检查专用 Bubblewrap、AppArmor 和 cgroup v2")
	errExecution = errors.New("查重工具运行失败，请检查隔离环境、完整 JDK、资源限额及有效样本数量与长度")
)

type job struct {
	jar, jdk, language, template string
	sources                      map[string]string
}

func (j job) args(jar string) []string {
	args := []string{"-Xmx192m", "-XX:ActiveProcessorCount=1", "-XX:-UsePerfData", "-Djava.awt.headless=true", "-Dfile.encoding=UTF-8", "-Duser.language=en", "-Duser.country=US", "-jar", jar, "-M", "RUN", "--cluster-skip", "--csv-export", "-m", "0", "-n", "50", "-l", j.language}
	if j.template != "" {
		args = append(args, "-bc", "base")
	}
	return append(args, "src")
}

func (j job) files() map[string]string {
	files := make(map[string]string, len(j.sources)+1)
	ext := extensions[j.language]
	for id, source := range j.sources {
		files["src/"+id+ext] = source
	}
	if j.template != "" {
		files["base/helper"+ext] = j.template
	}
	return files
}

func normalize(language string) string {
	switch s := strings.ToLower(language); s {
	case "cpp17", "c++", "c++17":
		return "cpp"
	case "c11":
		return "c"
	case "java17":
		return "java"
	case "python", "py":
		return "python3"
	default:
		return s
	}
}

func (j job) validate() error {
	if extensions[j.language] == "" {
		return errors.New("查重不支持该语言")
	}
	if len(j.sources) < 2 {
		return errors.New("查重至少需要两份样本")
	}
	if len(j.sources) > maxSources {
		return errors.New("查重单组超过 100 份或 4950 对预算")
	}
	total := len(j.template)
	if total > maxSource || !utf8.ValidString(j.template) {
		return errors.New("查重模板超限或编码无效")
	}
	for id, src := range j.sources {
		if !idPattern.MatchString(id) || !utf8.ValidString(src) {
			return errors.New("查重样本代号或编码无效")
		}
		total += len(src)
		if len(src) > maxSource || total > maxInput {
			return errors.New("查重样本超过单份 256 KiB 或整组 8 MiB 预算")
		}
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	for _, p := range []string{j.jar, filepath.Join(j.jdk, "bin", "java"+suffix), filepath.Join(j.jdk, "bin", "javac"+suffix), filepath.Join(j.jdk, "lib", "modules")} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return errors.New("查重程序或完整 JDK 缺失")
		}
	}
	return nil
}

// Run accepts installation paths from the trusted version manager only.
func Run(ctx context.Context, jar, jdk, language string, sources map[string]string, template string) (Report, error) {
	return run(ctx, job{jar, jdk, normalize(language), template, sources}, sandbox)
}

type executor func(context.Context, job) (archive, csv []byte, err error)

func run(ctx context.Context, j job, execute executor) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if err := j.validate(); err != nil {
		return Report{}, err
	}
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return Report{}, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	archive, scores, err := execute(ctx, j)
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if err != nil {
		return Report{}, err
	}
	report, err := j.parse(archive, scores)
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	return report, err
}

func Probe(ctx context.Context, jar, jdk string) (map[string]bool, error) {
	return probe(ctx, jar, jdk, sandbox)
}

func probe(ctx context.Context, jar, jdk string, execute executor) (map[string]bool, error) {
	result := map[string]bool{"c": false, "cpp": false, "java": false, "go": false, "python3": false}
	var failed []string
	for _, lang := range []string{"java", "c", "cpp", "go", "python3"} {
		sources := map[string]string{"s1": sample(lang, 1), "s2": sample(lang, 2)}
		r, err := run(ctx, job{jar, jdk, lang, "", sources}, execute)
		if errors.Is(err, ErrIsolation) || ctx.Err() != nil {
			return result, err
		}
		if err != nil || len(r.Pairs) != 1 || len(r.Pairs[0].Matches) == 0 || r.Pairs[0].Avg <= 0 {
			failed = append(failed, lang)
		} else {
			result[lang] = true
		}
	}
	if len(failed) > 0 {
		return result, fmt.Errorf("完整 JDK 或查重报告探针未通过（%s）", strings.Join(failed, ", "))
	}
	return result, nil
}

func sample(lang string, n int) string {
	var b strings.Builder
	for k := 2; k < 8; k++ {
		if lang == "python3" {
			fmt.Fprintf(&b, "    if x %% %d == 0:\n        x += %d\n    else:\n        x -= %d\n", k, n+k, k)
		} else {
			fmt.Fprintf(&b, "if (x %% %d == 0) { x += %d; } else { x -= %d; }\n", k, n+k, k)
		}
	}
	switch lang {
	case "python3":
		return "def f(x):\n" + b.String() + "    return x\n"
	case "java":
		return "class Main { static int f(int x) {\n" + b.String() + "return x; }}\n"
	case "go":
		return "package main\nfunc f(x int) int {\n" + b.String() + "return x\n}\n"
	default:
		return "int f(int x) {\n" + b.String() + "return x; }\n"
	}
}
