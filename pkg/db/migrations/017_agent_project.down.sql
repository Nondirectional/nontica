-- 017_agent_project.down.sql
-- 先删被依赖对象（索引 → 列），与 008 的 down 教训一致；
-- DROP … IF EXISTS 保证 sqlc 读 down 文件也能解析。
DROP INDEX IF EXISTS idx_agent_project;
ALTER TABLE agent DROP COLUMN IF EXISTS project_id;
