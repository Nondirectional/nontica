# 对话页输入支持附件（图片多模态 + 文件）

## Goal

对话页的输入框可以附带图片和文件：图片作为多模态内容直接送给模型（vision），文件落到任务工作目录供 agent 读取；两者在消息流中可回看。

## Background（已确认事实）

### 架构
- nontica 不直接调用 LLM provider API；agent 是 `pi --mode rpc` 子进程（`internal/agent/pi.go:161`），prompt 经 stdin JSONL 帧发送（`internal/agent/pi.go:428`）。
- pi RPC `prompt` 命令原生支持图片：`{"type":"prompt","message":"…","images":[{"type":"image","data":"<base64>","mimeType":"image/png"}]}`（pi `docs/rpc-commands.md:16-19`；`dist/modes/rpc/rpc-mode.js:322-323` 直接透传 `command.images` 到 `session.prompt`）。本机 pi 1.9.0。
- pi RPC 模式下 **`@path` 文件引用不会被展开**：`_preparePrompt`（`dist/core/agent-session.js:1771-1789`）只做 `/skill`、`/template` 展开，`@path` 是 TUI 交互模式功能。所以非图片附件没有"带进 prompt"的捷径，只能落盘后由 agent 用 `read` 工具读取。
- `RuntimeModel.Input []string`（含 `"image"`）已从 pi → `protocol.RuntimeModel`（`internal/protocol/messages.go:183`）→ `protocol.ts:122-131` 贯通，但全仓库无消费方，可用来判断当前模型是否支持看图。

### 现有输入链路（对话页）
```
ConversationView.tsx:78 draft → :292 handleSend → api.sendMessage (client.ts:495)
  → POST /conversations/{id}/messages  body {prompt, model, thinking_level}
  → handler/conversation.go:471 SendMessage → :481 decodeJSON（默认 1 MiB）
  → :558 CreateTask{Prompt…}  （task.prompt TEXT NOT NULL，001_init:46；未传 ContextFiles）
  → daemon claim → protocol.ClaimedTask (handler/daemon.go:487-513)
  → daemon.go:1290 backend.Execute(task.Prompt, …)
  → agent/pi.go:428  {"id":"initial-prompt","type":"prompt","message":prompt}  ← map[string]string，塞不进 images
```
- 对话页运行中禁止发送：`handleSend` 里 `busy` 直接 return（`ConversationView.tsx:293`），服务端 409。`steerTask` 在 renderer 无调用方。→ **本任务只需处理初始 prompt 帧，不碰 steer 帧。**
- 失败早退的 turn 用"合成轮"从 `task.prompt` 渲染用户气泡（`ConversationView.tsx:57-70` `synthesized`），正常 turn 来自 pi 的 `message_start`。`round-layout.ts` 的 `StitchedTurn` 已带 `taskId`。
- **system prompt 简报已有「Context files」一节**（`internal/daemon/prompt_files.go:159-179` `taskContextFilesSection`）：列出项目级（`(project)`）与任务级（`(task)`）文件的**绝对路径**，经 `--append-system-prompt` 注入，不在 `task.prompt` 里。
- **现有落盘会清空整个目录**：`writeContextFiles`（`daemon/context_files.go:30-37`）只要本次有文件就 `RemoveAll(<cwd>/.nontica/context/)`。同一对话连续两条带附件的消息，第二条启动时第一条的文件/图片全没。
- `piUserMessageText`（`internal/agent/pi_supplement.go:95-114`）解析 content 数组时只收 `type == "text"`，image part 会被静默丢弃。
- body 上限不对称：对话发送 1 MiB（`conversation.go:481`），建任务/issue 评论 ≈17 MiB（`comment.go:103`、`task.go:59`）。

