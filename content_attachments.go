package main

import (
	"database/sql"
	"io"
	"net/http"
	"strings"
	"unicode"
)

func contentAttachmentRoutes(add registrar) {
	add("GET /api/posts/{id}/attachments", guest, listContentAttachments)
	add("GET /api/posts/{id}/attachments/{file}", guest, downloadContentAttachment)
	add("POST /api/admin/posts/{id}/attachments", admin, uploadContentAttachment)
	add("DELETE /api/admin/posts/{id}/attachments/{file}", admin, deleteContentAttachment)
}

func (q *request) contentPost() (post, error) {
	p, err := q.getPost(q.id())
	if err == nil && p.Kind != "announcement" {
		return p, missing
	}
	return p, err
}

func listContentAttachments(q *request) (any, error) {
	p, err := q.contentPost()
	if err != nil {
		return nil, err
	}
	return list(q.db, func(s scanner) (object, error) {
		var id, size int64
		var name, mime string
		err := s.Scan(&id, &name, &mime, &size)
		return object{"id": id, "name": name, "mime": mime, "size": size}, err
	}, "SELECT id,name,mime,length(data) FROM content_attachments WHERE post=? ORDER BY id", p.ID)
}

func downloadContentAttachment(q *request) (any, error) {
	p, err := q.contentPost()
	if err != nil {
		return nil, err
	}
	var file attachment
	err = q.db.QueryRow("SELECT mime,data FROM content_attachments WHERE id=? AND post=?", number(q.PathValue("file")), p.ID).Scan(&file.mime, &file.data)
	return file, err
}

func uploadContentAttachment(q *request) (any, error) {
	p, err := q.contentPost()
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(q.param("name"))
	if name == "" || len(name) > 240 || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, bad("文件名无效")
	}
	if err = q.limit("uploads", 10); err != nil {
		return nil, err
	}
	const maxBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(q.Body, maxBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxBytes {
		return nil, bad("附件不得为空，且不能超过 8 MiB")
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "application/pdf", "image/png", "image/jpeg", "image/webp":
	default:
		return nil, bad("附件仅支持 PDF、PNG、JPG 和 WebP")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM content_attachments WHERE post=?", p.ID).Scan(&count); err != nil {
			return err
		}
		if count >= 10 {
			return bad("每篇内容最多上传 10 个附件")
		}
		_, err := tx.Exec("INSERT INTO content_attachments(post,name,mime,data) VALUES(?,?,?,?)", p.ID, name, contentType, data)
		return err
	})
}

func deleteContentAttachment(q *request) (any, error) {
	p, err := q.contentPost()
	if err != nil {
		return nil, err
	}
	return nil, changed(q.db.Exec("DELETE FROM content_attachments WHERE post=? AND id=?", p.ID, number(q.PathValue("file"))))
}
