package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/mail"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/haoran37/HnieOJ-backend/internal/judge"
)

type config struct {
	SessionPolicy         sessionPolicy `json:"sessionPolicy"`
	RegistrationEmail     bool          `json:"registrationEmailRequired"`
	PasswordReset         bool          `json:"passwordResetEnabled"`
	WelcomeEnabled        bool          `json:"welcomeEnabled"`
	WelcomeRequired       bool          `json:"welcomeRequired"`
	WelcomeBody           string        `json:"welcomeBody"`
	AccountEmail          bool          `json:"accountEmailEnabled"`
	IntranetOnly          bool          `json:"intranetAccessOnly"`
	LoginIPRestricted     bool          `json:"loginIpRestricted"`
	LoginIPWhitelist      []string      `json:"loginIpWhitelist"`
	ContestMode           bool          `json:"contestMode"`
	ContestID             int64         `json:"contestId"`
	Maintenance           bool          `json:"maintenanceMode"`
	DiscussEnabled        bool          `json:"discussEnabled"`
	DiscussPostingEnabled bool          `json:"discussPostingEnabled"`
	WebsiteName           string        `json:"websiteName"`
	IcpCode               string        `json:"icpCode"`
	LogoURL               string        `json:"logoUrl"`
	Suffixes              []string      `json:"allowedEmailSuffixes"`
	Interval              int           `json:"submissionInterval"`
	Registration          string        `json:"registration"`
	Notice                string        `json:"notice"`
}

type configSnapshot struct {
	cfg   config
	until time.Time
}

func (a *app) invalidateConfig() {
	a.cachedConfig.Store(nil)
}

