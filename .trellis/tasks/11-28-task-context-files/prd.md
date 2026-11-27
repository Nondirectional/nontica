# 任务级上下文文件：随任务附带文件落盘到 cwd/.nontica/context/

## Goal

v1.5 子任务 A：`POST /api/tasks` 与 `nontica task create` 可附带一组「上下文文件」；server 存入 `task.context_files JSONB`；daemon claim 后在 **StartTask 之前**把它们落盘到 `<cwd>/.nontica/context/`，任务简报里列出清单。CLI 传路径（client 读取内容后以 base64 发送），HTTP 传 base64 内容。

## Background

- `11-27-pi-capabilities/research/advice.md` §B 把「任务级附加资料（reference docs，agent 执行时按需 read）」定义为**任务字段**而非 agent 字段，当时留给 v2；v1.5 落地。
- 11-27-no-worktree 之后任务一律在 `task.Cwd` 原地执行，`.nontica/context/` 就落在用户仓库根；需要明确定义清理与 gitignore 行为（见 D3 / D4）。
- 现有链路：`createTaskRequest`（`internal/handler/task.go:29`）→ `db.CreateTaskParams` → `INSERT INTO task (...)`（`pkg/db/queries/task.sql:5`）→ claim 时 `buildClaimedTasks`（`internal/handler/daemon.go:294`）组装 `protocol.ClaimedTask`（`internal/protocol/messages.go:150`）→ daemon `handleTask`（`internal/daemon/daemon.go:570`）→ `writePromptFiles`（`internal/daemon/prompt_files.go:27`）写 brief.md。

## Requirements

- R1 **协议**：`createTaskRequest.context_files: [{path, content_base64}]`，每项 `path` 为相对路径（禁止绝对路径、`..`、空），`content_base64` 为文件内容；server 校验后以 JSONB 存入 `task.context_files`（形状 `[{path, content_base64}]`，与 wire 一致，便于回显）。
- R2 **限制**：单文件 ≤ 1 MiB（base64 解码后），每任务 ≤ 20 个文件，总大小 ≤ 8 MiB；超限 → 400。
- R3 **回显**：`taskResponse.context_files: [{path, size}]`（只回 path 与解码后字节数，**不回内容**，避免列表 / 详情把整份文件塞进响应）；`context_files` 为空时省略字段。
- R4 **claim**：`ClaimedTask.context_files: [{path, content_base64}]`（`omitempty`）；旧 daemon 忽略该字段，新 daemon 对旧 server 只是没有文件，两向兼容。
- R5 **daemon 落盘**：`handleTask` 在 `StartTask` 成功 **之后、`backend.Execute` 之前**调用 `writeContextFiles(logger, workDir, task.ContextFiles)`：
  - 目标目录 `<workDir>/.nontica/context/`，文件以 `path` 为相对路径写入（自动建父目录），权限 0644；
  - 落盘前清理上一次同目录残留：删除 `<workDir>/.nontica/context/` 整个目录后重建（避免上一任务的文件被本任务 agent 读到）；
  - 路径校验二次防御：`filepath.Clean` 后不得逃出 context 目录、不得为空；
  - 任一文件写失败 → 任务 `failed(agent_error)`，错误信息 `write context files: ...`，**不启动 pi**。
- R6 **简报**：`taskBriefHeader` 之后、`## Task` 之前插入 `## Context files` 段，逐行列出 `<cwd>/.nontica/context/<path>`（绝对路径），并说明「按需读取，不要修改」；无文件时该段省略。
- R7 **CLI**：`nontica task create --context <path>`（可重复），路径相对于 `--cwd`（默认当前目录）；client 读取文件、base64 编码后放入 `context_files`；文件不存在 / 是目录 / 读取失败 → 直接报错不发请求。`task get` 输出列出 context 文件 path 与 size。
- R8 **桌面端**：`CreateTaskInput.context_files?`、`Task.context_files?: {path, size}[]` 类型补充；详情页「上下文文件」MetaRow 列出 path + size。新建任务对话框**不加**附件 UI（v1.5 范围外，CLI / API 先行；见 Out of Scope）。
- R9 **README / spec**：API 表加 `context_files` 字段说明；CLI 用法加 `--context`；spec §Agent instruction & task brief delivery 补「Context files」子节；已知限制补「`.nontica/` 不自动加 gitignore」。

## Decisions

| # | 决策 |
|---|---|
| D1 | **base64 in JSON**，不用 multipart：`POST /api/tasks` 已是 JSON，multipart 要改解码与 cli 客户端两端；base64 膨胀 33% 在 8 MiB 上限内可接受。 |
| D2 | **内容存 DB**（JSONB）而非 server 本地文件：server 可能多实例 / 容器化，DB 是唯一真相源（与 agent 配置同理，advice.md §C）；retry 子任务 `CreateRetryTask` 复制 `context_files`，保证重试不丢附件。 |
| D3 | **每个任务开始前清空 `<cwd>/.nontica/context/`**：同一 cwd 并发任务本就互相干扰（no-worktree 已接受），清空保证「本任务看到的就是本任务的附件」；任务结束后**不删**（agent 可能写了引用，用户也要能看）。 |
| D4 | **不自动写 `.gitignore`**：应用零介入 git 是 no-worktree 的既定原则；README 提示用户把 `.nontica/` 加进 `.gitignore` 或全局 excludes。 |
| D5 | 落盘放在 `StartTask` 之后：claim 被 stale / cancel 拒绝时不应在用户目录留文件。 |

## Acceptance Criteria

- [x] AC1 迁移 `003_task_context_files.up.sql` 加 `task.context_files JSONB`；`sqlc generate` 后 `db.Task.ContextFiles []byte`。
- [x] AC2 `POST /api/tasks` 带 2 个 `context_files` → 201，响应 `context_files=[{path,size}]`；`GET /api/tasks/{id}` 同样回显；非法 path（`../x`、`/abs`、空）、超 1 MiB、超 20 个 → 400 带明确文案。
- [x] AC3 单测 `TestCreateTaskContextFiles`（handler，含 retry 子任务复制 context_files）、`TestWriteContextFiles`（daemon：正常写入含嵌套目录、二次调用清空旧文件、逃逸路径报错、写失败返回错误）。
- [x] AC4 端到端：真 server + daemon + 假 pi（把 `--append-system-prompt` 文件内容打到日志）→ `<cwd>/.nontica/context/a.txt`、`sub/b.md` 存在且内容一致；brief.md 含 `## Context files` 与两个绝对路径。
- [x] AC5 CLI：`nontica task create ... --context notes.md` 创建成功；`--context missing.txt` 报错且不创建任务；`task get` 列出文件。
- [x] AC6 桌面端 `tsc` + `vitest` 通过，`TaskDetail.test.tsx` 新增：带 context_files 的任务渲染 path 与 size。
- [x] AC7 门禁：go build/vet/test -race、golangci-lint 0、README/spec 更新。

## Out of Scope

- 桌面端新建任务对话框的附件选择 UI。
- 上下文文件的 gitignore 自动化、任务结束后的清理。
- agent 级常驻上下文文件（已有 instruction 承载）。
- 文件类型 / 二进制白名单（base64 任意字节；agent 读到二进制自行判断）。
