package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type mailSettings struct {
	Host     string `json:"smtpHost"`
	Port     int    `json:"smtpPort"`
	Email    string `json:"smtpEmail"`
	Password string `json:"smtpPassword,omitempty"`
	Nickname string `json:"smtpNickname"`
	Security string `json:"smtpSecurity"`
}

func loadMail(q *request) (mailSettings, error) {
	cfg := mailSettings{Port: 587, Security: "TLS"}
	var raw string
	err := q.db.QueryRow("SELECT value FROM settings WHERE key='smtp'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	err = json.Unmarshal([]byte(raw), &cfg)
	return cfg, err
}

func (m mailSettings) valid() bool {
	sender, err := mail.ParseAddress(m.Email)
	return err == nil && sender.Address == m.Email && m.Host != "" && len(m.Host) <= 253 &&
		!strings.ContainsAny(m.Host, " \t\r\n/") && m.Port > 0 && m.Port <= 65535 &&
		len(m.Nickname) <= 100 && !strings.ContainsAny(m.Nickname, "\r\n") &&
		len(m.Password) <= 512 && (m.Security == "TLS" || m.Security == "SSL")
}

func mailRoutes(add registrar) {
	add("GET /api/admin/smtp", root, func(q *request) (any, error) {
		cfg, err := loadMail(q)
		cfg.Password = ""
		return cfg, err
	})
	add("PUT /api/admin/smtp", root, func(q *request) (any, error) {
		var cfg mailSettings
		if err := q.read(&cfg); err != nil {
			return nil, err
		}
		if cfg.Password == "" {
			old, err := loadMail(q)
			if err != nil {
				return nil, err
			}
			if cfg.Host == old.Host && cfg.Email == old.Email {
				cfg.Password = old.Password
			}
		}
		if !cfg.valid() {
			return nil, bad("请检查发件人、SMTP 主机、端口和加密方式")
		}
		_, err := q.db.Exec("INSERT OR REPLACE INTO settings VALUES('smtp',?)", encode(cfg))
		return nil, err
	})
	add("POST /api/admin/smtp/test", root, func(q *request) (any, error) {
		if err := q.limit("mail-test", 3); err != nil {
			return nil, err
		}
		var in struct{ Recipient string }
		if err := q.read(&in); err != nil {
			return nil, err
		}
		addr, err := mail.ParseAddress(in.Recipient)
		if err != nil || addr.Address != in.Recipient {
			return nil, bad("收件人邮箱无效")
		}
		cfg, err := loadMail(q)
		if err != nil {
			return nil, err
		}
		if !cfg.valid() {
			return nil, bad("请先保存 SMTP 设置")
		}
		if err = sendMail(q.Context(), cfg, addr, "HnieOJ 邮件测试", "HnieOJ SMTP test."); err != nil {
			return nil, bad("邮件发送失败，请检查服务器地址、TLS、账号、授权码及收件地址")
		}
		return nil, nil
	})
}

func sendMail(ctx context.Context, cfg mailSettings, to *mail.Address, subject, body string) error {
	deadline := time.Now().Add(10 * time.Second)
	dialer := net.Dialer{Deadline: deadline}
	tlsConfig := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	if cfg.Security == "SSL" {
		conn = tls.Client(conn, tlsConfig)
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if cfg.Security == "TLS" {
		if err = client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if cfg.Password != "" {
		if err = client.Auth(smtp.PlainAuth("", cfg.Email, cfg.Password, cfg.Host)); err != nil {
			return err
		}
	}
	if err = client.Mail(cfg.Email); err != nil {
		return err
	}
	if err = client.Rcpt(to.Address); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	from := mail.Address{Name: cfg.Nickname, Address: cfg.Email}
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", from.String(), to.String(), mime.QEncoding.Encode("UTF-8", subject))
	if err != nil {
		return err
	}
	encoded := quotedprintable.NewWriter(writer)
	if _, err = encoded.Write([]byte(body + "\r\n")); err != nil {
		return err
	}
	if err = encoded.Close(); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}
