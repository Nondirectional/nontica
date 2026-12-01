-- 012_followup_suggestions.up.sql
-- Chat follow-up suggestions (12-01-chat-followup-suggestions). After each
-- completed conversation turn the daemon may generate up to three suggested
-- follow-up prompts and store them on the turn.
--
-- agent.followup_suggestions is the per-agent opt-in switch, off by default.
-- It is read at claim time: a toggle that lands mid-conversation takes effect
-- from the next claimed turn, and turning it off never deletes stored
-- suggestions.
--
-- task.followup_suggestions holds the result as a [{label,prompt}] JSONB
-- array, or NULL when nothing was ever generated for the turn ([] means
-- "generated, nothing suggested"). One generation per turn, latest wins: the
-- UPDATE overwrites. task.followup_suggestions_at is the generation timestamp.
ALTER TABLE agent ADD COLUMN IF NOT EXISTS followup_suggestions BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE task ADD COLUMN IF NOT EXISTS followup_suggestions JSONB;

ALTER TABLE task ADD COLUMN IF NOT EXISTS followup_suggestions_at TIMESTAMPTZ;
