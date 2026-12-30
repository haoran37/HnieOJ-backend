package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type post struct {
	Avatar      string `json:"avatar,omitempty"`
	ReadAt      int64  `json:"readAt"`
	Category    string `json:"category"`
	Starts      int64  `json:"starts"`
	Ends        int64  `json:"ends"`
	RequireRead bool   `json:"requireRead"`
	Direction   int    `json:"direction"`
	Problem     string `json:"problem"`
	Views       int    `json:"views"`
	ID          int64  `json:"id"`
	Kind        string `json:"kind"`
	User        int64  `json:"user"`
	Author      string `json:"author"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Parent      int64  `json:"parent"`
	Recipient   int64  `json:"recipient"`
	Pinned      bool   `json:"pinned"`
	Published   bool   `json:"published"`
	Created     int64  `json:"created"`
	Modified    int64  `json:"modified"`
	Votes       int    `json:"votes"`
	Voted       bool   `json:"voted"`
	Replies     int    `json:"replies"`
	Delivered   int    `json:"delivered,omitempty"`
	Link        string `json:"link,omitempty"`
	AckCount    int    `json:"ackCount,omitempty"`
	ReadCount   int    `json:"readCount,omitempty"`
}

const noticeRecipientSQL = `((p.recipient IS NULL AND p.targeted=0)
 OR p.recipient=? OR EXISTS(SELECT 1 FROM deliveries WHERE post=p.id AND uid=?))`

const postAuthor = `CASE WHEN p.kind IN ('discuss','answer','comment')
 THEN coalesce(nullif(nullif(trim(u.name),''),u.username COLLATE NOCASE),'匿名用户')
 ELSE u.username END`

const postSQL = `SELECT coalesce((SELECT read_at FROM notice_reads WHERE post=p.id AND uid=?),0),p.category,p.starts,p.ends,p.require_read,p.problem,p.views,p.id,p.kind,p.uid,` + postAuthor + `,` + avatarURL + `,p.title,p.body,coalesce(p.parent,0),coalesce(p.recipient,0),p.pinned,p.published,p.created,coalesce(nullif(p.modified,0),p.created),
 (SELECT coalesce(sum(direction),0) FROM votes WHERE post=p.id) AS vote_total,coalesce((SELECT direction FROM votes WHERE post=p.id AND uid=?),0),
 (SELECT count(*) FROM posts WHERE parent=p.id AND published) AS reply_total,
 (SELECT count(*) FROM deliveries WHERE post=p.id) AS delivered_total,
 p.link,
 (SELECT count(*) FROM notice_reads WHERE post=p.id) AS read_total
 FROM posts p JOIN users u ON u.id=p.uid
 WHERE ((p.published AND (p.kind<>'announcement'
         OR (p.starts<=unixepoch() AND (p.ends=0 OR p.ends>unixepoch())))
         AND (p.kind<>'discuss' OR p.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=p.problem AND public))) OR ?)
   AND (p.kind!='notice' OR (?>0 AND ` + noticeRecipientSQL + `) OR ?) `

func scanPost(s scanner) (p post, err error) {
	var readTotal int
	err = s.Scan(&p.ReadAt, &p.Category, &p.Starts, &p.Ends, &p.RequireRead, &p.Problem, &p.Views, &p.ID, &p.Kind, &p.User, &p.Author, &p.Avatar, &p.Title, &p.Body, &p.Parent, &p.Recipient, &p.Pinned, &p.Published, &p.Created, &p.Modified, &p.Votes, &p.Direction, &p.Replies, &p.Delivered, &p.Link, &readTotal)
	p.Voted = p.Direction == 1
	if p.Kind == "announcement" {
		p.AckCount = readTotal
	} else if p.Kind == "notice" {
		p.ReadCount = readTotal
	}
	return
}

func (q *request) postArgs() []any {
	return []any{q.user.ID, q.user.ID, q.user.level() >= admin && (q.param("manage") == "1" || q.Method != "GET"), q.user.ID, q.user.ID, q.user.ID, q.user.level() >= admin && q.param("manage") == "1"}
}

func (q *request) getPost(id int64) (post, error) {
	p, err := scanPost(q.db.QueryRow(postSQL+" AND p.id=?", append(q.postArgs(), id)...))
	if err == nil && p.Parent != 0 {
		_, err = q.getPost(p.Parent)
	}
	return p, err
}

func (q *request) siteConfig() config {
	if cfg, ok := q.Context().Value(siteConfigKey{}).(config); ok {
		return cfg
	}
	return config{DiscussEnabled: true, DiscussPostingEnabled: true}
}

func isDiscussKind(kind string) bool {
	return kind == "discuss" || kind == "answer" || kind == "comment"
}

func posts(q *request) (any, error) {
	size, offset := q.page()
	cfg := q.siteConfig()
	isAdminManage := q.user.level() >= admin && q.param("manage") == "1"
	query := postSQL
	args := q.postArgs()
	if parent := number(q.param("parent")); parent > 0 {
		parentPost, err := q.getPost(parent)
		if err != nil {
			return nil, err
		}
		if isDiscussKind(parentPost.Kind) && !cfg.DiscussEnabled && !isAdminManage {
			return nil, problemError{403, "站点已关闭讨论功能"}
		}
		query += " AND p.parent=?"
		if q.param("sort") == "Votes" {
			query += " ORDER BY vote_total DESC,p.id"
		} else {
			query += " ORDER BY p.id"
		}
		args = append(args, parent)
	} else {
		if pid := q.param("problem"); pid != "" {
			query += " AND p.problem=?"
			args = append(args, pid)
		}
		if id := number(q.param("exclude")); id > 0 {
			query += " AND p.id<>?"
			args = append(args, id)
		}
		if id := number(q.param("user")); id > 0 {
			query += " AND p.uid=?"
			args = append(args, id)
		}
		if q.param("category") == "Site" {
			query += " AND p.problem=''"
		}
		if q.param("category") == "Problem" {
			query += " AND p.problem!=''"
		}
		kind := q.param("kind")
		if kind == "news" {
			return nil, bad("新闻模块已下线，请使用公告")
		}
		if isDiscussKind(kind) && !cfg.DiscussEnabled && !isAdminManage {
			return nil, problemError{403, "站点已关闭讨论功能"}
		}
		if editorialPost(kind) && q.user.level() >= admin && q.param("manage") == "1" {
			switch q.param("state") {
			case "hidden":
				query += " AND NOT p.published"
			case "scheduled":
				query += " AND p.published AND p.starts>unixepoch()"
			case "visible":
				query += " AND p.published AND p.starts<=unixepoch() AND (p.ends=0 OR p.ends>unixepoch())"
			case "expired":
				query += " AND p.published AND p.ends>0 AND p.ends<=unixepoch()"
			}
		}
		query += " AND p.parent IS NULL AND p.kind=? AND instr(lower(title||' '||" + postAuthor + "||' '||p.problem),lower(?))>0 ORDER BY p.pinned DESC,p.id DESC"
		args = append(args, kind, strings.TrimSpace(q.param("q")))
	}
	if q.param("sort") == "Hot" {
		query = strings.Replace(query, "p.pinned DESC,p.id DESC", "p.pinned DESC,reply_total DESC,p.id DESC", 1)
	}
	return listPageRead(q, func(s scanner) (post, error) {
		p, err := scanPost(s)
		if err == nil && (q.user.level() < admin || q.param("manage") != "1") {
			p.AckCount = 0
			p.ReadCount = 0
		}
		return p, err
	}, query+" LIMIT ? OFFSET ?", append(args, size, offset)...)
}

func savePost(q *request) (any, error) {
	if err := q.limit("post", 20); err != nil {
		return nil, err
	}
	var input struct {
		post
		Problem   *string `json:"problem"`
		Published *bool   `json:"published"`
		Link      *string `json:"link"`
	}
	if err := q.read(&input); err != nil {
		return nil, err
	}
	p := input.post
	if input.Link != nil {
		link, err := validateNoticeLink(*input.Link)
		if err != nil {
			return nil, err
		}
		p.Link = link
		input.Link = &link
	}
	if input.Published != nil {
		p.Published = *input.Published
	}
	if input.Problem != nil {
		p.Problem = strings.TrimSpace(*input.Problem)
	}
	p.Title = strings.TrimSpace(p.Title)
	if p.Starts < 0 || (p.Ends != 0 && p.Ends <= p.Starts) || len(p.Category) > 40 {
		return nil, bad("请检查公告类型或时间")
	}

	if len(p.Title) > 240 || len(p.Body) > 128<<10 || strings.TrimSpace(p.Body) == "" || q.Method == "POST" && p.Parent == 0 && p.Title == "" {
		return nil, bad("请检查标题和正文")
	}
	staff := q.user.level() >= admin
	cfg := q.siteConfig()
	if q.Method == "PUT" {
		prev, err := q.getPost(q.id())
		if err != nil {
			return nil, err
		}
		if prev.Kind != "notice" {
			input.Link = nil
		}
		if !staff && isDiscussKind(prev.Kind) {
			if !cfg.DiscussEnabled {
				return nil, problemError{403, "站点已关闭讨论功能"}
			}
			if !cfg.DiscussPostingEnabled {
				return nil, problemError{403, "站点当前暂停发布讨论与评论"}
			}
		}
		if !staff && (prev.User != q.user.ID || editorialPost(prev.Kind) || prev.Kind == "notice") {
			return nil, denied
		}
		publication := input.Published
		if !staff {
			p.Pinned = prev.Pinned
			publication = nil
		}
		if prev.Parent != 0 {
			p.Published = true
			publication = &p.Published
		}
		if prev.Parent == 0 && p.Title == "" {
			return nil, bad("请检查标题和正文")
		}
		problem := prev.Problem
		if staff && prev.Kind == "discuss" && input.Problem != nil {
			problem = p.Problem
		}
		return nil, transaction(q.db, func(tx *sql.Tx) error {
			if problem != "" && problem != prev.Problem {
				var exists bool
				if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM problems WHERE id=? AND public)", problem).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return bad("只能关联公开题目")
				}
			}
			if err := changed(tx.Exec("UPDATE posts SET link=coalesce(?,link),title=?,body=?,pinned=?,published=coalesce(?,published),category=?,starts=?,ends=?,require_read=?,problem=?,modified=unixepoch() WHERE id=?", input.Link, p.Title, p.Body, p.Pinned, publication, p.Category, p.Starts, p.Ends, p.RequireRead, problem, prev.ID)); err != nil {
				return err
			}
			if err := q.bindImages(tx, "posts", prev.ID, p.Body); err != nil {
				return err
			}
			if staff && prev.Kind == "discuss" {
				if publication == nil {
					p.Published = prev.Published
				}
				return audit(tx, q.user, "discussion.update", object{"id": prev.ID, "problem": problem, "published": p.Published, "pinned": p.Pinned})
			}
			if prev.Kind == "announcement" && p.RequireRead && (!prev.RequireRead || p.Title != prev.Title || p.Body != prev.Body) {
				if _, err := tx.Exec("DELETE FROM notice_reads WHERE post=?", prev.ID); err != nil {
					return err
				}
			}
			if editorialPost(prev.Kind) {
				return audit(tx, q.user, prev.Kind+".update", object{"id": prev.ID})
			}
			return nil
		})
	}
	if p.Parent > 0 {
		prev, err := q.getPost(p.Parent)
		if err != nil {
			return nil, err
		}
		if prev.Kind != "discuss" && prev.Kind != "answer" {
			return nil, bad("此内容不支持回复")
		}
		if !staff {
			if !cfg.DiscussEnabled {
				return nil, problemError{403, "站点已关闭讨论功能"}
			}
			if !cfg.DiscussPostingEnabled {
				return nil, problemError{403, "站点当前暂停发布讨论与评论"}
			}
		}
		p.Kind = "answer"
		if prev.Kind == "answer" {
			p.Kind = "comment"
		}
		p.Published = true
		p.Pinned = false
	} else if p.Kind == "news" {
		return nil, bad("新闻模块已下线，请使用公告")
	} else if p.Kind == "discuss" {
		if !staff {
			if !cfg.DiscussEnabled {
				return nil, problemError{403, "站点已关闭讨论功能"}
			}
			if !cfg.DiscussPostingEnabled {
				return nil, problemError{403, "站点当前暂停发布讨论与评论"}
			}
			p.Pinned = false
			p.Published = true
		}
	} else if !staff || !slices.Contains([]string{"announcement", "notice"}, p.Kind) {
		return nil, denied
	}
	if p.Kind != "notice" {
		p.Link = ""
		p.Recipient = 0
	}
	if p.Problem != "" {
		var id string
		if err := q.db.QueryRow("SELECT id FROM problems WHERE public AND id=?", p.Problem).Scan(&id); err != nil {
			return nil, bad("只能关联公开题目")
		}
	}
	stmt := "INSERT INTO posts(problem,kind,uid,title,body,parent,recipient,pinned,published,category,starts,ends,require_read,link) VALUES(?,?,?,?,?,nullif(?,0),nullif(?,0),?,?,?,?,?,?,?)"
	args := []any{p.Problem, p.Kind, q.user.ID, p.Title, p.Body, p.Parent, p.Recipient, p.Pinned, p.Published, p.Category, p.Starts, p.Ends, p.RequireRead, p.Link}
	if p.Parent > 0 {
		var id int64
		var pending *PendingNotification
		err := transaction(q.db, func(tx *sql.Tx) error {
			if err := tx.QueryRow(stmt+" RETURNING id", args...).Scan(&id); err != nil {
				return err
			}
			if err := q.bindImages(tx, "posts", id, p.Body); err != nil {
				return err
			}
			var prevUID, prevParent int64
			var prevKind, prevTitle string
			if err := tx.QueryRow("SELECT uid,coalesce(parent,0),kind,title FROM posts WHERE id=?", p.Parent).Scan(&prevUID, &prevParent, &prevKind, &prevTitle); err != nil {
				return err
			}
			if prevUID != q.user.ID {
				topicID := p.Parent
				noticeTitle := "你的讨论收到新回答"
				if prevKind == "answer" && prevParent > 0 {
					topicID = prevParent
					noticeTitle = "你的回答收到新评论"
				}
				if strings.TrimSpace(prevTitle) != "" && prevKind == "discuss" {
					noticeTitle = noticeTitleWith("你的讨论「", prevTitle, "」收到新回答")
				}
				display := strings.TrimSpace(q.user.Name)
				if display == "" || strings.EqualFold(display, q.user.Username) {
					display = "匿名用户"
				}
				var nErr error
				pending, nErr = q.CreateNoticeTx(tx, NoticeInput{
					SenderUID:    q.user.ID,
					Category:     NoticeActivity,
					Title:        noticeTitle,
					Body:         display + " 回复了你的内容：\n\n" + plainSummary(p.Body, 160),
					Link:         fmt.Sprintf("/discuss/%d", topicID),
					RecipientIDs: []int64{prevUID},
				})
				if nErr != nil {
					return nErr
				}
			}
			return nil
		})
		if err == nil {
			q.PublishPending(pending)
		}
		return object{"id": id}, err
	}
	var id int64
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := tx.QueryRow(stmt+" RETURNING id", args...).Scan(&id); err != nil {
			return err
		}
		if err := q.bindImages(tx, "posts", id, p.Body); err != nil {
			return err
		}
		if !editorialPost(p.Kind) {
			return nil
		}
		return audit(tx, q.user, p.Kind+".create", object{"id": id, "published": p.Published})
	})
	return object{"id": id}, err
}

func vote(q *request) (any, error) {
	var in struct {
		Direction *int    `json:"direction"`
		RequestID *string `json:"requestId"`
	}
	if q.ContentLength != 0 {
		if err := q.read(&in); err != nil {
			return nil, err
		}
	}
	target := 1
	if in.Direction != nil {
		target = *in.Direction
	}
	if target < -1 || target > 1 || (in.RequestID == nil && target == 0) {
		return nil, bad("无效操作")
	}
	if in.RequestID != nil && (in.Direction == nil || len(*in.RequestID) > 128 || strings.TrimSpace(*in.RequestID) == "") {
		return nil, bad("请提供有效的投票方向和请求号")
	}
	id, reader := q.id(), q.user.ID
	var response json.RawMessage
	err := transaction(q.db, func(tx *sql.Tx) error {
		if in.RequestID != nil {
			result, err := tx.Exec("INSERT INTO contribution_request(reader,request_id,post,direction) VALUES(?,?,?,?) ON CONFLICT(reader,request_id) DO NOTHING", reader, *in.RequestID, id, target)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				var saved string
				var post int64
				var direction int
				if err := tx.QueryRow("SELECT post,direction,response FROM contribution_request WHERE reader=? AND request_id=?", reader, *in.RequestID).Scan(&post, &direction, &saved); err != nil {
					return err
				}
				if id != post || target != direction {
					return problemError{409, "请求号已用于其他投票操作"}
				}
				response = json.RawMessage(saved)
				return nil
			}
		}
		var p post
		for current := id; current != 0; {
			item, err := scanPost(tx.QueryRow(postSQL+" AND p.id=?", append(q.postArgs(), current)...))
			if err != nil {
				return err
			}
			if current == id {
				p = item
			}
			current = item.Parent
		}
		if p.ID == 0 {
			return missing
		}
		if isDiscussKind(p.Kind) {
			if q.user.level() < admin {
				cfg := q.siteConfig()
				if !cfg.DiscussEnabled {
					return problemError{403, "站点已关闭讨论功能"}
				}
				if !cfg.DiscussPostingEnabled {
					return problemError{403, "站点当前暂停发布讨论与评论"}
				}
			}
			if in.RequestID != nil && target != 0 && p.User == reader {
				return problemError{403, "不能给自己的内容投票"}
			}
			if target != 0 && p.Direction != target {
				var visible bool
				if err := tx.QueryRow("SELECT visible FROM contribution_chain WHERE post=?", id).Scan(&visible); err != nil {
					return err
				}
				if !visible {
					return missing
				}
			}
		}
		if in.RequestID == nil && target == p.Direction {
			target = 0
		}
		if target != p.Direction {
			var err error
			if target == 0 {
				_, err = tx.Exec("DELETE FROM votes WHERE post=? AND uid=?", id, reader)
			} else {
				_, err = tx.Exec("INSERT INTO votes(post,uid,direction) VALUES(?,?,?) ON CONFLICT(post,uid) DO UPDATE SET direction=excluded.direction", id, reader, target)
			}
			if err != nil {
				return err
			}
		}
		var eligible bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM contribution_recognition r JOIN contribution_chain c ON c.post=r.post
 WHERE r.post=? AND r.reader=? AND r.day IS NOT NULL AND NOT r.invalid AND c.visible)`, id, reader).Scan(&eligible); err != nil {
			return err
		}
		hint := "本次操作不计入贡献"
		if eligible && target != p.Direction {
			hint = "按首次点赞日期和限额重新结算，实际贡献以发布结果为准"
		}
		response = json.RawMessage(encode(object{"ok": true, "direction": target, "voted": target == 1, "contributionMessage": hint}))
		if in.RequestID != nil {
			_, err := tx.Exec("UPDATE contribution_request SET response=? WHERE reader=? AND request_id=?", string(response), reader, *in.RequestID)
			return err
		}
		return nil
	})
	return response, err
}

