-- A pre-upgrade registration is never evidence of unattended execution support.
ALTER TABLE agent_runtime ADD COLUMN codex_auto boolean NOT NULL DEFAULT false;
