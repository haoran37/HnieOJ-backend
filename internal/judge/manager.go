package judge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type Manager struct {
	*Client
	mu            sync.Mutex
	dir           string
	judgesDir     string
	metaPath      string
	activeVersion string
	childVersion  string
	addr          string
	platform      string
	external      bool
	controlDir    string
	child         *exec.Cmd
	done          chan error
}

func NewManager(dir string) *Manager {
	addr := os.Getenv("OJ_JUDGE_ADDR")
	ext := addr != ""
	if addr == "" {
		addr = "127.0.0.1:5050"
	}
	platform := runtime.GOOS + "_" + runtime.GOARCH
	judgesDir := filepath.Join(dir, "judges")
	metaPath := filepath.Join(dir, "judge-versions.json")
	meta := loadJudgeMeta(metaPath)
	c := New("http://"+addr, os.Getenv("OJ_JUDGE_TOKEN"), &http.Client{
		Timeout: 70 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	})
	return &Manager{
		Client:        c,
		dir:           dir,
		judgesDir:     judgesDir,
		metaPath:      metaPath,
		activeVersion: meta.ActiveVersion,
		addr:          addr,
		platform:      platform,
		external:      ext,
		controlDir:    os.Getenv("OJ_CONTROL"),
	}
}

func (m *Manager) versionPath(ver string) string {
	return filepath.Join(m.judgesDir, binaryFilename(ver, m.platform))
}

func (m *Manager) legacyPath(ver string) string {
	return filepath.Join(m.dir, binaryFilename(ver, m.platform))
}

func (m *Manager) resolvePath(ver string) (string, bool) {
	p := m.versionPath(ver)
	if _, err := os.Stat(p); err == nil {
		return p, false
	}
	if ver == defaultVersion {
		lp := m.legacyPath(ver)
		if _, err := os.Stat(lp); err == nil {
			return lp, true
		}
	}
	return p, false
}

func (m *Manager) probe(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", m.endpoint+"/version", nil)
	if err != nil {
		return ""
	}
	if m.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+m.authToken)
	}
	r, err := m.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer r.Body.Close()
	var v struct{ BuildVersion string }
	if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&v) != nil {
		return ""
	}
	return strings.TrimSpace(v.BuildVersion)
}

func (m *Manager) Probe(ctx context.Context) string {
	return m.probe(ctx)
}

func (m *Manager) syncInstalledMeta() judgeMeta {
	meta := loadJudgeMeta(m.metaPath)
	changed := false

	// 兼容自动发现旧版单文件安装路径
	if lp := m.legacyPath(defaultVersion); meta.Versions[defaultVersion].Version == "" {
		if st, err := os.Stat(lp); err == nil && st.Mode().IsRegular() {
			sum, _ := fileSHA256(lp)
			rel, _ := findOfficialRelease(defaultVersion)
			meta.Versions[defaultVersion] = InstalledVersion{
				Version:     defaultVersion,
				Filename:    filepath.Base(lp),
				SHA256:      sum,
				Size:        st.Size(),
				Source:      "legacy",
				Verified:    rel.Checksums[m.platform] != "" && sum == rel.Checksums[m.platform],
				InstalledAt: st.ModTime().Unix(),
			}
			changed = true
		}
	}

	// 清理磁盘上已不存在的元数据条目
	for ver := range meta.Versions {
		if _, err := os.Stat(m.versionPath(ver)); err != nil {
			if !(ver == defaultVersion && func() bool { _, e := os.Stat(m.legacyPath(ver)); return e == nil }()) {
				delete(meta.Versions, ver)
				changed = true
			}
		}
	}

	if _, ok := meta.Versions[meta.ActiveVersion]; !ok {
		if _, exists := meta.Versions[defaultVersion]; exists {
			meta.ActiveVersion = defaultVersion
		} else {
			for ver := range meta.Versions {
				meta.ActiveVersion = ver
				break
			}
		}
	}
	m.activeVersion = meta.ActiveVersion
	if changed {
		_ = saveJudgeMeta(m.metaPath, meta)
	}
	return meta
}

