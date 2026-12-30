package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
	_ "modernc.org/sqlite"
)

type app struct {
	configMu     sync.Mutex
	cachedConfig atomic.Pointer[configSnapshot]
	images       imageStore
	loginGuard   loginGuard
	testRoot     string
	accountMail  chan accountMailJob
	network      siteNetwork
	db           *sql.DB
	readDB       *sql.DB
	judge        *judge.Manager
	hub          *notificationHub
	wake         chan struct{}
	mu           sync.Mutex
	limits       map[string]int
	reset        time.Time
}
type object = map[string]any
type request struct {
	window      *sessionWindow
	publicImage bool
	total       *int64
	contestMode int64
	*http.Request
	*app
	w    http.ResponseWriter
	user User
}
type handler func(*request) (any, error)
type problemError struct {
	status int
	msg    string
}

func (e problemError) Error() string { return e.msg }

type codedError struct {
	status int
	msg    string
	code   string
}

func (e codedError) Error() string { return e.msg }

func bad(msg string) error { return problemError{400, msg} }

var denied = problemError{403, "没有访问权限"}
var missing = problemError{404, "内容不存在或暂未开放"}
var sessionReplaced = codedError{status: 401, msg: "账号已在其他设备登录，当前会话已下线", code: "SESSION_REPLACED"}
var sessionKicked = codedError{status: 401, msg: "当前会话已被管理员下线，请重新登录", code: "SESSION_KICKED"}
var contestAccountExpired = codedError{status: 401, msg: "关联比赛已结束，该比赛账号已过期", code: "CONTEST_ACCOUNT_EXPIRED"}

func env(key, fallback string) string {
	if s := os.Getenv(key); s != "" {
		return s
	}
	return fallback
}

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
	dir, err := filepath.Abs(env("OJ_DATA", "data"))
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", env("OJ_ADDR", "127.0.0.1:8080"))
	if err != nil {
		return err
	}
	defer ln.Close()
	a, err := openApp(dir)
	if err != nil {
		return err
	}
	defer a.closeDB()
	defer a.judge.Close()
	a.judge.AutoStart()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	srv := &http.Server{Handler: a.routes(env("OJ_WEB", "../frontend/dist")), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second}
	var wg sync.WaitGroup
	wg.Go(func() { a.worker(ctx) })
	wg.Go(func() { a.scoreWorker(ctx) })
	wg.Go(func() { a.similarityWorker(ctx) })
	wg.Go(func() { a.accountMailWorker(ctx) })
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	log.Printf("HnieOJ http://%s", ln.Addr())
	select {
	case err = <-done:
		a.hub.CloseAll()
		cancel()
	case <-ctx.Done():
		a.hub.CloseAll()
		stop, finish := context.WithTimeout(context.Background(), 10*time.Second)
		defer finish()
		err = srv.Shutdown(stop)
	}
	wg.Wait()
	return err
}

func openApp(dir string) (*app, error) {
	return openAppWith(dir, sql.Open)
}

func openAppWith(dir string, opener func(driverName, dataSourceName string) (*sql.DB, error)) (*app, error) {
	network, err := readSiteNetwork()
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "oj.db")
	readConns, parseErr := strconv.Atoi(env("OJ_DB_READ_CONNS", "4"))
	if parseErr != nil || readConns < 1 {
		readConns = 1
	}
	cacheKB := number(env("OJ_DB_CACHE_KB", "65536"))
	mmapBytes := number(env("OJ_DB_MMAP_BYTES", "268435456"))
	makeDSN := func(readOnly bool) string {
		q := "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
		if cacheKB > 0 {
			q += fmt.Sprintf("&_pragma=cache_size(-%d)", cacheKB)
		}
		if mmapBytes > 0 {
			q += fmt.Sprintf("&_pragma=mmap_size(%d)", mmapBytes)
		}
		if readOnly {
			q += "&_pragma=query_only(1)"
		}
		return dbPath + q
	}
	// 单写连接串行化写事务，独立只读连接池并发服务只读查询。
	db, err := opener("sqlite", makeDSN(false))
	if err != nil {
		if db != nil {
			_ = db.Close()
		}
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	readDB, err := opener("sqlite", makeDSN(true))
	if err != nil {
		if readDB != nil {
			_ = readDB.Close()
		}
		_ = db.Close()
		return nil, err
	}
	readDB.SetMaxOpenConns(readConns)
	readDB.SetMaxIdleConns(readConns)
	a := &app{network: network, db: db, readDB: readDB, judge: judge.NewManager(dir), hub: newNotificationHub(), wake: make(chan struct{}, 1), accountMail: make(chan accountMailJob, 16)}
	if _, err = db.Exec("PRAGMA journal_mode=WAL"); err == nil {
		err = migrate(db)
	}
	if err == nil {
		err = a.bootstrap(dir)
	}
	if err == nil {
		err = a.initTestData(dir)
	}
	if err == nil {
		err = a.initImages(dir)
	}
	if err == nil {
		_, err = db.Exec("UPDATE submissions SET status='Pending' WHERE status IN ('Running','Compiling')")
	}
	if err != nil {
		a.closeDB()
		return nil, err
	}
	return a, nil
}

