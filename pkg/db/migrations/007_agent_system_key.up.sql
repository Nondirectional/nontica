-- agent.system_key: identity of a server-owned agent. NULL for user agents.
-- A partial unique index keeps at most one row per system key. It is an
-- index (like agent_pkey), so it does not break the no-FK convention.
ALTER TABLE agent ADD COLUMN IF NOT EXISTS system_key TEXT;
-- Existing installs: the row that resolveAgent used to auto-create by name
-- becomes Nino. Only the oldest duplicate gets the key; the name is kept.
-- The UPDATE must run before the index exists: with the index in place a
-- second 'default' row would violate uniqueness if it were updated too.
-- NOT EXISTS keeps the script re-runnable: once a row carries the key (also
-- after a down/up round trip dropped the column) nothing is selected, so
-- duplicates can never both be set and hit the unique index with a 23505.
UPDATE agent SET system_key = 'nino'
WHERE id = (SELECT id FROM agent WHERE name = 'default' AND system_key IS NULL ORDER BY created_at ASC LIMIT 1)
  AND system_key IS NULL
  AND NOT EXISTS (SELECT 1 FROM agent WHERE system_key = 'nino');
CREATE UNIQUE INDEX IF NOT EXISTS agent_system_key_key
  ON agent (system_key) WHERE system_key IS NOT NULL;
