package main

import (
	"strings"
	"testing"
)

func TestDiscussPolicyDefaultsAndGuards(t *testing.T) {
	a, root, student := testSite(t)
	defer a.hub.CloseAll()

	// 旧配置 JSON 缺少新字段时默认必须均为 true
	if _, err := a.db.Exec(`INSERT OR REPLACE INTO settings VALUES('public', '{"websiteName":"LegacyOJ","registration":"open"}')`); err != nil {
		t.Fatal(err)
	}
	cfg := root.get("/config")
	if !strings.Contains(cfg, `"discussEnabled":true`) || !strings.Contains(cfg, `"discussPostingEnabled":true`) {
		t.Fatalf("legacy config should default discuss flags to true: %s", cfg)
	}

	student.post("/posts", object{"kind": "discuss", "title": "测试讨论", "body": "讨论正文"})
	student.post("/posts", object{"parent": 1, "body": "学生回答"})

	// 关闭发帖与评论（只读模式）：允许阅读，禁止学生发帖/回答/评论/编辑/投票，管理员豁免
	root.call("PUT", "/admin/config", object{"discussPostingEnabled": false}, 200)
	student.get("/posts?kind=discuss")
	student.get("/posts/1")
	student.call("POST", "/posts", object{"kind": "discuss", "title": "新讨论", "body": "应被拦截"}, 403)
	student.call("POST", "/posts", object{"parent": 1, "body": "应被拦截"}, 403)
	student.call("POST", "/posts", object{"parent": 2, "body": "应被拦截"}, 403)
	student.call("PUT", "/posts/1", object{"title": "修改", "body": "应被拦截"}, 403)
	student.call("POST", "/posts/1/vote", object{"direction": 1}, 403)
	// 管理员仍可发帖
	root.post("/posts", object{"kind": "discuss", "title": "管理员公告帖", "body": "禁言说明"})

	// 关闭讨论模块：普通用户读写删全拦截，后台 manage=1 仍可管理
	root.call("PUT", "/admin/config", object{"discussEnabled": false}, 200)
	student.call("GET", "/posts?kind=discuss", nil, 403)
	student.call("GET", "/posts?parent=1", nil, 403)
	student.call("GET", "/posts/1", nil, 403)
	student.call("DELETE", "/posts/1", nil, 403)
	if body := root.get("/posts?kind=discuss&manage=1"); !strings.Contains(body, "测试讨论") {
		t.Fatalf("admin manage=1 should still see discussions: %s", body)
	}
	// 公告不受讨论开关影响
	root.post("/posts", object{"kind": "announcement", "title": "正常公告", "body": "正文", "published": true})
	student.get("/posts?kind=announcement")

	// 重新开启后恢复
	root.call("PUT", "/admin/config", object{"discussEnabled": true, "discussPostingEnabled": true}, 200)
	student.get("/posts?kind=discuss")
}
