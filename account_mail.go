package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"net/mail"
	"strings"
)

type accountMailJob struct {
	settings                   mailSettings
	destination, subject, body string
}

func (a *app) accountMailWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.accountMail:
			if err := sendMail(ctx, job.settings, &mail.Address{Address: job.destination}, job.subject, job.body); err != nil {
				log.Print("account email delivery failed")
			}
		}
	}
}

func accountMailRoutes(add registrar) {
	add("POST /api/auth/register/code", guest, requestRegistrationCode)
	add("POST /api/me/email/verify/request", student, requestEmailVerification)
	add("POST /api/me/email/verify/confirm", student, confirmEmailVerification)
	add("POST /api/auth/password-reset/request", guest, requestPasswordReset)
	add("POST /api/auth/password-reset/confirm", guest, confirmPasswordReset)
}

func validAccountEmail(value string) bool {
	if len(value) > 254 {
		return false
	}
	email, err := mail.ParseAddress(value)
	return err == nil && email.Address == value
}

func (q *request) emailDelivery() (mailSettings, error) {
	cfg := q.Context().Value(siteConfigKey{}).(config)
	enabled := cfg.AccountEmail
	if strings.HasPrefix(q.URL.Path, "/api/auth/password-reset/") {
		enabled = cfg.PasswordReset
	}
	if q.URL.Path == "/api/auth/register/code" {
		enabled = cfg.RegistrationEmail && cfg.Registration != "closed"
	}
	if !enabled {
		return mailSettings{}, missing
	}
	settings, err := loadMail(q)
	if err != nil {
		return settings, err
	}
	if !settings.valid() {
		return settings, problemError{503, "邮件服务暂不可用"}
	}
	return settings, nil
}

func (q *request) issueAccountMail(cfg mailSettings, uid int64, email, purpose string) error {
	value := rand.Text()
	secret := digest(value)
	result, err := q.db.Exec(`INSERT INTO account_mail_tokens(uid,purpose,email,token,expires)
 SELECT u.id,?,u.email,?,unixepoch()+900 FROM users u
 WHERE u.id=? AND u.email=? AND u.state='active'
 AND coalesce((SELECT CASE WHEN ?='reset' THEN coalesce(json_extract(value,'$.passwordResetEnabled'),json_extract(value,'$.accountEmailEnabled')) ELSE json_extract(value,'$.accountEmailEnabled') END FROM settings WHERE key='public'),0)
 AND (?='verify' OR EXISTS(SELECT 1 FROM verified_emails v WHERE v.uid=u.id AND v.email=u.email))
 ON CONFLICT(uid,purpose) DO UPDATE SET email=excluded.email,token=excluded.token,created=unixepoch(),expires=excluded.expires
 WHERE account_mail_tokens.created<=unixepoch()-60`, purpose, secret, uid, email, purpose, purpose)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return err
	}
	subject := "HnieOJ 邮箱验证"
	if purpose == "reset" {
		subject = "HnieOJ 密码找回"
	}
	body := "你的验证码为 " + value + "\r\n\r\n验证码在 15 分钟内有效，只能使用一次。请在你发起操作的 HnieOJ 页面输入。"
	select {
	case q.accountMail <- accountMailJob{cfg, email, subject, body}:
		return nil
	default:
		_, err = q.db.Exec("DELETE FROM account_mail_tokens WHERE token=?", secret)
		return err
	}
}

func requestEmailVerification(q *request) (any, error) {
	cfg, err := q.emailDelivery()
	if err != nil {
		return nil, err
	}
	if err = q.limit("verify-email-request", 5); err != nil {
		return nil, err
	}
	var in struct{ Password string }
	if err = q.read(&in); err != nil {
		return nil, err
	}
	if !validAccountEmail(q.user.Email) {
		return nil, bad("请先填写邮箱并完成资料审核")
	}
	var stored string
	if err = q.db.QueryRow("SELECT password FROM users WHERE id=?", q.user.ID).Scan(&stored); err != nil {
		return nil, err
	}
	if len(in.Password) > 128 || !matches(in.Password, stored) {
		return nil, bad("当前密码错误")
	}
	return nil, q.issueAccountMail(cfg, q.user.ID, q.user.Email, "verify")
}

func confirmEmailVerification(q *request) (any, error) {
	if _, err := q.emailDelivery(); err != nil {
		return nil, err
	}
	if err := q.limit("verify-email-confirm", 10); err != nil {
		return nil, err
	}
	var in struct{ Code string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	secret := digest(strings.TrimSpace(in.Code))
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM account_mail_tokens WHERE uid=? AND purpose='verify' AND token=? AND expires>unixepoch()
  AND email IN(SELECT email FROM users WHERE id=? AND state='active')`, q.user.ID, secret, q.user.ID)
		if err = changed(result, err); errors.Is(err, missing) {
			return bad("验证码无效或已过期")
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO verified_emails(uid,email) SELECT id,email FROM users WHERE id=?
   ON CONFLICT(uid) DO UPDATE SET email=excluded.email,verified=unixepoch()`, q.user.ID)
		return err
	})
}

func requestPasswordReset(q *request) (any, error) {
	cfg, err := q.emailDelivery()
	if err != nil {
		return nil, err
	}
	if err = q.limit("password-reset-request", 5); err != nil {
		return nil, err
	}
	var in struct{ Username, Email string }
	if err = q.read(&in); err != nil {
		return nil, err
	}
	var uid int64
	var email string
	err = q.db.QueryRow(`SELECT u.id,v.email FROM users u JOIN verified_emails v ON v.uid=u.id AND v.email=u.email
 WHERE u.username=? AND v.email=? COLLATE NOCASE AND u.state='active'`,
		strings.TrimSpace(in.Username), strings.TrimSpace(in.Email)).Scan(&uid, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, q.issueAccountMail(cfg, uid, email, "reset")
}

func confirmPasswordReset(q *request) (any, error) {
	if _, err := q.emailDelivery(); err != nil {
		return nil, err
	}
	if err := q.limit("password-reset-confirm", 10); err != nil {
		return nil, err
	}
	var in struct{ Code, Password string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.Password) < 8 || len(in.Password) > 128 {
		return nil, bad("密码长度须为 8 到 128 字节")
	}
	secret := digest(strings.TrimSpace(in.Code))
	const eligible = `SELECT t.uid FROM account_mail_tokens t JOIN users u ON u.id=t.uid AND u.email=t.email
 JOIN verified_emails v ON v.uid=u.id AND v.email=t.email
 WHERE t.token=? AND t.purpose='reset' AND t.expires>unixepoch() AND u.state='active'`
	var uid int64
	err := q.db.QueryRow(eligible, secret).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bad("验证码无效或已过期")
	}
	if err != nil {
		return nil, err
	}
	hashed, err := passwordHash(in.Password)
	if err != nil {
		return nil, err
	}
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := tx.QueryRow(eligible, secret).Scan(&uid); errors.Is(err, sql.ErrNoRows) {
			return bad("验证码无效或已过期")
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM account_mail_tokens WHERE uid=?", uid); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE users SET password=? WHERE id=?", hashed, uid); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE account_details SET reset_required=0 WHERE uid=?", uid); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE uid=?", uid)
		return err
	})
	if err == nil {
		q.hub.DisconnectUser(uid, "SESSION_KICKED")
	}
	return nil, err
}