### 已有的 context_files 机制（本任务复用）
- 契约 `TaskContextFile{Path, ContentBase64}`（`protocol/messages.go:264-270`），JSONB 列 `task.context_files`（`003_task_context_files`）。
- handler 校验 `validateContextFiles`（`handler/task_context_files.go:18-66`）：1 MiB/文件（decoded）、≤20 个、8 MiB/总；拒绝对路径 / `..` / 重复 / 空文件 / 非法 base64。回显视图 `taskContextFileView{Path, Size}`（`handler.go:484-500`），**内容不出服务端**（`task_context_files_test.go:71-86` 有防泄漏回归）。
- daemon 落盘 `writeContextFiles`（`daemon/context_files.go:28-60`）到 `<cwd>/.nontica/context/`，先清空目录，路径二次校验；项目级 `project.context_files` 已随 `ClaimedTask.ProjectContextFiles` 合并（`mergeContextFiles`）。
- Electron IPC：`nontica:selectFiles`（`main/ipc.ts:66`，无 filters）、`nontica:readFileBase64`（`:76-93`，1 MiB 硬上限）、`pathForDroppedFile`（`preload/index.ts:20`）。renderer hook `useContextAttachments.ts`、纯函数 `context-attachments.ts`。
- CSP `img-src 'self' data:`（`main/csp.ts:20`）；`blob:` 不允许。
- 没有的：剪贴板读图（renderer sandbox 拿不到 clipboard，需新 IPC）、粘贴事件处理、图片渲染（`UserBubble` 只有 `content:string`，`MessageStream.tsx:71-87`）。

### `@non/ui` ChatComposer
- pin `github:Nondirectional/non-ui-kit#8b2ad04`（= `non-ui-kit-react` master，v0.9.0；`desktop/package.json:20`）。
- 本地检出 `/Users/non/Projects/non-ui-kit/non-ui-kit-react`，与 pin 同步、干净。
- props 只有 `accessory?: ReactNode`（右下角 32px 插槽），无附件入口（`ChatComposer.tsx:13-41`）。
- 规范：缺 widget 改 kit 仓库 + bump pin，不在 nontica 侧 wrap/绕（`component-guidelines.md` §accessory 禁令；`IssueDetail.test.tsx` 有 `composerArea.childElementCount === 1` 结构断言）。

## Requirements

### R1 协议与 handler
- `protocol.TaskContextFile` 加 `Kind string \`json:"kind,omitempty"\``：`"image"` = 该文件同时作为多模态图片送给模型；空 / `"file"` = 普通文件。**这是本任务唯一新增的契约字段**，JSONB 形状随之扩展，旧数据无 `kind` 字段 → 视为 file，不需要迁移。
- `TaskContextFileView` 加 `Kind string \`json:"kind,omitempty"\``（`handler.go` 与 `protocol.ts`），回显仍不含内容。
- 对话发送请求体 `sendMessageRequest`（`conversation.go:86-90`）加 `ContextFiles []protocol.TaskContextFile \`json:"context_files"\``；`:481` 换 `decodeJSONLimit(..., maxCreateTaskBodyBytes)`（与建任务同值）；`:558` `CreateTask` 传 `ContextFiles`。
- `validateContextFiles` 加图片规则：`kind == "image"` 时 decoded ≤ 5 MiB（`maxContextImageBytes`），每条消息 ≤ 8 张（`maxContextImagesPerTask`），base64 魔数必须匹配白名单 `image/png` / `image/jpeg` / `image/webp` / `image/gif` 之一（魔数表在 handler 侧，`Kind` 不额外存 MIME，daemon 用 http.DetectContentType 复核）。图片计入现有的 20 个总数，但**不计入** 8 MiB 文件总预算（另有 `maxContextImagesTotal = 32 MiB`）。body 上限按新预算推导（`handler.go:127-128`）。
- CLI / 其他创建任务的入口（`task.go:59`、`issue.go`、`project`）对 `kind` 透传不拒绝，但本期不暴露 UI。

### R2 daemon → pi
- `agent.ExecOptions` 加 `Images []ImageContent`；新类型 `agent.ImageContent{Type:"image", Data, MimeType}` 放 `internal/agent/`（该包不 import 仓库其他包，`directory-structure.md`），由 daemon 从 `protocol` 映射——同 `CommandInfo` / `RuntimeModel` 的分层方式。`Backend.Execute` 签名不变。
- `pi.go:428` 的 prompt 帧改为结构体 `promptFrame{ID, Type, Message, Images omitempty}`。
- daemon：`writeContextFiles` 落盘后，对 `kind == "image"` 的条目读回文件 → `http.DetectContentType` 复核（与白名单不符则降级为普通文件并打 warn 日志，不中断任务）→ 组装 `agent.ImageContent` 列表，按 `context_files` 顺序 → `executeTaskAttempt`（`daemon.go:1290`）传入 `ExecOptions.Images`。
- **落盘目录按任务隔离**（D12）：项目级文件继续写 `<cwd>/.nontica/context/<path>`（每次重写，覆盖同名）；任务级文件写 `<cwd>/.nontica/context/<task-id>/<path>`，**不删除**其他任务的子目录。`RemoveAll` 只针对当前任务自己的子目录（重试时幂等）。
- 简报 `taskContextFilesSection`（`prompt_files.go:159`）扩展：任务级路径改为子目录绝对路径；每行带 human-readable 大小；`kind == image` 的条目追加「已作为图片提供，无需再读取」。**不新增段落、不碰 `task.prompt`**。
- `piUserMessageText`（`pi_supplement.go:95-114`）：遇 image part 输出占位 `[图片]`，不再静默丢弃；保证 `content` 非空（`task_message` 的 `NULLIF(content,'')` 会把它变 NULL）。