type siteConfigKey struct{}

func (a *app) routes(web string) http.Handler {
	mux := http.NewServeMux()
	add := func(pattern string, level int, h handler) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			r.Body = http.MaxBytesReader(w, r.Body, problemBodyLimit(pattern))
			q := &request{Request: r, app: a, w: w}
			var data any
			var err error
			var revokedReason string
			if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("X-OJ-Request") != "1" {
				err = denied
			} else if q.user, revokedReason, err = q.sessionState(); err == nil {
				if r.Context().Value(siteConfigKey{}).(config).Maintenance && q.user.ID > 0 && q.user.level() < admin {
					q.user = User{}
					revokedReason = "kicked"
				}
				if revokedReason != "" {
					q.window = nil
					q.cookie("", -1)
					if level > 0 || r.URL.Path == "/api/me" {
						switch revokedReason {
						case "expired":
							err = sessionExpired
						case "replaced":
							err = sessionReplaced
						case "contest_expired":
							err = contestAccountExpired
						default:
							err = sessionKicked
						}
					}
				}
				switch {
				case err != nil:
				case level > 0 && q.user.ID == 0:
					err = problemError{status: 401, msg: "请先登录"}
				case q.user.ResetRequired && r.URL.Path != "/api/me" && r.URL.Path != "/api/auth/logout" && level > 0:
					err = problemError{status: 403, msg: "请先修改初始密码"}
				case level > q.user.level():
					err = denied
				default:
					cfg := r.Context().Value(siteConfigKey{}).(config)
					if cfg.ContestMode {
						q.contestMode = cfg.ContestID
						if q.contestMode <= 0 {
							q.contestMode = -1
						}
					}
					err = q.contestModeAccess(pattern, q.contestMode)
					if err == nil && q.user.level() == teacher && strings.Contains(pattern, "/api/admin/activities/{id}/announcements") {
						err = q.requireContestManager(q.db, q.id())
					}
					if err == nil && q.user.ID > 0 && q.user.ContestID > 0 && q.user.level() < admin {
						err = q.scopedContestAccess(pattern, q.user.ContestID)
					}
					if err == nil && level < admin && q.user.level() < admin && r.Method != "GET" && r.Method != "HEAD" && r.URL.Path != "/api/auth/logout" && r.URL.Path != "/api/auth/login" && pattern != "PUT /api/me/announcements/{id}/read" && pattern != "PUT /api/me/welcome/read" && cfg.Maintenance {
						err = problemError{status: 503, msg: "系统维护中，暂时无法操作"}
					}
					if err == nil && q.user.ContestID == 0 {
						err = q.requireAcknowledgement(pattern)
					}
					if err == nil {
						data, err = h(q)
					}
				}
			}
			if err != nil {
				var ce codedError
				var e problemError
				var status int
				var errBody object
				switch {
				case errors.As(err, &ce):
					status = ce.status
					errBody = object{"error": ce.msg, "code": ce.code}
				case errors.As(err, &e):
					status = e.status
					errBody = object{"error": e.msg}
				case errors.Is(err, sql.ErrNoRows):
					status = missing.status
					errBody = object{"error": missing.msg}
				case strings.Contains(err.Error(), "UNIQUE constraint failed"):
					status = 409
					errBody = object{"error": "记录已存在，请检查账号、邮箱或编号"}
				case strings.Contains(err.Error(), "FOREIGN KEY constraint failed"):
					status = 409
					errBody = object{"error": "记录仍被引用或关联数据不存在"}
				default:
					log.Printf("%s: %v", pattern, err)
					status = 500
					errBody = object{"error": "服务暂时不可用，请稍后再试"}
				}
				w.WriteHeader(status)
				data = errBody
			}
			if stream, ok := data.(zipStream); ok && err == nil {
				stream.send(w)
				return
			}
			if file, ok := data.(attachment); ok && err == nil {
				if q.publicImage {
					tag := fmt.Sprintf(`"%x"`, sha256.Sum256(file.data))
					w.Header().Set("ETag", tag)
					w.Header().Set("Cache-Control", "public, no-cache")
					if r.Header.Get("If-None-Match") == tag {
						w.WriteHeader(http.StatusNotModified)
						return
					}
				}
				w.Header().Set("Content-Type", file.mime)
				if file.name != "" {
					w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote(file.name))
				}
				w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
				w.Write(file.data)
				return
			}
			if err == nil && q.total != nil {
				data = object{"rows": data, "total": *q.total}
			}
			if data == nil {
				data = object{"ok": true}
			}
			if err := json.NewEncoder(w).Encode(data); err != nil {
				log.Print(err)
			}
		})
	}
	a.accountRoutes(add)
	a.problemRoutes(add)
	a.activityRoutes(add)
	a.contentRoutes(add)
	a.systemRoutes(add)
	a.scoreRoutes(add)
	a.contestRatingRoutes(add)
	a.similarityRoutes(add)
	a.jplagRoutes(add)
	mux.HandleFunc("GET /api/me/notifications/stream", a.handleNotificationStream)
	mux.HandleFunc("POST /api/admin/judge/upload", a.handleJudgeUpload)
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) { http.Error(w, `{"error":"接口不存在"}`, 404) })
	hashedAsset := regexp.MustCompile("^/assets/[^/]+-[a-zA-Z0-9_-]{8}[.][a-zA-Z0-9]+$")
	files := http.FileServer(http.Dir(web))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if hashedAsset.MatchString(r.URL.Path) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if filepath.Ext(r.URL.Path) == "" {
			r.URL.Path = "/"
		}
		files.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		cfg, err := a.config()
		if err != nil {
			log.Printf("read site config: %v", err)
			writeSiteAccessError(w, r, http.StatusServiceUnavailable, "站点配置暂不可用")
			return
		}
		if cfg.IntranetOnly && !a.network.allows(r) {
			writeSiteAccessError(w, r, http.StatusForbidden, "站点仅向指定内网开放")
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), siteConfigKey{}, cfg)))
	})
}

