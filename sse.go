package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

const (
	sseMaxPerUser = 5
	sseMaxTotal   = 2000
	sseQueueSize  = 32
	ssePingPeriod = 25 * time.Second
)

type sseMessage struct {
	Event string
	ID    string
	Data  string
}

type sseClient struct {
	uid       int64
	ch        chan sseMessage
	done      chan struct{}
	order     uint64
	session   string
	revoked   string
	closeOnce sync.Once
}

func (c *sseClient) close() {
	c.closeOnce.Do(func() { close(c.done) })
}

type notificationHub struct {
	mu       sync.RWMutex
	clients  map[int64]map[*sseClient]struct{}
	total    int
	sequence uint64
	closed   bool
	shutdown chan struct{}
	stopOnce sync.Once
}

func newNotificationHub() *notificationHub {
	return &notificationHub{
		clients:  make(map[int64]map[*sseClient]struct{}),
		shutdown: make(chan struct{}),
	}
}

var errSSEOverload = errors.New("实时通知连接数已达上限")

func (h *notificationHub) Register(uid int64) (*sseClient, error) {
	return h.register(uid, "")
}

func (h *notificationHub) register(uid int64, session string) (*sseClient, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errSSEOverload
	}
	userSet := h.clients[uid]
	if len(userSet) >= sseMaxPerUser {
		var oldest *sseClient
		for existing := range userSet {
			if oldest == nil || existing.order < oldest.order {
				oldest = existing
			}
		}
		if oldest != nil {
			delete(userSet, oldest)
			h.total--
			oldest.close()
		}
	}
	if h.total >= sseMaxTotal {
		return nil, errSSEOverload
	}
	if userSet == nil {
		userSet = make(map[*sseClient]struct{})
		h.clients[uid] = userSet
	}
	h.sequence++
	c := &sseClient{
		uid:     uid,
		ch:      make(chan sseMessage, sseQueueSize),
		done:    make(chan struct{}),
		order:   h.sequence,
		session: session,
	}
	userSet[c] = struct{}{}
	h.total++
	return c, nil
}

func (h *notificationHub) Unregister(c *sseClient) {
	if c == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if userSet, ok := h.clients[c.uid]; ok {
		if _, exists := userSet[c]; exists {
			delete(userSet, c)
			h.total--
			if len(userSet) == 0 {
				delete(h.clients, c.uid)
			}
		}
	}
	c.close()
}

func (h *notificationHub) HasClient(uid int64) bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients[uid]) > 0
}

func (h *notificationHub) OnlineUIDs(uids []int64) []int64 {
	if h == nil || len(uids) == 0 {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.clients) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(uids))
	var out []int64
	for _, uid := range uids {
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		if len(h.clients[uid]) > 0 {
			out = append(out, uid)
		}
	}
	return out
}

func (h *notificationHub) Send(uid int64, msg sseMessage) {
	if h == nil {
		return
	}
	h.mu.Lock()
	userSet := h.clients[uid]
	if len(userSet) == 0 {
		h.mu.Unlock()
		return
	}
	var slow []*sseClient
	for c := range userSet {
		select {
		case c.ch <- msg:
		default:
			slow = append(slow, c)
		}
	}
	for _, c := range slow {
		delete(userSet, c)
		h.total--
		c.close()
	}
	if len(userSet) == 0 {
		delete(h.clients, uid)
	}
	h.mu.Unlock()
}

func (h *notificationHub) BroadcastUnread(uid int64, unread int) {
	if h == nil || !h.HasClient(uid) {
		return
	}
	h.Send(uid, sseMessage{
		Event: "unread",
		Data:  encode(object{"unread": unread}),
	})
}

// Close existing streams without draining messages that are no longer authorized.
// A contest transition closes streams without revoking the login itself.
func (h *notificationHub) disconnect(uid int64, session, code string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	disconnectUser := func(id int64) {
		clients := h.clients[id]
		for c := range clients {
			if session != "" && c.session != session {
				continue
			}
			delete(clients, c)
			h.total--
			c.revoked = code
			c.close()
		}
		if len(clients) == 0 {
			delete(h.clients, id)
		}
	}
	if uid != 0 {
		disconnectUser(uid)
		return
	}
	for id := range h.clients {
		disconnectUser(id)
	}
}

func (h *notificationHub) DisconnectUser(uid int64, code string) {
	if uid > 0 {
		h.disconnect(uid, "", code)
	}
}

func (h *notificationHub) OnlineUsers() []int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]int64, 0, len(h.clients))
	for uid := range h.clients {
		ids = append(ids, uid)
	}
	return ids
}

func (h *notificationHub) CloseAll() {
	if h == nil {
		return
	}
	h.stopOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		for uid, userSet := range h.clients {
			for c := range userSet {
				c.close()
			}
			delete(h.clients, uid)
		}
		h.total = 0
		h.mu.Unlock()
		close(h.shutdown)
	})
}

