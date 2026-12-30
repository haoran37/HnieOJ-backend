package similarity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// This launcher exists ONLY in the test binary and only accepts generated samples.
// Production code cannot enable a direct launch with a flag or an environment variable.
func synthetic(ctx context.Context, j job) ([]byte, []byte, error) {
	dir, err := os.MkdirTemp("", "hnie-jplag-test-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	for name, data := range j.files() {
		p := filepath.Join(dir, name)
		if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return nil, nil, err
		}
		if err = os.WriteFile(p, []byte(data), 0600); err != nil {
			return nil, nil, err
		}
	}
	exe := "java"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.CommandContext(ctx, filepath.Join(j.jdk, "bin", exe), j.args(j.jar)...)
	cmd.Dir = dir
	cmd.Env = []string{"TEMP=" + dir, "TMP=" + dir, "HOME=" + dir, "LANG=C.UTF-8"}
	if err = cmd.Run(); err != nil {
		return nil, nil, errExecution
	}
	data, err := os.ReadFile(filepath.Join(dir, "results.jplag"))
	if err != nil {
		return nil, nil, err
	}
	csv, err := os.ReadFile(filepath.Join(dir, "results", "results.csv"))
	return data, csv, err
}

func realJob(t *testing.T) job {
	t.Helper()
	jar, jdk := os.Getenv("HNIE_TEST_JPLAG_JAR"), os.Getenv("HNIE_TEST_JPLAG_JDK")
	if jar == "" || jdk == "" {
		t.Skip("set HNIE_TEST_JPLAG_JAR and HNIE_TEST_JPLAG_JDK for synthetic CLI tests")
	}
	f, err := os.Open(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil || fmt.Sprintf("%x", hash.Sum(nil)) != "5f2c21e8b88ed77134effcb3a5a3ab13d188f6a3e16d401387f7479e92db9aa2" {
		t.Fatal("unexpected test JAR")
	}
	return job{jar, jdk, "cpp", "", map[string]string{"s1": sample("cpp", 1), "s2": sample("cpp", 2)}}
}

func TestRealLanguages(t *testing.T) {
	j := realJob(t)
	m, err := probe(t.Context(), j.jar, j.jdk, synthetic)
	t.Log(m)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRealScale(t *testing.T) { testScale(t, synthetic) }
func TestLinuxSandboxScale(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires isolated Linux test host")
	}
	testScale(t, sandbox)
}
func testScale(t *testing.T, launch executor) {
	j := realJob(t)
	for i := 0; i < 100; i++ {
		j.sources[fmt.Sprintf("s%d", i)] = strings.ReplaceAll(sample("cpp", i), "x", fmt.Sprintf("x%d", i))
	}
	r, err := run(t.Context(), j, launch)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	var missing Pair
	for _, p := range r.Pairs {
		if p.Matches != nil {
			n++
		} else {
			missing = p
		}
	}
	t.Logf("pairs=%d details=%d failed=%d", len(r.Pairs), n, len(r.Failed))
	if len(r.Pairs) != 4950 || n != 50 || len(r.Failed) != 0 {
		t.Fatal("incomplete")
	}
	j.sources = map[string]string{missing.A: j.sources[missing.A], missing.B: j.sources[missing.B]}
	d, err := run(t.Context(), j, launch)
	if err != nil || len(d.Pairs) != 1 || d.Pairs[0].Avg != missing.Avg || d.Pairs[0].Max != missing.Max || len(d.Pairs[0].Matches) == 0 {
		t.Fatal("detail replay", err)
	}
}

func TestRealTemplate(t *testing.T) {
	testTemplate(t, synthetic)
}
func testTemplate(t *testing.T, launch executor) {
	j := realJob(t)
	j.template = strings.Replace(sample("cpp", 1), "int f", "int helper", 1)
	a := "int f(int* a,int n){int s=0;for(int i=0;i<n;i++){if(a[i]>0){s+=a[i];}else{s-=a[i];}}return s;}"
	b := "int f(int* v,int n){int sum=0;while(n>0){n--;int x=v[n];if(x<0){x=-x;}sum+=x;}return sum;}"
	j.sources = map[string]string{
		"s1": j.template + "// 中文\r\n\t" + a,
		"s2": j.template + b,
		"s3": j.template + strings.NewReplacer("s=", "total=", "s+", "total+", "s-", "total-", "return s", "return total").Replace(a),
		"s4": j.template + strings.Replace(a, ">0", ">7", 1),
		"s5": "int f(){return 1;}",
	}
	r, err := run(t.Context(), j, launch)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Pairs) != 6 || r.Failed["s5"] != "代码过短" {
		t.Fatal(r)
	}
	for _, p := range r.Pairs {
		if p.A == "s2" || p.B == "s2" {
			if p.Avg != 0 || p.Matches == nil || len(p.Matches) != 0 {
				t.Fatal(p)
			}
		} else if p.Avg != 1 || len(p.Matches) != 1 || p.Matches[0].StartB != 9 || p.A == "s1" && p.Matches[0].StartA != 10 {
			t.Fatal(p)
		}
	}
}

func TestRealFailure(t *testing.T) {
	j := realJob(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, j, synthetic); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	j.sources = map[string]string{"s1": "int f(){return 1;}", "s2": "int g(){return 2;}"}
	if r, err := run(t.Context(), j, synthetic); err == nil || len(r.Pairs) > 0 {
		t.Fatal("short batch treated as valid")
	}
	if runtime.GOOS != "linux" {
		if _, err := Run(t.Context(), j.jar, j.jdk, j.language, j.sources, ""); !errors.Is(err, ErrIsolation) {
			t.Fatal(err)
		}
	}
}

func TestLinuxSandbox(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires isolated Linux test host")
	}
	j := realJob(t)
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, j, sandbox); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("timeout", err)
	}
	testTemplate(t, sandbox)
	if _, err := Probe(t.Context(), j.jar, j.jdk); err != nil {
		t.Fatal(err)
	}
}