func writeSiteAccessError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(object{"error": message})
		return
	}
	http.Error(w, message, status)
}

type registrar func(string, int, handler)

func (q *request) read(dst any) error {
	d := json.NewDecoder(q.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil || d.Decode(new(any)) != io.EOF {
		return bad("请求内容无效或超过 16 MiB")
	}
	return nil
}

func (q *request) param(k string) string { return strings.TrimSpace(q.URL.Query().Get(k)) }

func (q *request) id() int64 { return number(q.PathValue("id")) }

func number(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }

func (q *request) page() (int64, int64) {
	n := number(q.param("size"))
	if n <= 0 || n > 200 {
		n = 30
	}
	return n, (min(max(1, number(q.param("page"))), 1000000) - 1) * n
}

func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (q *request) limit(key string, n int) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if time.Now().After(q.reset) {
		q.limits = make(map[string]int)
		q.reset = time.Now().Add(time.Minute)
	}
	ip := clientIP(q)
	key = fmt.Sprintf("%s:%s:%d", key, ip, q.user.ID)
	q.limits[key]++
	if q.limits[key] > n {
		return problemError{429, "操作过于频繁，请稍后再试"}
	}
	return nil
}

type scanner interface{ Scan(...any) error }

type rowQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func list[T any](db rowQuerier, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *app) closeDB() {
	if a.readDB != nil && a.readDB != a.db {
		_ = a.readDB.Close()
	}
	if a.db != nil {
		_ = a.db.Close()
	}
}

func (a *app) rdb() *sql.DB {
	if a.readDB != nil {
		return a.readDB
	}
	return a.db
}

func transaction(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return missing
	}
	return nil
}

func inserted(res sql.Result, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	return object{"id": id}, err
}

// 使用同一组过滤条件统计总数，只有分页控件需要额外查询。
func listPageDB[T any](q *request, db *sql.DB, scan func(scanner) (T, error), stmt string, args ...any) ([]T, error) {
	if q.param("paged") == "1" {
		base, ok := strings.CutSuffix(stmt, " LIMIT ? OFFSET ?")
		if !ok || len(args) < 2 {
			return nil, errors.New("missing pagination clause")
		}
		var n int64
		if err := db.QueryRow("SELECT count(*) FROM ("+base+")", args[:len(args)-2]...).Scan(&n); err != nil {
			return nil, err
		}
		q.total = &n
	}
	return list(db, scan, stmt, args...)
}

func listPage[T any](q *request, scan func(scanner) (T, error), stmt string, args ...any) ([]T, error) {
	return listPageDB(q, q.db, scan, stmt, args...)
}

func listPageRead[T any](q *request, scan func(scanner) (T, error), stmt string, args ...any) ([]T, error) {
	return listPageDB(q, q.rdb(), scan, stmt, args...)
}
