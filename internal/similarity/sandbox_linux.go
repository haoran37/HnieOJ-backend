//go:build linux

package similarity

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Require a dedicated, empty cgroup v2 leaf next to the backend leaf.
// The operator delegates migration rights and sets the limits in advance.
// Never edit, drain or kill the backend's own cgroup (or the judge's).
func claimGroup() (*os.File, error) {
	if os.Geteuid() == 0 || os.Getuid() != os.Geteuid() || os.Getegid() == 0 {
		return nil, ErrIsolation
	}
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil, ErrIsolation
	}
	line := strings.TrimSpace(string(raw))
	rel, ok := strings.CutPrefix(line, "0::/")
	if !ok || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || strings.Contains(rel, "\n") || filepath.Base(rel) == "hnieoj-similarity" {
		return nil, ErrIsolation
	}
	path := filepath.Join("/sys/fs/cgroup", filepath.Dir(rel), "hnieoj-similarity")
	dir, err := os.Open(path)
	if err != nil {
		return nil, ErrIsolation
	}
	var stat unix.Statfs_t
	fd := int(dir.Fd())
	if unix.Fstatfs(fd, &stat) != nil || stat.Type != unix.CGROUP2_SUPER_MAGIC || unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		dir.Close()
		return nil, ErrIsolation
	}
	// A cgroup FD pins the actual leaf, even across a rename by the supervisor.
	root := "/proc/self/fd/" + strconv.Itoa(fd)
	for name, want := range map[string]string{
		"cpu.max": "50000 100000", "cpu.weight": "10", "memory.max": "805306368",
		"memory.swap.max": "0", "memory.oom.group": "1", "pids.max": "64",
		"cgroup.procs": "", "cgroup.type": "domain", "cgroup.max.descendants": "0",
	} {
		v, e := os.ReadFile(root + "/" + name)
		if e != nil || strings.TrimSpace(string(v)) != want {
			dir.Close()
			return nil, ErrIsolation
		}
	}
	// Check cancellation capability before handing any inputs to the process.
	kill, err := os.OpenFile(root+"/cgroup.kill", os.O_WRONLY, 0)
	if err != nil {
		dir.Close()
		return nil, ErrIsolation
	}
	kill.Close()
	return dir, nil
}

// Only a narrow set of host runtime libraries is visible. The launch profile
// targets glibc x86_64 Linux. Other layouts fail the five-language probe.
func (j job) mounts() ([]string, error) {
	if runtime.GOARCH != "amd64" {
		return nil, ErrIsolation
	}
	jar, e1 := filepath.Abs(j.jar)
	jdk, e2 := filepath.Abs(j.jdk)
	if e1 != nil || e2 != nil || jdk == "/" {
		return nil, ErrIsolation
	}
	args := []string{
		"--die-with-parent", "--new-session", "--unshare-all", "--unshare-user", "--disable-userns", "--assert-userns-disabled", "--unshare-cgroup",
		"--uid", "65534", "--gid", "65534", "--cap-drop", "ALL", "--clearenv",
		"--setenv", "HOME", "/tmp", "--setenv", "TMPDIR", "/tmp", "--setenv", "LANG", "C.UTF-8",
		"--proc", "/proc", "--remount-ro", "/proc",
		"--ro-bind", jar, "/tool.jar",
		"--ro-bind", jdk + "/lib", "/jdk/lib", "--ro-bind", jdk + "/conf", "/jdk/conf",
		"--ro-bind", jdk + "/bin/java", "/jdk/bin/java", "--ro-bind", jdk + "/release", "/jdk/release",
		"--ro-bind", "/bin/dash", "/bin/sh", "--ro-bind", "/usr/bin/cat", "/bin/cat",
		"--ro-bind", "/lib64/ld-linux-x86-64.so.2", "/lib64/ld-linux-x86-64.so.2",
	}
	for _, name := range []string{"null", "zero", "random", "urandom"} {
		args = append(args, "--ro-bind", "/dev/"+name, "/dev/"+name)
	}
	for _, name := range []string{"libc.so.6", "libm.so.6", "libz.so.1", "libstdc++.so.6", "libgcc_s.so.1", "libpthread.so.0", "libdl.so.2", "librt.so.1", "libresolv.so.2"} {
		args = append(args, "--ro-bind", "/lib/x86_64-linux-gnu/"+name, "/lib/x86_64-linux-gnu/"+name)
	}
	return args, nil
}

// Fixed script, no interpolation. The only channel back is bounded stdout.
// JPlag's diagnostic streams can contain source text and are discarded.
// CSV uses restricted ASCII IDs, so NUL separates it unambiguously from ZIP.
const launcher = "/jdk/bin/java \"$@\" >&2 && /bin/cat results/results.csv && printf '\\000' && /bin/cat results.jplag"

func sandbox(ctx context.Context, j job) ([]byte, []byte, error) {
	if !IsolationInstalled() {
		return nil, nil, ErrIsolation
	}
	group, err := claimGroup()
	if err != nil {
		return nil, nil, err
	}
	defer group.Close()
	args, err := j.mounts()
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/nice")
	cmd.Dir = "/"
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(group.Fd()), Pdeathsig: syscall.SIGKILL, Setpgid: true}
	for path, data := range j.files() {
		fd, e := unix.MemfdCreate("input", unix.MFD_CLOEXEC)
		if e != nil {
			return nil, nil, ErrIsolation
		}
		f := os.NewFile(uintptr(fd), "input")
		defer f.Close()
		if _, e = f.WriteString(data); e != nil {
			return nil, nil, ErrIsolation
		}
		if _, e = f.Seek(0, io.SeekStart); e != nil {
			return nil, nil, ErrIsolation
		}
		args = append(args, "--file", strconv.Itoa(3+len(cmd.ExtraFiles)), "/"+path)
		cmd.ExtraFiles = append(cmd.ExtraFiles, f)
	}
	args = append(args, "--size", "134217728", "--tmpfs", "/tmp", "--symlink", "/src", "/tmp/src")
	if j.template != "" {
		args = append(args, "--symlink", "/base", "/tmp/base")
	}
	args = append(args, "--remount-ro", "/", "--chdir", "/tmp", "--", "/bin/sh", "-c", guard+launcher, "jplag")
	args = append(args, j.args("/tool.jar")...)
	cmd.Args = append([]string{"/usr/bin/nice", "-n", "15", privateWrap}, args...)
	stop := func() error {
		return os.WriteFile("/proc/self/fd/"+strconv.Itoa(int(group.Fd()))+"/cgroup.kill", []byte("1"), 0)
	}
	cmd.Cancel = func() error {
		if err := stop(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var output limitedOutput
	cmd.Stdout = &output
	if cmd.Start() != nil {
		return nil, nil, ErrIsolation
	}
	err = cmd.Wait()
	if stop() != nil {
		return nil, nil, ErrIsolation
	}
	if err != nil {
		// bwrap setup errors and an insufficient sample can both exit 1.
		return nil, nil, errExecution
	}
	return splitOutput(output.buf.Bytes())
}

type limitedOutput struct{ buf bytes.Buffer }

func (w *limitedOutput) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > maxArchive+maxCSV+1 {
		return 0, errReport
	}
	return w.buf.Write(p)
}

func splitOutput(raw []byte) ([]byte, []byte, error) {
	csv, archive, ok := bytes.Cut(raw, []byte{0})
	if !ok || len(csv) == 0 || len(csv) > maxCSV || len(archive) == 0 || len(archive) > maxArchive {
		return nil, nil, errReport
	}
	return archive, csv, nil
}
