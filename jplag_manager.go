package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/haoran37/HnieOJ-backend/internal/similarity"
)

// 单机互斥仅用于管理操作，下载、自检期间不占数据库写锁，不影响旧版运行。
var jpBusy atomic.Bool

type jpCheck struct {
	Languages map[string]bool
	Problem   string
	Tree      string
}
type jpState struct {
	Enabled     bool
	Version     string
	Checks      map[string]jpCheck
	LastFailure string
}

func (a *app) jpDir() string { return filepath.Join(filepath.Dir(a.testRoot), "jplag") }

func (a *app) jpLoad() (jpState, error) {
	var s jpState
	b, err := os.ReadFile(filepath.Join(a.jpDir(), "state.json"))
	if !errors.Is(err, os.ErrNotExist) && (err != nil || json.Unmarshal(b, &s) != nil) {
		return jpState{}, bad("查重配置损坏，请检查私有目录")
	}
	if s.Checks == nil {
		s.Checks = make(map[string]jpCheck)
	}
	return s, nil
}
func (a *app) jpSave(s jpState) error {
	dir := a.jpDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "state.json"))
}
func jpPassed(langs map[string]bool) bool {
	return langs["c"] && langs["cpp"] && langs["java"] && langs["python3"] && langs["go"]
}

func (a *app) jpInspect(v *jpVersion, c jpCheck, verify bool) (jar, jdk, tree string, err error) {
	base := filepath.Join(a.jpDir(), v.Version)
	jar = filepath.Join(base, "jar", "tool.jar")
	jdk = filepath.Join(base, "jdk", "home")
	jpReadReceipt(filepath.Join(base, "jar"), &v.Jar)
	receipt := jpReadReceipt(filepath.Join(base, "jdk"), &v.JDK)
	tree = receipt.Tree
	v.Installed = v.Jar.Installed && v.JDK.Installed
	v.Languages, v.Problem = c.Languages, c.Problem
	if v.Languages == nil {
		v.Languages = map[string]bool{}
	}
	if !v.Installed {
		return "", "", "", bad("请先安装指定版本的 JAR 和完整 JDK")
	}
	info, e := os.Lstat(jar)
	if e != nil || !info.Mode().IsRegular() || info.Size() != v.Jar.size || !jpComplete(jdk) || tree == "" {
		v.Problem = "程序文件或完整 JDK 缺失，请检查安装"
		return "", "", "", bad(v.Problem)
	}
	if verify {
		sum, e := jpDigest(jar)
		if e != nil || sum != v.Jar.SHA {
			return "", "", "", bad("JAR 摘要校验失败")
		}
		sum, e = jpDigest(jdk)
		if e != nil || sum != tree {
			return "", "", "", bad("JDK 文件校验失败")
		}
	}
	v.Verified = c.Problem == "" && jpPassed(c.Languages) && c.Tree == tree
	return
}

// 调度器可能在事务内查询运行时，此处只读私有目录，不再访问 SQLite。
func (a *app) jplagRuntime(version string) (jar, jdk, selected string, err error) {
	s, err := a.jpLoad()
	if err != nil {
		return "", "", "", err
	}
	if version == "" {
		version = s.Version
	}
	if version == "" {
		return "", "", "", bad("查重程序尚未配置")
	}
	if !s.Enabled {
		return "", "", "", bad("查重调度已暂停")
	}
	if !similarity.IsolationInstalled() {
		return "", "", "", similarity.ErrIsolation
	}
	v, err := jpLookup(version)
	if err != nil {
		return "", "", "", err
	}
	jar, jdk, _, err = a.jpInspect(&v, s.Checks[version], true)
	if err != nil {
		return "", "", "", err
	}
	if !v.Verified {
		return "", "", "", bad("查重版本未通过完整自检")
	}
	return jar, jdk, version, nil
}

