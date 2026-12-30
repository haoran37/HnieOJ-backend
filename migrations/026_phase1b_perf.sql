-- Phase 1B migration v26 (additive only; never modifies historical schema or v1-v25 upgrades).
-- 1. Evidence-backed non-redundant indexes (screened on Medium 1M in B1).
--    Note: Explicitly excludes idx_opt_sub_activity_created (regressed practice rank 1981->4161 ms)
--    and idx_opt_sub_problem_status (duplicates existing stats(problem,status)).
CREATE INDEX IF NOT EXISTS idx_p1b_sub_created_problem
  ON submissions(created, problem);

CREATE INDEX IF NOT EXISTS idx_p1b_sub_prac_created
  ON submissions(created, uid, problem, status)
  WHERE activity IS NULL;

CREATE INDEX IF NOT EXISTS idx_p1b_sub_prac_uid_cover
  ON submissions(uid, problem, status, created)
  WHERE activity IS NULL;

CREATE INDEX IF NOT EXISTS idx_p1b_sub_problem_id
  ON submissions(problem, id DESC);

CREATE INDEX IF NOT EXISTS idx_p1b_sub_uid_id
  ON submissions(uid, id DESC);

CREATE INDEX IF NOT EXISTS idx_p1b_posts_kind_pub
  ON posts(kind, published, id);

CREATE INDEX IF NOT EXISTS idx_p1b_notice_reads_uid
  ON notice_reads(uid, post);

