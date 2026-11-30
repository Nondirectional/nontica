-- 011_agent_extensions_inherit_pi.down.sql

ALTER TABLE agent DROP COLUMN IF EXISTS extensions_inherit_pi;