func (a *app) jpStatus(full bool) object {
	s, loadErr := a.jpLoad()
	versions := jpCatalog(jpPlatform)
	state, msg := "uninstalled", "尚未安装或选择查重版本"
	if loadErr != nil || len(versions) == 0 || s.Version != "" {
		state, msg = "error", "平台不受支持或配置异常"
	}
	var current, queue int64
	statsErr := a.db.QueryRow("SELECT COUNT(*) FILTER (WHERE state IN ('waiting','queued')),COALESCE(MAX(id) FILTER (WHERE state='running'),0) FROM similarity_runs WHERE state IN ('waiting','queued','running')").Scan(&queue, &current)
	for i := range versions {
		v := &versions[i]
		_, _, _, err := a.jpInspect(v, s.Checks[v.Version], false)
		if full {
			if e := a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM similarity_runs WHERE version=?)", v.Version).Scan(&v.Referenced); e != nil {
				v.Referenced = true
			}
		}
		if v.Version != s.Version {
			if s.Version == "" && v.Problem != "" {
				state, msg = "error", "候选版本未通过自检"
			}
			continue
		}
		switch {
		case err != nil || !v.Verified:
			state, msg = "error", "当前版本配置异常，请联系系统管理员"
		case !s.Enabled:
			state, msg = "paused", "查重调度已暂停"
		case !similarity.IsolationInstalled():
			state, msg = "error", similarity.ErrIsolation.Error()
		case current > 0:
			state, msg = "running", "查重任务运行中"
		default:
			state, msg = "ready", "查重程序就绪"
		}
	}
	if statsErr != nil {
		state, msg = "error", "查重任务存储未就绪"
	}
	out := object{"state": state, "ready": state == "ready" || state == "running", "enabled": s.Enabled, "version": s.Version, "message": msg}
	if full {
		out["versions"], out["platform"], out["busy"] = versions, jpPlatform, jpBusy.Load()
		out["queue"], out["currentTask"], out["freeBytes"] = queue, current, jpFree(filepath.Dir(a.testRoot))
		failure := s.LastFailure
		if failure == "" {
			_ = a.db.QueryRow("SELECT reason FROM similarity_runs WHERE state IN ('failed','partial') ORDER BY updated DESC,id DESC LIMIT 1").Scan(&failure)
		}
		out["lastFailure"] = failure
	}
	return out
}

type jpAction struct {
	Version string `json:"version"`
	Kind    string `json:"kind"`
}

func (a *app) jplagRoutes(add registrar) {
	add("GET /api/admin/jplag", teacher, func(q *request) (any, error) { return a.jpStatus(q.user.level() >= root), nil })
	for _, action := range []string{"download", "upload", "probe", "use", "enable", "pause", "delete"} {
		pattern := "POST /api/admin/jplag/" + action
		if action == "delete" {
			pattern = "DELETE /api/admin/jplag/versions/{version}"
		}
		add(pattern, root, func(q *request) (any, error) {
			if err := q.limit("jplag-manage", 15); err != nil {
				return nil, err
			}
			var in jpAction
			switch action {
			case "delete":
				in.Version = q.PathValue("version")
			case "upload":
				in.Version, in.Kind = q.param("version"), q.param("kind")
			default:
				if q.ContentLength != 0 {
					if err := q.read(&in); err != nil {
						return nil, err
					}
				}
			}
			if !jpBusy.CompareAndSwap(false, true) {
				return nil, problemError{409, "查重程序管理操作进行中，请稍后重试"}
			}
			err := func() error {
				defer jpBusy.Store(false)
				return a.jpManage(q, action, in, similarity.Probe)
			}()
			if err != nil {
				return nil, err
			}
			return a.jpStatus(true), nil
		})
	}
}

type jpProbe func(context.Context, string, string) (map[string]bool, error)

