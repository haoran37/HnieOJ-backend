package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	guest = iota
	student
	assistant
	teacher
	admin
	root
)

type teamMemberBrief struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

type scopedContestMeta struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Rule        string `json:"rule"`
	Start       int64  `json:"start"`
	End         int64  `json:"end"`
	RankPrivate bool   `json:"rankPrivate"`
}

type User struct {
	EmailVerified bool               `json:"emailVerified,omitempty"`
	Avatar        string             `json:"avatar,omitempty"`
	Extra         *personal          `json:"extra,omitempty"`
	ResetRequired bool               `json:"resetRequired,omitempty"`
	IPs           []string           `json:"ips,omitempty"`
	Restricted    bool               `json:"restricted,omitempty"`
	Created       int64              `json:"created,omitempty"`
	LastLogin     int64              `json:"lastLogin,omitempty"`
	AwardCount    int                `json:"awardCount,omitempty"`
	ID            int64              `json:"id"`
	Username      string             `json:"username"`
	Name          string             `json:"name"`
	Email         string             `json:"email,omitempty"`
	College       string             `json:"college,omitempty"`
	Class         string             `json:"class,omitempty"`
	Role          string             `json:"role"`
	State         string             `json:"state,omitempty"`
	AccountType   string             `json:"accountType,omitempty"`
	ContestBatch  string             `json:"contestBatch,omitempty"`
	ContestID     int64              `json:"contestId,omitempty"`
	ScopedContest *scopedContestMeta `json:"scopedContest,omitempty"`
	TeamMembers   []teamMemberBrief  `json:"teamMembers,omitempty"`
	BoundClasses  []group            `json:"boundClasses,omitempty"`
}

func loadScopedContest(db rowQuerier, cid int64) (*scopedContestMeta, bool, []string, bool, error) {
	var m scopedContestMeta
	var isPublic, ipRestricted bool
	var whitelistRaw string
	err := db.QueryRow(
		"SELECT id,title,rule,start,end,public,ip_restricted,ip_whitelist,rank_private FROM activities WHERE id=? AND kind='contest' AND scope<>'EXTERNAL'",
		cid,
	).Scan(&m.ID, &m.Title, &m.Rule, &m.Start, &m.End, &isPublic, &ipRestricted, &whitelistRaw, &m.RankPrivate)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil, false, nil
	}
	if err != nil {
		return nil, false, nil, false, err
	}
	var rules []string
	if ipRestricted && strings.TrimSpace(whitelistRaw) != "" {
		if err := json.Unmarshal([]byte(whitelistRaw), &rules); err != nil {
			return nil, false, nil, false, err
		}
	}
	return &m, isPublic, rules, ipRestricted, nil
}

func replaceTeamAccountMembers(tx *sql.Tx, teamUID int64, rawRefs []string) error {
	if _, err := tx.Exec("DELETE FROM team_account_members WHERE team_uid=?", teamUID); err != nil {
		return err
	}
	seen := map[int64]bool{}
	count := 0
	for _, raw := range rawRefs {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		if err := unambiguousStudent(tx, key); err != nil {
			return err
		}
		var uid, memberContestID int64
		var accountType string
		err := tx.QueryRow(
			"SELECT id, account_type, contest_id FROM users WHERE role='STUDENT' AND state='active' AND (lower(username)=lower(?) OR id=?) ORDER BY lower(username)=lower(?) DESC LIMIT 1",
			key, number(key), key,
		).Scan(&uid, &accountType, &memberContestID)
		if errors.Is(err, sql.ErrNoRows) {
			return bad("绑定成员不存在或已停用：" + key)
		}
		if err != nil {
			return err
		}
		if uid == teamUID {
			return bad("不能绑定队伍账号自身")
		}
		if accountType != "personal" || memberContestID > 0 {
			return bad("只能绑定站内普通个人账号：" + key)
		}
		if seen[uid] {
			continue
		}
		seen[uid] = true
		count++
		if count > 10 {
			return bad("单个队伍账号最多绑定 10 名成员")
		}
		if _, err := tx.Exec("INSERT INTO team_account_members(team_uid, member_uid) VALUES(?,?)", teamUID, uid); err != nil {
			return err
		}
	}
	return nil
}

