-- 021_context_usage.down.sql
DROP TABLE IF EXISTS issue_context_usage;
ALTER TABLE conversation DROP COLUMN IF EXISTS context_sampled_at;
ALTER TABLE conversation DROP COLUMN IF EXISTS context_window;
ALTER TABLE conversation DROP COLUMN IF EXISTS context_tokens;
