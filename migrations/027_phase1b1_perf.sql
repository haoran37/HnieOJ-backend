-- Phase 1B.1 migration v27 (additive only; never modifies historical schema or v1-v26 migrations).
-- Provides O(1) exact per-user submission counts for inclusion-exclusion pagination totals:
--   |public_practice U own| = |public_practice| + |own| - |public_practice ∩ own|
-- Also enables O(#users) exact total for unfiltered admin submissions pagination.

CREATE TABLE IF NOT EXISTS user_submission_stats (
  uid   INTEGER PRIMARY KEY,
  total INTEGER NOT NULL DEFAULT 0
);

-- One-time idempotent backfill (runs only when upgrading < v27).
DELETE FROM user_submission_stats;
INSERT INTO user_submission_stats(uid, total)
  SELECT uid, count(*) FROM submissions GROUP BY uid;

-- Incremental triggers (do NOT fire on status transitions during judging).
DROP TRIGGER IF EXISTS p1b1_sub_cnt_ins;
CREATE TRIGGER p1b1_sub_cnt_ins AFTER INSERT ON submissions
BEGIN
  INSERT INTO user_submission_stats(uid, total)
  VALUES(NEW.uid, 1)
  ON CONFLICT(uid) DO UPDATE SET total = total + 1;
END;

DROP TRIGGER IF EXISTS p1b1_sub_cnt_del;
CREATE TRIGGER p1b1_sub_cnt_del AFTER DELETE ON submissions
BEGIN
  UPDATE user_submission_stats SET total = total - 1 WHERE uid = OLD.uid;
  DELETE FROM user_submission_stats WHERE uid = OLD.uid AND total <= 0;
END;

DROP TRIGGER IF EXISTS p1b1_sub_cnt_upd;
CREATE TRIGGER p1b1_sub_cnt_upd AFTER UPDATE OF uid ON submissions
WHEN OLD.uid <> NEW.uid
BEGIN
  UPDATE user_submission_stats SET total = total - 1 WHERE uid = OLD.uid;
  DELETE FROM user_submission_stats WHERE uid = OLD.uid AND total <= 0;
  INSERT INTO user_submission_stats(uid, total)
  VALUES(NEW.uid, 1)
  ON CONFLICT(uid) DO UPDATE SET total = total + 1;
END;

PRAGMA user_version = 27;