func loadTeamMembers(db rowQuerier, uids []int64) (map[int64][]teamMemberBrief, error) {
	out := map[int64][]teamMemberBrief{}
	if len(uids) == 0 {
		return out, nil
	}
	rows, err := db.Query(`SELECT tm.team_uid, u.id, u.username, u.name
 FROM team_account_members tm
 JOIN users u ON u.id=tm.member_uid
 WHERE tm.team_uid IN (SELECT value FROM json_each(?))
 ORDER BY tm.team_uid, u.id`, encode(uids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var teamUID int64
		var m teamMemberBrief
		if err := rows.Scan(&teamUID, &m.ID, &m.Username, &m.Name); err != nil {
			return nil, err
		}
		out[teamUID] = append(out[teamUID], m)
	}
	return out, rows.Err()
}

func validAccountType(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "personal", nil
	}
	if v != "personal" && v != "team" {
		return "", bad("账号类型无效，仅支持 personal 或 team")
	}
	return v, nil
}

func (u User) level() int {
	return map[string]int{"STUDENT": student, "TA": assistant, "TEACHER": teacher, "ADMIN": admin, "ROOT": root}[u.Role]
}

const userCols = "u.id,u.username,u.name,u.email,u.college,u.class,u.role,u.state,u.created,u.last_login,(SELECT count(*) FROM requests WHERE uid=u.id AND kind='award' AND state='approved'),coalesce((SELECT reset_required FROM account_details WHERE uid=u.id),0)" + "," + avatarURL + ",EXISTS(SELECT 1 FROM verified_emails v WHERE v.uid=u.id AND v.email=u.email),u.account_type,u.contest_batch,u.contest_id"

func scanUser(s scanner) (u User, err error) {
	err = s.Scan(&u.ID, &u.Username, &u.Name, &u.Email, &u.College, &u.Class, &u.Role, &u.State, &u.Created, &u.LastLogin, &u.AwardCount, &u.ResetRequired, &u.Avatar, &u.EmailVerified, &u.AccountType, &u.ContestBatch, &u.ContestID)
	return
}

func digest(s string) []byte { v := sha256.Sum256([]byte(s)); return v[:] }

func hash(password, salt string) string {
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), 600000, 32)
	if err != nil {
		panic(err)
	}
	return salt + ":" + hex.EncodeToString(key)
}

func passwordHash(s string) (string, error) {
	if len(s) < 8 || len(s) > 128 {
		return "", bad("密码长度须为 8 到 128 字节")
	}
	return hash(s, rand.Text()), nil
}

func matches(s, stored string) bool {
	salt, _, _ := strings.Cut(stored, ":")
	return subtle.ConstantTimeCompare([]byte(hash(s, salt)), []byte(stored)) == 1
}

func (a *app) bootstrap(dir string) error {
	var n int
	if err := a.db.QueryRow("SELECT count(*) FROM users").Scan(&n); err != nil || n != 0 {
		return err
	}
	pw := os.Getenv("OJ_ADMIN_PASSWORD")
	if pw == "" {
		pw = rand.Text()
		path := filepath.Join(dir, "initial-password.txt")
		if err := os.WriteFile(path, []byte(pw+"\n"), 0600); err != nil {
			return err
		}
		log.Printf("首次登录账号 admin，随机密码见 %s，登录后请立即修改并删除密码文件", path)
	}
	h, err := passwordHash(pw)
	if err != nil {
		return err
	}
	return transaction(a.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO users(username,password,name,role) VALUES('admin',?,'系统管理员','ROOT')", h); err != nil {
			return err
		}
		return seed(tx)
	})
}

