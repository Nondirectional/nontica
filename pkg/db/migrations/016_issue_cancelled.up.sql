-- 016_issue_cancelled.up.sql
-- cancelled terminal state (12-04-row-hover-archive-cancel-button).
-- issue.status gains a fifth value: a human may cancel an open / in_progress /
-- in_review issue (PATCH, whitelist in internal/service/issue.go); done stays
-- terminal. The 004 CHECK was declared inline (anonymous), so PG named it
-- issue_status_check — the default-name rewrite 014 used for task_source_check.

ALTER TABLE issue DROP CONSTRAINT issue_status_check;
ALTER TABLE issue ADD CONSTRAINT issue_status_check
    CHECK (status IN ('open','in_progress','in_review','done','cancelled'));