func requests(q *request) (any, error) {
	size, off := q.page()
	return listPage(q, func(s scanner) (object, error) {
		var id, uid, created int
		var reason, college, class, email, previous, proposed, why, mime string
		var file int
		var name, kind, title, body, state string
		err := s.Scan(&id, &uid, &name, &kind, &title, &body, &state, &created, &reason, &college, &class, &email, &previous, &proposed, &why, &file, &mime)
		return object{"id": id, "uid": uid, "previous": json.RawMessage(previous), "proposed": json.RawMessage(proposed), "justification": why, "file": file, "mime": mime, "created": created, "reason": reason, "college": college, "class": class, "email": email, "username": name, "kind": kind, "title": title, "body": body, "state": state}, err
	}, "SELECT r.id,r.uid,username,r.kind,title,body,r.state,r.created,r.reason,u.college,u.class,u.email,coalesce(c.previous,'null'),coalesce(c.proposed,'null'),coalesce(c.justification,''),coalesce(e.resource,0),coalesce(f.mime,'') FROM requests r JOIN users u ON u.id=r.uid LEFT JOIN profile_changes c ON c.request=r.id LEFT JOIN evidence e ON e.request=r.id LEFT JOIN resources f ON f.id=e.resource WHERE (? OR r.uid=?) AND (?='' OR r.kind=?) AND (?='' OR r.state=?) AND instr(lower(u.username||' '||u.name||' '||u.id),lower(?))>0 ORDER BY r.id DESC LIMIT ? OFFSET ?", q.user.level() >= admin && q.param("all") == "1", q.user.ID, q.param("kind"), q.param("kind"), q.param("state"), q.param("state"), strings.TrimSpace(q.param("q")), size, off)
}