func (q *request) sessionState() (User, string, error) {
	c, err := q.Cookie("oj_session")
	if err != nil {
		return User{}, "", nil
	}
	tokenHash := digest(c.Value)
	var revoked string
	var state string
	var active, created, expires int64
	err = q.db.QueryRow("SELECT s.revoked_reason, u.state,s.last_active,s.created,s.expires FROM sessions s JOIN users u ON u.id=s.uid WHERE s.token=? AND s.expires>unixepoch()", tokenHash).Scan(&revoked, &state, &active, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		var expired bool
		if err := q.db.QueryRow("SELECT EXISTS(SELECT 1 FROM expired_contest_sessions WHERE token=? AND expires>unixepoch())", tokenHash).Scan(&expired); err != nil {
			return User{}, "", err
		}
		if expired {
			return User{}, "contest_expired", nil
		}
		return User{}, "", nil
	}
	if err != nil {
		return User{}, "", err
	}
	if revoked != "" {
		return User{}, revoked, nil
	}
	if state != "active" {
		return User{}, "", nil
	}
	u, err := scanUser(q.db.QueryRow("SELECT "+userCols+" FROM users u JOIN sessions s ON u.id=s.uid WHERE s.token=? AND s.expires>unixepoch() AND s.revoked_reason='' AND u.state='active'", tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", nil
	}
	if err != nil {
		return User{}, "", err
	}
	if u.AccountType == "team" && u.ContestID == 0 {
		return User{}, "kicked", nil
	}
	if u.ContestID > 0 {
		meta, isPublic, _, _, mErr := loadScopedContest(q.db, u.ContestID)
		if mErr != nil {
			return User{}, "", mErr
		}
		if meta == nil || !isPublic || (meta.End > 0 && time.Now().Unix() >= meta.End) {
			return User{}, "contest_expired", nil
		}
		var eligible bool
		if err := q.db.QueryRow("SELECT EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=?)", u.ContestID, u.ID).Scan(&eligible); err != nil {
			return User{}, "", err
		}
		if !eligible || u.Role != "STUDENT" {
			return User{}, "kicked", nil
		}
		u.ScopedContest = meta
		q.window = &sessionWindow{UID: u.ID, Expires: expires}
		if meta.End > 0 {
			q.window.Expires = min(meta.End, expires)
		}
	} else {
		cfg, e := q.app.config()
		if e != nil {
			return User{}, "", e
		}
		q.window = cfg.SessionPolicy.window(u, created, active, expires)
		if q.window.deadline() <= time.Now().Unix() {
			res, e := q.db.Exec("UPDATE sessions SET revoked_reason='expired' WHERE token=? AND last_active=? AND revoked_reason=''", tokenHash, active)
			if e != nil {
				return User{}, "", e
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return q.sessionState()
			}
			q.window = nil
			return User{}, "expired", nil
		}
	}
	return u, "", nil
}

func (q *request) session() (User, error) {
	u, _, err := q.sessionState()
	return u, err
}

func (q *request) cookie(token string, age int) {
	http.SetCookie(q.w, &http.Cookie{Name: "oj_session", Value: token, MaxAge: age, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: q.TLS != nil || os.Getenv("OJ_HTTPS") == "1"})
}

func login(q *request) (any, error) {
	if err := q.limit("login", 300); err != nil {
		q.w.Header().Set("Retry-After", "60")
		return nil, err
	}
	var in struct{ Username, Password string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Username = strings.TrimSpace(in.Username)
	if len(in.Username) > 128 {
		return nil, bad("用户名或密码错误")
	}
	finish, err := q.startLogin(strings.ToLower(in.Username))
	if err != nil {
		return nil, err
	}
	var id, userContestID int64
	var h, state, role, accountType string
	err = q.db.QueryRow("SELECT id,password,state,role,account_type,contest_id FROM users WHERE username=?", strings.TrimSpace(in.Username)).Scan(&id, &h, &state, &role, &accountType, &userContestID)
	valid := len(in.Password) <= 128 && matches(in.Password, h)
	finish(valid || err != nil && !errors.Is(err, sql.ErrNoRows))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if q.Context().Value(siteConfigKey{}).(config).Maintenance && (!valid || (User{Role: role}).level() < admin) {
		return nil, problemError{503, "系统维护中，普通用户暂时无法登录"}
	}
	if !valid {
		return nil, bad("用户名或密码错误")
	}
	if state != "active" {
		if state == "pending" {
			return nil, bad("注册申请仍在审核，请稍后登录")
		}
		var reason string
		err := q.db.QueryRow("SELECT reason FROM registrations WHERE uid=? AND state='rejected'", id).Scan(&reason)
		if err == nil && strings.TrimSpace(reason) != "" {
			return nil, bad("注册申请未通过：" + reason)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return nil, bad("账号已停用")
	}

	addr := clientAddr(q)
	token := rand.Text()
	var age int
	replacedSession := false
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT role,account_type,contest_id FROM users WHERE id=? AND password=? AND state='active'", id, h).Scan(&role, &accountType, &userContestID); err != nil {
			return err
		}
		if userContestID > 0 && role != "STUDENT" {
			return denied
		}
		isAdmin := (User{Role: role}).level() >= admin
		cfg, err := readConfig(tx)
		if err != nil {
			return err
		}
		age = int(cfg.SessionPolicy.limits(User{Role: role}).Hours * 3600)
		if cfg.Maintenance && !isAdmin {
			return problemError{503, "系统维护中，暂时无法登录"}
		}
		q.contestMode = 0
		if cfg.ContestMode {
			q.contestMode = cfg.ContestID
			if !isAdmin && q.contestMode <= 0 {
				return denied
			}
		}
		if !isAdmin && cfg.LoginIPRestricted && !matchIPRules(addr, cfg.LoginIPWhitelist) {
			return problemError{status: 403, msg: "当前 IP 不在允许登录的范围内"}
		}
		if err := checkIP(tx, id, addr); err != nil {
			return err
		}
		if !isAdmin && accountType == "team" && userContestID == 0 {
			return problemError{status: 403, msg: "该团队账号未绑定有效比赛，无法登录"}
		}
		if !isAdmin && userContestID > 0 {
			if q.contestMode > 0 && q.contestMode != userContestID {
				return problemError{status: 403, msg: "该比赛账号仅限对应比赛使用"}
			}
			meta, isPublic, ipRules, ipRestricted, mErr := loadScopedContest(tx, userContestID)
			if mErr != nil {
				return mErr
			}
			if meta == nil || !isPublic {
				return problemError{status: 403, msg: "关联比赛暂未开放，无法登录"}
			}
			if meta.End > 0 && time.Now().Unix() >= meta.End {
				return problemError{status: 403, msg: "关联比赛已结束，该比赛账号已失效"}
			}
			if meta.End > 0 {
				age = int(max(1, meta.End-time.Now().Unix()))
			}
			if ipRestricted && !matchIPRules(addr, ipRules) {
				return problemError{status: 403, msg: "当前 IP 不在本场比赛允许登录范围内"}
			}
			var eligible bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=?)", userContestID, id).Scan(&eligible); err != nil {
				return err
			}
			if !eligible {
				return problemError{status: 403, msg: "该比赛账号已不在参赛白名单内"}
			}
		}
		if cid := q.contestMode; cid > 0 && !isAdmin {
			var accessMode, whitelistRaw string
			var ipRestricted bool
			var end int64
			err := tx.QueryRow("SELECT access_mode,ip_restricted,ip_whitelist,end FROM activities WHERE id=? AND kind='contest' AND public AND scope<>'EXTERNAL'", cid).Scan(&accessMode, &ipRestricted, &whitelistRaw, &end)
			if err != nil {
				return err
			}
			if end > 0 && time.Now().Unix() >= end {
				return problemError{status: 403, msg: "比赛已结束，暂不开放参赛登录"}
			}
			if accessMode == "private" {
				var eligible bool
				if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM allowed_users WHERE activity=? AND uid=?)", cid, id).Scan(&eligible); err != nil {
					return err
				}
				if !eligible {
					return problemError{status: 403, msg: "当前处于私有比赛模式，仅限指定参赛账号登录"}
				}
			}
			if ipRestricted {
				var rules []string
				if err := json.Unmarshal([]byte(whitelistRaw), &rules); err != nil {
					return err
				}
				if !matchIPRules(addr, rules) {
					return problemError{status: 403, msg: "当前 IP 不在本场比赛允许登录范围内"}
				}
			}
		}
		if _, err := tx.Exec("DELETE FROM expired_contest_sessions WHERE expires<=unixepoch()"); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sessions WHERE expires<=unixepoch()"); err != nil {
			return err
		}
		if accountType == "personal" && !isAdmin {
			res, err := tx.Exec("UPDATE sessions SET revoked_reason='replaced' WHERE uid=? AND revoked_reason=''", id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				replacedSession = true
			}
		} else if accountType == "team" {
			const maxTeamSessions = 20
			if _, err := tx.Exec(`DELETE FROM sessions WHERE token IN (
 SELECT token FROM sessions WHERE uid=? AND revoked_reason='' ORDER BY created DESC, rowid DESC LIMIT -1 OFFSET ?
)`, id, maxTeamSessions-1); err != nil {
				return err
			}
		}
		if cfg.WelcomeEnabled {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO welcome_announcements(uid) SELECT id FROM users WHERE id=? AND last_login=0 AND role NOT IN ('ADMIN','ROOT')`, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("UPDATE users SET last_login=unixepoch() WHERE id=?", id); err != nil {
			return err
		}
		return changed(tx.Exec("INSERT INTO sessions(token,uid,expires,revoked_reason,created,last_active) SELECT ?,id,unixepoch()+?,'',unixepoch(),unixepoch() FROM users WHERE id=? AND password=? AND state='active'", digest(token), age, id, h))
	})
	if err != nil {
		return nil, err
	}
	if replacedSession && q.hub != nil {
		q.hub.DisconnectUser(id, "SESSION_REPLACED")
	}
	q.cookie(token, age)
	u, err := scanUser(q.db.QueryRow("SELECT "+userCols+" FROM users u WHERE id=?", id))
	if err != nil {
		return nil, err
	}
	if u.ContestID > 0 {
		if meta, _, _, _, mErr := loadScopedContest(q.db, u.ContestID); mErr == nil {
			u.ScopedContest = meta
		}
	}
	if u.AccountType == "team" {
		if mapMembers, mErr := loadTeamMembers(q.db, []int64{u.ID}); mErr == nil {
			u.TeamMembers = mapMembers[u.ID]
		}
	}
	return u, nil
}

func logout(q *request) (any, error) {
	if c, err := q.Cookie("oj_session"); err == nil {
		token := digest(c.Value)
		if _, err = q.db.Exec("DELETE FROM sessions WHERE token=?", token); err != nil {
			return nil, err
		}
		q.hub.disconnect(q.user.ID, string(token), "")
	}
	q.cookie("", -1)
	return nil, nil
}

var accountPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{2,31}$`)

