# Server 云服务器 Docker Compose 部署

## Goal

把 nontica server 部署到个人云服务器（Debian amd64, 2C2G/40G），以 Docker Compose 生产栈运行：postgres + migrate + server 三容器；本地交叉编译 + rsync + ssh 的一键 `make deploy` 流程；经 TLS 反代对外提供 human API 与 daemon API，端到端跑通 desktop 客户端与工作机 daemon。

## Decisions

- D1 (user, 2026-12-01): Docker Compose 部署形态（对比裸跑 systemd / 托管 Postgres）。
- D2 (user): 个人自用，单用户，无多租户/鉴权体系扩展需求；服务器上还运行着其他服务。
- D3 (user): 需要一键部署（`make deploy` 级别，不允许每次手工多步操作）。
- D4 (user confirm 2026-12-01): 本地交叉编译 + rsync 二进制到服务器 + 服务器上仅做秒级 `COPY` 构建，服务器零编译负载（对比服务器上 git pull + 容器内编译 Go，2C 上慢且占资源）。
- D5 (user): 有域名可解析到该服务器；现有 ERP 栈已用容器化 Caddy 占用 80/443，nontica 以子域名接入现有 Caddy。
- D6 (探查定案 2026-12-01, **revised after first deploy — see design.md §1.a**): 反代接入形态 = nontica compose 以 external 网络加入 ERP 的 `non-erp-prod_default`，Caddy 按容器名反代 `nontica-server-1:8080`；loopback publish `127.0.0.1:8080` 仅保留给宿主本地排查。原「宿主回环 172.17.0.1」方案实测不可达（docker0 路由 linkdown + Docker 28+ loopback publish 的 per-network hairpin 隔离），已弃用。不动 ERP 的 compose/网络。

## Resolved Questions

- Q1 ✅ 答案为「容器化统一反代」：80/443 由 `non-erp-prod-caddy-1`（Caddy，HTTP/1.1-3 + 2019 管理 API）占用，Caddyfile 宿主 bind mount 于 `/opt/non-erp/deploy/prod/Caddyfile`（只读挂载，站点块用 `{$SITE_HOST}` → `reverse_proxy web:80` 模式）。nontica 接入 = 追加站点块 + `caddy reload`，见 D6。
- Q2 ✅ `root@47.113.180.54`（免密已验证），端口 22 默认；deploy 脚本以 `DEPLOY_HOST` 变量暴露。
- Q3（新增，部署前需用户操作）：nontica 子域名定名（建议 `nontica.nondirectional.bond`），并在 DNS 服务商添加 A 记录 → 47.113.180.54。

## Requirements

### 部署产物
- R1 生产镜像 `Dockerfile`（多阶段或 COPY-only）：入口仅 `nontica-server` 与 `nontica-migrate` 两个静态二进制（`CGO_ENABLED=0`，linux/amd64 交叉编译产物），基础镜像含 healthcheck 所需工具。
- R2 `deploy/docker-compose.prod.yml` 生产栈：
  - postgres: `postgres:17-alpine`，凭据走 `.env`，**不暴露宿主端口**（仅 compose 内网），数据卷持久化，`pg_isready` healthcheck。
  - migrate: oneshot 容器，`depends_on: postgres(healthy)`，运行幂等迁移器后退出；迁移版本表保证重复部署安全。
  - server: `BIND_ADDR=0.0.0.0` + `PORT`，`HUMAN_TOKEN`/`DAEMON_TOKEN` 必填（沿用 config.go 既有的非 loopback 强制校验），`depends_on: migrate(service_completed_successfully)`，healthcheck 打 `/api/health`，日志 `json-file` 轮转限额（防 slog 无限增长吃满 40G 盘）。
- R3 密钥管理：服务器端 `.env`（`POSTGRES_PASSWORD`/`DAEMON_TOKEN`/`HUMAN_TOKEN`，`openssl rand -hex 32` 生成）不入 git；仓库内提供 `.env.example` 与首次生成指引文档。

