-- 020_conversation_title_state.down.sql
ALTER TABLE conversation DROP CONSTRAINT IF EXISTS conversation_title_state_check;
ALTER TABLE conversation DROP COLUMN IF EXISTS title_state;