func (u *User) valid() error {
	u.Name = strings.TrimSpace(u.Name)
	u.Email = strings.TrimSpace(u.Email)
	if u.Name == "" || len(u.Name) > 80 || len(u.Class) > 100 || len(u.College) > 100 || len(u.Email) > 254 {
		return bad("请检查姓名和班级等资料")
	}
	if u.Email != "" {
		m, err := mail.ParseAddress(u.Email)
		if err != nil || m.Address != u.Email {
			return bad("邮箱格式不正确")
		}
	}
	return nil
}

type accountInput struct {
	User
	Password, OldPassword, Code string
	TeamMemberUsernames         []string `json:"teamMemberUsernames,omitempty"`
}

func register(q *request) (any, error) {
	if err := q.limit("register", 10); err != nil {
		return nil, err
	}
	var in accountInput
	if err := q.read(&in); err != nil {
		return nil, err
	}
	return createAccount(q, in, q.URL.Path == "/api/auth/register", false)
}

func createAccount(q *request, in accountInput, self, imported bool) (object, error) {
	in.Username = strings.TrimSpace(in.Username)
	if !accountPattern.MatchString(in.Username) {
		return nil, bad("登录账号为 3 至 32 位字母、数字、下划线、点或短横线")
	}
	if in.Name == "" {
		in.Name = in.Username
	}
	accountType := "personal"
	if self {
		in.ContestBatch = ""
	}
	if !self {
		var err error
		accountType, err = validAccountType(in.AccountType)
		if err != nil {
			return nil, err
		}
		if accountType == "team" {
			return nil, bad("团队账号须在具体比赛内创建")
		}
	}
	if in.Extra == nil {
		in.Extra = &personal{}
	}
	state := "active"
	var verify bool
	var pending *PendingNotification
	if self {
		c, err := q.config()
		if err != nil {
			return nil, err
		}
		in.Email = strings.TrimSpace(in.Email)
		if err = c.checkEmail(in.Email); err != nil {
			return nil, err
		}
		if in.Extra.ClassID == "" || in.Extra.CollegeID == "" || in.Extra.Grade == "" {
			return nil, bad("请选择学院、年级和班级")
		}
		if c.Registration == "review" {
			state = "pending"
		}
		verify = c.RegistrationEmail
		if verify {
			in.Code = strings.TrimSpace(in.Code)
			res, e := q.db.Exec("UPDATE registration_codes SET attempts=attempts+1 WHERE email=? AND attempts<5 AND created>unixepoch()-900 AND token<>?", in.Email, digest(in.Code))
			if e != nil {
				return nil, e
			}
			if n, e := res.RowsAffected(); e != nil {
				return nil, e
			} else if n > 0 {
				return nil, bad("验证码无效或已过期")
			}
		}
	}
	if err := in.valid(); err != nil {
		return nil, err
	}
	if err := in.Extra.validate(); err != nil {
		return nil, err
	}
	out := object{"state": state}
	generated := in.Password == "" && !self
	if generated {
		in.Password = rand.Text()
		out["initialPassword"] = in.Password
	}
	pw, err := passwordHash(in.Password)
	if err != nil {
		return nil, err
	}
	err = transaction(q.db, func(tx *sql.Tx) error {
		if self {
			current, e := readConfig(tx)
			if e != nil {
				return e
			}
			if current.Maintenance || current.RegistrationEmail != verify || (current.Registration == "review") != (state == "pending") {
				return bad("注册策略已变更，请刷新后重试")
			}
			if e = current.checkEmail(in.Email); e != nil {
				return e
			}
			if verify {
				res, e := tx.Exec("DELETE FROM registration_codes WHERE email=? AND token=? AND created>unixepoch()-900 AND attempts<5", in.Email, digest(in.Code))
				if e != nil {
					return e
				}
				if n, e := res.RowsAffected(); e != nil {
					return e
				} else if n != 1 {
					return bad("验证码无效或已过期")
				}
			}
		}
		if err := resolveClass(tx, in.Extra, &in.User); err != nil {
			return err
		}
		r, err := tx.Exec("INSERT INTO users(username,password,name,email,college,class,state,account_type,contest_batch) VALUES(?,?,?,?,?,?,?,?,?)", in.Username, pw, in.Name, in.Email, in.College, in.Class, state, accountType, strings.TrimSpace(in.ContestBatch))
		if err != nil {
			return err
		}
		uid, err := r.LastInsertId()
		if err != nil {
			return err
		}
		out["id"] = uid
		if _, err = tx.Exec("INSERT INTO account_details(uid,profile,reset_required) VALUES(?,?,?)", uid, encode(in.Extra), generated); err != nil {
			return err
		}
		if verify {
			if _, err = tx.Exec("INSERT INTO verified_emails(uid,email) VALUES(?,?)", uid, in.Email); err != nil {
				return err
			}
		}
		if self && state == "pending" {
			pending, err = q.registrationNotice(tx, uid)
			if err != nil {
				return err
			}
		}
		if self || imported {
			review := "approved"
			if state == "pending" {
				review = "pending"
			}
			_, err = tx.Exec("INSERT INTO registrations(uid,state,ip,reviewed) VALUES(?,?,?,CASE WHEN ?='approved' THEN unixepoch() ELSE 0 END)", uid, review, clientIP(q), review)
		}
		return err
	})
	if err == nil && pending != nil {
		q.PublishPending(pending)
	}
	return out, err
}