-- 2. Derived practice statistics tables (maintained transactionally by triggers).
CREATE TABLE IF NOT EXISTS problem_practice_stats (
  problem  TEXT PRIMARY KEY,
  total    INTEGER NOT NULL DEFAULT 0,
  accepted INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS practice_user_problem_stats (
  uid      INTEGER NOT NULL,
  problem  TEXT NOT NULL,
  total    INTEGER NOT NULL DEFAULT 0,
  accepted INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(uid, problem)
);

CREATE INDEX IF NOT EXISTS idx_p1b_pups_problem
  ON practice_user_problem_stats(problem, uid);

CREATE TABLE IF NOT EXISTS practice_user_stats (
  uid               INTEGER PRIMARY KEY,
  solved            INTEGER NOT NULL DEFAULT 0,
  accepted          INTEGER NOT NULL DEFAULT 0,
  total             INTEGER NOT NULL DEFAULT 0,
  distinct_problems INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_p1b_pus_rank
  ON practice_user_stats(solved DESC, total ASC, uid ASC);

-- 3. One-time idempotent backfill (runs only when upgrading < v26).
DELETE FROM problem_practice_stats;
INSERT INTO problem_practice_stats(problem, total, accepted)
  SELECT problem, count(*), count(*) FILTER (WHERE status='Accepted')
  FROM submissions
  WHERE activity IS NULL
  GROUP BY problem;

DELETE FROM practice_user_problem_stats;
INSERT INTO practice_user_problem_stats(uid, problem, total, accepted)
  SELECT uid, problem, count(*), count(*) FILTER (WHERE status='Accepted')
  FROM submissions
  WHERE activity IS NULL
  GROUP BY uid, problem;

DELETE FROM practice_user_stats;
INSERT INTO practice_user_stats(uid, solved, accepted, total, distinct_problems)
  SELECT
    s.uid,
    count(*) FILTER (WHERE s.accepted > 0),
    sum(s.accepted),
    sum(s.total),
    count(*)
  FROM practice_user_problem_stats s
  JOIN problems p ON p.id = s.problem
  WHERE p.public = 1
  GROUP BY s.uid;

-- 4. Incremental maintenance triggers (only fire on practice-relevant mutations;
--    skip Pending->Compiling->Running status updates to avoid write amplification).
DROP TRIGGER IF EXISTS p1b_sub_stats_ins;
CREATE TRIGGER p1b_sub_stats_ins AFTER INSERT ON submissions
WHEN NEW.activity IS NULL
BEGIN
  INSERT INTO problem_practice_stats(problem, total, accepted)
  VALUES(NEW.problem, 1, CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END)
  ON CONFLICT(problem) DO UPDATE SET
    total = total + 1,
    accepted = accepted + excluded.accepted;

  INSERT INTO practice_user_problem_stats(uid, problem, total, accepted)
  VALUES(NEW.uid, NEW.problem, 1, CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END)
  ON CONFLICT(uid, problem) DO UPDATE SET
    total = total + 1,
    accepted = accepted + excluded.accepted;

  INSERT INTO practice_user_stats(uid, solved, accepted, total, distinct_problems)
  SELECT
    NEW.uid,
    CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END,
    CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END,
    1,
    1
  WHERE EXISTS(SELECT 1 FROM problems WHERE id=NEW.problem AND public=1)
  ON CONFLICT(uid) DO UPDATE SET
    solved = solved + (
      CASE WHEN NEW.status='Accepted' AND (SELECT accepted FROM practice_user_problem_stats WHERE uid=NEW.uid AND problem=NEW.problem)=1
           THEN 1 ELSE 0 END
    ),
    accepted = accepted + excluded.accepted,
    total = total + 1,
    distinct_problems = distinct_problems + (
      CASE WHEN (SELECT total FROM practice_user_problem_stats WHERE uid=NEW.uid AND problem=NEW.problem)=1
           THEN 1 ELSE 0 END
    );
END;

DROP TRIGGER IF EXISTS p1b_sub_stats_del;
CREATE TRIGGER p1b_sub_stats_del AFTER DELETE ON submissions
WHEN OLD.activity IS NULL
BEGIN
  UPDATE problem_practice_stats
  SET total = total - 1,
      accepted = accepted - (CASE WHEN OLD.status='Accepted' THEN 1 ELSE 0 END)
  WHERE problem = OLD.problem;
  DELETE FROM problem_practice_stats WHERE problem = OLD.problem AND total <= 0;

  UPDATE practice_user_problem_stats
  SET total = total - 1,
      accepted = accepted - (CASE WHEN OLD.status='Accepted' THEN 1 ELSE 0 END)
  WHERE uid = OLD.uid AND problem = OLD.problem;

  UPDATE practice_user_stats
  SET solved = solved - (
        CASE WHEN OLD.status='Accepted' AND coalesce((SELECT accepted FROM practice_user_problem_stats WHERE uid=OLD.uid AND problem=OLD.problem), 0)=0
             THEN 1 ELSE 0 END
      ),
      accepted = accepted - (CASE WHEN OLD.status='Accepted' THEN 1 ELSE 0 END),
      total = total - 1,
      distinct_problems = distinct_problems - (
        CASE WHEN coalesce((SELECT total FROM practice_user_problem_stats WHERE uid=OLD.uid AND problem=OLD.problem), 0)=0
             THEN 1 ELSE 0 END
      )
  WHERE uid = OLD.uid
    AND EXISTS(SELECT 1 FROM problems WHERE id=OLD.problem AND public=1);

  DELETE FROM practice_user_problem_stats WHERE uid = OLD.uid AND problem = OLD.problem AND total <= 0;
  DELETE FROM practice_user_stats WHERE uid = OLD.uid AND total <= 0;
END;

DROP TRIGGER IF EXISTS p1b_sub_stats_upd;
CREATE TRIGGER p1b_sub_stats_upd AFTER UPDATE OF uid, problem, status, activity ON submissions
WHEN (OLD.activity IS NULL OR NEW.activity IS NULL)
 AND (
   OLD.uid <> NEW.uid
   OR OLD.problem <> NEW.problem
   OR (OLD.activity IS NULL) <> (NEW.activity IS NULL)
   OR (OLD.status = 'Accepted') <> (NEW.status = 'Accepted')
 )
BEGIN
  -- Remove OLD contribution if it was a practice submission
  UPDATE problem_practice_stats
  SET total = total - 1,
      accepted = accepted - (CASE WHEN OLD.status='Accepted' THEN 1 ELSE 0 END)
  WHERE OLD.activity IS NULL AND problem = OLD.problem;
  DELETE FROM problem_practice_stats WHERE OLD.activity IS NULL AND problem = OLD.problem AND total <= 0;

  UPDATE practice_user_problem_stats
  SET total = total - 1,
      accepted = accepted - (CASE WHEN OLD.status='Accepted' THEN 1 ELSE 0 END)
  WHERE OLD.activity IS NULL AND uid = OLD.uid AND problem = OLD.problem;

  UPDATE practice_user_stats
  SET solved = solved - (
        CASE WHEN OLD.status='Accepted' AND coalesce((SELECT accepted FROM practice_user_problem_stats WHERE uid=OLD.uid AND problem=OLD.problem), 0)=0
             THEN 1 ELSE 0 END
      ),
      accepted = accepted - (CASE WHEN OLD.status='Accepted' THEN 1 ELSE 0 END),
      total = total - 1,
      distinct_problems = distinct_problems - (
        CASE WHEN coalesce((SELECT total FROM practice_user_problem_stats WHERE uid=OLD.uid AND problem=OLD.problem), 0)=0
             THEN 1 ELSE 0 END
      )
  WHERE OLD.activity IS NULL
    AND uid = OLD.uid
    AND EXISTS(SELECT 1 FROM problems WHERE id=OLD.problem AND public=1);

  DELETE FROM practice_user_problem_stats WHERE OLD.activity IS NULL AND uid = OLD.uid AND problem = OLD.problem AND total <= 0;
  DELETE FROM practice_user_stats WHERE OLD.activity IS NULL AND uid = OLD.uid AND total <= 0;

  -- Add NEW contribution if it is a practice submission
  INSERT INTO problem_practice_stats(problem, total, accepted)
  SELECT NEW.problem, 1, CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END
  WHERE NEW.activity IS NULL
  ON CONFLICT(problem) DO UPDATE SET
    total = total + 1,
    accepted = accepted + excluded.accepted;

  INSERT INTO practice_user_problem_stats(uid, problem, total, accepted)
  SELECT NEW.uid, NEW.problem, 1, CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END
  WHERE NEW.activity IS NULL
  ON CONFLICT(uid, problem) DO UPDATE SET
    total = total + 1,
    accepted = accepted + excluded.accepted;

  INSERT INTO practice_user_stats(uid, solved, accepted, total, distinct_problems)
  SELECT
    NEW.uid,
    CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END,
    CASE WHEN NEW.status='Accepted' THEN 1 ELSE 0 END,
    1,
    1
  WHERE NEW.activity IS NULL
    AND EXISTS(SELECT 1 FROM problems WHERE id=NEW.problem AND public=1)
  ON CONFLICT(uid) DO UPDATE SET
    solved = solved + (
      CASE WHEN NEW.status='Accepted' AND (SELECT accepted FROM practice_user_problem_stats WHERE uid=NEW.uid AND problem=NEW.problem)=1
           THEN 1 ELSE 0 END
    ),
    accepted = accepted + excluded.accepted,
    total = total + 1,
    distinct_problems = distinct_problems + (
      CASE WHEN (SELECT total FROM practice_user_problem_stats WHERE uid=NEW.uid AND problem=NEW.problem)=1
           THEN 1 ELSE 0 END
    );
END;

DROP TRIGGER IF EXISTS p1b_problem_pub_stats;
CREATE TRIGGER p1b_problem_pub_stats AFTER UPDATE OF public ON problems
WHEN OLD.public <> NEW.public
BEGIN
  -- Recompute affected users when a problem's visibility flips (rare admin operation).
  DELETE FROM practice_user_stats
  WHERE uid IN (SELECT uid FROM practice_user_problem_stats WHERE problem = NEW.id);

  INSERT INTO practice_user_stats(uid, solved, accepted, total, distinct_problems)
  SELECT
    s.uid,
    count(*) FILTER (WHERE s.accepted > 0),
    sum(s.accepted),
    sum(s.total),
    count(*)
  FROM practice_user_problem_stats s
  JOIN problems p ON p.id = s.problem
  WHERE p.public = 1
    AND s.uid IN (SELECT uid FROM practice_user_problem_stats WHERE problem = NEW.id)
  GROUP BY s.uid;
END;

PRAGMA user_version = 26;
