package main

import (
	"database/sql"
	"time"
)

var sessionExpired = codedError{status: 401, msg: "登录已过期，请重新登录", code: "SESSION_EXPIRED"}

type sessionLimits struct {
	Minutes int64 `json:"minutes"`
	Hours   int64 `json:"hours"`
}
type sessionPolicy struct {
	IdleEnabled bool          `json:"idleEnabled"`
	Student     sessionLimits `json:"student"`
	Staff       sessionLimits `json:"staff"`
	Admin       sessionLimits `json:"admin"`
}

func defaultSessionPolicy() sessionPolicy {
	return sessionPolicy{true, sessionLimits{60, 168}, sessionLimits{60, 72}, sessionLimits{30, 24}}
}
func (p sessionPolicy) valid() bool {
	for _, v := range []sessionLimits{p.Student, p.Staff, p.Admin} {
		if v.Minutes < 1 || v.Minutes > 1440 || v.Hours < 1 || v.Hours > 720 {
			return false
		}
	}
	return true
}
func (p sessionPolicy) limits(u User) sessionLimits {
	if u.level() >= admin {
		return p.Admin
	}
	if u.level() >= assistant {
		return p.Staff
	}
	return p.Student
}

type sessionWindow struct {
	UID     int64 `json:"uid"`
	Expires int64 `json:"expires"`
	Idle    int64 `json:"idle"`
	Seconds int64 `json:"seconds"`
}

func (p sessionPolicy) window(u User, created, active, expires int64) *sessionWindow {
	l := p.limits(u)
	w := &sessionWindow{UID: u.ID, Expires: min(expires, created+l.Hours*3600)}
	if p.IdleEnabled {
		w.Seconds = l.Minutes * 60
		w.Idle = active + w.Seconds
	}
	return w
}
func (w *sessionWindow) deadline() int64 {
	if w.Idle > 0 {
		return min(w.Idle, w.Expires)
	}
	return w.Expires
}
func (p sessionPolicy) expireInactive(tx *sql.Tx) error {
	_, err := tx.Exec(`UPDATE sessions SET revoked_reason='expired' FROM users u
 WHERE sessions.uid=u.id AND u.contest_id=0 AND sessions.revoked_reason=''
 AND (sessions.created + 3600 * CASE
 WHEN u.role IN ('ADMIN','ROOT') THEN ? WHEN u.role IN ('TA','TEACHER') THEN ? ELSE ? END <= unixepoch()
 OR (? AND sessions.last_active + 60 * CASE
 WHEN u.role IN ('ADMIN','ROOT') THEN ? WHEN u.role IN ('TA','TEACHER') THEN ? ELSE ? END <= unixepoch()))`,
		p.Admin.Hours, p.Staff.Hours, p.Student.Hours, p.IdleEnabled, p.Admin.Minutes, p.Staff.Minutes, p.Student.Minutes)
	return err
}

func recordActivity(q *request) (any, error) {
	var in struct{ UID int64 }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if q.user.ID == 0 || q.user.ID != in.UID || q.window == nil {
		return nil, sessionExpired
	}
	w := q.window
	if w.Idle == 0 {
		return w, nil
	}
	cookie, _ := q.Cookie("oj_session")
	now := time.Now().Unix()
	res, err := q.db.Exec("UPDATE sessions SET last_active=max(last_active,?) WHERE token=? AND uid=? AND revoked_reason='' AND min(expires,?,last_active+?)>unixepoch()", now, digest(cookie.Value), in.UID, w.Expires, w.Seconds)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, sessionExpired
	}
	w.Idle = now + w.Seconds
	return w, nil
}