func updateUser(q *request) (any, error) {
	var in accountInput
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if err := in.valid(); err != nil {
		return nil, err
	}
	self := q.id() == 0 && q.URL.Path == "/api/me"
	id := q.id()
	if self {
		id = q.user.ID
		if in.Password == "" {
			return nil, bad("修改资料请提交审核申请")
		}
	}
	var old, h string
	if err := q.db.QueryRow("SELECT password FROM users WHERE id=?", id).Scan(&old); err != nil {
		return nil, err
	}
	if in.Password != "" {
		if self && !matches(in.OldPassword, old) {
			return nil, bad("原密码错误")
		}
		var err error
		if h, err = passwordHash(in.Password); err != nil {
			return nil, err
		}
	} else {
		h = old
	}
	kickedSession := false
	err := transaction(q.db, func(tx *sql.Tx) error {
		u, err := scanUser(tx.QueryRow("SELECT "+userCols+" FROM users u WHERE id=? AND password=?", id, old))
		if err != nil {
			return err
		}
		if !self {
			if u.ContestID > 0 || u.AccountType == "team" {
				return bad("请在所属比赛中管理专属账号")
			}
			if q.user.level() <= u.level() || in.level() == guest || in.level() >= q.user.level() || (in.State != "active" && in.State != "disabled" && in.State != "pending") {
				return denied
			}
			nextAccountType := u.AccountType
			if in.AccountType != "" {
				var err error
				nextAccountType, err = validAccountType(in.AccountType)
				if err != nil {
					return err
				}
				if nextAccountType != u.AccountType {
					return bad("不支持在用户管理中切换个人/团队账号类型")
				}
			}
			profile := in.Extra
			if profile == nil {
				current, err := userDetails(tx, u, false)
				if err != nil {
					return err
				}
				profile = current.Extra
			}
			if profile != nil {
				if err := resolveClass(tx, profile, &in.User); err != nil {
					return err
				}
			}
			if in.State != u.State {
				var blocked bool
				if err = tx.QueryRow("SELECT ?='pending' OR EXISTS(SELECT 1 FROM registrations WHERE uid=? AND state<>'approved')", u.State, id).Scan(&blocked); err != nil {
					return err
				}
				if blocked || in.State == "pending" {
					return bad("注册状态请在注册审核中处理")
				}
			}
			u.Role = in.Role
			u.State = in.State
			u.College = in.College
			u.Class = in.Class
			u.AccountType = nextAccountType
		} else {
			if u.AccountType == "team" {
				return problemError{status: 403, msg: "团队账号不支持自行修改密码，请联系管理员"}
			}
			in.Name, in.Email = u.Name, u.Email
		}
		if h != old {
			if _, err = tx.Exec("INSERT INTO account_details(uid,reset_required) VALUES(?,?) ON CONFLICT(uid) DO UPDATE SET reset_required=excluded.reset_required", id, !self); err != nil {
				return err
			}
		}
		if !self && in.Extra != nil {
			if err = in.Extra.validate(); err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO account_details(uid,profile) VALUES(?,?) ON CONFLICT(uid) DO UPDATE SET profile=excluded.profile", id, encode(in.Extra)); err != nil {
				return err
			}
		}
		if !self || h != old {
			if _, err := tx.Exec("UPDATE sessions SET revoked_reason='kicked' WHERE uid=? AND revoked_reason=''", id); err != nil {
				return err
			}
			kickedSession = true
		}
		if !self && (u.State != "active" || (u.Role != "TA" && u.Role != "TEACHER")) {
			if _, err := tx.Exec("DELETE FROM class_staff WHERE uid=?", id); err != nil {
				return err
			}
		}

		return changed(tx.Exec("UPDATE users SET name=?,email=?,college=?,class=?,role=?,state=?,password=?,account_type=? WHERE id=?", in.Name, in.Email, u.College, u.Class, u.Role, u.State, h, u.AccountType, id))
	})
	if err == nil && kickedSession && q.hub != nil {
		q.hub.DisconnectUser(id, "SESSION_KICKED")
	}
	return nil, err
}

