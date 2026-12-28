package judge

import (
	"errors"
	"fmt"
	"strings"
)

// Retain only the initial diagnostics. Judge output can contain configuration
// values or come from an uploaded program. Never forward raw lines to the UI.
type startupLog struct{ data []byte }

func (l *startupLog) Write(p []byte) (int, error) {
	const limit = 32 << 10
	l.data = append(l.data, p[:min(len(p), limit-len(l.data))]...)
	return len(p), nil
}

func (l *startupLog) failure(err error) error {
	text := strings.ToLower(string(l.data))
	switch {
	case (strings.Contains(text, "prefork environment failed") || strings.Contains(text, "failed to start container")) && strings.Contains(text, "operation not permitted"):
		return errors.New("宿主机禁止创建判题沙箱。请检查容器的命名空间和进程隔离权限，或接入独立判题机。")
	case strings.Contains(text, "/sys/fs/cgroup") && strings.Contains(text, "read-only file system"):
		return errors.New("服务器的 cgroup 文件系统只读，无法创建判题资源组。请使用支持 cgroup 委派和沙箱隔离的主机，或接入独立判题机。")
	case strings.Contains(text, "failed to create cgroup") && strings.Contains(text, "permission denied"):
		return errors.New("判题进程无权创建 cgroup 资源组，请检查宿主机的 cgroup 委派权限。")
	case strings.Contains(text, "address already in use"):
		return errors.New("判题机监听地址已被占用，请检查端口配置。")
	default:
		return fmt.Errorf("进程在就绪前退出，请检查服务日志 (%v)", err)
	}
}
