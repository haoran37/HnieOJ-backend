package judge

import (
	"errors"
	"strings"
	"testing"
)

func TestStartupDiagnostics(t *testing.T) {
	for _, tc := range []struct{ output, want string }{
		{"mkdir /sys/fs/cgroup/cpu/gojudge: read-only file system", "只读"},
		{"failed to create cgroup: permission denied", "委派"},
		{"mkdir /sys/fs/cgroup/cpu: read-only file system\nprefork environment failed container: failed to start container: fork/exec /proc/self/exe: operation not permitted", "禁止创建判题沙箱"},
		{"listen tcp: address already in use", "占用"},
		{"unknown fatal error", "服务日志"},
	} {
		var l startupLog
		for _, s := range []string{"secret-value", tc.output, strings.Repeat("x", 1<<18)} {
			if n, err := l.Write([]byte(s)); n != len(s) || err != nil {
				t.Fatal(n, err)
			}
		}
		got := l.failure(errors.New("exit status 1")).Error()
		if !strings.Contains(got, tc.want) || strings.Contains(got, "secret-value") || len(l.data) > 32<<10 {
			t.Fatal(got)
		}
	}
}
