package main

import (
	"database/sql"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// NoticeCategory 表示站内通知的统一类型，供后台发布与各业务模块复用。
type NoticeCategory string

const (
	NoticeSystem   NoticeCategory = "SYSTEM"   // 系统通知
	NoticeUrgent   NoticeCategory = "URGENT"   // 紧急通知
	NoticeActivity NoticeCategory = "ACTIVITY" // 活动通知
	NoticeAcademic NoticeCategory = "ACADEMIC" // 教务通知
)

func normalizeNoticeCategory(raw string) NoticeCategory {
	cat := NoticeCategory(strings.ToUpper(strings.TrimSpace(raw)))
	switch cat {
	case NoticeSystem, NoticeUrgent, NoticeActivity, NoticeAcademic:
		return cat
	default:
		return NoticeSystem
	}
}

func noticeCategoryLabel(cat NoticeCategory) string {
	switch cat {
	case NoticeUrgent:
		return "紧急通知"
	case NoticeActivity:
		return "活动通知"
	case NoticeAcademic:
		return "教务通知"
	default:
		return "系统通知"
	}
}

func validateNoticeLink(raw string) (string, error) {
	link := strings.TrimSpace(raw)
	if link == "" {
		return "", nil
	}
	if len(link) > 300 || !strings.HasPrefix(link, "/") || strings.HasPrefix(link, "//") || strings.ContainsAny(link, "\r\n\\") {
		return "", bad("通知跳转链接仅支持站内相对路径")
	}
	return link, nil
}

var mdStripRe = regexp.MustCompile("(?m)(```[\\s\\S]*?```|`[^`]*`|!\\[[^\\]]*\\]\\([^)]*\\)|\\[([^\\]]*)\\]\\([^)]*\\)|[#>*_~\\-]+)")

// Fit the generated title only. Keep the original business title intact.
func noticeTitleWith(prefix, title, suffix string) string {
	const ellipsis = "…"
	if len(prefix)+len(title)+len(suffix) > 240 {
		n := 240 - len(prefix) - len(suffix) - len(ellipsis)
		for n > 0 && !utf8.RuneStart(title[n]) {
			n--
		}
		title = title[:n] + ellipsis
	}
	return prefix + title + suffix
}

func plainSummary(body string, maxRunes int) string {
	s := mdStripRe.ReplaceAllStringFunc(body, func(m string) string {
		if strings.HasPrefix(m, "[") {
			if idx := strings.Index(m, "]("); idx > 1 {
				return m[1:idx]
			}
		}
		return " "
	})
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}

// NoticeInput 是跨模块发送站内通知的统一入参。
type NoticeInput struct {
	SenderUID    int64
	Category     NoticeCategory
	Title        string
	Body         string
	Link         string
	RecipientIDs []int64
}

// NotificationEvent 是通过 SSE 推向在线前端的统一通知事件载荷。
type NotificationEvent struct {
	ID            int64          `json:"id"`
	Category      NoticeCategory `json:"category"`
	CategoryLabel string         `json:"categoryLabel"`
	Title         string         `json:"title"`
	Summary       string         `json:"summary"`
	Link          string         `json:"link,omitempty"`
	Created       int64          `json:"created"`
	Unread        int            `json:"unread"`
}

// PendingNotification 保存事务内写入但尚未推送的通知，必须在 tx.Commit() 成功后调用 PublishPending。
type PendingNotification struct {
	Event      NotificationEvent
	Recipients []int64
}

// CreateNoticeTx 在调用方事务内原子写入通知记录与投递明细，自动去重并仅投递给启用账号。
// 若无有效接收者，返回 (nil, nil)，不插入空通知。
func (a *app) CreateNoticeTx(tx *sql.Tx, in NoticeInput) (*PendingNotification, error) {
	title := strings.TrimSpace(in.Title)
	body := strings.TrimSpace(in.Body)
	if title == "" || len(title) > 240 || body == "" || len(body) > 32768 {
		return nil, bad("请检查通知标题和内容")
	}
	link, err := validateNoticeLink(in.Link)
	if err != nil {
		return nil, err
	}
	if len(in.RecipientIDs) == 0 {
		return nil, nil
	}
	dedup := make([]int64, 0, len(in.RecipientIDs))
	seen := make(map[int64]struct{}, len(in.RecipientIDs))
	for _, uid := range in.RecipientIDs {
		if uid <= 0 {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		dedup = append(dedup, uid)
	}
	if len(dedup) == 0 {
		return nil, nil
	}
	activeIDs, err := list(tx, func(s scanner) (int64, error) {
		var id int64
		err := s.Scan(&id)
		return id, err
	}, "SELECT id FROM users WHERE state='active' AND id IN (SELECT value FROM json_each(?))", encode(dedup))
	if err != nil {
		return nil, err
	}
	if len(activeIDs) == 0 {
		return nil, nil
	}
	sender := in.SenderUID
	if sender <= 0 {
		if err := tx.QueryRow("SELECT id FROM users WHERE role='ROOT' ORDER BY id LIMIT 1").Scan(&sender); err != nil {
			sender = activeIDs[0]
		}
	}
	cat := normalizeNoticeCategory(string(in.Category))
	now := time.Now().Unix()
	res, err := tx.Exec(
		"INSERT INTO posts(kind,uid,title,body,category,link,targeted,created) VALUES('notice',?,?,?,?,?,1,?)",
		sender, title, body, string(cat), link, now,
	)
	if err != nil {
		return nil, err
	}
	postID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	stmt, err := tx.Prepare("INSERT OR IGNORE INTO deliveries(post,uid) VALUES(?,?)")
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, uid := range activeIDs {
		if _, err := stmt.Exec(postID, uid); err != nil {
			return nil, err
		}
	}
	return &PendingNotification{
		Event: NotificationEvent{
			ID:            postID,
			Category:      cat,
			CategoryLabel: noticeCategoryLabel(cat),
			Title:         title,
			Summary:       plainSummary(body, 120),
			Link:          link,
			Created:       now,
		},
		Recipients: activeIDs,
	}, nil
}

// PublishPending 仅对当前在线（存在于 SSE Hub）的接收者查询权威未读数并异步推送，严禁对离线用户查库。
func (a *app) PublishPending(pending ...*PendingNotification) {
	if a == nil || a.hub == nil {
		return
	}
	q := &request{app: a}
	for _, p := range pending {
		if p == nil || len(p.Recipients) == 0 {
			continue
		}
		online := a.hub.OnlineUIDs(p.Recipients)
		if len(online) == 0 {
			continue
		}
		idStr := strconv.FormatInt(p.Event.ID, 10)
		for _, uid := range online {
			unread, err := q.unreadNoticeCount(uid)
			if err != nil {
				unread = 0
			}
			ev := p.Event
			ev.Unread = unread
			a.hub.Send(uid, sseMessage{
				Event: "notice",
				ID:    idStr,
				Data:  encode(ev),
			})
		}
	}
}

// SendNotification 使用独立短事务写入通知并在提交后推送至在线用户。
func (a *app) SendNotification(in NoticeInput) (int64, error) {
	var pending *PendingNotification
	err := transaction(a.db, func(tx *sql.Tx) error {
		var err error
		pending, err = a.CreateNoticeTx(tx, in)
		return err
	})
	if err != nil {
		return 0, err
	}
	if pending == nil {
		return 0, nil
	}
	a.PublishPending(pending)
	return pending.Event.ID, nil
}

// IsValidNoticeCategory 检查外部传入的通知类型是否合法。
func IsValidNoticeCategory(raw string) bool {
	return slices.Contains([]string{
		string(NoticeSystem),
		string(NoticeUrgent),
		string(NoticeActivity),
		string(NoticeAcademic),
	}, strings.ToUpper(strings.TrimSpace(raw)))
}