func (a *app) config() (config, error) {
	if snap := a.cachedConfig.Load(); snap != nil && time.Now().Before(snap.until) {
		return snap.cfg, nil
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if snap := a.cachedConfig.Load(); snap != nil && time.Now().Before(snap.until) {
		return snap.cfg, nil
	}
	c, err := readConfig(a.rdb())
	if err == nil {
		a.cachedConfig.Store(&configSnapshot{cfg: c, until: time.Now().Add(5 * time.Second)})
	}
	return c, err
}
func readConfig(db rowQuerier) (config, error) {
	var raw string
	v := config{
		SessionPolicy:         defaultSessionPolicy(),
		WebsiteName:           "HNIEOJ",
		Registration:          env("OJ_REGISTRATION", "open"),
		DiscussEnabled:        true,
		DiscussPostingEnabled: true,
	}
	err := db.QueryRow("SELECT value FROM settings WHERE key='public'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &v)
		if len(v.Suffixes) > 0 {
			v.RegistrationEmail = true
		}
		var flags struct {
			PasswordReset *bool `json:"passwordResetEnabled"`
		}
		if err == nil {
			err = json.Unmarshal([]byte(raw), &flags)
		}
		if flags.PasswordReset == nil {
			v.PasswordReset = v.AccountEmail
		}
	}
	return v, err
}

func (a *app) systemRoutes(add registrar) {
	mailRoutes(add)
	contestModeRoutes(add)
	add("GET /api/health", guest, func(q *request) (any, error) { return object{"ok": true}, nil })
	add("GET /api/system/time", guest, func(q *request) (any, error) { return object{"timestamp": time.Now().UnixMilli()}, nil })
	add("GET /api/system/register/check-email", guest, func(q *request) (any, error) {
		c, err := a.config()
		if err != nil {
			return nil, err
		}
		if err = c.checkEmail(q.param("email")); err != nil {
			return object{"allowed": false, "message": err.Error()}, nil
		}
		return object{"allowed": true}, nil
	})
	add("GET /api/admin/config", admin, func(q *request) (any, error) {
		c, err := a.config()
		if err != nil {
			return nil, err
		}
		if c.LoginIPWhitelist == nil {
			c.LoginIPWhitelist = []string{}
		}
		return object{
			"registrationEmailRequired": c.RegistrationEmail,
			"passwordResetEnabled":      c.PasswordReset,
			"welcomeEnabled":            c.WelcomeEnabled,
			"welcomeRequired":           c.WelcomeRequired,
			"welcomeBody":               c.WelcomeBody,
			"accountEmailEnabled":       c.AccountEmail,
			"intranetAccessOnly":        c.IntranetOnly,
			"loginIpRestricted":         c.LoginIPRestricted,
			"loginIpWhitelist":          c.LoginIPWhitelist,
			"contestMode":               c.ContestMode,
			"contestId":                 c.ContestID,
			"sessionPolicy":             c.SessionPolicy,
			"maintenanceMode":           c.Maintenance,
			"discussEnabled":            c.DiscussEnabled,
			"discussPostingEnabled":     c.DiscussPostingEnabled,
			"websiteName":               c.WebsiteName,
			"icpCode":                   c.IcpCode,
			"logoUrl":                   c.LogoURL,
			"allowedEmailSuffixes":      c.Suffixes,
			"submissionInterval":        c.Interval,
			"registration":              c.Registration,
			"notice":                    c.Notice,
			"clientIp":                  clientIP(q),
		}, nil
	})
	add("GET /api/config", guest, func(q *request) (any, error) {
		c, err := a.config()
		if err != nil {
			return nil, err
		}
		registration := c.Registration
		var contestMeta any
		if q.contestMode > 0 {
			if q.user.level() < admin {
				registration = "closed"
			}
			var title, accessMode, rule string
			var start, end int64
			var teamSize int
			var rankPrivate, ipRestricted bool
			if err := q.db.QueryRow(
				"SELECT title,rule,start,end,access_mode,rank_private,teamSize,ip_restricted FROM activities WHERE id=? AND public AND kind='contest' AND scope<>'EXTERNAL'",
				q.contestMode,
			).Scan(&title, &rule, &start, &end, &accessMode, &rankPrivate, &teamSize, &ipRestricted); err == nil {
				contestMeta = object{
					"id":           q.contestMode,
					"title":        title,
					"rule":         rule,
					"start":        start,
					"end":          end,
					"accessMode":   accessMode,
					"rankPrivate":  rankPrivate,
					"teamSize":     teamSize,
					"ipRestricted": ipRestricted,
				}
			}
		}
		return object{"session": q.window, "registrationEmailRequired": c.RegistrationEmail, "passwordResetEnabled": c.PasswordReset && !c.Maintenance && q.contestMode == 0, "websiteName": c.WebsiteName, "logoUrl": c.LogoURL, "icpCode": c.IcpCode, "maintenanceMode": c.Maintenance, "discussEnabled": c.DiscussEnabled, "discussPostingEnabled": c.DiscussPostingEnabled, "accountEmailEnabled": c.AccountEmail && q.contestMode == 0, "contestId": q.contestMode, "contestMeta": contestMeta, "serverTime": time.Now().Unix(), "registration": registration, "notice": c.Notice, "languages": judge.Languages()}, nil
	})
	add("PUT /api/admin/config", admin, func(q *request) (any, error) {
		prev, err := readConfig(a.db)
		if err != nil {
			return nil, err
		}
		c := prev
		c.LoginIPWhitelist = slices.Clone(prev.LoginIPWhitelist)
		c.Suffixes = slices.Clone(prev.Suffixes)
		if err := q.read(&c); err != nil {
			return nil, err
		}
		if !c.SessionPolicy.valid() {
			return nil, bad("空闲时间须为 1–1440 分钟，登录有效期须为 1–720 小时")
		}
		c.WelcomeBody = strings.TrimSpace(c.WelcomeBody)
		if len(c.WelcomeBody) > 8192 || c.WelcomeEnabled && c.WelcomeBody == "" {
			return nil, bad("请填写有效的欢迎公告，最多 8 KiB")
		}
		if c.Interval < 0 || c.Interval > 3600 || len(c.WebsiteName) > 100 || len(c.Suffixes) > 100 || len(c.Notice) > 1000 || c.Registration != "open" && c.Registration != "review" && c.Registration != "closed" {
			return nil, bad("配置无效")
		}
		if c.LoginIPRestricted {
			rules, err := validateIPRules(c.LoginIPWhitelist, 200)
			if err != nil {
				return nil, err
			}
			if len(rules) == 0 {
				return nil, bad("启用全站登录 IP 限制时白名单不能为空")
			}
			c.LoginIPWhitelist = rules
		} else if len(c.LoginIPWhitelist) > 0 {
			rules, err := validateIPRules(c.LoginIPWhitelist, 200)
			if err != nil {
				return nil, err
			}
			c.LoginIPWhitelist = rules
		} else {
			c.LoginIPWhitelist = []string{}
		}
		if c.IntranetOnly && !q.network.allows(q.Request) {
			return nil, bad("请在服务端配置 OJ_INTRANET_CIDRS，并从允许的网络启用")
		}
		contestAccessMode := ""
		if c.ContestMode {
			id, err := a.contestModeID(c)
			if err != nil {
				return nil, err
			}
			if id == 0 {
				return nil, bad("请选择已公开的站内比赛")
			}
			var end int64
			if err := q.db.QueryRow("SELECT access_mode,end FROM activities WHERE id=?", id).Scan(&contestAccessMode, &end); err != nil {
				return nil, err
			}
			if (!prev.ContestMode || prev.ContestID != c.ContestID) && end > 0 && time.Now().Unix() >= end {
				return nil, bad("请选择尚未结束的站内比赛")
			}
		} else {
			c.ContestID = 0
		}
		for i, suffix := range c.Suffixes {
			domain := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(suffix), "@"))
			if !validAccountEmail("user@"+domain) || strings.ContainsAny(domain, "@[]") {
				return nil, bad("邮箱后缀无效")
			}
			c.Suffixes[i] = domain
		}
		if len(c.Suffixes) > 0 {
			c.RegistrationEmail = true
		}
		if c.AccountEmail || c.PasswordReset || c.Registration != "closed" && c.RegistrationEmail {
			cfg, err := loadMail(q)
			if err != nil {
				return nil, err
			}
			if !cfg.valid() {
				return nil, bad("请先保存可用的 SMTP 配置")
			}
		}
		var kickedContestUsers []int64
		err = transaction(q.db, func(tx *sql.Tx) error {
			current, err := readConfig(tx)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(current, prev) {
				return problemError{409, "配置已变更，请刷新后重试"}
			}
			if err := q.bindImages(tx, "welcome", 1, c.WelcomeBody); err != nil {
				return err
			}
			oldMail := current.AccountEmail
			if q.user.level() < root && (c.IntranetOnly != current.IntranetOnly || c.AccountEmail != oldMail || c.LoginIPRestricted != current.LoginIPRestricted || !slices.Equal(c.LoginIPWhitelist, current.LoginIPWhitelist)) {
				return denied
			}
			if c.ContestMode {
				var end int64
				if err := tx.QueryRow("SELECT access_mode,end FROM activities WHERE id=? AND kind='contest' AND public AND scope<>'EXTERNAL'", c.ContestID).Scan(&contestAccessMode, &end); err != nil {
					return err
				}
				if (!current.ContestMode || c.ContestID != current.ContestID) && end > 0 && end <= time.Now().Unix() {
					return bad("请选择尚未结束的比赛")
				}
				if err := validateContestRoster(tx, c.ContestID); err != nil {
					return err
				}
			}
			if current.SessionPolicy != c.SessionPolicy {
				// Relaxing the policy must not restore sessions that expired before the change.
				if err := current.SessionPolicy.expireInactive(tx); err != nil {
					return err
				}
				if err := c.SessionPolicy.expireInactive(tx); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("INSERT OR REPLACE INTO settings VALUES('public',?)", encode(c)); err != nil {
				return err
			}
			if c.Maintenance {
				uids, err := list(tx, func(s scanner) (int64, error) { var id int64; err := s.Scan(&id); return id, err }, `UPDATE sessions SET revoked_reason='kicked' WHERE revoked_reason='' AND uid IN (SELECT id FROM users WHERE role NOT IN ('ADMIN','ROOT')) RETURNING uid`)
				if err != nil {
					return err
				}
				kickedContestUsers = uids
			}
			if !c.PasswordReset {
				if _, err := tx.Exec("DELETE FROM account_mail_tokens WHERE purpose='reset'"); err != nil {
					return err
				}
			}
			if c.Registration != current.Registration || c.RegistrationEmail != current.RegistrationEmail || !slices.Equal(c.Suffixes, current.Suffixes) {
				if _, err := tx.Exec("DELETE FROM registration_codes"); err != nil {
					return err
				}
			}
			if oldMail && !c.AccountEmail {
				if _, err := tx.Exec("DELETE FROM account_mail_tokens WHERE purpose='verify'"); err != nil {
					return err
				}
			}
			if c.ContestMode && contestAccessMode == "private" {
				if uids, uErr := list(tx, func(s scanner) (int64, error) {
					var uid int64
					return uid, s.Scan(&uid)
				}, `UPDATE sessions SET revoked_reason='kicked'
 WHERE revoked_reason=''
   AND uid IN (
     SELECT id FROM users
     WHERE role NOT IN ('ADMIN','ROOT')
       AND NOT EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=users.id)
   ) RETURNING uid`, c.ContestID); uErr != nil {
					return uErr
				} else {
					kickedContestUsers = append(kickedContestUsers, uids...)
				}
			}
			return audit(tx, q.user, "site.config", object{"intranetOnly": c.IntranetOnly, "loginIpRestricted": c.LoginIPRestricted, "contestId": c.ContestID, "maintenance": c.Maintenance, "accountEmail": c.AccountEmail, "discussEnabled": c.DiscussEnabled, "discussPostingEnabled": c.DiscussPostingEnabled})
		})
		if err == nil {
			a.configMu.Lock()
			a.invalidateConfig()
			a.configMu.Unlock()
		}
		if err == nil && q.hub != nil {
			for _, uid := range kickedContestUsers {
				q.hub.DisconnectUser(uid, "SESSION_KICKED")
			}
			if c.ContestMode {
				q.hub.disconnect(0, "", "")
			}
		}
		return nil, err
	})
	add("GET /api/admin/audit", admin, func(q *request) (any, error) {
		size, offset := q.page()
		return listPage(q, func(s scanner) (object, error) {
			var id, created int64
			var actor, action, detail string
			err := s.Scan(&id, &actor, &action, &detail, &created)
			return object{"id": id, "actor": actor, "action": action, "detail": json.RawMessage(detail), "created": created}, err
		}, "SELECT id,actor,action,detail,created FROM admin_audit WHERE instr(lower(actor||' '||action),lower(?))>0 ORDER BY id DESC LIMIT ? OFFSET ?", strings.TrimSpace(q.param("q")), size, offset)
	})
	add("GET /api/admin/dashboard", teacher, dashboard)
	add("GET /api/stats", guest, func(q *request) (any, error) {
		var users, problems, total, ac, waiting int
		err := a.db.QueryRow(`SELECT (SELECT count(*) FROM users WHERE state='active'),(SELECT count(*) FROM problems WHERE public),count(*),count(*) FILTER(WHERE status='Accepted'),count(*) FILTER(WHERE status IN ('Pending','Running','Compiling')) FROM submissions`).Scan(&users, &problems, &total, &ac, &waiting)
		return object{"users": users, "problems": problems, "total": total, "accepted": ac, "waiting": waiting}, err
	})
	add("GET /api/admin/judge", teacher, func(q *request) (any, error) { return a.judge.Status(q.Context()), nil })
	add("POST /api/admin/judge/{action}", root, func(q *request) (any, error) {
		action := q.PathValue("action")
		var version string
		if q.ContentLength != 0 {
			// An empty chunked request is allowed, malformed JSON is not.
			var in *struct {
				Version json.RawMessage `json:"version"`
			}
			dec := json.NewDecoder(q.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&in); err != io.EOF {
				if err != nil || in == nil || dec.Decode(new(any)) != io.EOF {
					return nil, bad("判题机操作参数无效")
				}
				if in.Version != nil && (json.Unmarshal(in.Version, &version) != nil || strings.TrimSpace(version) == "") {
					return nil, bad("判题机版本号无效")
				}
			}
		}
		log.Printf("judge action %s version=%s by user %d", action, version, q.user.ID)
		if err := a.judge.Action(q.Context(), action, version); err != nil {
			log.Print(err)
			return nil, bad(err.Error())
		}
		_ = transaction(q.db, func(tx *sql.Tx) error {
			return audit(tx, q.user, "judge."+action, object{"version": version})
		})
		a.notify()
		return a.judge.Status(q.Context()), nil
	})
	add("POST /api/admin/judge/use", root, func(q *request) (any, error) {
		var in struct {
			Version string `json:"version"`
			Restart *bool  `json:"restart"`
		}
		if err := q.read(&in); err != nil {
			return nil, err
		}
		restart := true
		if in.Restart != nil {
			restart = *in.Restart
		}
		if err := a.judge.SwitchVersion(q.Context(), in.Version, restart); err != nil {
			return nil, bad(err.Error())
		}
		_ = transaction(q.db, func(tx *sql.Tx) error {
			return audit(tx, q.user, "judge.use", object{"version": in.Version, "restart": restart})
		})
		a.notify()
		return a.judge.Status(q.Context()), nil
	})
	add("DELETE /api/admin/judge/versions/{version}", root, func(q *request) (any, error) {
		ver := q.PathValue("version")
		if err := a.judge.DeleteVersion(ver); err != nil {
			return nil, problemError{409, err.Error()}
		}
		_ = transaction(q.db, func(tx *sql.Tx) error {
			return audit(tx, q.user, "judge.deleteVersion", object{"version": ver})
		})
		return a.judge.Status(q.Context()), nil
	})
}

