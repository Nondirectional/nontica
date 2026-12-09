-- 018_runtime_daemon_version.down.sql
-- 撤销 018：可空展示列，直接删列即可（sqlc 的 schema 目录会读到本文件，
-- DROP COLUMN IF EXISTS 对刚加的列也能解析）。
ALTER TABLE agent_runtime DROP COLUMN IF EXISTS daemon_version;
