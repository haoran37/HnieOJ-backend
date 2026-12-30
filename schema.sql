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
 ip_whitelist TEXT NOT NULL DEFAULT '[]',
 auto_similarity INTEGER NOT NULL DEFAULT 0, similarity_generation INTEGER NOT NULL DEFAULT 0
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

-- v25 tables

CREATE TABLE IF NOT EXISTS score_event(
 id INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT NOT NULL,uid INTEGER NOT NULL DEFAULT 0,
 activity INTEGER NOT NULL DEFAULT 0,source INTEGER NOT NULL DEFAULT 0,revision INTEGER NOT NULL DEFAULT 0,
 at INTEGER NOT NULL DEFAULT(unixepoch()),facts TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS score_release(
 id INTEGER PRIMARY KEY,watermark INTEGER NOT NULL UNIQUE,created INTEGER NOT NULL DEFAULT(unixepoch()),
 rule TEXT NOT NULL DEFAULT 'v1',people INTEGER NOT NULL,reason TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS score_job(
 id INTEGER PRIMARY KEY CHECK(id=1),current INTEGER DEFAULT 0,enabled INTEGER DEFAULT 1,
 opening INTEGER NOT NULL,attempts INTEGER DEFAULT 0,error TEXT DEFAULT '',lease INTEGER DEFAULT 0
);

CREATE TABLE IF NOT EXISTS problem_family(
 problem TEXT PRIMARY KEY,family TEXT NOT NULL,difficulty INTEGER NOT NULL,visible_since INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS difficulty_release(
 id INTEGER PRIMARY KEY,at INTEGER DEFAULT(unixepoch()),actor INTEGER,term TEXT,evidence TEXT UNIQUE,reason TEXT,snapshot TEXT
);

CREATE TABLE IF NOT EXISTS rating_state(
 uid INTEGER,release INTEGER,points INTEGER,practice REAL,hold REAL,confirmed REAL,contests INTEGER,peak REAL,families INTEGER,
 internal TEXT NOT NULL,PRIMARY KEY(uid,release)
);

CREATE TABLE IF NOT EXISTS rating_current(uid INTEGER PRIMARY KEY,release INTEGER NOT NULL,points INTEGER);

CREATE TABLE IF NOT EXISTS practice_first(
 uid INTEGER,release INTEGER,family TEXT,submission INTEGER,at INTEGER,PRIMARY KEY(uid,release,family)
);

CREATE TABLE IF NOT EXISTS rating_history(
 uid INTEGER,release INTEGER,seq INTEGER,at INTEGER,reason TEXT,before INTEGER,after INTEGER,hold REAL,practice REAL,confirmed REAL,activity INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(uid,release,seq)
);

CREATE TABLE IF NOT EXISTS contest_rating_result(
 activity INTEGER,release INTEGER,uid INTEGER,n INTEGER,result TEXT,PRIMARY KEY(activity,release,uid)
);

CREATE TABLE IF NOT EXISTS contest_rating_policy (
 activity INTEGER PRIMARY KEY REFERENCES activities(id) ON DELETE CASCADE,
 enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
 materials TEXT NOT NULL DEFAULT '',
 rule_version INTEGER NOT NULL DEFAULT 1,
 locked_at INTEGER NOT NULL,
 contest_rule TEXT NOT NULL,
 personal INTEGER NOT NULL,
 families TEXT NOT NULL,
 revision INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS contest_rating_revision (
 activity INTEGER NOT NULL, revision INTEGER NOT NULL,
 token TEXT NOT NULL, actor INTEGER NOT NULL, reason TEXT NOT NULL,
 confirmed INTEGER NOT NULL DEFAULT(unixepoch()),
 snapshot TEXT NOT NULL,
 PRIMARY KEY(activity,revision)
);

CREATE TABLE IF NOT EXISTS contest_rating_binding (
 activity INTEGER NOT NULL REFERENCES contest_rating_policy(activity) ON DELETE CASCADE,
 account INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 person INTEGER NOT NULL REFERENCES users(id),
 PRIMARY KEY(activity,account), UNIQUE(activity,person)
);

CREATE TABLE IF NOT EXISTS similarity_runs (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE,
 start INTEGER NOT NULL, end INTEGER NOT NULL, generation INTEGER NOT NULL,
 problem TEXT NOT NULL DEFAULT '', manual INTEGER NOT NULL DEFAULT 0,
 forced INTEGER NOT NULL DEFAULT 0, stale INTEGER NOT NULL DEFAULT 0,
 version TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'waiting',
 reason TEXT NOT NULL DEFAULT '等待评测及程序就绪',
 fingerprint TEXT NOT NULL DEFAULT '', omissions TEXT NOT NULL DEFAULT '[]',
 options TEXT NOT NULL DEFAULT 'RUN --cluster-skip --csv-export -m 0 -n 50',
 created INTEGER NOT NULL DEFAULT(unixepoch()), updated INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS similarity_requests (
 activity INTEGER NOT NULL, request TEXT NOT NULL, run INTEGER NOT NULL REFERENCES similarity_runs(id) ON DELETE CASCADE,
 PRIMARY KEY(activity,request)
);

CREATE TABLE IF NOT EXISTS similarity_dirty (
 activity INTEGER PRIMARY KEY REFERENCES activities(id) ON DELETE CASCADE, changed INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS similarity_templates (
 activity INTEGER NOT NULL REFERENCES activities(id) ON DELETE CASCADE, problem TEXT NOT NULL, language TEXT NOT NULL,
 template TEXT NOT NULL, PRIMARY KEY(activity,problem,language)
);

CREATE TABLE IF NOT EXISTS similarity_groups (
 id INTEGER PRIMARY KEY AUTOINCREMENT, run INTEGER NOT NULL REFERENCES similarity_runs(id) ON DELETE CASCADE,
 problem TEXT NOT NULL, problem_version INTEGER NOT NULL, language TEXT NOT NULL, fingerprint TEXT NOT NULL,
 template TEXT NOT NULL, template_hash TEXT NOT NULL, state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
 selected INTEGER NOT NULL, parsed INTEGER NOT NULL DEFAULT 0, UNIQUE(run,problem,language)
);

CREATE TABLE IF NOT EXISTS similarity_samples (
 gid INTEGER NOT NULL REFERENCES similarity_groups(id) ON DELETE CASCADE,
 token TEXT NOT NULL, subject TEXT NOT NULL, label TEXT NOT NULL, submission INTEGER NOT NULL,
 revision INTEGER NOT NULL, hash TEXT NOT NULL, failure TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(gid,token), UNIQUE(gid,subject)
);

CREATE TABLE IF NOT EXISTS similarity_pairs (
 id INTEGER PRIMARY KEY AUTOINCREMENT, gid INTEGER NOT NULL REFERENCES similarity_groups(id) ON DELETE CASCADE,
 a TEXT NOT NULL,b TEXT NOT NULL,avg REAL NOT NULL,max REAL NOT NULL,first REAL NOT NULL,second REAL NOT NULL,
 matches TEXT NOT NULL, detail_state TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending',
 note TEXT NOT NULL DEFAULT '', reviewer TEXT NOT NULL DEFAULT '', reviewed INTEGER NOT NULL DEFAULT 0,
 CHECK(a<b), UNIQUE(gid,a,b),
 FOREIGN KEY(gid,a) REFERENCES similarity_samples(gid,token), FOREIGN KEY(gid,b) REFERENCES similarity_samples(gid,token)
);

CREATE TABLE IF NOT EXISTS similarity_reviews (
 id INTEGER PRIMARY KEY AUTOINCREMENT, pair INTEGER NOT NULL REFERENCES similarity_pairs(id) ON DELETE CASCADE,
 actor TEXT NOT NULL, status TEXT NOT NULL, note TEXT NOT NULL, created INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS contribution_cutover (
 id INTEGER PRIMARY KEY CHECK(id=1), created INTEGER NOT NULL DEFAULT(unixepoch())
);

CREATE TABLE IF NOT EXISTS contribution_request (
 reader INTEGER NOT NULL, request_id TEXT NOT NULL, post INTEGER NOT NULL,
 direction INTEGER NOT NULL CHECK(direction BETWEEN -1 AND 1), response TEXT,
 PRIMARY KEY(reader,request_id)
);

CREATE TABLE IF NOT EXISTS contribution_event (
 id INTEGER PRIMARY KEY AUTOINCREMENT, created INTEGER NOT NULL DEFAULT(unixepoch()),
 kind TEXT NOT NULL, reader INTEGER NOT NULL, uid INTEGER NOT NULL,
 post INTEGER NOT NULL, root INTEGER NOT NULL, problem TEXT NOT NULL,
 before_vote INTEGER NOT NULL, after_vote INTEGER NOT NULL, visible INTEGER NOT NULL,
 request_id TEXT, actor INTEGER, reason TEXT, revision INTEGER
);

CREATE TABLE IF NOT EXISTS contribution_recognition (
 reader INTEGER NOT NULL, post INTEGER NOT NULL, uid INTEGER NOT NULL,
 first_event INTEGER NOT NULL, day TEXT, month TEXT,
 invalid INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(post,reader), CHECK((day IS NULL)=(month IS NULL))
);

CREATE TABLE IF NOT EXISTS contribution_legacy (
 post INTEGER NOT NULL, reader INTEGER NOT NULL, uid INTEGER NOT NULL, direction INTEGER NOT NULL,
 PRIMARY KEY(post,reader)
);

CREATE TABLE IF NOT EXISTS contribution_dirty (
 uid INTEGER NOT NULL, month TEXT NOT NULL, PRIMARY KEY(uid,month)
);

CREATE TABLE IF NOT EXISTS contribution_day (
 uid INTEGER NOT NULL, day TEXT NOT NULL, reader INTEGER NOT NULL,
 reserved INTEGER NOT NULL, active INTEGER NOT NULL, PRIMARY KEY(uid,day,reader)
);

CREATE TABLE IF NOT EXISTS contribution_author_day (
 uid INTEGER NOT NULL, day TEXT NOT NULL, points INTEGER NOT NULL, PRIMARY KEY(uid,day)
);

CREATE TABLE IF NOT EXISTS contribution_month (
 uid INTEGER NOT NULL, month TEXT NOT NULL, points INTEGER NOT NULL, PRIMARY KEY(uid,month)
);

CREATE TABLE IF NOT EXISTS contribution_total (
 uid INTEGER PRIMARY KEY, points INTEGER NOT NULL, legacy INTEGER NOT NULL, likes INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS contribution_history (
 uid INTEGER NOT NULL, release INTEGER NOT NULL, points INTEGER NOT NULL,
 legacy INTEGER NOT NULL, likes INTEGER NOT NULL, watermark INTEGER NOT NULL,
 PRIMARY KEY(uid,release)
);

CREATE TABLE IF NOT EXISTS contribution_month_history (
 uid INTEGER NOT NULL, month TEXT NOT NULL, release INTEGER NOT NULL, points INTEGER NOT NULL,
 PRIMARY KEY(uid,month,release)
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

-- v25 views, indexes, initialization and triggers

-- Views

CREATE VIEW IF NOT EXISTS contribution_chain AS
 SELECT p.id post,p.uid,coalesce(t.id,a.id,p.id) root,
        coalesce(t.problem,a.problem,p.problem) problem,
        p.published AND p.targeted=0 AND p.recipient IS NULL
        AND (p.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=p.problem AND public))
        AND (a.id IS NULL OR (a.published AND a.targeted=0 AND a.recipient IS NULL
          AND (a.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=a.problem AND public))))
        AND (t.id IS NULL OR (t.published AND t.targeted=0 AND t.recipient IS NULL
          AND (t.problem='' OR EXISTS(SELECT 1 FROM problems WHERE id=t.problem AND public))))
        AND ((p.kind='discuss' AND p.parent IS NULL)
          OR (p.kind='answer' AND a.kind='discuss' AND a.parent IS NULL)
          OR (p.kind='comment' AND a.kind='answer' AND t.kind='discuss' AND t.parent IS NULL)) visible
 FROM posts p LEFT JOIN posts a ON a.id=p.parent LEFT JOIN posts t ON t.id=a.parent;

CREATE VIEW IF NOT EXISTS contribution_change AS
 SELECT post,reader,before_vote,after_vote FROM contribution_event WHERE 0;

CREATE VIEW IF NOT EXISTS contribution_affected AS
 SELECT c.post,c.uid,c.root,c.problem,c.visible,r.reader,coalesce(v.direction,0) direction
 FROM contribution_chain c JOIN contribution_recognition r ON r.post=c.post
 LEFT JOIN votes v ON v.post=r.post AND v.uid=r.reader
 UNION ALL
 SELECT c.post,c.uid,c.root,c.problem,c.visible,l.reader,coalesce(v.direction,0)
 FROM contribution_chain c JOIN contribution_legacy l ON l.post=c.post
 LEFT JOIN votes v ON v.post=l.post AND v.uid=l.reader
 WHERE NOT EXISTS(SELECT 1 FROM contribution_recognition r WHERE r.post=l.post AND r.reader=l.reader);

-- Indexes

CREATE INDEX IF NOT EXISTS score_activity ON score_event(activity,kind,at);

CREATE INDEX IF NOT EXISTS score_subject ON score_event(uid,id);

CREATE INDEX IF NOT EXISTS score_release_users ON rating_state(release,uid);

CREATE INDEX IF NOT EXISTS rating_order ON rating_current(points DESC,uid);

CREATE INDEX IF NOT EXISTS rating_person ON contest_rating_result(uid,release);

CREATE INDEX IF NOT EXISTS sim_history ON similarity_runs(activity,problem,id);

CREATE INDEX IF NOT EXISTS sim_queue ON similarity_runs(state,id);

CREATE UNIQUE INDEX IF NOT EXISTS sim_active ON similarity_runs(activity,problem)
 WHERE state IN ('waiting','queued','running');

CREATE INDEX IF NOT EXISTS sim_scores ON similarity_pairs(gid,avg DESC,id);

CREATE INDEX IF NOT EXISTS sim_details ON similarity_pairs(detail_state,id) WHERE detail_state IN ('queued','running');

CREATE UNIQUE INDEX IF NOT EXISTS contribution_pending ON contribution_request(reader,post) WHERE response IS NULL;

CREATE INDEX IF NOT EXISTS contribution_source ON contribution_event(post,reader,id);

CREATE INDEX IF NOT EXISTS contribution_author ON contribution_event(uid,id);

CREATE INDEX IF NOT EXISTS contribution_calendar ON contribution_recognition(uid,month,first_event);

CREATE UNIQUE INDEX IF NOT EXISTS contribution_first ON contribution_recognition(first_event);

CREATE INDEX IF NOT EXISTS contribution_pair ON contribution_recognition(reader,uid,month,day);

CREATE INDEX IF NOT EXISTS contribution_old_author ON contribution_legacy(uid);

CREATE INDEX IF NOT EXISTS contribution_reader_day ON contribution_day(reader,uid,day);

CREATE INDEX IF NOT EXISTS contribution_month_rank ON contribution_month(month,points DESC,uid);

CREATE INDEX IF NOT EXISTS contribution_total_rank ON contribution_total(points DESC,uid);

CREATE INDEX IF NOT EXISTS contribution_problem_posts ON posts(problem,id);

-- One-time idempotent baseline initialization (before v25 triggers)

INSERT OR IGNORE INTO score_job(id,opening) SELECT 1,coalesce(max(id),0) FROM submissions;

INSERT INTO score_event(kind) SELECT 'opening' WHERE NOT EXISTS(SELECT 1 FROM score_event);

INSERT OR IGNORE INTO problem_family(problem,family,difficulty)
 SELECT id,id,CASE difficulty WHEN 1 THEN 800 WHEN 2 THEN 1200 WHEN 3 THEN 1600 WHEN 4 THEN 2000 WHEN 5 THEN 2600 ELSE 0 END FROM problems;

INSERT INTO contribution_legacy(post,reader,uid,direction)
 SELECT v.post,v.uid,p.uid,v.direction FROM votes v JOIN posts p ON p.id=v.post
 WHERE NOT EXISTS(SELECT 1 FROM contribution_cutover);

INSERT INTO contribution_event(kind,reader,uid,post,root,problem,before_vote,after_vote,visible)
 SELECT 'legacy',l.reader,l.uid,l.post,c.root,c.problem,0,l.direction,c.visible
 FROM contribution_legacy l JOIN contribution_chain c ON c.post=l.post
 WHERE NOT EXISTS(SELECT 1 FROM contribution_cutover);

INSERT INTO contribution_recognition(reader,post,uid,first_event)
 SELECT reader,post,uid,id FROM contribution_event WHERE kind='legacy' AND after_vote=1
 AND NOT EXISTS(SELECT 1 FROM contribution_cutover);

INSERT INTO score_event(kind,uid)
 SELECT 'vote',0 WHERE NOT EXISTS(SELECT 1 FROM contribution_cutover) AND EXISTS(SELECT 1 FROM contribution_legacy);

INSERT OR IGNORE INTO contribution_cutover(id) VALUES(1);

-- Triggers

CREATE TRIGGER IF NOT EXISTS score_problem AFTER INSERT ON problems BEGIN
 INSERT OR IGNORE INTO problem_family(problem,family,difficulty) VALUES(NEW.id,NEW.id,
 CASE NEW.difficulty WHEN 1 THEN 800 WHEN 2 THEN 1200 WHEN 3 THEN 1600 WHEN 4 THEN 2000 WHEN 5 THEN 2600 ELSE 0 END);
END;

CREATE TRIGGER IF NOT EXISTS score_visibility AFTER UPDATE OF public ON problems WHEN OLD.public<>NEW.public BEGIN
 UPDATE problem_family SET visible_since=unixepoch() WHERE problem=NEW.id AND NEW.public;
 INSERT INTO score_event(kind,facts) VALUES('visibility',json_object('problem',NEW.id,'public',NEW.public));
END;

CREATE TRIGGER IF NOT EXISTS score_person AFTER UPDATE OF contest_id,account_type ON users
 WHEN NEW.contest_id<>OLD.contest_id OR NEW.account_type<>OLD.account_type BEGIN
 INSERT INTO score_event(kind,uid) VALUES('identity',NEW.id);
END;

CREATE TRIGGER IF NOT EXISTS score_new AFTER INSERT ON submissions WHEN NEW.status='Accepted' OR NEW.activity IS NOT NULL BEGIN
 INSERT INTO score_event(kind,uid,activity,source,revision,facts) VALUES('submit',NEW.uid,coalesce(NEW.activity,0),NEW.id,NEW.revision,json_object('status',NEW.status,'problem',NEW.problem));
END;

CREATE TRIGGER IF NOT EXISTS score_change AFTER UPDATE OF status,uid,revision,score,activity,contest_uid,contest_team ON submissions
 WHEN (OLD.status='Accepted' OR NEW.status='Accepted' OR NEW.activity IS NOT NULL OR OLD.activity IS NOT NULL)
 AND (OLD.status<>NEW.status OR OLD.uid<>NEW.uid OR OLD.revision<>NEW.revision OR OLD.score<>NEW.score OR OLD.activity IS NOT NEW.activity OR OLD.contest_uid IS NOT NEW.contest_uid OR OLD.contest_team IS NOT NEW.contest_team) BEGIN
 INSERT INTO score_event(kind,uid,activity,source,revision,facts) VALUES('revision',NEW.uid,coalesce(NEW.activity,OLD.activity,0),NEW.id,NEW.revision,json_object('old',OLD.status,'status',NEW.status,'problem',NEW.problem,'score',NEW.score));
 INSERT INTO score_event(kind,uid,source) SELECT 'revision',OLD.uid,NEW.id WHERE OLD.uid<>NEW.uid;
END;

CREATE TRIGGER IF NOT EXISTS score_delete BEFORE DELETE ON submissions BEGIN
 INSERT INTO score_event(kind,uid,activity,source,revision) VALUES('delete',OLD.uid,coalesce(OLD.activity,0),OLD.id,OLD.revision);
END;

CREATE TRIGGER IF NOT EXISTS sim_reschedule AFTER UPDATE OF start,end,auto_similarity ON activities
WHEN NEW.kind='contest'
BEGIN
 UPDATE similarity_runs SET stale=1,state=CASE WHEN state IN ('waiting','queued','running') THEN 'cancelled' ELSE state END,
 reason='比赛时间已变更',updated=unixepoch()
 WHERE activity=NEW.id AND (start<>NEW.start OR end<>NEW.end);
 UPDATE similarity_runs SET state='cancelled',reason='自动查重已关闭',updated=unixepoch()
 WHERE activity=NEW.id AND NEW.auto_similarity=0 AND manual=0 AND state IN ('waiting','queued');
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_submissions_0 AFTER INSERT ON submissions
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT NEW.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=NEW.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_items_0 AFTER INSERT ON items
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT NEW.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=NEW.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_similarity_templates_0 AFTER INSERT ON similarity_templates
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT NEW.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=NEW.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_submissions_1 AFTER UPDATE OF status,revision,code,contest_uid,contest_team,uid,language,score,created,activity,problem ON submissions
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT NEW.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=NEW.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
 INSERT INTO similarity_dirty(activity) SELECT OLD.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=OLD.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_items_1 AFTER UPDATE ON items
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT NEW.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=NEW.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
 INSERT INTO similarity_dirty(activity) SELECT OLD.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=OLD.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_similarity_templates_1 AFTER UPDATE ON similarity_templates
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT NEW.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=NEW.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
 INSERT INTO similarity_dirty(activity) SELECT OLD.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=OLD.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_submissions_2 AFTER DELETE ON submissions
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT OLD.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=OLD.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_items_2 AFTER DELETE ON items
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT OLD.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=OLD.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_dirty_similarity_templates_2 AFTER DELETE ON similarity_templates
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT OLD.activity WHERE EXISTS(SELECT 1 FROM similarity_runs WHERE activity=OLD.activity)
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS score_grade AFTER UPDATE OF difficulty ON problems WHEN NEW.difficulty<>OLD.difficulty BEGIN
 INSERT INTO score_event(kind,facts) VALUES('grade',json_object('problem',NEW.id,'grade',NEW.difficulty));
END;

CREATE TRIGGER IF NOT EXISTS score_contest_visibility AFTER UPDATE OF public,rank_private,restricted,access_mode ON activities
 WHEN NEW.kind='contest' AND NEW.end<=unixepoch() AND (OLD.public<>NEW.public OR OLD.rank_private<>NEW.rank_private OR OLD.restricted<>NEW.restricted OR OLD.access_mode<>NEW.access_mode)
BEGIN
 INSERT INTO score_event(kind,activity) VALUES('visibility',NEW.id);
END;

CREATE TRIGGER IF NOT EXISTS score_policy_delete BEFORE DELETE ON contest_rating_policy BEGIN
 INSERT INTO score_event(kind,activity) VALUES('withdraw',OLD.activity);
END;

CREATE TRIGGER IF NOT EXISTS sim_version_change AFTER UPDATE OF updated ON problems WHEN NEW.updated<>OLD.updated BEGIN
 INSERT INTO similarity_dirty(activity) SELECT DISTINCT r.activity FROM similarity_runs r JOIN items i ON i.activity=r.activity WHERE i.problem=NEW.id
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_team_account_members_INSERT AFTER INSERT ON team_account_members
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT DISTINCT r.activity FROM similarity_runs r JOIN users u ON u.contest_id=r.activity WHERE u.id=NEW.team_uid
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_team_account_members_DELETE AFTER DELETE ON team_account_members
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT DISTINCT r.activity FROM similarity_runs r JOIN users u ON u.contest_id=r.activity WHERE u.id=OLD.team_uid
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_contest_rating_binding_INSERT AFTER INSERT ON contest_rating_binding
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT DISTINCT r.activity FROM similarity_runs r JOIN users u ON u.contest_id=r.activity WHERE u.id=NEW.account
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS sim_contest_rating_binding_DELETE AFTER DELETE ON contest_rating_binding
BEGIN
 INSERT INTO similarity_dirty(activity) SELECT DISTINCT r.activity FROM similarity_runs r JOIN users u ON u.contest_id=r.activity WHERE u.id=OLD.account
 ON CONFLICT(activity) DO UPDATE SET changed=unixepoch();
END;

CREATE TRIGGER IF NOT EXISTS contribution_record AFTER INSERT ON contribution_event
BEGIN
 INSERT INTO contribution_recognition(reader,post,uid,first_event,day,month)
 SELECT NEW.reader,NEW.post,NEW.uid,NEW.id,date(NEW.created,'unixepoch','+8 hours'),
        strftime('%Y-%m',NEW.created,'unixepoch','+8 hours')
 WHERE NEW.kind='vote' AND NEW.visible AND NEW.after_vote=1 AND NEW.reader<>NEW.uid
 AND (SELECT count(*) FROM users WHERE id IN (NEW.reader,NEW.uid)
       AND account_type='personal' AND contest_id=0 AND state='active')=2
 ON CONFLICT(post,reader) DO NOTHING;

 INSERT INTO contribution_dirty(uid,month)
 SELECT uid,coalesce(month,'') FROM contribution_recognition WHERE post=NEW.post AND reader=NEW.reader
 ON CONFLICT DO NOTHING;
 INSERT INTO score_event(kind,uid)
 SELECT 'vote',NEW.uid WHERE EXISTS(SELECT 1 FROM contribution_recognition WHERE post=NEW.post AND reader=NEW.reader)
 OR EXISTS(SELECT 1 FROM contribution_legacy WHERE post=NEW.post AND reader=NEW.reader);
END;

CREATE TRIGGER IF NOT EXISTS contribution_append INSTEAD OF INSERT ON contribution_change
BEGIN
 INSERT INTO contribution_event(kind,reader,uid,post,root,problem,before_vote,after_vote,visible,request_id)
 SELECT 'vote',NEW.reader,c.uid,c.post,c.root,c.problem,NEW.before_vote,NEW.after_vote,c.visible,
   (SELECT request_id FROM contribution_request WHERE reader=NEW.reader AND post=NEW.post AND response IS NULL)
 FROM contribution_chain c WHERE c.post=NEW.post;
END;

CREATE TRIGGER IF NOT EXISTS contribution_insert AFTER INSERT ON votes
BEGIN
 INSERT INTO contribution_change VALUES(NEW.post,NEW.uid,0,NEW.direction);
END;

CREATE TRIGGER IF NOT EXISTS contribution_update AFTER UPDATE OF direction ON votes WHEN NEW.direction<>OLD.direction
BEGIN
 INSERT INTO contribution_change VALUES(NEW.post,NEW.uid,OLD.direction,NEW.direction);
END;

CREATE TRIGGER IF NOT EXISTS contribution_delete AFTER DELETE ON votes
BEGIN
 INSERT INTO contribution_change VALUES(OLD.post,OLD.uid,OLD.direction,0);
END;

CREATE TRIGGER IF NOT EXISTS contribution_before_delete BEFORE DELETE ON posts
BEGIN
 INSERT INTO contribution_event(kind,reader,uid,post,root,problem,before_vote,after_vote,visible)
 SELECT 'delete',reader,uid,post,root,problem,direction,0,0 FROM contribution_affected
 WHERE (post=OLD.id OR post IN (SELECT id FROM posts WHERE parent=OLD.id) OR root=OLD.id)
 AND EXISTS(SELECT 1 FROM posts WHERE id=OLD.id AND (parent IS NULL OR parent IN (SELECT id FROM posts)))
 AND NOT EXISTS(SELECT 1 FROM contribution_event e WHERE e.post=contribution_affected.post
  AND e.reader=contribution_affected.reader AND e.kind='delete');
END;

CREATE TRIGGER IF NOT EXISTS contribution_visibility AFTER UPDATE OF published,problem,targeted,recipient ON posts
 WHEN NEW.published<>OLD.published OR NEW.problem<>OLD.problem OR NEW.targeted<>OLD.targeted OR NEW.recipient IS NOT OLD.recipient
BEGIN
 INSERT INTO contribution_event(kind,reader,uid,post,root,problem,before_vote,after_vote,visible)
 SELECT 'visibility',reader,uid,post,root,problem,direction,direction,visible FROM contribution_affected
 WHERE post=NEW.id OR post IN (SELECT id FROM posts WHERE parent=NEW.id) OR root=NEW.id;
END;

CREATE TRIGGER IF NOT EXISTS contribution_problem AFTER UPDATE OF public ON problems WHEN NEW.public<>OLD.public
BEGIN
 INSERT INTO contribution_event(kind,reader,uid,post,root,problem,before_vote,after_vote,visible)
 SELECT 'problem',reader,uid,post,root,problem,direction,direction,visible FROM contribution_affected
 WHERE problem=NEW.id OR post IN (SELECT id FROM posts WHERE problem=NEW.id)
 OR post IN (SELECT p.id FROM posts p JOIN posts a ON a.id=p.parent WHERE a.problem=NEW.id);
END;

PRAGMA user_version=25;