func (a *app) accountRoutes(add registrar) {
	userAdminRoutes(add)
	contestAccountRoutes(add)
	avatarRoutes(add)
	accountMailRoutes(add)
	add("POST /api/auth/login", guest, login)
	add("POST /api/auth/register", guest, register)
	add("POST /api/auth/activity", guest, recordActivity)
	add("POST /api/auth/logout", guest, logout)
	add("GET /api/me", guest, func(q *request) (any, error) {
		if q.user.ID == 0 {
			return q.user, nil
		}
		u, err := details(q, q.user, false)
		if err != nil {
			return nil, err
		}
		if u.AccountType == "team" {
			if mapMembers, mErr := loadTeamMembers(q.db, []int64{u.ID}); mErr == nil {
				u.TeamMembers = mapMembers[u.ID]
			}
		}
		return u, nil
	})
	add("PUT /api/me", student, updateUser)
	add("POST /api/admin/users", admin, register)
	add("PUT /api/admin/users/{id}", admin, updateUser)
	add("DELETE /api/admin/users/{id}", admin, func(q *request) (any, error) {
		return nil, changed(q.db.Exec("DELETE FROM users WHERE id=? AND contest_id=0 AND account_type='personal' AND role IN ('STUDENT','TEACHER','TA')", q.id()))
	})
	add("GET /api/admin/users", admin, func(q *request) (any, error) {
		size, offset := q.page()
		state := q.param("state")
		accountType := q.param("accountType")
		batch := q.param("batch")
		scope := q.param("scope")
		rows, err := listPage(q, scanUser, "SELECT "+userCols+" FROM users u WHERE (?='' OR state=?) AND (?='' OR account_type=?) AND (?='' OR contest_batch=?) AND (?='' OR (?='site' AND contest_id=0) OR (?='contest' AND contest_id>0)) AND (?=0 OR role<>'STUDENT') AND instr(lower(username||' '||name||' '||class||' '||contest_batch),lower(?))>0 ORDER BY id DESC LIMIT ? OFFSET ?", state, state, accountType, accountType, batch, batch, scope, scope, scope, number(q.param("staff")), q.param("q"), size, offset)
		if err != nil {
			return nil, err
		}
		teamUIDs := []int64{}
		for i, u := range rows {
			rows[i], err = details(q, u, true)
			if err != nil {
				return nil, err
			}
			if rows[i].AccountType == "team" {
				teamUIDs = append(teamUIDs, rows[i].ID)
			}
		}
		if len(teamUIDs) > 0 {
			membersMap, err := loadTeamMembers(q.db, teamUIDs)
			if err != nil {
				return nil, err
			}
			for i := range rows {
				if rows[i].AccountType == "team" {
					rows[i].TeamMembers = membersMap[rows[i].ID]
				}
			}
		}
		if number(q.param("staff")) != 0 && len(rows) > 0 {
			staffUIDs := make([]int64, 0, len(rows))
			for _, u := range rows {
				if u.Role == "TA" || u.Role == "TEACHER" {
					staffUIDs = append(staffUIDs, u.ID)
				}
			}
			if len(staffUIDs) > 0 {
				boundMap, bErr := loadStaffClassesMap(q.db, staffUIDs)
				if bErr != nil {
					return nil, bErr
				}
				for i := range rows {
					if rows[i].Role == "TA" || rows[i].Role == "TEACHER" {
						rows[i].BoundClasses = boundMap[rows[i].ID]
					}
				}
			}
		}
		return rows, nil
	})
	add("GET /api/users/search", guest, searchUsers)
	add("GET /api/users/{id}", guest, profile)
	add("GET /api/rank", guest, rank)
	add("GET /api/groups", guest, groups)
	add("GET /api/leaders", guest, leaders)
}