func (a *app) jpManage(q *request, action string, in jpAction, probe jpProbe) error {
	s, err := a.jpLoad()
	if err != nil {
		return err
	}
	if action == "pause" || action == "enable" {
		in.Version = s.Version
	}
	if len(in.Version) > 100 || len(in.Kind) > 8 {
		return bad("查重管理参数无效")
	}
	record := func(result string) error {
		return transaction(a.db, func(tx *sql.Tx) error {
			return audit(tx, q.user, "jplag."+action, object{"version": in.Version, "kind": in.Kind, "result": result})
		})
	}
	if err = record("started"); err != nil {
		return err
	}
	rc := http.NewResponseController(q.w)
	_ = rc.SetWriteDeadline(time.Now().Add(12 * time.Minute))
	if action == "upload" {
		_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
	}
	err = a.jpApply(q, action, in, &s, probe)
	result := "success"
	if err != nil {
		result = "failed"
		var pe problemError
		s.LastFailure = "查重程序管理失败，请检查磁盘与目录权限"
		if errors.As(err, &pe) {
			s.LastFailure = pe.msg
		}
	} else {
		s.LastFailure = ""
	}
	if saveErr := a.jpSave(s); saveErr != nil {
		err = saveErr
		result = "failed"
	}
	if auditErr := record(result); auditErr != nil {
		return auditErr
	}
	return err
}

func (a *app) jpApply(q *request, action string, in jpAction, s *jpState, probe jpProbe) error {
	if action == "pause" {
		s.Enabled = false
		return nil
	}
	v, err := jpLookup(in.Version)
	if err != nil {
		return err
	}
	base := filepath.Join(a.jpDir(), v.Version)
	switch action {
	case "upload", "download":
		var kind string
		var p jpPackage
		switch in.Kind {
		case "jar":
			kind, p = "jar", v.Jar
		case "jdk":
			kind, p = "jdk", v.JDK
		default:
			return bad("请选择 JAR 或 JDK")
		}
		if _, err = os.Lstat(filepath.Join(base, kind)); !errors.Is(err, os.ErrNotExist) {
			return problemError{409, "已安装的程序包禁止覆盖"}
		}
		if action == "download" {
			body, e := jpDownload(q, p)
			if e != nil {
				return e
			}
			defer body.Close()
			return jpInstall(base, kind, action, p, body, nil)
		}
		q.Body = http.MaxBytesReader(q.w, q.Body, p.Max+(1<<20))
		reader, e := q.MultipartReader()
		if e != nil {
			return bad("请使用 multipart 上传单个官方文件")
		}
		part, e := reader.NextPart()
		if e != nil || part.FormName() != "file" || part.FileName() == "" {
			return bad("缺少官方包文件")
		}
		return jpInstall(base, kind, action, p, part, func() error {
			if _, e := reader.NextPart(); e != io.EOF {
				return bad("只允许上传一个文件")
			}
			return nil
		})
	case "delete":
		if s.Version == v.Version {
			return problemError{409, "禁止删除当前版本"}
		}
		var trash string
		err = transaction(a.db, func(tx *sql.Tx) error {
			var used bool
			if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM similarity_runs WHERE version=?)", v.Version).Scan(&used); e != nil {
				return e
			}
			if used {
				return problemError{409, "任务或历史报告仍需此版本，禁止删除"}
			}
			var e error
			trash, e = os.MkdirTemp(a.jpDir(), ".delete-")
			if e != nil {
				return e
			}
			return os.Rename(base, filepath.Join(trash, "version"))
		})
		if trash != "" {
			defer os.RemoveAll(trash)
		}
		if err != nil {
			return err
		}
		delete(s.Checks, v.Version)
		return nil
	case "enable", "probe", "use":
		jar, jdk, tree, e := a.jpInspect(&v, s.Checks[v.Version], true)
		if e != nil {
			return e
		}
		if action == "enable" && v.Verified && s.Enabled && similarity.IsolationInstalled() {
			s.Enabled = true
			return nil
		}
		ctx, cancel := context.WithTimeout(q.Context(), 10*time.Minute)
		defer cancel()
		langs, e := probe(ctx, jar, jdk)
		if ctx.Err() != nil {
			return bad("自检中断或超时，请重试")
		}
		check := jpCheck{Languages: langs, Tree: tree}
		if e != nil || !jpPassed(langs) {
			check.Problem = "五语言探针或报告读取未通过"
			if errors.Is(e, similarity.ErrIsolation) {
				check.Problem = similarity.ErrIsolation.Error()
			}
			s.Checks[v.Version] = check
			return bad(check.Problem)
		}
		s.Checks[v.Version] = check
		if action == "use" {
			s.Version = v.Version
		}
		if action == "enable" {
			s.Enabled = true
		}
		return nil
	}
	return bad("查重操作无效")
}