func (m *Manager) Status(ctx context.Context) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reap()
	meta := m.syncInstalledMeta()
	_, isInstalled := meta.Versions[m.activeVersion]

	releases := make([]map[string]any, 0, len(officialReleases))
	for _, rel := range officialReleases {
		sum := rel.Checksums[m.platform]
		if sum == "" {
			continue
		}
		fn := binaryFilename(rel.Version, m.platform)
		_, inst := meta.Versions[rel.Version]
		releases = append(releases, map[string]any{
			"version":     rel.Version,
			"filename":    fn,
			"sha256":      sum,
			"downloadUrl": releaseDownloadURL(rel.Version, fn),
			"installed":   inst,
		})
	}

	installedList := make([]InstalledVersion, 0, len(meta.Versions))
	for _, item := range meta.Versions {
		item.Active = item.Version == m.activeVersion
		installedList = append(installedList, item)
	}
	sort.Slice(installedList, func(i, j int) bool {
		if installedList[i].Active != installedList[j].Active {
			return installedList[i].Active
		}
		return installedList[i].InstalledAt > installedList[j].InstalledAt
	})

	latest := officialReleases[0].Version
	hasUpdate := isInstalled && m.activeVersion != latest && func() bool {
		_, ok := findOfficialRelease(m.activeVersion)
		return ok
	}()

	return map[string]any{
		"version":           m.activeVersion,
		"activeVersion":     m.activeVersion,
		"latestVersion":     latest,
		"hasUpdate":         hasUpdate,
		"platform":          m.platform,
		"installed":         isInstalled,
		"running":           m.probe(ctx),
		"managed":           m.child != nil || m.controlDir != "",
		"external":          m.external,
		"controlMode":       m.controlDir != "",
		"allowCustomUpload": !m.external && m.controlDir == "",
		"supported":         len(releases) > 0,
		"availableReleases": releases,
		"installedVersions": installedList,
	}
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxBinaryBytes+1)); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func verify(r io.Reader, w io.Writer, want string) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, maxBinaryBytes+1))
	if err != nil {
		return "", n, err
	}
	if n > maxBinaryBytes {
		return "", n, errors.New("文件超过 64 MiB 上限")
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	if want != "" && sum != want {
		return sum, n, errors.New("文件 SHA-256 校验失败")
	}
	return sum, n, nil
}

