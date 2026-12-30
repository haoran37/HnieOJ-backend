package main

import (
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Only pre-release databases with existing data need these transformations.
// New databases execute schema.sql directly and never replay historical DDL.
func upgradeDevelopmentDB(tx *sql.Tx, version int) error {
	tables, indexes, ok := strings.Cut(schema, "-- Indexes and triggers")
	if !ok {
		return fmt.Errorf("missing schema index section")
	}
	// Existing tables need their added columns before backfills can run.
	for _, step := range []struct {
		before int
		sql    string
	}{
		{1, `ALTER TABLE items ADD COLUMN display_id TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN display_title TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN color TEXT NOT NULL DEFAULT '';
ALTER TABLE activities ADD COLUMN rank_private INTEGER NOT NULL DEFAULT 0;
ALTER TABLE activities ADD COLUMN rank_name TEXT NOT NULL DEFAULT 'username';`},
		{2, `ALTER TABLE activities ADD COLUMN training_order INTEGER NOT NULL DEFAULT 0;`},
		{8, `ALTER TABLE submissions ADD COLUMN contest_uid INTEGER REFERENCES users(id);
ALTER TABLE submissions ADD COLUMN contest_team TEXT;`},
		{12, `ALTER TABLE requests ADD COLUMN awarded_at INTEGER NOT NULL DEFAULT 0;`},
		{13, `ALTER TABLE posts ADD COLUMN modified INTEGER NOT NULL DEFAULT 0;`},
		{16, `ALTER TABLE users ADD COLUMN account_type TEXT NOT NULL DEFAULT 'personal';
ALTER TABLE users ADD COLUMN contest_batch TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN revoked_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN created INTEGER NOT NULL DEFAULT 0;
ALTER TABLE activities ADD COLUMN access_mode TEXT NOT NULL DEFAULT 'register';
ALTER TABLE activities ADD COLUMN ip_restricted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE activities ADD COLUMN ip_whitelist TEXT NOT NULL DEFAULT '[]';`},
		{18, `ALTER TABLE users ADD COLUMN contest_id INTEGER NOT NULL DEFAULT 0;`},
		{22, `ALTER TABLE posts ADD COLUMN link TEXT NOT NULL DEFAULT '';`},
		{24, `ALTER TABLE sessions ADD COLUMN last_active INTEGER NOT NULL DEFAULT 0;
UPDATE sessions SET last_active=unixepoch() WHERE expires>unixepoch();`},
	} {
		if version < step.before {
			if _, err := tx.Exec(step.sql); err != nil {
				return fmt.Errorf("upgrade columns before v%d: %w", step.before, err)
			}
		}
	}
	var similarityColumns int
	if err := tx.QueryRow("SELECT count(*) FROM pragma_table_info('activities') WHERE name='auto_similarity'").Scan(&similarityColumns); err != nil {
		return err
	}
	if version < 25 && similarityColumns == 0 {
		if _, err := tx.Exec("ALTER TABLE activities ADD COLUMN auto_similarity INTEGER NOT NULL DEFAULT 0; ALTER TABLE activities ADD COLUMN similarity_generation INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(tables); err != nil {
		return err
	}
	for _, step := range []struct {
		before int
		sql    string
	}{
		{8, `UPDATE submissions AS s
 SET contest_uid=s.uid,
     contest_team=coalesce((SELECT team FROM members WHERE activity=s.activity AND uid=s.uid),'')
 WHERE EXISTS(SELECT 1 FROM activities a WHERE a.id=s.activity AND a.kind='contest');`},
		{11, classProfileBackfill},
		{12, `UPDATE requests SET awarded_at=created WHERE kind='award' AND state='approved';`},
		{16, `UPDATE activities
SET access_mode = CASE
  WHEN restricted = 1 THEN 'private'
  WHEN password <> '' THEN 'password'
  WHEN kind = 'contest' THEN 'register'
  ELSE 'open'
END;`},
		{17, `UPDATE activities SET access_mode='register' WHERE kind='contest' AND access_mode='open';

DROP TRIGGER IF EXISTS revoke_invitation_on_member_delete;
DROP TABLE IF EXISTS team_invite_requests;
DROP TABLE IF EXISTS team_invitations;`},
		{19, `-- A cleared team key is recoverable only when its snapshots agree.
WITH history AS (
 SELECT activity,coalesce(contest_uid,uid) AS participant,min(contest_team) AS team
 FROM submissions WHERE contest_team<>''
 GROUP BY activity,coalesce(contest_uid,uid) HAVING count(DISTINCT contest_team)=1
)
UPDATE members AS m SET team=h.team FROM history h
 WHERE m.activity=h.activity AND m.uid=h.participant AND m.team='';


-- A self-supplied batch label alone is not proof of ownership.
INSERT INTO contest_account_review
 SELECT id,'verify-personal-batch' FROM users
 WHERE account_type='personal' AND contest_id=0 AND contest_batch<>'';

CREATE TEMP TABLE valid_contest_links AS
 SELECT au.uid, min(au.activity) AS cid FROM allowed_users au
 JOIN activities a ON a.id=au.activity JOIN users u ON u.id=au.uid
 WHERE u.account_type='team' OR u.contest_id>0
 GROUP BY au.uid HAVING count(*)=1 AND a.kind='contest' AND a.scope<>'EXTERNAL'
 AND a.access_mode='private' AND (a.teamSize>1)=(u.account_type='team')
 AND (u.contest_id=0 OR u.contest_id=a.id);
UPDATE users SET contest_id=(SELECT cid FROM valid_contest_links WHERE uid=users.id)
 WHERE account_type='team' AND contest_id=0 AND id IN (SELECT uid FROM valid_contest_links);
INSERT INTO contest_account_review
 SELECT id,'invalid-contest-link' FROM users
 WHERE (account_type='team' OR contest_id>0) AND
 (role<>'STUDENT' OR id NOT IN (SELECT uid FROM valid_contest_links)
 OR EXISTS(SELECT 1 FROM submissions s WHERE (s.uid=users.id OR s.contest_uid=users.id)
              AND coalesce(s.activity,0)<>users.contest_id));
DROP TABLE valid_contest_links;
UPDATE users SET state='disabled' WHERE id IN
 (SELECT uid FROM contest_account_review WHERE reason='invalid-contest-link');
UPDATE sessions SET revoked_reason='kicked' WHERE revoked_reason='' AND uid IN
 (SELECT id FROM users WHERE account_type='team' OR contest_id>0);
UPDATE account_details SET reset_required=0 WHERE uid IN
 (SELECT id FROM users WHERE account_type='team');`},
		{20, `-- Normalize bare-numeric local problem IDs (e.g. 1001 -> P1001) into canonical Display IDs.
INSERT INTO problems(id, title, difficulty, tags, source, public, statement, tests, checker, uploader, updated)
SELECT 'P' || id, title, difficulty, tags, source, public, statement, tests, checker, uploader, updated
FROM problems
WHERE id GLOB '[0-9]*'
  AND id NOT GLOB '*[^0-9]*'
  AND NOT EXISTS (SELECT 1 FROM problems p2 WHERE p2.id = 'P' || problems.id);

UPDATE items
SET problem = 'P' || problem
WHERE problem GLOB '[0-9]*'
  AND problem NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM problems p WHERE p.id = 'P' || items.problem)
  AND NOT EXISTS (SELECT 1 FROM items i2 WHERE i2.activity = items.activity AND i2.problem = 'P' || items.problem);

UPDATE submissions
SET problem = 'P' || problem
WHERE problem GLOB '[0-9]*'
  AND problem NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM problems p WHERE p.id = 'P' || submissions.problem);

UPDATE resources
SET problem = 'P' || problem
WHERE problem IS NOT NULL
  AND problem GLOB '[0-9]*'
  AND problem NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM problems p WHERE p.id = 'P' || resources.problem);

UPDATE posts
SET problem = 'P' || problem
WHERE problem GLOB '[0-9]*'
  AND problem NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM problems p WHERE p.id = 'P' || posts.problem);

UPDATE rejudges
SET problem = 'P' || problem
WHERE problem GLOB '[0-9]*'
  AND problem NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM problems p WHERE p.id = 'P' || rejudges.problem);

DELETE FROM problems
WHERE id GLOB '[0-9]*'
  AND id NOT GLOB '*[^0-9]*'
  AND EXISTS (SELECT 1 FROM problems p2 WHERE p2.id = 'P' || problems.id)
  AND NOT EXISTS (SELECT 1 FROM items i WHERE i.problem = problems.id)
  AND NOT EXISTS (SELECT 1 FROM submissions s WHERE s.problem = problems.id)
  AND NOT EXISTS (SELECT 1 FROM resources r WHERE r.problem = problems.id);`},
		{21, `UPDATE users
SET name = name || ' (' || username || ')'
WHERE contest_id > 0
  AND EXISTS (
    SELECT 1 FROM users u2
    WHERE u2.contest_id = users.contest_id
      AND lower(u2.name) = lower(users.name)
      AND u2.id < users.id
  );`},
		{22, `-- 下线新闻模块：将存量新闻无损转为普通公告（保留正文、发布状态、置顶、附件与阅读数）
UPDATE posts
SET kind = 'announcement',
    category = CASE WHEN trim(category) = '' THEN 'NORMAL' ELSE category END
WHERE kind = 'news';`},
	} {
		if version < step.before {
			if _, err := tx.Exec(step.sql); err != nil {
				return fmt.Errorf("upgrade data before v%d: %w", step.before, err)
			}
		}
	}
	// Version 22 already owns a complete, independently maintained catalog.
	if version < 22 {
		if err := backfillColleges(tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(indexes); err != nil {
		return err
	}
	// Existing installations keep their public legacy boards until an administrator
	// has checked the isolated opening release and explicitly enabled the new board.
	if version < 25 {
		_, err := tx.Exec("UPDATE score_job SET enabled=0")
		return err
	}
	return nil
}

const classProfileBackfill = `-- 以稳定班级编号修正旧库中已绑定账号的显示资料。
UPDATE users AS u SET college=c.college, class=c.name
FROM account_details d JOIN class_catalog c ON c.id=json_extract(d.profile,'$.classId')
WHERE u.id=d.uid AND (u.college<>c.college OR u.class<>c.name);

UPDATE account_details AS d SET profile=json_set(d.profile,'$.collegeId',c.college_id,'$.grade',c.grade)
FROM class_catalog c
WHERE c.id=json_extract(d.profile,'$.classId')
  AND (json_extract(d.profile,'$.collegeId') IS NOT c.college_id OR json_extract(d.profile,'$.grade') IS NOT c.grade);`

// Preserve every college ID, reserving all original names before assigning
// suffixes. Record generated names for administrators to review.
func backfillColleges(tx *sql.Tx) error {
	type college struct{ id, name string }
	colleges, err := list(tx, func(s scanner) (college, error) {
		var c college
		err := s.Scan(&c.id, &c.name)
		return c, err
	}, "SELECT DISTINCT college_id,college FROM class_catalog ORDER BY college_id,college")
	if err != nil {
		return err
	}
	reserved := map[string]bool{}
	for _, c := range colleges {
		reserved[c.name] = true
	}
	used := map[string]bool{}
	for i, c := range colleges {
		if strings.TrimSpace(c.id) == "" || strings.TrimSpace(c.name) == "" || i > 0 && colleges[i-1].id == c.id {
			return fmt.Errorf("学院编号 %q 缺少有效名称或对应多个名称，请先核对班级目录", c.id)
		}
		name := c.name
		if used[name] {
			for n := 1; ; n++ {
				suffix := " (" + c.id + ")"
				if n > 1 {
					suffix += fmt.Sprintf("-%d", n)
				}
				if len(suffix) >= 100 {
					return fmt.Errorf("学院编号过长 %q", c.id)
				}
				prefix := c.name
				for len(prefix)+len(suffix) > 100 {
					_, size := utf8.DecodeLastRuneInString(prefix)
					prefix = prefix[:len(prefix)-size]
				}
				name = prefix + suffix
				if !reserved[name] && !used[name] {
					break
				}
			}
			if err := syncCollegeName(tx, c.id, name); err != nil {
				return err
			}
			if err := audit(tx, User{Username: "migration"}, "college.rename", object{"id": c.id, "before": c.name, "name": name}); err != nil {
				return err
			}
		}
		used[name] = true
		if _, err := tx.Exec("INSERT INTO colleges(id,name) VALUES(?,?)", c.id, name); err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT INTO college_grades(college_id,grade) SELECT DISTINCT college_id,grade FROM class_catalog WHERE trim(grade)<>''")
	return err
}
