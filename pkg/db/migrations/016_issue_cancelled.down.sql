-- 016_issue_cancelled.down.sql
-- Normalize cancelled rows back to open first so the restored 4-value CHECK
-- validates: a cancelled issue reopens as an ordinary open issue.

UPDATE issue SET status = 'open' WHERE status = 'cancelled';

ALTER TABLE issue DROP CONSTRAINT issue_status_check;
ALTER TABLE issue ADD CONSTRAINT issue_status_check
    CHECK (status IN ('open','in_progress','in_review','done'));