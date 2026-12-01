-- 012_followup_suggestions.down.sql

ALTER TABLE task DROP COLUMN IF EXISTS followup_suggestions_at;
ALTER TABLE task DROP COLUMN IF EXISTS followup_suggestions;
ALTER TABLE agent DROP COLUMN IF EXISTS followup_suggestions;