func apply(q *request) (any, error) {
	var v struct {
		Kind, Title, Body string
		UID, File         int64
	}
	if err := q.read(&v); err != nil {
		return nil, err
	}
	if v.UID != 0 {
		return nil, bad("请通过成就管理指定获奖账号")
	}
	if v.Kind != "award" || len(v.Title) > 100 || strings.TrimSpace(v.Title) == "" || len(v.Body) > 1000 || v.File <= 0 {
		return nil, bad("请填写成就名称并上传证明文件")
	}
	var id int64
	err := transaction(q.db, func(tx *sql.Tx) error {
		r, err := tx.Exec("INSERT INTO requests(uid,kind,title,body) VALUES(?,?,?,?)", q.user.ID, v.Kind, v.Title, v.Body)
		if err != nil {
			return err
		}
		id, err = r.LastInsertId()
		if err != nil {
			return err
		}
		if v.File > 0 {
			res, err := tx.Exec("INSERT INTO evidence SELECT ?,id FROM resources WHERE id=? AND owner=? AND kind='evidence'", id, v.File, q.user.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return bad("证明材料不存在或不属于当前账号")
			}
		}
		return nil
	})
	return object{"id": id}, err
}

func review(q *request) (any, error) {
	var in struct {
		IDs     []int64
		Approve bool
		Reason  string
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if q.id() > 0 {
		in.IDs = []int64{q.id()}
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.IDs) == 0 || len(in.IDs) > 1000 || (!in.Approve && in.Reason == "") || len(in.Reason) > 1000 {
		return nil, bad("请检查待审申请与驳回原因")
	}
	state := "rejected"
	if in.Approve {
		state = "approved"
	}
	var notifications []*PendingNotification
	err := transaction(q.db, func(tx *sql.Tx) error {
		for _, id := range in.IDs {
			var uid int64
			var kind, title string
			if err := tx.QueryRow("SELECT uid,kind,title FROM requests WHERE id=? AND state='pending'", id).Scan(&uid, &kind, &title); err != nil {
				return err
			}
			if kind == "class" && uid != q.user.ID {
				if err := manageable(tx, q, uid); err != nil {
					return err
				}
			}
			if in.Approve && kind == "class" {
				if err := approveChange(tx, id, uid); err != nil {
					return err
				}
			}
			if err := changed(tx.Exec("UPDATE requests SET state=?,reason=?,awarded_at=CASE WHEN kind='award' AND ? THEN unixepoch() ELSE awarded_at END WHERE id=?", state, in.Reason, in.Approve, id)); err != nil {
				return err
			}
			cat := NoticeAcademic
			noticeTitle := "资料变动申请已通过"
			noticeBody := "你的资料变动申请已审核通过，最新资料已生效。"
			link := "/user/" + strconv.FormatInt(uid, 10) + "/setting"
			if kind == "award" {
				cat = NoticeActivity
				noticeTitle = "成就申请已通过：" + title
				noticeBody = "你提交的成就申请「" + title + "」已通过审核。"
				link = "/user/" + strconv.FormatInt(uid, 10)
			}
			if !in.Approve {
				if kind == "class" {
					noticeTitle = "资料变动申请已驳回"
					noticeBody = "你的资料变动申请未通过审核，原因：" + in.Reason
				} else {
					noticeTitle = "成就申请已驳回：" + title
					noticeBody = "你提交的成就申请「" + title + "」未通过审核，原因：" + in.Reason
				}
			}
			pending, nErr := q.CreateNoticeTx(tx, NoticeInput{
				SenderUID:    q.user.ID,
				Category:     cat,
				Title:        noticeTitle,
				Body:         noticeBody,
				Link:         link,
				RecipientIDs: []int64{uid},
			})
			if nErr != nil {
				return nErr
			}
			notifications = append(notifications, pending)
		}
		return audit(tx, q.user, "request."+state, in.IDs)
	})
	if err == nil {
		q.PublishPending(notifications...)
	}
	return nil, err
}

func (a *app) contentRoutes(add registrar) {
	resources(add)
	add("GET /api/posts", guest, posts)
	noticeRoutes(add)
	announcementAckRoutes(add)
	contentAttachmentRoutes(add)
	add("GET /api/posts/{id}", guest, func(q *request) (any, error) {
		p, err := q.getPost(q.id())
		if err == nil && isDiscussKind(p.Kind) && !q.siteConfig().DiscussEnabled && !(q.user.level() >= admin && q.param("manage") == "1") {
			return nil, problemError{403, "站点已关闭讨论功能"}
		}
		if err == nil && (q.user.level() < admin || q.param("manage") != "1") {
			p.AckCount = 0
			p.ReadCount = 0
		}
		if err == nil && q.Method == "GET" {
			_, err = q.db.Exec("UPDATE posts SET views=views+1 WHERE id=?", p.ID)
			p.Views++
		}
		return p, err
	})
	add("POST /api/posts", student, savePost)
	add("PUT /api/posts/{id}", student, savePost)
	add("PUT /api/admin/posts/{id}/publication", admin, updatePostPublication)
	add("DELETE /api/posts/{id}", student, func(q *request) (any, error) {
		staff := q.user.level() >= admin
		var kind string
		var recipients []int64
		var broadcast bool
		err := transaction(q.db, func(tx *sql.Tx) error {
			var targetKind string
			if err := tx.QueryRow("SELECT kind,recipient IS NULL AND targeted=0 FROM posts WHERE id=?", q.id()).Scan(&targetKind, &broadcast); err != nil {
				return err
			}
			if !staff && isDiscussKind(targetKind) && !q.siteConfig().DiscussEnabled {
				return problemError{403, "站点已关闭讨论功能"}
			}
			if targetKind == "notice" && staff && !broadcast {
				var err error
				recipients, err = list(tx, func(s scanner) (int64, error) {
					var uid int64
					err := s.Scan(&uid)
					return uid, err
				}, "SELECT DISTINCT uid FROM deliveries WHERE post=? UNION SELECT recipient FROM posts WHERE id=? AND recipient IS NOT NULL", q.id(), q.id())
				if err != nil {
					return err
				}
			}
			if err := tx.QueryRow("DELETE FROM posts WHERE id=? AND (? OR (uid=? AND kind IN ('discuss','answer','comment'))) RETURNING kind", q.id(), staff, q.user.ID).Scan(&kind); err != nil {
				return err
			}
			if staff && slices.Contains([]string{"discuss", "answer", "comment"}, kind) {
				return audit(tx, q.user, "discussion.delete", object{"id": q.id(), "kind": kind})
			}
			if staff && kind == "notice" {
				return audit(tx, q.user, "notice.delete", object{"id": q.id()})
			}
			if editorialPost(kind) {
				return audit(tx, q.user, kind+".delete", object{"id": q.id()})
			}
			return nil
		})
		if err == nil && kind == "notice" && q.hub != nil {
			affectedOnline := q.hub.OnlineUIDs(recipients)
			if broadcast {
				affectedOnline = q.hub.OnlineUsers()
			}
			for _, uid := range affectedOnline {
				if unread, uErr := q.unreadNoticeCount(uid); uErr == nil {
					q.hub.BroadcastUnread(uid, unread)
				}
			}
		}
		return nil, err
	})
	add("POST /api/posts/{id}/vote", student, vote)
	add("PUT /api/admin/contribution/{id}/review", root, reviewContribution)
	add("GET /api/requests", student, requests)
	add("POST /api/requests", student, apply)
	add("PUT /api/admin/requests/{id}", admin, review)
	add("PUT /api/admin/requests/batch", admin, review)
	add("POST /api/admin/awards", admin, grantAward)
	add("DELETE /api/admin/awards/{id}", admin, revokeAward)
	add("GET /api/admin/users/{id}/awards", admin, userAwards)
}
