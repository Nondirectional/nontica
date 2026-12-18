# Spec Index

> 指针，不是目标：这里只登记"写代码前该读什么、提交前该查什么"，规范正文在各文件里。

---

## 分层结构

| 层 | 入口 | 覆盖范围 |
|---|---|---|
| `backend/` | [backend/index.md](./backend/index.md) | Go 服务端（chi、sqlc + pgx/v5、PostgreSQL 17）、daemon、CLI、部署 |
| `frontend/` | [frontend/index.md](./frontend/index.md) | `desktop/`（electron-vite、React 19、Tailwind v4、`@non/ui`） |
| `guides/` | [guides/index.md](./guides/index.md) | 跨层思考触发器：代码复用、跨层数据流 |

---

## Pre-Development Checklist

写代码前按改动落点读对应入口，**读入口不算读完**——入口里 Pre-Development Checklist 指向的具体文件必须逐个打开。

- [ ] 改 `internal/`、`cmd/`、`pkg/`、SQL/迁移、`deploy/`：读 [backend/index.md](./backend/index.md) 的 Pre-Development Checklist，按其中条目打开对应正文
- [ ] 改 `desktop/`（main / preload / renderer / `@non/ui` 用法）：读 [frontend/index.md](./frontend/index.md) 的 Pre-Development Checklist，按其中条目打开对应正文
- [ ] 新增或修改事件 `kind`、JSONL 记录、WS `ui:*` 帧、RPC / HTTP payload 字段：读 [guides/cross-layer-thinking-guide.md](./guides/cross-layer-thinking-guide.md)
- [ ] 改技能、命令探测、标题或后续建议时，读 [Codex 输入与辅助隔离](./backend/quality-guidelines.md#codex-skills-and-isolated-helpers)、[目录与领取](./backend/database-guidelines.md#skill-catalogs-and-dispatch) 和 [桌面目录分区](./frontend/state-management.md)。

- [ ] 改闲时调度、自动委派、失败重试或原机恢复时，读 [自动入队与预算](./backend/database-guidelines.md#unattended-issue-admission) 和 [进程与权限](./backend/quality-guidelines.md#codex-app-server-execution)。
- [ ] 改 MCP 注册、工作区工具、凭据或自动运行权限时，读 [Pi 与 Codex 共用工具](./backend/quality-guidelines.md#shared-pi-and-codex-run-tools) 及 [数据库锁与领取规则](./backend/database-guidelines.md)。
- [ ] 改桌面引擎选择、历史归属或会话重开时，读 [引擎和会话](./frontend/component-guidelines.md#execution-engines-and-sessions) 与 [重连回放](./frontend/state-management.md#reconnect--resume-realtimewsts)。
- [ ] 改执行引擎、Nino 切换、会话恢复、模型上报或任务领取时，读 [Codex 会话与重放](./backend/quality-guidelines.md#persistent-codex-sessions)、 [运行时路由与模型目录](./backend/quality-guidelines.md#runtime-routing-and-model-lists) 和 [入队快照与调度约束](./backend/database-guidelines.md#task-routing)
- [ ] 改 `context_files`（含 `kind`）、`.nontica/context/` 落盘布局、任务简报，或动 pi 的 `prompt` / `steer` 帧：读 [backend/quality-guidelines.md](./backend/quality-guidelines.md) §Context files（两级目录、`kind` 语义、daemon 侧尺寸与图片复核）与 §The pi RPC prompt frame（键序、`images`、`[图片]` 兜底）
- [ ] 在桌面端加 main↔renderer 的能力（新 `nontica:*` channel、文件 / 剪贴板 / 图片读取）：读 [frontend/directory-structure.md](./frontend/directory-structure.md) §IPC channel naming → §Renderer-supplied sizes and paths are untrusted → §Reading the clipboard image — 传入的尺寸与路径在 main 侧一律不可信，`clipboard.readImage()` 在 Electron 45 不存在
- [ ] 动 `@non/ui` 的 `ChatComposer`（附件插槽、粘贴/拖放、accessory 宽度），或在消息流里展示附件：读 [frontend/component-guidelines.md](./frontend/component-guidelines.md) §`ChatComposer` 的附件能力 → §历史消息里的附件 — `attachments` 必须在空列表时传 `undefined`，历史 turn 的 task 不在 WS 快照里
- [ ] 要写一段"看起来项目里已经有了"的代码、改常量 / 配置、新建工具函数：先读 [guides/code-reuse-thinking-guide.md](./guides/code-reuse-thinking-guide.md)，并先 grep 现成实现
- [ ] 改符号 / 常量 / 配置项之前先 `rg` 全仓库引用（guides 的 Pre-Modification Rule）

## Quality Check

提交前按改动范围执行；完整条目在各层 index 的 Quality Check 段，这里只列闸门入口。

- [ ] 后端：`go build ./... && go vet ./... && golangci-lint run ./...`；DB 测试 `DATABASE_URL=… go test -race -count=1 ./...` 且**确认 DB 用例真的跑了**（不是 `--- SKIP`）——详见 [backend/index.md](./backend/index.md) §Quality Check
- [ ] 前端：`pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`、`pnpm -C desktop build`（main/preload 产出 `.cjs`）——详见 [frontend/index.md](./frontend/index.md) §Quality Check
- [ ] 跨层改动：新增字段 / 帧 / 记录后，按 [guides/cross-layer-thinking-guide.md](./guides/cross-layer-thinking-guide.md) 的 checklist 核对所有消费方
- [ ] 提交批次计划先给用户确认，`git commit` 不用 `--amend`，不 `push`

---

## 文件登记

| 文件 | 内容 |
|---|---|
| `backend/directory-structure.md` | Go 布局、依赖方向、`_<os>.go` 约定、平台 seam、服务文件 ownership marker |
| `backend/database-guidelines.md` | sqlc 约定、迁移、任务 CAS、孤儿恢复、sqlc 坑 |
| `backend/error-handling.md` | daemon API 状态码矩阵（正文在 Quality §Errors） |
| `backend/quality-guidelines.md` | 工具链、取消/进程/goroutine/日志规则、监听暴露、daemon 自启、版本与兼容闸门、评审沉淀规则 |
| `backend/logging-guidelines.md` | 日志键与级别（正文在 Quality §Logging） |
| `backend/deployment-guidelines.md` | prod compose、`make deploy`、Caddy、部署脚本规则 |
| `frontend/directory-structure.md` | `desktop/src` 布局、main/preload/renderer 边界、IPC 命名、服务器地址规则 |
| `frontend/component-guidelines.md` | `@non/ui` 用法、业务组件位置、Markdown/shiki、中文文案、设置页注册表 |
| `frontend/hook-guidelines.md` | `useSyncExternalStore` 选择器稳定性、WS 重连/订阅、IPC 订阅 |
| `frontend/state-management.md` | 单一 `RealtimeStore`、snapshot 替换 / by-id upsert、`seq` 去重、supervisor 状态机 |
| `frontend/type-safety.md` | `shared/protocol.ts` ↔ Go DTO 契约、边界用 `unknown`、禁 `any` |
| `frontend/quality-guidelines.md` | 工具链、构建/打包坑（`.cjs`、electron 缓存、`@non/ui` pin）、测试规则 |
| `guides/code-reuse-thinking-guide.md` | 重复代码识别、抽象时机、改常量前先搜 |
| `guides/cross-layer-thinking-guide.md` | 跨层数据流、事件日志/投影边界、流程文档时机 |

新增规范文件时，用 `nonllis-update-spec` 写正文并回到本表登记一行，同时确认对应层的 index 有指向它的 checklist 条目。
