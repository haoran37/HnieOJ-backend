package judge

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSanitizeVersionRejectsTraversal(t *testing.T) {
	for _, bad := range []string{"", "../1.0", "1.0/2", "1.0\\2", "a..b", ".hidden"} {
		if _, err := sanitizeVersion(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
	if v, err := sanitizeVersion("v1.14.2"); err != nil || v != "1.14.2" {
		t.Fatalf("got %q %v", v, err)
	}
}

func TestUploadRejectsInvalidBinaryAndProtectsActive(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)

	// 小于 1 MiB 被拒
	if err := m.UploadVersion(context.Background(), "1.14.2-custom", true, bytes.NewReader([]byte("tiny"))); err == nil {
		t.Fatal("expected small binary error")
	}

	// 官方版本摘要错误被拒
	fake := bytes.Repeat([]byte("A"), minBinaryBytes+10)
	if err := m.UploadVersion(context.Background(), "1.14.2", false, bytes.NewReader(fake)); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}

	// 自定义版本非可执行头被拒
	if err := m.UploadVersion(context.Background(), "9.9.9-test", true, bytes.NewReader(fake)); err == nil {
		t.Fatal("expected invalid executable header error")
	}

	// systemd 受控模式禁用自定义版本上传
	m.controlDir = t.TempDir()
	if err := m.UploadVersion(context.Background(), "9.9.9-test", true, bytes.NewReader(fake)); err == nil || !strings.Contains(err.Error(), "受控模式") {
		t.Fatalf("expected control mode rejection, got %v", err)
	}
	m.controlDir = ""

	// 兼容发现旧版单文件 & 禁止删除激活版本
	legacy := filepath.Join(dir, binaryFilename(defaultVersion, runtime.GOOS+"_"+runtime.GOARCH))
	if err := os.WriteFile(legacy, fake, 0700); err != nil {
		t.Fatal(err)
	}
	st := m.Status(context.Background())
	if st["installed"] != true {
		t.Fatalf("legacy binary should be discovered: %+v", st)
	}
	if err := m.DeleteVersion(defaultVersion); err == nil {
		t.Fatal("should reject deleting active version")
	}
}

// Exercise the real manager and request files, with a fake version endpoint
// and a controller that never executes a binary or touches systemd.
func TestControlledActivation(t *testing.T) {
	t.Setenv("OJ_JUDGE_ADDR", "")
	t.Setenv("OJ_CONTROL", t.TempDir())
	m := NewManager(t.TempDir())
	if err := os.MkdirAll(m.judgesDir, 0700); err != nil {
		t.Fatal(err)
	}
	const target = "1.14.1"
	meta := judgeMeta{ActiveVersion: defaultVersion, Versions: map[string]InstalledVersion{}}
	m.platform = "test_fixture"
	for _, v := range []string{defaultVersion, target} {
		if err := os.WriteFile(m.versionPath(v), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
		sum, err := fileSHA256(m.versionPath(v))
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := findOfficialRelease(v)
		rel.Checksums[m.platform] = sum
		t.Cleanup(func() { delete(rel.Checksums, m.platform) })
		meta.Versions[v] = InstalledVersion{Version: v}
	}
	if err := saveJudgeMeta(m.metaPath, meta); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	running := defaultVersion
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, `{"BuildVersion":"v%s"}`, running)
	}))
	defer srv.Close()
	m.Client.endpoint = srv.URL
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	path := filepath.Join(m.controlDir, "restart")
	// Process one file per expected request. Leave the old endpoint alive
	// on controller failure and on a false-positive acknowledgement.
	serve := func(want, report string, ack bool, after func()) {
		t.Helper()
		go func() {
			for ctx.Err() == nil {
				b, err := os.ReadFile(path)
				if err != nil {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if string(b) != want+"\n" {
					t.Errorf("request %q want %q", b, want)
				}
				mu.Lock()
				running = report
				mu.Unlock()
				if after != nil {
					after()
				}
				if ack {
					err = os.Rename(path, path+".ok")
				} else {
					err = os.Remove(path)
				}
				if err != nil {
					t.Error(err)
				}
				return
			}
		}()
	}
	check := func(active, live string) {
		t.Helper()
		if v := loadJudgeMeta(m.metaPath).ActiveVersion; v != active || m.activeVersion != active || m.runningLocked() != live {
			t.Fatalf("persisted=%s active=%s live=%s", v, m.activeVersion, m.runningLocked())
		}
	}
	for _, ack := range []bool{false, true} {
		serve(target, defaultVersion, ack, nil)
		if err := m.SwitchVersion(ctx, target, true); err == nil {
			t.Fatal("stale endpoint accepted")
		}
		check(defaultVersion, defaultVersion)
	}
	serve(target, target, true, nil)
	if err := m.Action(ctx, "restart", target); err != nil {
		t.Fatal(err)
	}
	check(target, target)
	if err := m.SwitchVersion(ctx, defaultVersion, false); err != nil {
		t.Fatal(err)
	}
	check(defaultVersion, target)
	for _, v := range []string{target, defaultVersion} {
		if err := m.DeleteVersion(v); err == nil {
			t.Fatal("removed protected version", v)
		}
	}
	req, abort := context.WithCancel(ctx)
	defer abort()
	serve(defaultVersion, defaultVersion, true, func() { abort() })
	// Wait for the first request to be consumed before serving the rollback.
	go func() {
		select {
		case <-req.Done():
		case <-ctx.Done():
			return
		}
		for ctx.Err() == nil {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if ctx.Err() == nil {
			serve(target, target, true, nil)
		}
	}()
	if err := m.SwitchVersion(req, defaultVersion, true); err == nil {
		t.Fatal("expected cancellation")
	}
	check(defaultVersion, target)
}

func TestOfficialUploadRequiresPlatformDigest(t *testing.T) {
	t.Setenv("OJ_JUDGE_ADDR", "")
	t.Setenv("OJ_CONTROL", "")
	m := NewManager(t.TempDir())
	m.platform = "unsupported"
	if err := m.UploadVersion(context.Background(), defaultVersion, false, bytes.NewReader(make([]byte, minBinaryBytes))); err == nil {
		t.Fatal("missing digest accepted")
	}
}