### R3 Electron main / preload
- `nontica:readFileBase64` 加 `maxBytes` 入参（默认 `MAX_CONTEXT_FILE_BYTES`，图片传 `MAX_IMAGE_BYTES`）。
- `nontica:selectFiles` 加可选 `filters` 入参（图片模式只列图片扩展名）。
- 新增 `nontica:readClipboardImage`：main 用 `clipboard.readImage()` 读剪贴板位图，`toPNG()` 后返回 `{contentBase64, mime:'image/png'}`；剪贴板无图返回 `null`。**当前仓库无任何 clipboard 读 IPC，这是新能力。**
- 新增 `nontica:readContextImage({cwd, taskId, path})`：读 `<cwd>/.nontica/context/<taskId>/<path>` 返回 `{contentBase64}`，供气泡渲染历史缩略图。路径校验：`taskId` 必须是 UUID 形状、`path` 必须相对且 resolve 后仍在 `<cwd>/.nontica/context/<taskId>/` 内（与 `writeContextFiles` 同规则）；超出上限 `MAX_IMAGE_BYTES` 时返回错误（缩略图由 renderer 侧 canvas 缩放）。文件不存在返回 `null`，气泡退化为文件 chip。
- `preload/index.ts` `NonticaBridge` 加对应方法；`IPC_CHANNELS` 同步（`main/ipc.ts:127-139`）。
- `shared/types.ts` 新增 `MAX_IMAGE_BYTES = 5 << 20`。

### R4 `@non/ui` ChatComposer 扩展（上游，kit 0.10.0）
- 新增 `attachments?: ReactNode` 插槽：渲染在 textarea **上方**、输入框边框内，横向排列；传 falsy 时不渲染，DOM 与 0.9.0 逐字一致。
- 新增 `onPaste?: (event: React.ClipboardEvent<HTMLTextAreaElement>) => void` 与 `onDrop?: (event: React.DragEvent<HTMLTextAreaElement>) => void`：在 kit 自己的 handler 之前调用；消费方 `preventDefault()` 则 kit 不再处理。默认不传时行为与 0.9.0 一致。
- kit 的行数→高度数学（`ROW_PX`/`CHROME_PX`）不受影响：attachments 插槽在正常流中撑高容器，textarea 自身 `min-h`/`max-h` 不变。
- 新增 `accessoryWidth?: number`（默认 32）：右内距按它查表而非写死 `pr-20`。对话页的 `accessory` 已被 `ContextRing`（28px）占用，再加 📎 按钮后总宽 ≈64px，不参数化会压到输入文本。
- CHANGELOG 记录；nontica bump pin 到新 commit。

