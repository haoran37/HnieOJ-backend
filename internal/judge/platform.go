package judge

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const StatusOutputLimitExceeded = 9

type Task struct {
	SubmissionID, Language, Code       string
	TimeLimit, MemoryLimit, StackLimit int64
	IsRemoveEndBlank                   bool
	Checker, Interactor                *Program
}
type Case struct {
	ID       string `json:"-"`
	Input    string `json:"input"`
	Expected string `json:"output"`
}

// Windows 只用于本机调试，使用固定编译器和独立的程序环境。
func specFor(language string) (languageSpec, error) {
	spec, err := linuxSpec(language)
	if err != nil || runtime.GOOS != "windows" || os.Getenv("OJ_JUDGE_LINUX") == "1" {
		return spec, err
	}
	var name string
	switch language {
	case "cpp":
		name = "g++"
	case "c":
		name = "gcc"
	case "python":
		name = "python"
	default:
		return languageSpec{}, errors.New("Windows 调试模式支持 C、C++ 和 Python")
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return languageSpec{}, err
	}
	env := []string{"SystemRoot=" + os.Getenv("SystemRoot"), "PATH=" + filepath.Dir(path) + ";" + filepath.Join(os.Getenv("SystemRoot"), "System32"), "TEMP=.", "TMP=.", "PYTHONUTF8=1"}
	spec.RunEnv = env
	if spec.Interpreted {
		spec.RunArgs = []string{path, "-I", "main.py"}
	} else {
		spec.CompileEnv = env
		spec.Artifact = "main.exe"
		spec.CompileArgs[0] = path
		spec.CompileArgs[len(spec.CompileArgs)-2] = spec.Artifact
		spec.CompileArgs = append(spec.CompileArgs, "-static")
		spec.RunArgs = []string{spec.Artifact}
	}
	return spec, nil
}
func Languages() []string {
	langs := []string{}
	for _, l := range []string{"cpp", "c", "python", "java", "go"} {
		if _, e := specFor(l); e == nil {
			langs = append(langs, l)
		}
	}
	return langs
}