func (m *Manager) downloadLocked(ctx context.Context, ver string) error {
	rel, ok := findOfficialRelease(ver)
	if !ok {
		return errors.New("不支持远程下载未知版本，请使用本地上传")
	}
	wantSum := rel.Checksums[m.platform]
	if wantSum == "" {
		return fmt.Errorf("当前平台 %s 不在官方支持列表中", m.platform)
	}
	if err := os.MkdirAll(m.judgesDir, 0700); err != nil {
		return err
	}
	fn := binaryFilename(rel.Version, m.platform)
	url := releaseDownloadURL(rel.Version, fn)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("远程下载失败，可尝试使用「本地下载判题机」后上传：%w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("上游下载返回状态码 %d", res.StatusCode)
	}
	f, err := os.CreateTemp(m.judgesDir, ".judge-dl-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	sum, size, err := verify(res.Body, f, wantSum)
	if err == nil {
		err = f.Chmod(0700)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	target := m.versionPath(rel.Version)
	if err := os.Rename(f.Name(), target); err != nil {
		return err
	}
	meta := m.syncInstalledMeta()
	meta.Versions[rel.Version] = InstalledVersion{
		Version:     rel.Version,
		Filename:    fn,
		SHA256:      sum,
		Size:        size,
		Source:      "remote",
		Verified:    true,
		InstalledAt: time.Now().Unix(),
	}
	if _, activeExists := meta.Versions[meta.ActiveVersion]; !activeExists || len(meta.Versions) == 1 {
		meta.ActiveVersion = rel.Version
		m.activeVersion = rel.Version
	}
	return saveJudgeMeta(m.metaPath, meta)
}

func (m *Manager) UploadVersion(ctx context.Context, rawVersion string, custom bool, r io.Reader) error {
	if !m.mu.TryLock() {
		return errors.New("判题机管理操作进行中")
	}
	defer m.mu.Unlock()
	m.reap()
	if m.external {
		return errors.New("当前使用外部判题机模式，不支持上传")
	}
	ver, err := sanitizeVersion(rawVersion)
	if err != nil {
		return err
	}
	rel, isOfficial := findOfficialRelease(ver)
	if !isOfficial && !custom {
		return errors.New("未识别的官方版本号；如需上传自定义构建请勾选自定义版本")
	}
	if !isOfficial && m.controlDir != "" {
		return errors.New("systemd 受控模式下仅允许安装官方已核验版本")
	}
	if m.isRunningLocked(ver) {
		return errors.New("请先停止正在运行的该版本判题机，再进行替换")
	}
	if err := os.MkdirAll(m.judgesDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.judgesDir, ".judge-up-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	wantSum := ""
	if isOfficial {
		wantSum = rel.Checksums[m.platform]
		if wantSum == "" {
			_ = f.Close()
			return fmt.Errorf("当前平台 %s 无官方校验摘要", m.platform)
		}
	}
	sum, size, err := verify(r, f, wantSum)
	if err == nil && size < minBinaryBytes {
		err = errors.New("上传文件过小（小于 1 MiB），请确认上传的是完整的 go-judge 可执行程序")
	}
	if err == nil {
		err = f.Chmod(0700)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if !isOfficial {
		if err := validateExecutable(f.Name(), runtime.GOOS, runtime.GOARCH); err != nil {
			return err
		}
		if _, err := probeBinaryVersion(ctx, f.Name()); err != nil {
			return err
		}
	}
	target := m.versionPath(ver)
	if err := os.Rename(f.Name(), target); err != nil {
		return err
	}
	meta := m.syncInstalledMeta()
	meta.Versions[ver] = InstalledVersion{
		Version:     ver,
		Filename:    filepath.Base(target),
		SHA256:      sum,
		Size:        size,
		Source:      "upload",
		Verified:    isOfficial && wantSum != "",
		InstalledAt: time.Now().Unix(),
	}
	if _, activeExists := meta.Versions[meta.ActiveVersion]; !activeExists || len(meta.Versions) == 1 {
		meta.ActiveVersion = ver
		m.activeVersion = ver
	}
	return saveJudgeMeta(m.metaPath, meta)
}

func (m *Manager) SwitchVersion(ctx context.Context, rawVersion string, restart bool) error {
	if !m.mu.TryLock() {
		return errors.New("判题机管理操作进行中")
	}
	defer m.mu.Unlock()
	m.reap()
	if m.external {
		return errors.New("当前使用外部判题机模式，不支持切换版本")
	}
	ver, err := sanitizeVersion(rawVersion)
	if err != nil {
		return err
	}
	return m.activateLocked(ctx, ver, restart, false)
}

// A deferred switch changes only the next startup target. A restart commits
// that target only after the requested process has passed its readiness check.
func (m *Manager) activateLocked(ctx context.Context, ver string, restart, force bool) error {
	meta := m.syncInstalledMeta()
	if _, ok := meta.Versions[ver]; !ok {
		return errors.New("目标版本尚未安装")
	}
	if m.controlDir != "" {
		if _, ok := findOfficialRelease(ver); !ok {
			return errors.New("受控模式下仅允许官方版本")
		}
	}
	if err := m.verifyVersionFile(ver); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	previous := m.runningLocked()
	if err := ctx.Err(); err != nil {
		return err
	}
	start := restart && (force || previous != "")
	var err error
	if start {
		err = m.startLocked(ctx, ver)
	}
	if err == nil {
		meta.ActiveVersion = ver
		err = saveJudgeMeta(m.metaPath, meta)
		if err == nil {
			m.activeVersion = ver
			return nil
		}
	}
	if !start {
		return err
	}
	// The caller may already be gone. Recovery must have its own deadline.
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
	defer cancel()
	var restore error
	if previous != "" {
		if m.runningLocked() != previous {
			restore = m.startLocked(recovery, previous)
		}
	} else if m.controlDir != "" {
		if m.Ready(recovery) {
			restore = m.control(recovery, filepath.Join(m.controlDir, "stop"), "", false)
		}
	} else {
		m.stop()
	}
	if restore != nil {
		return fmt.Errorf("启动 %s 失败 (%v)，恢复原状态失败: %w", ver, err, restore)
	}
	if previous == "" {
		return fmt.Errorf("判题机 %s 未能启动：%w", ver, err)
	}
	return fmt.Errorf("启动 %s 失败，已恢复原状态: %w", ver, err)
}

func (m *Manager) runningLocked() string {
	if m.child != nil {
		return m.childVersion
	}
	if m.controlDir != "" {
		return strings.TrimPrefix(m.probe(context.Background()), "v")
	}
	return ""
}

func (m *Manager) isRunningLocked(ver string) bool {
	return m.runningLocked() == ver
}

func (m *Manager) DeleteVersion(rawVersion string) error {
	if !m.mu.TryLock() {
		return errors.New("判题机管理操作进行中")
	}
	defer m.mu.Unlock()
	m.reap()
	ver, err := sanitizeVersion(rawVersion)
	if err != nil {
		return err
	}
	meta := m.syncInstalledMeta()
	if _, ok := meta.Versions[ver]; !ok {
		return errors.New("目标版本不存在")
	}
	if ver == meta.ActiveVersion || m.isRunningLocked(ver) {
		return errors.New("不能删除当前激活版本，请先切换至其他版本")
	}
	paths := []string{m.versionPath(ver)}
	if ver == defaultVersion {
		paths = append(paths, m.legacyPath(ver))
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	delete(meta.Versions, ver)
	return saveJudgeMeta(m.metaPath, meta)
}

func (m *Manager) verifyVersionFile(ver string) error {
	p, _ := m.resolvePath(ver)
	if _, err := os.Stat(p); err != nil {
		return errors.New("请先下载或上传判题机")
	}
	if rel, ok := findOfficialRelease(ver); ok {
		if rel.Checksums[m.platform] == "" {
			return fmt.Errorf("当前平台 %s 无官方校验摘要", m.platform)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, _, err = verify(f, io.Discard, rel.Checksums[m.platform])
		return err
	}
	return validateExecutable(p, runtime.GOOS, runtime.GOARCH)
}

func (m *Manager) reap() {
	if m.child != nil {
		select {
		case err := <-m.done:
			log.Printf("go-judge exited: %v", err)
			m.child = nil
		default:
		}
	}
}

func (m *Manager) stop() {
	if m.child == nil {
		return
	}
	_ = m.child.Process.Signal(os.Interrupt)
	select {
	case <-m.done:
	case <-time.After(2 * time.Second):
		_ = m.child.Process.Kill()
		<-m.done
	}
	m.child = nil
}

func (m *Manager) Close() { m.mu.Lock(); defer m.mu.Unlock(); m.stop() }

func (m *Manager) AutoStart() {
	if m.external || os.Getenv("OJ_JUDGE_AUTOSTART") == "0" {
		return
	}
	meta := m.syncInstalledMeta()
	if _, ok := meta.Versions[meta.ActiveVersion]; ok {
		if err := m.Action(context.Background(), "restart", meta.ActiveVersion); err != nil {
			log.Print(err)
		}
	}
}

func (m *Manager) startLocked(ctx context.Context, ver string) error {
	if m.controlDir != "" {
		return m.control(ctx, filepath.Join(m.controlDir, "restart"), ver, true)
	}
	p, _ := m.resolvePath(ver)
	if err := m.verifyVersionFile(ver); err != nil {
		return err
	}
	m.stop()
	ln, err := net.Listen("tcp", m.addr)
	if err != nil {
		return errors.New("端口已被其他进程占用，未进行重启")
	}
	ln.Close()
	cmd := exec.Command(p, "-http-addr", m.addr, "-file-timeout", "15m", "-parallelism", "2", "-release")
	cmd.Dir = m.dir
	// Both streams share one copier. Wait drains it before the error is inspected.
	var startup startupLog
	cmd.Stderr = io.MultiWriter(os.Stderr, &startup)
	cmd.Stdout = cmd.Stderr
	cmd.WaitDelay = time.Second
	for _, k := range []string{"PATH", "SystemRoot", "SYSTEMDRIVE", "TEMP", "TMP", "HOME", "USERPROFILE", "LANG"} {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	if m.authToken != "" {
		cmd.Env = append(cmd.Env, "ES_AUTH_TOKEN="+m.authToken)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	m.child = cmd
	m.childVersion = ver
	m.done = done
	go func() { done <- cmd.Wait() }()
	for range 35 {
		select {
		case <-ctx.Done():
			m.stop()
			return ctx.Err()
		case err := <-done:
			m.child = nil
			return startup.failure(err)
		case <-time.After(150 * time.Millisecond):
			if running := m.probe(ctx); running != "" {
				if _, official := findOfficialRelease(ver); !official || strings.TrimPrefix(running, "v") == ver {
					return nil
				}
				m.stop()
				return fmt.Errorf("判题机版本不匹配，期望 %s，实际 %s", ver, running)
			}
		}
	}
	m.stop()
	return errors.New("判题机启动超时，请检查日志")
}

func (m *Manager) Action(ctx context.Context, action string, optVersion ...string) error {
	if !m.mu.TryLock() {
		return errors.New("判题机管理操作进行中")
	}
	defer m.mu.Unlock()
	m.reap()
	if m.external {
		return errors.New("当前使用外部管理模式，不支持安装或启停操作")
	}
	ver := m.activeVersion
	if len(optVersion) > 0 && strings.TrimSpace(optVersion[0]) != "" {
		sanitized, err := sanitizeVersion(optVersion[0])
		if err != nil {
			return err
		}
		ver = sanitized
	}
	if m.controlDir != "" && action == "stop" {
		return m.control(ctx, filepath.Join(m.controlDir, "stop"), "", false)
	}
	switch action {
	case "download":
		if m.isRunningLocked(ver) {
			return errors.New("请先停止正在运行的该版本判题机")
		}
		return m.downloadLocked(ctx, ver)
	case "stop":
		m.stop()
		return nil
	case "restart":
		return m.activateLocked(ctx, ver, true, true)
	default:
		return errors.New("未知操作")
	}
}

func (m *Manager) Ready(ctx context.Context) bool { return m.probe(ctx) != "" }

func (m *Manager) control(ctx context.Context, path, content string, start bool) error {
	// Publish a complete request atomically. The control service renames
	// the request to .ok only after systemctl succeeds.
	if err := ctx.Err(); err != nil {
		return err
	}
	ack := path + ".ok"
	if err := os.Remove(ack); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(m.controlDir, ".request-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(content + "\n")
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(f.Name(), path); err != nil {
		return err
	}
	// Do not race a still-pending systemd request with a rollback on cancellation.
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	accepted := false
	for {
		select {
		case <-wait.Done():
			return errors.New("判题机操作超时，请检查 hnieoj-control 服务日志")
		case <-ticker.C:
			if !accepted {
				if _, err := os.Stat(path); err == nil {
					continue
				} else if !os.IsNotExist(err) {
					return err
				}
				if err := os.Remove(ack); err != nil {
					return fmt.Errorf("判题机控制服务未确认成功: %w", err)
				}
				accepted = true
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			running := strings.TrimPrefix(m.probe(wait), "v")
			if !start && running == "" || start && running == content {
				return nil
			}
			if start && running != "" {
				return fmt.Errorf("判题机版本不匹配，期望 %s，实际 %s", content, running)
			}
		}
	}
}