### R5 renderer UI（对话页）
- 新建 `features/conversations/ComposerAttachments.tsx`：横向 chip 条，每个 chip 显示缩略图（图片，data: URL）或文件名 + 大小（文件），带 × 移除按钮；超过 N 个时尾部显示 "+M"。
- 新建 `features/conversations/useComposerAttachments.ts`：状态为 `Map<path, ComposerAttachment>`，`ComposerAttachment = {kind:'image'|'file', path, size, contentBase64, previewUrl?}`；提供 `addImages(paths)`、`addFiles(paths)`、`addFromClipboard()`、`remove(path)`、`clear()`；上限与错误 toast 复用 `useContextAttachments` 的形态。
- 入口：composer 左下角 `accessory` 插槽放 📎 `IconButton` + 现有 `ContextRing` 并排（kit `accessoryWidth={64}`），点击 📎 弹 `FloatingMenu`（选择图片 / 选择文件 / 粘贴剪贴板图片）；粘贴和拖放通过 kit 的 `onPaste` / `onDrop` 处理。
- 提交：`ConversationView.tsx:292 handleSend` 把 `context_files`（含 `kind`）一并传给 `api.sendMessage`；成功后 `clear()`。
- 模型不支持图片时（`RuntimeModel.input` 不含 `"image"`）：添加图片给出 warning toast「当前模型不支持图片，图片将作为文件附带」，并以 `kind` 空（file）提交。
- 展示：`MessageStream.tsx` `UserBubble` 接收 `attachments: TaskContextFileView[]`，图片显示缩略图网格（点击放大用现有 `AppDialog`），文件显示为 chip。附件视图由 `StitchedTurn.taskId`（`ConversationView.tsx:40`）从 store 的 task 取（`task.context_files`），经 `RoundSegmentsView`（`MessageStream.tsx:26`，合成轮与真转录轮的共同入口，`ConversationView.tsx:372`）透传到 `UserBubble`，**不改 `Message` / `task_message` 契约**。
- 历史缩略图的图片内容经新 IPC `nontica:readContextImage({cwd, taskId, path})` 从 `<cwd>/.nontica/context/<taskId>/<path>` 读取（见 R3），`cwd` 取 `task.cwd`（Task DTO 已有，`protocol.ts:167`），`taskId` 即 `StitchedTurn.taskId`。
- 添加时用 `createImageBitmap` + canvas 生成 ≤256px 的 JPEG 缩略图用于 composer 预览，**原图 base64 不进 DOM**（只进 payload）。

### R6 契约与规范
- `desktop/src/shared/protocol.ts` 同 commit 加 `TaskContextFile.kind`、`TaskContextFileView.kind`、`sendMessage` 入参类型。
- 按 `guides/cross-layer-thinking-guide.md` checklist 核对所有消费方：`GetTask` / replay DTO（`conversation.go:92-108`）/ `task_response` / CLI（`cmd/nontica/conversation.go:257`）。
- `.nonllis/spec/frontend/component-guidelines.md` 加 §附件插槽 一节（kit 0.10.0 用法、R4 的语义约定）；`backend/database-guidelines.md` 记录 `kind` 字段的兼容语义。

## Acceptance Criteria

- [ ] AC1 发送带 1 张 PNG 的消息：daemon 日志可见 prompt 帧含 `images` 数组且 `mimeType` 正确；pi 会话正常完成；`task.context_files` 落库为 `[{kind:"image", path:"<name>.png", content_base64:…}]`；该文件出现在 `<cwd>/.nontica/context/<task-id>/<name>.png`。
- [ ] AC2 发送带 1 个 `.txt` 文件的消息：daemon 启动前 `<cwd>/.nontica/context/<task-id>/<name>.txt` 存在且内容与上传一致；system prompt 简报的「Context files」节列出该文件绝对路径与大小；`task.prompt` 落库内容不变。
- [ ] AC3 用户气泡显示该消息的图片缩略图与文件 chip；刷新页面（replay）后仍显示；失败早退的合成轮同样显示。
- [ ] AC3b 同一对话连续发两条带附件的消息：第一条的文件与缩略图在第二条运行期间与之后都仍可读（不再被 `RemoveAll` 清掉）；项目级 `context_files` 仍每次覆盖重写到根目录。
- [ ] AC4 粘贴剪贴板中的截图：composer 立即出现缩略图 chip；发送后与 AC1 相同。
- [ ] AC5 拖拽一张图片到输入框：同 AC4。
- [ ] AC6 超过 5 MiB 的图片、非白名单 MIME、超过 8 张：客户端拒绝并 toast；服务端对同样输入返回 4xx（两道闸都有测试）。
- [ ] AC7 `RuntimeModel.input` 不含 `"image"` 时添加图片：warning toast + 以 file 提交；发送后 prompt 帧不含 `images`，文件仍落盘。
- [ ] AC8 对话页不传 `context_files` 时：HTTP 请求体与改动前逐字节一致；prompt 帧不含 `images` 键；简报无「Context files」节；kit 不传 `attachments` / `onPaste` / `onDrop` 时 DOM 与 0.9.0 快照一致。
- [ ] AC9 `GET /api/tasks/{id}` 与 replay DTO 的 `context_files` 只含 `{path, size, kind}`，不含 `content_base64`（测试断言）。
- [ ] AC10 daemon 侧复核：一个 `kind:"image"` 但内容不是图片的条目 → 降级为文件 + warn 日志，任务不失败（单测）。
- [ ] AC11 `go build ./... && go vet ./... && golangci-lint run ./...` 通过；DB 测试真的跑了；`pnpm -C desktop exec tsc --noEmit`、`test`、`build` 通过；kit `pnpm test && pnpm typecheck` 通过。
- [ ] AC12 手动：真实 Electron 启动，`(client)` 零错误，`pnpm dev` 下 AC1–AC7 逐条走通（无显示环境，不声称自动化）。

