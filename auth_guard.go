package main

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"
)

type loginFailure struct {
	count       int
	last, until time.Time
}
type loginGuard struct {
	mu       sync.Mutex
	attempts map[string]loginFailure
	sweep    time.Time
	slots    chan struct{}
}

// Bound expensive password checks independently from shared campus IP quotas.
func (q *request) startLogin(name string) (func(bool), error) {
	g := &q.loginGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if g.slots == nil {
		g.slots = make(chan struct{}, 8)
		g.attempts = make(map[string]loginFailure)
	}
	if now.After(g.sweep) {
		for k, v := range g.attempts {
			if now.Sub(v.last) > 15*time.Minute {
				delete(g.attempts, k)
			}
		}
		g.sweep = now.Add(time.Minute)
	}
	keys := []string{"account:" + name, "origin:" + clientIP(q) + ":" + name}
	for _, key := range keys {
		if wait := g.attempts[key].until.Sub(now); wait > 0 {
			sec := int(wait/time.Second) + 1
			q.w.Header().Set("Retry-After", fmt.Sprint(sec))
			return nil, problemError{429, fmt.Sprintf("尝试次数过多，请在 %d 秒后重试", sec)}
		}
	}
	select {
	case g.slots <- struct{}{}:
	default:
		q.w.Header().Set("Retry-After", "2")
		return nil, problemError{429, "登录请求较多，请在 2 秒后重试"}
	}
	return func(ok bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		<-g.slots
		for i, k := range keys {
			if ok {
				delete(g.attempts, k)
				continue
			}
			v := g.attempts[k]
			if v.count == 0 && len(g.attempts) >= 50000 {
				continue
			}
			v.count++
			v.last = time.Now()
			threshold := []int{10, 5}[i]
			if v.count >= threshold {
				v.until = v.last.Add(time.Second * (5 << min(6, v.count-threshold)))
			}
			g.attempts[k] = v
		}
	}, nil
}

func requestRegistrationCode(q *request) (any, error) {
	cfg, err := q.emailDelivery()
	if err != nil {
		return nil, err
	}
	if err = q.limit("register-mail", 30); err != nil {
		return nil, err
	}
	var in struct{ Email string }
	if err = q.read(&in); err != nil {
		return nil, err
	}
	email := strings.TrimSpace(in.Email)
	c := q.Context().Value(siteConfigKey{}).(config)
	if err = c.checkEmail(email); err != nil {
		return nil, err
	}
	if !validAccountEmail(email) {
		return nil, bad("请填写有效邮箱")
	}
	code := rand.Text()
	secret := digest(code)
	err = transaction(q.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM registration_codes WHERE created<=unixepoch()-900"); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO registration_codes(email,token) VALUES(?,?)
 ON CONFLICT(email) DO UPDATE SET token=excluded.token,created=unixepoch(),attempts=0
 WHERE created<=unixepoch()-60`, email, secret)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return problemError{429, "请在 60 秒后重新获取验证码"}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	select {
	case q.accountMail <- accountMailJob{cfg, email, "HnieOJ 注册验证", "你的验证码为 " + code + "  请在 15 分钟内完成注册，请勿转发。"}:
		return nil, nil
	default:
		if _, err = q.db.Exec("DELETE FROM registration_codes WHERE email=? AND token=?", email, secret); err != nil {
			return nil, err
		}
		return nil, problemError{503, "邮件队列繁忙，请稍后重试"}
	}
}

func (a *app) registrationNotice(tx *sql.Tx, uid int64) (*PendingNotification, error) {
	ids, err := list(tx, func(s scanner) (int64, error) { var id int64; err := s.Scan(&id); return id, err }, "SELECT id FROM users WHERE state='active' AND role IN ('ADMIN','ROOT')")
	if err != nil {
		return nil, err
	}
	return a.CreateNoticeTx(tx, NoticeInput{Category: NoticeSystem, Title: "有新的注册申请", Body: fmt.Sprintf("账号 #%d 已提交注册申请，请前往用户管理审核。", uid), Link: "/admin/user/registration", RecipientIDs: ids})
}