// 独立挂载的 64 MiB 判题机上传接口：保留完整 CSRF / 会话 / root / 限流防护，绕过全局 16 MiB body 限制。
func (a *app) handleJudgeUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Header.Get("X-OJ-Request") != "1" {
		writeJSONError(w, denied.status, denied.msg, "")
		return
	}
	q := &request{Request: r, app: a, w: w}
	user, revokedReason, err := q.sessionState()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "服务暂时不可用", "")
		return
	}
	if revokedReason != "" {
		q.cookie("", -1)
		writeJSONError(w, sessionKicked.status, sessionKicked.msg, sessionKicked.code)
		return
	}
	q.user = user
	if user.ID == 0 {
		writeJSONError(w, http.StatusUnauthorized, "请先登录", "")
		return
	}
	if user.ResetRequired {
		writeJSONError(w, http.StatusForbidden, "请先修改初始密码", "")
		return
	}
	if user.level() < root {
		writeJSONError(w, denied.status, denied.msg, "")
		return
	}
	if err := q.limit("judge-upload", 10); err != nil {
		var pe problemError
		if errors.As(err, &pe) {
			writeJSONError(w, pe.status, pe.msg, "")
			return
		}
		writeJSONError(w, http.StatusTooManyRequests, "操作过于频繁，请稍后再试", "")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(3 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(3 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, 66<<20)

	ver := strings.TrimSpace(q.param("version"))
	custom := q.param("custom") == "1" || q.param("custom") == "true"
	var reader io.Reader = r.Body
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		mr, mErr := r.MultipartReader()
		if mErr != nil {
			writeJSONError(w, http.StatusBadRequest, "解析上传表单失败", "")
			return
		}
		found := false
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				writeJSONError(w, http.StatusBadRequest, "读取上传文件失败", "")
				return
			}
			switch part.FormName() {
			case "version":
				b, _ := io.ReadAll(io.LimitReader(part, 128))
				if ver == "" {
					ver = strings.TrimSpace(string(b))
				}
			case "custom":
				b, _ := io.ReadAll(io.LimitReader(part, 16))
				v := strings.TrimSpace(string(b))
				if v == "1" || v == "true" {
					custom = true
				}
			case "file":
				reader = part
				found = true
			}
			if found {
				break
			}
		}
		if !found {
			writeJSONError(w, http.StatusBadRequest, "请选择要上传的判题机二进制文件", "")
			return
		}
	}
	if err := a.judge.UploadVersion(r.Context(), ver, custom, reader); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error(), "")
		return
	}
	_ = transaction(a.db, func(tx *sql.Tx) error {
		return audit(tx, user, "judge.upload", object{"version": ver, "custom": custom})
	})
	_ = json.NewEncoder(w).Encode(a.judge.Status(r.Context()))
}

func (c config) checkEmail(email string) error {
	if c.Registration == "closed" {
		return bad("暂未开放注册")
	}
	if email == "" && !c.RegistrationEmail && len(c.Suffixes) == 0 {
		return nil
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return bad("邮箱格式不正确")
	}
	if len(c.Suffixes) == 0 {
		return nil
	}
	for _, suffix := range c.Suffixes {
		if strings.HasSuffix(strings.ToLower(email), "@"+strings.ToLower(strings.TrimPrefix(strings.TrimSpace(suffix), "@"))) {
			return nil
		}
	}
	return bad("邮箱后缀不符合注册策略")
}