func writeSSE(w http.ResponseWriter, msg sseMessage) error {
	if msg.ID != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", msg.ID); err != nil {
			return err
		}
	}
	if msg.Event != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", msg.Event); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "data: %s\n\n", msg.Data)
	return err
}

func writeJSONError(w http.ResponseWriter, status int, msg, code string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	body := object{"error": msg}
	if code != "" {
		body["code"] = code
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (a *app) handleNotificationStream(w http.ResponseWriter, r *http.Request) {
	q := &request{Request: r, app: a, w: w}
	user, revokedReason, err := q.sessionState()
	if err != nil {
		log.Printf("sse session: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "服务暂时不可用", "")
		return
	}
	if revokedReason != "" {
		q.cookie("", -1)
		switch revokedReason {
		case "replaced":
			writeJSONError(w, sessionReplaced.status, sessionReplaced.msg, sessionReplaced.code)
		case "contest_expired":
			writeJSONError(w, contestAccountExpired.status, contestAccountExpired.msg, contestAccountExpired.code)
		default:
			writeJSONError(w, sessionKicked.status, sessionKicked.msg, sessionKicked.code)
		}
		return
	}
	if user.ID == 0 {
		writeJSONError(w, http.StatusUnauthorized, "请先登录", "")
		return
	}
	if user.ResetRequired {
		writeJSONError(w, http.StatusForbidden, "请先修改初始密码", "")
		return
	}
	cfg, _ := r.Context().Value(siteConfigKey{}).(config)
	if cfg.ContestMode {
		writeJSONError(w, http.StatusForbidden, "比赛模式下暂不推送站内消息", "")
		return
	}
	if user.ContestID > 0 {
		writeJSONError(w, http.StatusForbidden, "比赛专属账号暂不推送站内消息", "")
		return
	}

	_, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "当前环境不支持流式推送", "")
		return
	}

	cookie, _ := q.Cookie("oj_session") // sessionState already validated it.
	token := digest(cookie.Value)
	client, err := a.hub.register(user.ID, string(token))
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, err.Error(), "")
		return
	}
	defer a.hub.Unregister(client)

	// Register before the definitive check, so a concurrent logout or mode
	// change is observed either here or by the post-commit disconnect.
	var expires int64
	var blocked bool
	err = a.db.QueryRow(`SELECT s.expires,coalesce((SELECT json_extract(value,'$.contestMode') FROM settings WHERE key='public'),0)
 FROM sessions s JOIN users u ON u.id=s.uid LEFT JOIN account_details d ON d.uid=u.id
 WHERE s.token=? AND s.uid=? AND s.expires>unixepoch() AND s.revoked_reason=''
 AND u.state='active' AND u.contest_id=0 AND coalesce(d.reset_required,0)=0`, token, user.ID).Scan(&expires, &blocked)
	if errors.Is(err, sql.ErrNoRows) || blocked {
		writeJSONError(w, http.StatusForbidden, "当前会话暂不可接收通知", "")
		return
	}
	if err != nil {
		writeJSONError(w, 500, "读取会话失败", "")
		return
	}
	expiry := time.Unix(expires, 0)
	timeout := time.NewTimer(time.Until(expiry))
	defer timeout.Stop()
	unread, err := q.unreadNoticeCount(user.ID)
	if err != nil {
		writeJSONError(w, 500, "读取未读消息数失败", "")
		return
	}
	select {
	case <-client.done:
		writeJSONError(w, 403, "连接已失效", "")
		return
	default:
	}

	// 每次写入刷新超时，避免慢连接阻塞关机。
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if err := writeSSE(w, sseMessage{Event: "init", Data: encode(object{"unread": unread})}); err != nil {
		return
	}
	if rc.Flush() != nil {
		return
	}
	_ = rc.SetWriteDeadline(time.Time{})

	ticker := time.NewTicker(ssePingPeriod)
	defer ticker.Stop()

	for {
		var msg sseMessage
		select {
		case <-r.Context().Done():
			return
		case <-a.hub.shutdown:
			return
		case <-timeout.C:
			return
		case <-client.done:
		case msg = <-client.ch:
		case <-ticker.C:
		}
		if !time.Now().Before(expiry) {
			return
		}
		_ = rc.SetWriteDeadline(time.Now().Add(8 * time.Second))
		select {
		case <-client.done:
			if client.revoked != "" {
				_ = writeSSE(w, sseMessage{Event: "session_revoked", Data: encode(object{"code": client.revoked})})
				_ = rc.Flush()
			}
			return
		default:
		}
		if u, _, e := q.sessionState(); e != nil || u.ID != user.ID {
			return
		}
		if msg.Event == "" {
			_, err = fmt.Fprint(w, ": ping\n\n")
		} else {
			err = writeSSE(w, msg)
		}
		if err != nil || rc.Flush() != nil {
			return
		}
		_ = rc.SetWriteDeadline(time.Time{})
	}
}
