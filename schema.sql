-- HnieOJ 首版 SQLite 基线。直接创建最终结构，保留开发库版本号。

PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS users (
 id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE, password TEXT NOT NULL,
 name TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', college TEXT NOT NULL DEFAULT '', class TEXT NOT NULL DEFAULT '',
 last_login INTEGER NOT NULL DEFAULT 0, role TEXT NOT NULL DEFAULT 'STUDENT', state TEXT NOT NULL DEFAULT 'active',
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 account_type TEXT NOT NULL DEFAULT 'personal',
 contest_batch TEXT NOT NULL DEFAULT '',
 contest_id INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS sessions (
 token BLOB PRIMARY KEY, uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires INTEGER NOT NULL,
 last_active INTEGER NOT NULL DEFAULT 0,
 revoked_reason TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS settings (
 key TEXT PRIMARY KEY, value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS problems (
 id TEXT PRIMARY KEY, title TEXT NOT NULL, difficulty INTEGER NOT NULL,
 tags TEXT NOT NULL, source TEXT NOT NULL, public INTEGER NOT NULL,
 statement TEXT NOT NULL, tests TEXT NOT NULL, checker TEXT NOT NULL, uploader TEXT NOT NULL DEFAULT '', updated INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS activities (
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, rule TEXT NOT NULL,
 start INTEGER NOT NULL, end INTEGER NOT NULL, public INTEGER NOT NULL, password TEXT NOT NULL, class TEXT NOT NULL,
 teamSize INTEGER NOT NULL, freeze INTEGER NOT NULL, scope TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', tags TEXT NOT NULL DEFAULT '[]',
 link TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL DEFAULT(unixepoch()), restricted INTEGER NOT NULL DEFAULT 0,
 rank_private INTEGER NOT NULL DEFAULT 0,
 rank_name TEXT NOT NULL DEFAULT 'username',
 training_order INTEGER NOT NULL DEFAULT 0,
 access_mode TEXT NOT NULL DEFAULT 'register',
 ip_restricted INTEGER NOT NULL DEFAULT 0,
 ip_whitelist TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS allowed_users (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE, uid INTEGER NOT NULL REFERENCES users(id), PRIMARY KEY(activity,uid)
);

CREATE TABLE IF NOT EXISTS items (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 problem TEXT NOT NULL REFERENCES problems(id), position INTEGER NOT NULL,
 display_id TEXT NOT NULL DEFAULT '',
 display_title TEXT NOT NULL DEFAULT '',
 color TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(activity,problem)
);

CREATE TABLE IF NOT EXISTS members (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE, uid INTEGER NOT NULL REFERENCES users(id),
 team TEXT NOT NULL DEFAULT '', PRIMARY KEY(activity,uid)
);

CREATE TABLE IF NOT EXISTS submissions (
 id INTEGER PRIMARY KEY AUTOINCREMENT, uid INTEGER NOT NULL REFERENCES users(id), problem TEXT NOT NULL REFERENCES problems(id),
 activity INTEGER REFERENCES activities(id), language TEXT NOT NULL, code TEXT NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 status TEXT NOT NULL DEFAULT 'Pending', time INTEGER NOT NULL DEFAULT 0, memory INTEGER NOT NULL DEFAULT 0,
 score INTEGER NOT NULL DEFAULT 0, details TEXT NOT NULL DEFAULT '[]', message TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0,
 judged INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 0,
 contest_uid INTEGER REFERENCES users(id),
 contest_team TEXT
);

CREATE TABLE IF NOT EXISTS posts (
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, uid INTEGER NOT NULL REFERENCES users(id),
 targeted INTEGER NOT NULL DEFAULT 0, category TEXT NOT NULL DEFAULT '',starts INTEGER NOT NULL DEFAULT 0, ends INTEGER NOT NULL DEFAULT 0, require_read INTEGER NOT NULL DEFAULT 0,
 problem TEXT NOT NULL DEFAULT '',views INTEGER NOT NULL DEFAULT 0,title TEXT NOT NULL, body TEXT NOT NULL, parent INTEGER REFERENCES posts(id) ON DELETE CASCADE,
 recipient INTEGER REFERENCES users(id), pinned INTEGER NOT NULL DEFAULT 0, published INTEGER NOT NULL DEFAULT 1,
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 modified INTEGER NOT NULL DEFAULT 0,
 link TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS votes (
 post INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, uid INTEGER NOT NULL REFERENCES users(id),
 direction INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(post,uid)
);

CREATE TABLE IF NOT EXISTS requests (
 id INTEGER PRIMARY KEY AUTOINCREMENT, uid INTEGER NOT NULL REFERENCES users(id), kind TEXT NOT NULL,
 reason TEXT NOT NULL DEFAULT '',title TEXT NOT NULL, body TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'pending',
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 awarded_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS favorites(
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY(activity,uid)
);

CREATE TABLE IF NOT EXISTS rejudges (
 id INTEGER PRIMARY KEY AUTOINCREMENT, operator TEXT NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 since INTEGER NOT NULL, until INTEGER NOT NULL, problem TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS rejudge_items (
 task INTEGER NOT NULL REFERENCES rejudges(id) ON DELETE CASCADE, submission INTEGER NOT NULL REFERENCES submissions(id),
 revision INTEGER NOT NULL, original TEXT NOT NULL, result TEXT, PRIMARY KEY(task,submission)
);

CREATE TABLE IF NOT EXISTS deliveries (
 post INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, PRIMARY KEY(post,uid)
);

CREATE TABLE IF NOT EXISTS account_details (
 uid INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 profile TEXT NOT NULL DEFAULT '{}', ips TEXT NOT NULL DEFAULT '[]', restricted INTEGER NOT NULL DEFAULT 0,
 reset_required INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS registrations (
 uid INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '', reviewed INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS class_catalog (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, college_id TEXT NOT NULL, college TEXT NOT NULL, grade TEXT NOT NULL,
 UNIQUE(college,name)
);

CREATE TABLE IF NOT EXISTS profile_changes (
 request INTEGER PRIMARY KEY REFERENCES requests(id) ON DELETE CASCADE,
 previous TEXT NOT NULL, proposed TEXT NOT NULL, justification TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS resources (
 id INTEGER PRIMARY KEY, owner INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 problem TEXT REFERENCES problems(id) ON DELETE CASCADE, kind TEXT NOT NULL, mime TEXT NOT NULL, data BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS evidence (
 request INTEGER PRIMARY KEY REFERENCES requests(id) ON DELETE CASCADE,
 resource INTEGER UNIQUE NOT NULL REFERENCES resources(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS class_staff (
 class_id TEXT NOT NULL REFERENCES class_catalog(id) ON DELETE CASCADE,
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY(class_id,uid)
);

CREATE TABLE IF NOT EXISTS notice_reads (
 post INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 read_at INTEGER NOT NULL,
 PRIMARY KEY(post,uid)
);

CREATE TABLE IF NOT EXISTS admin_audit (
 id INTEGER PRIMARY KEY, actor TEXT NOT NULL, action TEXT NOT NULL,
 detail TEXT NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS activity_classes (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 class_id TEXT NOT NULL REFERENCES class_catalog(id),
 PRIMARY KEY(activity,class_id)
);

CREATE TABLE IF NOT EXISTS contest_announcements (
 id INTEGER PRIMARY KEY,
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 title TEXT NOT NULL,
 body TEXT NOT NULL,
 published INTEGER NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS avatars (
 uid INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 mime TEXT NOT NULL CHECK(mime IN ('image/png','image/jpeg')),
 data BLOB NOT NULL,
 revision INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS content_attachments (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 post INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
 name TEXT NOT NULL,
 mime TEXT NOT NULL,
 data BLOB NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS contest_awards (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 title TEXT NOT NULL,
 request INTEGER NOT NULL UNIQUE REFERENCES requests(id) ON DELETE CASCADE,
 PRIMARY KEY(activity,uid,title)
);

CREATE TABLE IF NOT EXISTS verified_emails (
 uid INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 email TEXT NOT NULL,
 verified INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS account_mail_tokens (
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 purpose TEXT NOT NULL CHECK(purpose IN ('verify','reset')),
 email TEXT NOT NULL,
 token BLOB NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 expires INTEGER NOT NULL,
 PRIMARY KEY(uid,purpose)
);

CREATE TABLE IF NOT EXISTS welcome_announcements (
 uid INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 read_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS activity_ratings (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 score REAL NOT NULL CHECK(score >= 0.5 AND score <= 5 AND round(score * 2) = score * 2),
 updated INTEGER NOT NULL DEFAULT(unixepoch()),
 PRIMARY KEY(activity, uid)
);

CREATE TABLE IF NOT EXISTS team_account_members (
 team_uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 member_uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY(team_uid, member_uid)
);

CREATE TABLE IF NOT EXISTS contest_account_review (
 uid INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 reason TEXT NOT NULL, PRIMARY KEY(uid,reason)
);

CREATE TABLE IF NOT EXISTS expired_contest_sessions (
 token BLOB PRIMARY KEY, expires INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS colleges (
  id   TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS college_grades (
  college_id TEXT NOT NULL REFERENCES colleges(id) ON DELETE RESTRICT,
  grade      TEXT NOT NULL,
  PRIMARY KEY (college_id, grade)
);

CREATE TABLE IF NOT EXISTS registration_codes(
 email TEXT PRIMARY KEY COLLATE NOCASE,
 token BLOB NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch()),
 attempts INTEGER NOT NULL DEFAULT 0
);

-- Indexes and triggers

CREATE UNIQUE INDEX IF NOT EXISTS emails ON users(lower(email)) WHERE email<>'';

CREATE INDEX IF NOT EXISTS session_user ON sessions(uid);

CREATE INDEX IF NOT EXISTS queue ON submissions(status,id);

CREATE INDEX IF NOT EXISTS solved ON submissions(uid,problem,status);

CREATE INDEX IF NOT EXISTS stats ON submissions(problem,status);

CREATE INDEX IF NOT EXISTS board ON submissions(activity,id);

CREATE INDEX IF NOT EXISTS threads ON posts(parent,kind,pinned,id);

CREATE INDEX IF NOT EXISTS pending_rejudges ON rejudge_items(submission,revision) WHERE result IS NULL;

CREATE INDEX IF NOT EXISTS requests_by_user ON requests(uid,kind,state);

CREATE INDEX IF NOT EXISTS deliveries_by_user ON deliveries(uid,post);

CREATE INDEX IF NOT EXISTS contest_announcements_by_activity ON contest_announcements(activity,id DESC);

CREATE INDEX IF NOT EXISTS content_attachments_post ON content_attachments(post,id);

CREATE UNIQUE INDEX IF NOT EXISTS account_mail_token_lookup ON account_mail_tokens(token,purpose);

CREATE INDEX IF NOT EXISTS users_account_type ON users(account_type, state);

CREATE INDEX IF NOT EXISTS users_contest_batch ON users(contest_batch) WHERE contest_batch<>'';

CREATE INDEX IF NOT EXISTS submissions_activity_team ON submissions(activity, contest_team, problem, status);

CREATE INDEX IF NOT EXISTS team_account_members_by_member ON team_account_members(member_uid);

CREATE INDEX IF NOT EXISTS users_contest_id ON users(contest_id) WHERE contest_id > 0;

CREATE UNIQUE INDEX IF NOT EXISTS users_contest_name
  ON users(contest_id, lower(name))
  WHERE contest_id > 0;

CREATE TRIGGER IF NOT EXISTS save_rejudge_result AFTER UPDATE OF status ON submissions
 WHEN NEW.status NOT IN ('Pending','Running','Compiling')
 BEGIN
 UPDATE rejudge_items SET result=NEW.status WHERE submission=NEW.id AND revision=NEW.revision AND result IS NULL;
 END;

CREATE TRIGGER IF NOT EXISTS capture_contest_participant AFTER INSERT ON submissions
 WHEN EXISTS(SELECT 1 FROM activities WHERE id=NEW.activity AND kind='contest')
 BEGIN
   UPDATE submissions
   SET contest_uid=NEW.uid,
       contest_team=coalesce((SELECT team FROM members WHERE activity=NEW.activity AND uid=NEW.uid),'')
   WHERE id=NEW.id;
 END;

CREATE TRIGGER IF NOT EXISTS revoke_mail_verification AFTER UPDATE OF email ON users
 WHEN NEW.email<>OLD.email
 BEGIN
  DELETE FROM verified_emails WHERE uid=NEW.id;
  DELETE FROM account_mail_tokens WHERE uid=NEW.id;
 END;

CREATE TRIGGER IF NOT EXISTS revoke_mail_tokens_after_password_change AFTER UPDATE OF password ON users
 WHEN NEW.password<>OLD.password
 BEGIN
  DELETE FROM account_mail_tokens WHERE uid=NEW.id;
 END;

CREATE TRIGGER IF NOT EXISTS revoke_mail_tokens_after_state_change AFTER UPDATE OF state ON users
 WHEN NEW.state<>OLD.state
 BEGIN
  DELETE FROM account_mail_tokens WHERE uid=NEW.id;
 END;

CREATE TRIGGER IF NOT EXISTS remember_contest_sessions BEFORE DELETE ON users WHEN OLD.contest_id>0
BEGIN
 INSERT OR IGNORE INTO expired_contest_sessions
 SELECT token,expires FROM sessions WHERE uid=OLD.id AND expires>unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS expire_contest_sessions AFTER UPDATE OF public,end ON activities
 WHEN NEW.kind='contest' AND (NOT NEW.public OR (NEW.end>0 AND NEW.end<=unixepoch())
 OR (OLD.end>0 AND OLD.end<=unixepoch()))
BEGIN
 UPDATE sessions SET revoked_reason='contest_expired' WHERE revoked_reason='' AND uid IN
 (SELECT id FROM users WHERE contest_id=NEW.id);
END;

PRAGMA user_version=24;
