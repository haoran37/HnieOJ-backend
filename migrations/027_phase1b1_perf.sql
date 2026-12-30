-- Phase 1B.1 migration v27 (additive only; never modifies historical schema or v1-v26 migrations).
-- Provides O(1) exact per-user submission counts for inclusion-exclusion pagination totals:
--   |public_practice U own| = |public_practice| + |own| - |public_practice ∩ own|
-- Also enables O(#users) exact total for unfiltered admin submissions pagination.

CREATE TABLE user_submission_stats (
  uid   INTEGER PRIMARY KEY,
  total INTEGER NOT NULL DEFAULT 0
);

-- One-time backfill (runs only when upgrading < v27).
INSERT INTO user_submission_stats(uid, total)
  SELECT uid, count(*) FROM submissions GROUP BY uid;

-- Incremental triggers (do NOT fire on status transitions during judging).
CREATE TRIGGER p1b1_sub_cnt_ins AFTER INSERT ON submissions
BEGIN
  INSERT INTO user_submission_stats(uid, total)
  VALUES(NEW.uid, 1)
  ON CONFLICT(uid) DO UPDATE SET total = total + 1;
END;

CREATE TRIGGER p1b1_sub_cnt_del AFTER DELETE ON submissions
BEGIN
  UPDATE user_submission_stats SET total = total - 1 WHERE uid = OLD.uid;
  DELETE FROM user_submission_stats WHERE uid = OLD.uid AND total <= 0;
END;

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