## 范围外

- Issue 页评论 / steer 帧发图（`pi_supplement.go:179`）。
- 非对话页（NewIssueDialog / ProjectForm）的 UI 变化。
- 图片编辑、压缩选项 UI。
- CLI `nontica conversation send` 加 `--image` 参数。
- pi 版本闸门（`prompt.images` 需要的最低 pi 版本）：本期不加。
- `.nontica/context/<task-id>/` 的清理策略：本期不清理（与 README:375 「任务结束后不清理」一致），由用户 `.gitignore` / 自行处理。

## Plan（草案，design.md 定稿后细化）

1. `@non/ui` 0.10.0：`attachments` / `onPaste` / `onDrop` + 测试 + CHANGELOG → push → 得到 commit hash。
2. nontica bump pin，`pnpm install`，`tsc --noEmit`。
3. 协议 + handler（R1）→ Go 测试。
4. daemon → pi（R2）→ `pi_test.go` 加帧断言。
5. Electron IPC（R3）。
6. renderer hook + 组件 + 展示（R5）→ vitest。
7. 规范更新（R6）、手动验收（AC12）。

## Decisions

- D1 真多模态（方案 B）而非 context_files 降级：用户决定。A 模型只拿到路径靠工具读，不是 vision。
- D2 本期只做对话页：用户决定。steer 帧、issue 评论另开任务。
- D3 改 `@non/ui` 上游而非 nontica 侧 wrap：用户决定，也是 `component-guidelines.md` 的硬规则。
- D4 图片与文件同时做：用户决定。
- D5 非图片附件走 `context_files` 落盘：技术事实决定——pi RPC 不展开 `@path`，没有其他通路。
- D6 只改初始 prompt 帧、不碰 steer 帧：对话页运行中禁止发送（`ConversationView.tsx:293`），steer 在 renderer 无调用方。
- D7 图片落盘到 `<cwd>/.nontica/context/` 而非存库（方案 B）：用户决定。图片与文件共用一套存储、校验、回显、落盘机制，不新增表 / 迁移；代价是对话历史里的缩略图依赖工作目录。
- D8 用显式 `kind` 字段区分图片与文件，而非扩展名 / 魔数嗅探：显式语义可测试、回显能区分缩略图与 chip、用户可控。魔数只在 handler 与 daemon 作为**校验**，不作为分类依据。
- D9 附件元数据挂在 task 上、气泡按 `taskId` 取，不改 `Message` / `task_message`：一个 turn = 一个 task，`StitchedTurn` 已带 `taskId`（`ConversationView.tsx:40`），`RoundSegmentsView` 是合成轮与真转录轮的共同入口，零契约改动即可覆盖两条路径。
- D10 历史缩略图经 desktop IPC 读取（方案 A），不加服务端路由：用户决定。desktop 模式下 daemon 一定在本机，`task.cwd` 已在 DTO；与 `readFileBase64` 的「renderer 不碰文件系统，经 main 读」模式一致，少一条路由就少一个鉴权 / 审计面。代价：CLI / 其他客户端拿到的视图仍只有元数据。
- D11 kit 的 `accessory` 宽度参数化（`accessoryWidth`）而非把 📎 挪到 hint 行或外层：`accessory` 已被 `ContextRing` 占用，规范禁止外层 wrap；hint 行在输入框下方，语义上不是「输入的一部分」。
- D12 任务级 context_files 落盘到 `<cwd>/.nontica/context/<task-id>/` 且不删其他任务的子目录（方案 B）：用户决定。现状是每次 `RemoveAll` 整个目录，第二条带附件的消息会让第一条的图片/文件消失——历史缩略图和 agent 跨轮读文件都会坏。项目级文件仍写根目录并每次覆盖（「环境」语义不变）。代价：目录多一层、磁盘不自动回收。
