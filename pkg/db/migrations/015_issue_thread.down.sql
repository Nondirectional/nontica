ALTER TABLE issue DROP COLUMN IF EXISTS session_ref;
ALTER TABLE task DROP COLUMN IF EXISTS coalesced_comment_ids;
ALTER TABLE task DROP COLUMN IF EXISTS trigger_comment_id;
DROP TABLE IF EXISTS issue_comment;
