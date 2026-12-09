-- 018_runtime_daemon_version.up.sql
-- agent_runtime.daemon_version：daemon 注册时上报的 nontica 自身构建版本
-- （internal/version，12-09-release-version-foundation，PRD R2.3）。仅用于展示
-- （runtime list / GET runtimes）；闸门只读 X-Client-Version 请求头，不查库。
-- 可空、无默认：旧 daemon 不发 daemon_version 字段 → NULL，与「未知」语义一致。
-- cli_version 继续存 pi 版本，语义不变（PRD F2）。
ALTER TABLE agent_runtime ADD COLUMN daemon_version TEXT;
