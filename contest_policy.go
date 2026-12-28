package main

import (
	"database/sql"
	"strings"
	"time"
)

// The contest author is the responsible teacher. Site administrators retain recovery access.
func (q *request) managesContest(author string) bool {
	return q.user.level() >= admin || (q.user.level() == teacher && author != "" && strings.EqualFold(author, q.user.Username))
}

func (q *request) requireContestManager(db rowQuerier, id int64) error {
	var author string
	if err := db.QueryRow("SELECT author FROM activities WHERE id=? AND kind='contest'", id).Scan(&author); err != nil {
		return err
	}
	if !q.managesContest(author) {
		return denied
	}
	return nil
}

func guardContestChange(tx *sql.Tx, id int64, available, deleting bool) error {
	if available {
		return nil
	}
	cfg, err := readConfig(tx)
	if err != nil {
		return err
	}
	if cfg.ContestMode && cfg.ContestID == id {
		return problemError{409, "请先在系统配置关闭当前比赛模式"}
	}
	if deleting {
		return checkContestReferences(tx, id, 0)
	}
	return nil
}

func checkContestReferences(tx *sql.Tx, cid, uid int64) error {
	var blocked bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users u WHERE contest_id=?1 AND (?2=0 OR u.id=?2) AND (
 EXISTS(SELECT 1 FROM submissions WHERE uid=u.id OR contest_uid=u.id)
 OR EXISTS(SELECT 1 FROM contest_awards WHERE uid=u.id)
 OR EXISTS(SELECT 1 FROM posts WHERE uid=u.id OR recipient=u.id)
 OR EXISTS(SELECT 1 FROM requests WHERE uid=u.id)
 OR EXISTS(SELECT 1 FROM votes WHERE uid=u.id)
 OR EXISTS(SELECT 1 FROM allowed_users WHERE uid=u.id AND activity<>?1)
 OR EXISTS(SELECT 1 FROM members WHERE uid=u.id AND activity<>?1)))`, cid, uid).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return problemError{409, "专属账号仍有关联记录，请保留账号并停用"}
	}
	return nil
}

// Check the final state after pending accounts and roster replacements have been written.
func validateContestRoster(tx *sql.Tx, id int64) error {
	var public, invalid, eligible, external bool
	var mode string
	err := tx.QueryRow(`SELECT public,access_mode,scope='EXTERNAL',
 EXISTS(SELECT 1 FROM users u WHERE u.contest_id=a.id AND
 (a.access_mode<>'private' OR a.scope='EXTERNAL' OR (a.teamSize>1)<>(u.account_type='team'))) OR
 EXISTS(SELECT 1 FROM allowed_users l JOIN users u ON u.id=l.uid WHERE l.activity=a.id
 AND (u.role<>'STUDENT' OR u.contest_id NOT IN(0,a.id) OR
 (a.teamSize>1 AND (u.account_type<>'team' OR u.contest_id<>a.id)) OR
 (a.teamSize=1 AND u.account_type<>'personal'))),
 EXISTS(SELECT 1 FROM allowed_users l JOIN users u ON u.id=l.uid WHERE l.activity=a.id AND u.state='active')
 FROM activities a WHERE id=? AND kind='contest'`, id).Scan(&public, &mode, &external, &invalid, &eligible)
	if err != nil {
		return err
	}
	if invalid {
		return bad("请先处理与赛制不匹配的专属账号或名单")
	}
	if public && !external && mode == "private" && !eligible {
		return bad("发布私有比赛须保留至少一个有效白名单账号")
	}
	return nil
}

// Recheck inside the same SQLite transaction as the subsequent membership or submission write.
func (q *request) recheckParticipant(tx *sql.Tx, id int64) error {
	cookie, err := q.Cookie("oj_session")
	if err != nil {
		return denied
	}
	var active bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users u JOIN sessions s ON s.uid=u.id
 WHERE u.id=? AND u.state='active' AND u.role=? AND u.class=? AND u.account_type=? AND u.contest_id=?
 AND s.token=? AND s.expires>unixepoch() AND s.revoked_reason='')`, q.user.ID, q.user.Role, q.user.Class, q.user.AccountType, q.user.ContestID, digest(cookie.Value)).Scan(&active)
	if err != nil {
		return err
	}
	if !active {
		return denied
	}
	cfg, err := readConfig(tx)
	if err != nil {
		return err
	}
	if q.user.level() < admin && (cfg.Maintenance || (cfg.ContestMode && (cfg.ContestID != id || id <= 0)) || (q.user.ContestID > 0 && q.user.ContestID != id)) {
		return denied
	}
	return nil
}

func (q *request) contestAccountType(db rowQuerier, id int64) (string, error) {
	if id <= 0 {
		return "", bad("请先保存比赛草稿")
	}
	if err := q.requireContestManager(db, id); err != nil {
		return "", err
	}
	var mode, scope string
	var size int
	var end int64
	if err := db.QueryRow("SELECT access_mode,scope,teamSize,end FROM activities WHERE id=?", id).Scan(&mode, &scope, &size, &end); err != nil {
		return "", err
	}
	if mode != "private" || scope == "EXTERNAL" || end > 0 && end <= time.Now().Unix() {
		return "", bad("仅未结束的站内私有比赛支持生成专属账号")
	}
	if size > 1 {
		return "team", nil
	}
	return "personal", nil
}

func (q *request) recheckCreation(tx *sql.Tx, id int64, want string) error {
	if err := q.Context().Err(); err != nil {
		return err
	}
	actual, err := q.contestAccountType(tx, id)
	if err != nil {
		return err
	}
	if actual != want {
		return problemError{409, "赛制已变更，请刷新后重试"}
	}
	return nil
}

func unambiguousStudent(db rowQuerier, key string) error {
	if number(key) <= 0 {
		return nil
	}
	var ambiguous bool
	if err := db.QueryRow("SELECT count(*)>1 FROM users WHERE state='active' AND role='STUDENT' AND (username=? OR id=?)", key, number(key)).Scan(&ambiguous); err != nil {
		return err
	}
	if ambiguous {
		return bad("数字账号与其他用户 UID 冲突，请核对后使用唯一标识")
	}
	return nil
}
