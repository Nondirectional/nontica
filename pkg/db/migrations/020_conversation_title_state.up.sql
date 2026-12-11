-- 020_conversation_title_state.up.sql
-- Conversation title provenance for the workspace tool model
-- (12-11-conversation-title-tool-model, PRD D2/D3).
--
-- title_state drives who may still change the title:
--   'user'    — set by a human (create-with-title or a rename). Never
--               overwritten by the automatic path.
--   'pending' — the first turn's first-line fallback is stored and a
--               model-generated title may still replace it.
--   'auto'    — a model-generated title was stored; never regenerated.
--
-- Existing rows default to 'user', so the upgrade is behaviour-preserving:
-- nothing in the pre-12-11 history gets rewritten, and only a conversation
-- created after this migration can ever enter 'pending'.
ALTER TABLE conversation ADD COLUMN IF NOT EXISTS title_state TEXT NOT NULL DEFAULT 'user';

ALTER TABLE conversation ADD CONSTRAINT conversation_title_state_check
    CHECK (title_state IN ('user', 'pending', 'auto'));