### 一键部署
- R4 `make deploy`（或其调用的 `scripts/deploy.sh`）端到端完成：交叉编译 → rsync 二进制 + compose 文件 + Dockerfile 到服务器 → ssh 触发 `docker compose up -d --build` → 远端 `curl /api/health` 验收成功才退出非零；SSH 目标通过变量/本地配置文件指定（Q2）。
- R5 幂等重部署：再次 `make deploy` 不丢数据（postgres 卷保留）、不重复迁移（migrate 幂等）、server 容器平滑替换。
- R6 全程无服务器侧 Go 工具链 / git 依赖（rsync 产物即完整部署上下文）。

### TLS 反代与网络
- R7 对外唯一入口是 TLS 反代（形态取决于 Q1）：human API、desktop UI WS、daemon WS（`daemon:task_available` 等唤醒 + HTTP claim）全部可达；反代配置支持 WebSocket upgrade 与合理超时。
- R8 Postgres 永不对公网暴露。
- R9 daemon 断线兜底不回归：WS 断开时 5s HTTP claim 轮询照常工作（服务器重启后 daemon 自动重连并继续领任务）。

### 客户端接入
- R10 部署文档写清两端接入：工作机 daemon `~/.nontica/config.yaml`（`server_url` 指向公网地址 + 新 `daemon_token`）；desktop 客户端连接配置。

## Acceptance Criteria

- [ ] AC1 空白服务器上首次 `make deploy` 一条命令从零到 `curl https://<域名>/api/health` 返回 200。
- [ ] AC2 第二次 `make deploy`：postgres 数据保留（旧任务/会话仍在）、迁移不重复执行、部署总时长 < 首次。
- [ ] AC3 工作机 daemon 以 `server_url=https://<域名>` 完成注册，端到端领取一个任务并驱动 pi 到终态落库。
- [ ] AC4 desktop 连接公网 server：登录/对话/流式事件/取消均正常（`wss://` 经反代）。
- [ ] AC5 证书有效（浏览器绿锁），HTTP 明文访问被拒或重定向。
- [ ] AC6 `docker ps` 中 postgres 无 `0.0.0.0:5432` 类端口映射；容器日志有 size 上限。
- [ ] AC7 服务器重启后：compose 自动拉起（restart policy），daemon 自动重连，无人工干预恢复服务。
- [ ] AC8 仓库内新增文件不包含任何真实密钥/域名敏感值（`.env.example` 占位即可）。

## Out of scope (MVP)

- 数据备份自动化（pg_dump cron / 异地备份）——后续任务；MVP 仅确保数据卷持久化。
- CI/CD 镜像发布（GHCR 等）与多环境（staging/prod）区分。
- 监控/告警、资源限额（2C2G 个人用暂不需要）。
- 升级回滚脚本（`migrate -down` 已有，编排不包）。

## Notes

- **服务器实测现状（2026-12-01 探查）**：Debian 12 bookworm, x86_64, 2C, 内存 total 1.6G / available ~1.0G, 盘 40G 已用 4.2G；Docker 29.10.1 + Compose v5.8.1 已装；运行中的 ERP 栈（non-erp-prod-{web,api,caddy,db}）占 80/443（caddy）并自建 Postgres；caddy 容器 → 宿主网关 172.17.0.1 连通性实测 OK；现有域名 `wash.nondirectional.bond`（Caddy 注释：国内机 ACME 需域名已备案路径）。
- server 配置面已确认：`DATABASE_URL` 必填；非 loopback 绑定强制要求 `HUMAN_TOKEN`（`internal/config/config.go`）；`DAEMON_TOKEN` 空则拒绝一切 daemon 请求。生产栈三项 token/env 全部必填。
- `cmd/migrate` 为幂等迁移器（内嵌 SQL + `schema_migrations` 版本表），oneshot 容器化天然安全。
- ERP 栈在 `/opt/non-erp/deploy/prod/` 已有 setup/release/backup/restore 脚本模式，nontica 的部署脚本对齐该风格；nontica 服务器目录定 `/opt/nontica/`。
- **AC8 豁免（user, 2026-12-01）**：AC8 的意图是部署产物（`deploy/`、`scripts/`、`Makefile`）不含真实密钥/部署目标——此约束对部署产物全部成立（V4 复验通过）。本任务文档（`.trellis/tasks/12-01-server-deploy/`）中记录的服务器 IP 与域名是探查事实，属运维文档的一部分；仓库为个人私有仓库，用户显式豁免任务文档入库存放这些值。
