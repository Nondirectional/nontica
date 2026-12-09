-- 017_agent_project.up.sql
-- agent.project_id：agent 可选地归属到一个项目（12-08-agent-project-binding，PRD R1）。
-- 可空 + ON DELETE SET NULL：删除项目时绑定的 agent 保留并回到工作区级（D6）。
-- 工作区 agent（system_key 非空）从不绑定——由 API 层保证（R2.3），不加 CHECK。
ALTER TABLE agent
    ADD COLUMN project_id UUID REFERENCES project(id) ON DELETE SET NULL;
CREATE INDEX idx_agent_project ON agent (project_id);