func profile(q *request) (any, error) {
	u, err := scanUser(q.db.QueryRow("SELECT "+userCols+" FROM users u WHERE id=? AND state='active'", q.id()))
	if err != nil {
		return nil, err
	}
	if q.user.ID != u.ID && q.user.level() < admin {
		u.Email = ""
		u.EmailVerified = false
		u.Class = ""
		u.College = ""
		u.State = ""
		u.LastLogin = 0
		u.ResetRequired = false
		u.ContestBatch = ""
		u.ContestID = 0
	}
	if q.user.ID == u.ID || q.user.level() >= admin {
		u, err = details(q, u, false)
		if err != nil {
			return nil, err
		}
	}
	solved, err := list(q.db, func(s scanner) (string, error) { var id string; err := s.Scan(&id); return id, err },
		"SELECT DISTINCT problem FROM submissions s JOIN problems p ON s.problem=p.id WHERE uid=? AND status='Accepted' AND p.public=1 AND activity IS NULL ORDER BY problem", u.ID)
	if err != nil {
		return nil, err
	}
	awardDetails, err := list(q.db, scanAward, userAwardsQuery, u.ID)
	if err != nil {
		return nil, err
	}
	awards := make([]string, 0, len(awardDetails))
	for _, award := range awardDetails {
		awards = append(awards, award.Title)
	}
	wrong, err := list(q.db, func(s scanner) (string, error) { var id string; err := s.Scan(&id); return id, err }, "SELECT problem FROM submissions JOIN problems p ON problem=p.id WHERE uid=? AND p.public AND activity IS NULL GROUP BY problem HAVING max(status='Accepted')=0", u.ID)
	if err != nil {
		return nil, err
	}
	var contribution, rating int
	err = q.db.QueryRow(`SELECT (SELECT coalesce(sum(direction),0) `+publicVotes+` AND p.uid=?),(SELECT coalesce(sum(best),0) FROM (SELECT max(score) best FROM submissions JOIN problems p ON problem=p.id WHERE uid=? AND p.public AND activity IS NULL GROUP BY problem))`, u.ID, u.ID).Scan(&contribution, &rating)
	if err != nil {
		return nil, err
	}
	summary, err := list(q.db, func(s scanner) (object, error) {
		var status string
		var n int
		err := s.Scan(&status, &n)
		return object{"name": status, "value": n}, err
	}, "SELECT status,count(*) FROM submissions JOIN problems p ON problem=p.id WHERE uid=? AND activity IS NULL AND p.public GROUP BY status", u.ID)
	if err != nil {
		return nil, err
	}
	records, err := list(q.db, func(s scanner) (object, error) {
		var day string
		var points int
		err := s.Scan(&day, &points)
		return object{"day": day, "points": points}, err
	}, `WITH results AS (
 SELECT date(created,'unixepoch','+8 hours') AS day,score-coalesce(max(score) OVER (PARTITION BY problem ORDER BY s.id ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),0) AS delta
 FROM submissions s JOIN problems p ON problem=p.id WHERE uid=? AND p.public AND activity IS NULL)
 SELECT day,sum(sum(max(delta,0))) OVER (ORDER BY day) FROM results GROUP BY day ORDER BY day`, u.ID)
	if err != nil {
		return nil, err
	}
	votes, err := list(q.db, func(s scanner) (object, error) {
		var day string
		var n int
		err := s.Scan(&day, &n)
		return object{"day": day, "points": n}, err
	}, `SELECT date(p.created,'unixepoch','+8 hours'),sum(direction) `+publicVotes+` AND p.uid=? GROUP BY 1 ORDER BY 1`, u.ID)
	if err != nil {
		return nil, err
	}
	history := map[string]int{}
	rows, err := q.db.Query("SELECT date(created,'unixepoch','+8 hours'),count(*) FROM submissions s JOIN problems p ON problem=p.id WHERE uid=? AND p.public AND activity IS NULL AND created>=unixepoch()-31622400 GROUP BY 1", u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		var n int
		if err = rows.Scan(&day, &n); err != nil {
			return nil, err
		}
		history[day] = n
	}
	return object{"user": u, "solved": solved, "wrong": wrong, "awards": awards, "awardDetails": awardDetails, "history": history, "distribution": summary, "points": records, "votes": votes, "rating": rating, "contribution": contribution}, rows.Err()
}

func groups(q *request) (any, error) {
	return list(q.db, func(s scanner) (object, error) {
		var college, class string
		err := s.Scan(&college, &class)
		grade := regexp.MustCompile("[0-9]{2}").FindString(class)
		return object{"college": college, "class": class, "grade": grade}, err
	}, "SELECT DISTINCT college,class FROM users WHERE state='active' AND class!='' UNION SELECT college,name FROM class_catalog ORDER BY college,class")
}
