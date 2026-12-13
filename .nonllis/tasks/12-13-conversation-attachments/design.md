# Design：对话页输入支持附件（图片多模态 + 文件）

> 对应 `prd.md` D1–D10。本文只记方案、契约、取舍；需求与验收见 prd。

## 1. 方案总览

图片和文件统一走现有的 **context_files** 通路：都是 `{path, content_base64}` 落到 `<cwd>/.nontica/context/`，由 daemon 落盘。区别只在一个新字段 `kind: "image"`——daemon 落盘后把 `kind == "image"` 的条目读回、复核魔数、组成 pi RPC `prompt` 帧的 `images` 数组送给 vision。

```
renderer                          server (handler)                 daemon                         pi
─────────────────────────────    ─────────────────────────────    ──────────────────────────    ─────────────
sendMessage({prompt,
  context_files:[                 validateContextFiles             claim → ClaimedTask
   {kind,path,content_base64},    + 图片规则(R1)                    writeContextFiles → <cwd>/
   …]})                           CreateTask.ContextFiles             .nontica/context/
      │                                   │                         image 条目读回复核 → images
      ▼                                   ▼                         prompt += 附件清单
POST /conversations/{id}/messages   task.context_files JSONB           │
                                                                  ▼
                                                            ExecOptions.Images
                                                                  │
                                                                  ▼
                                                            {"type":"prompt","message":…,
                                                             "images":[{type:"image",data,mimeType}]}
```

不新增表、不新增迁移、不新增服务端路由。新增：1 个 JSON 字段、2 个 IPC channel、3 个 kit prop。

## 2. 契约

### 2.1 `TaskContextFile.kind`（唯一的数据契约改动）

```go
// internal/protocol/messages.go
type TaskContextFile struct {
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64"`
	// Kind 为 "image" 时该文件同时作为多模态图片送给模型；空或 "file" 为普通文件。
	// 回显视图同名字段；内容不出服务端的约定不变。
	Kind string `json:"kind,omitempty"`
}
```

- JSONB 旧数据无 `kind` → Go 零值 `""` → 视为 file。**无需迁移**。
- 回显 `TaskContextFileView` 加 `Kind string \`json:"kind,omitempty"\``（`handler.go` + `protocol.ts`）。
- 存储时 `Kind` 只接受 `"image"` / `""` / `"file"`，其他值 handler 400（防客户端塞任意字符串进库）。

### 2.2 限额（handler 侧，`task_context_files.go`）

| 规则 | 值 | 说明 |
|---|---|---|
| `maxContextFileBytes` | 1 MiB | 不变，`kind != image` |
| `maxContextImageBytes` | **5 MiB** | decoded；pi 侧会 resize 到 ≤2000×2000，原图不必须更大 |
| `maxContextFilesPerTask` | 20 | 不变，图片 + 文件合计 |
| `maxContextImagesPerTask` | **8** | 仅 `kind == image` |
| `maxContextFilesTotal` | 8 MiB | 不变，**只计文件** |
| `maxContextImagesTotal` | **32 MiB** | 仅图片 |
| 图片 MIME 白名单 | png / jpeg / webp / gif | 由 **魔数** 判定（`imageSniff` 表），扩展名不参与 |

`maxCreateTaskBodyBytes`（`handler.go:128`）改为 `maxContextImagesTotal*4/3 + maxContextFilesTotal*4/3 + 1 MiB` ≈ 42 MiB。对话发送路由（`conversation.go:481`）换用这个上限。

### 2.3 daemon → agent

```go
// internal/agent/agent.go（该包不 import 仓库其他包）
type ImageContent struct {
	Type     string `json:"type"` // 固定 "image"
	Data     string `json:"data"` // base64
	MimeType string `json:"mimeType"`
}
// ExecOptions 加：
Images []ImageContent
```

prompt 帧（`pi.go:428`）：
```go
type promptFrame struct {
	ID      string         `json:"id"`
	Message string         `json:"message"`
	Type    string         `json:"type"`
	Images  []ImageContent `json:"images,omitempty"`
}
```
无图片时序列化结果与现在逐字节一致：`omitempty` 去掉 `images` 键，**字段序 `id/message/type`** 对齐原 `map[string]string` 的字母序（实现时发现 map 是按键名排序序列化的，结构体按声明序）。

### 2.4 Electron IPC（新增 2 个 channel，改 2 个）

| channel | 入参 | 返回 | 说明 |
|---|---|---|---|
| `nontica:readFileBase64` | `{path, maxBytes?}` | `ReadFileResult` | 加可选 `maxBytes`，默认 `MAX_CONTEXT_FILE_BYTES` |
| `nontica:selectFiles` | `{filters?: Electron.FileFilter[]}` | `string[]` | 加可选 filters |
| `nontica:readClipboardImage` | — | `{contentBase64, mime:'image/png'} \| null` | `clipboard.read()` → `ClipboardItem[]` → `getType(image/*)` → `nativeImage.createFromBuffer` → `toPNG()`。**`clipboard.readImage()` 在 Electron 45 不存在**（实现时发现，已按 W3C 异步 API 改） |
| `nontica:readContextImage` | `{cwd, taskId, path}` | `{contentBase64} \| null` | 读 `<cwd>/.nontica/context/<taskId>/<path>`；`taskId` 必须 UUID 形状，`path` resolve 后必须仍在该子目录内；不存在 → null |

`readContextImage` 的路径校验：`taskId` 匹配 `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`（大小写不敏感）；`path` 经 `path.resolve` 后必须以 `path.resolve(cwd, '.nontica', 'context', taskId) + sep` 开头，否则抛错。main 侧校验，renderer 不可信。

### 2.5 kit 0.10.0（`@non/ui` ChatComposer）

```ts
export interface ChatComposerProps {
  // … 0.9.0 的 props 不变 …
  /** 渲染在 textarea 上方、边框内的附件条；falsy 时不渲染，DOM 与 0.9.0 一致。 */
  attachments?: ReactNode
  /** 在 kit 自己的 paste 处理之前调用；消费方 preventDefault() 则 kit 不再处理。 */
  onPaste?: (event: React.ClipboardEvent<HTMLTextAreaElement>) => void
  /** 同上语义。 */
  onDrop?: (event: React.DragEvent<HTMLTextAreaElement>) => void
}
```

- 挂在 `Textarea` 透传的 `...rest` 上（`textareaProps` 已走这条路，kit 自己的 `handleKeyDown` 也在 bubble 阶段），所以 **capture 阶段优先**由消费方在 `onPaste` 内部决定是否 `preventDefault()`。kit 现有行为：不传 = 不挂监听，与 0.9.0 一致。
- attachments 插槽放在 `<div class="relative">` 容器的第一个子节点、`<Textarea>` 之前，正常流撑高；`ROW_PX` / `CHROME_PX` 只描述 textarea 自身，不受影响。
- 测试：三条新用例（不传 falsy 时 DOM 快照不变；`attachments` 渲染位置在 textarea 之前；`onPaste` preventDefault 后 kit 默认不触发）。

## 3. daemon 侧图片处理与落盘布局

### 3.1 落盘布局（D12）

```
<cwd>/.nontica/context/
├── README.md            ← 项目级（project.context_files），每次重写、同名覆盖
├── docs/style.md        ← 项目级
└── <task-id>/           ← 任务级（task.context_files），一个任务一个子目录
    ├── shot.png         (kind: image)
    └── notes.md
```

`writeContextFiles` 拆成两段：
- 项目级：`RemoveAll(root 下非 UUID 子目录的文件)` 不现实也不必要——**只写不删**，同名覆盖。旧的项目级文件如果从 project 配置里移除了会残留在磁盘，这是现有行为（现状也是只在有文件时清空），本期不改。
- 任务级：`os.RemoveAll(<root>/<task-id>)` 后 `MkdirAll` + 写入（重试幂等）；**不碰**其他子目录。
- `mergeContextFiles` 退役：分目录后不再有「同名覆盖」问题，项目级和任务级各写各的。简报里仍按 `(project)` / `(task)` 分列。

受影响的文档 / 帮助文本（同 commit 改）：`README.md:77,130,160,228,375`、`cmd/nontica/task.go:177,195` 的 flag 描述、`desktop/src/renderer/src/features/issues/NewIssueDialog.tsx:215` 的 hint、`protocol.ts:149` 与 `client.ts:60` 的注释、`003_task_context_files.up.sql:5` 的注释（迁移文件不改，只在 database-guidelines 记一笔）。

### 3.2 图片复核与组装

```
writeContextFiles → 落盘（3.1）
  │
  └─ for f in task.ContextFiles where f.Kind == "image":
        raw := os.ReadFile(<cwd>/.nontica/context/<task-id>/<f.Path>)
        mime := http.DetectContentType(raw[:512])
        if mime ∉ whitelist: log.Warn("image kind mismatch", path, mime); continue  // 降级为文件
        images = append(images, ImageContent{Type:"image", Data: base64(raw), MimeType: mime})
```

- **复核而非信任**：handler 已按魔数校验，daemon 再查一次是因为它不信任 wire shape（`writeContextFiles` 注释的原则）。不符只降级不失败——图片进不了 vision 不该让整个任务挂掉。
- 图片路径只从 **task 级** `ContextFiles` 取，项目级不参与（项目级文件是"环境"，不是"这条消息的图"）。
- 顺序：按 `context_files` 数组顺序，与简报一致。

### 3.3 简报（`prompt_files.go:159` `taskContextFilesSection`）

> **实现时调整**：为了拿到 `dropped`，`writePromptFiles` 从 `StartTask` 之前挪到了 `writeContextFiles` 之后（即 `StartTask` 之后）。`writeContextFiles` 仍在 `StartTask` 成功之后，"stale claim 不碰用户目录"的保证不变；新增的失败面（prompt 文件写失败 → `running→failed`）与 `writeContextFiles` 失败同类。规范已同步。

扩展现有 `## Context files` 节，不新增段落：

```
## Context files

The following reference files were attached to this task and written under this directory. Read them when relevant; do not modify or delete them.
- /abs/cwd/.nontica/context/README.md (project, 2 KiB)
- /abs/cwd/.nontica/context/<task-id>/notes.md (task, 12 KiB)
- /abs/cwd/.nontica/context/<task-id>/shot.png (task, 340 KiB, image — already provided to you visually, do not read it again)
```

- 大小：daemon 侧对已落盘文件 `os.Stat` 取，human-readable（B/KiB/MiB）。
- 图片标注只对**复核通过**的条目写（降级的不写，agent 该去 `read`）——所以 `taskContextFilesSection` 需要知道哪些被降级了：`writeContextFiles` 返回 `dropped map[path]bool`，透传给简报函数。
- 仍在 system prompt（`--append-system-prompt`）里，`task.prompt` 不变。

### `piUserMessageText`（`pi_supplement.go:95`）

遇 `type == "image"` part 追加 `[图片]`（有 N 张就 N 个），不再静默丢弃。它用于 steer 去重键——本期 steer 不带图，这个改动只是防御性的，保证 content 永不为空。

## 4. renderer

### 4.1 状态：`useComposerAttachments(cwd, modelSupportsImage)`

```ts
interface ComposerAttachment {
  kind: 'image' | 'file'
  sourcePath: string          // 本机绝对路径
  path: string                // 相对 <cwd>/.nontica/context/，用 attachmentTargetPath
  size: number
  contentBase64: string       // 原图/原文件，只在提交时进 payload
  previewUrl?: string         // 仅 image：≤256px JPEG data: URL，进 DOM
}
```

- `addImages(paths)`：每个文件 `readFileBase64(path, MAX_IMAGE_BYTES)` → `createImageBitmap` → canvas 缩到 ≤256px → `toDataURL('image/jpeg', 0.8)`。失败（非图、解码失败）→ toast 跳过。
- `addFiles(paths)`：复用 `readFileBase64(path)`（1 MiB）。
- `addFromClipboard()`：`readClipboardImage()` → null 时 toast「剪贴板没有图片」；否则生成一个 `path = attachments/clipboard-<yyyyMMdd-HHmmss>.png`。
- `modelSupportsImage === false` 时 `addImages` / `addFromClipboard` 发 warning toast「当前模型不支持图片，图片将作为文件附带」，`kind` 置 `'file'`。
- 粘贴图片的 `path` 与拖入文件的去重：按 `path` 键，同路径覆盖（与 `mergeAttachments` 一致）。
- 纯函数（路径推导、合并、上限、base64 → bitmap → 缩略图）放 `composer-attachments.ts`，hook 只做状态与 IPC 编排——与 `context-attachments.ts` / `useContextAttachments.ts` 的拆分一致。

### 4.2 UI

- `ComposerAttachments`：chip 条，渲染在 kit 的 `attachments` 插槽。图片 chip = 48×48 圆角缩略图 + 右上角 ×；文件 chip = 图标 + 文件名（truncate）+ 大小 + ×。横向 `flex gap-1 overflow-x-auto`，超过 6 个显示 "+N"。
- 入口：`accessory` 插槽（已有，32px）放 📎 `IconButton`，点击弹 `FloatingMenu`（项目内已有，`components/FloatingMenu.tsx`）：选择图片… / 选择文件… / 粘贴剪贴板图片。**注意**：`accessory` 当前被 `ContextRing` 占用（`ConversationView` 传 `scopeLabel="本对话"`）——本期把 📎 和 ContextRing 并排放进同一个 `accessory` ReactNode，总宽 32+28+gap ≈ 64px，超出 kit 预留的 32px。**这需要 kit 0.10.0 把 `accessory` 宽度参数化**（`accessoryWidth?: number`，默认 32，右内距按它查表）——否则会压到输入文本。这是 kit 的第 4 个改动，与 R4 一起做。
- 提交：`handleSend` 调 `contextFilesPayload(attachments)` → `{kind?, path, content_base64}[]` → `api.sendMessage(id, {prompt, context_files})`；成功 `clear()`。
- 气泡：`RoundSegmentsView` 加 `attachments?: TaskContextFileView[]` prop → `UserBubble`。`ConversationView` 在构造 `StitchedTurn` 时从 store 的 task 取 `context_files`。图片 chip 用 `readContextImage({cwd: task.cwd, path})` 异步加载后 canvas 缩略（hook `useContextImageThumbnail`，带 `Map<path, dataUrl>` 缓存），加载前显示占位；返回 null → 退化为文件 chip。点击缩略图 → `AppDialog` 显示原图（data: URL）。

### 4.3 模型能力判断

`modelSupportsImage = runtimeModel?.input?.includes('image') ?? true`。`runtimeModel` 取法与 `ConversationView` 现有的模型选择器一致（`useRuntimeModels` / 当前 `model` 字段）。未知模型默认允许（宁可发出去让 pi 报错，也不要误拦）。

## 5. 兼容性

| 面 | 影响 | 处理 |
|---|---|---|
| 旧 `task.context_files` 数据 | 无 `kind` | 零值 = file，无需迁移 |
| 旧 desktop → 新 server | 不发 `context_files` | 行为不变 |
| 新 desktop → 旧 server | `context_files` 被静默忽略（`decodeJSONLimit` 无 `DisallowUnknownFields`） | 文件不落盘、图不进 vision，**静默失败**。可接受：desktop 自带 server（supervisor），版本同步 |
| 旧 pi（< `images` 支持） | 未知字段被忽略 | pi 1.9.0 已支持；nontica 部署的 pi 版本由 supervisor 探测，本期不加闸门 |
| kit 0.9.0 → 0.10.0 | 新 prop 全可选 | `IssueDetail` 不传，DOM 不变；`IssueDetail.test.tsx` 的 `childElementCount === 1` 断言不受影响（attachments 插槽 falsy 不渲染） |
| `@non/ui` pin | `desktop/package.json:20` hash 变更 | 按 `component-guidelines.md` 流程：改 hash → `pnpm install` → `tsc --noEmit` → `pnpm dev` 零 `(client)` 错误 |

## 6. 关键取舍

| 取舍 | 选择 | 放弃的 | 理由 |
|---|---|---|---|
| 图片存储 | 落盘（D7） | 存库 | 一套机制；代价是缩略图依赖工作目录 |
| 图片分类 | 显式 `kind`（D8） | 魔数嗅探 | 可测试、回显可区分、用户可控；魔数只做校验 |
| 历史缩略图 | IPC 读（D10） | 服务端路由 | daemon 本机、`cwd` 已在 DTO、少一个鉴权面 |
| 清单追加位置 | daemon 组 prompt 时 | handler 存进 `task.prompt` | 不污染标题 / 合成轮 / CLI 显示 |
| 图片魔数复核 | handler + daemon 两次 | 只 handler | daemon 不信任 wire shape 是既有原则；不符降级不失败 |
| 项目级 context_files | 不参与 images | 参与 | 项目文件是环境，不是消息附带的图 |
| 任务级落盘子目录 | `<task-id>/`，不删旧任务 | 维持根目录 + RemoveAll | 第二条带附件的消息会清掉第一条的图片/文件（D12） |
| `mergeContextFiles` | 退役 | 保留并加路径前缀 | 分目录后同名不再冲突，项目级/任务级各写各的 |
| 清单追加位置 | 扩展 system prompt 简报 | 追加到 `task.prompt` | 简报已有「Context files」节；`task.prompt` 不该被污染 |

## 7. 测试策略

| 层 | 测试 | 锚点 |
|---|---|---|
| handler | `task_context_files_test.go` 加：kind 合法值、5 MiB / 8 张 / 32 MiB 边界（各 N、N+1）、魔数不匹配、图片不计入文件总预算 | `handler/task_context_files_test.go` |
| handler | `conversation_test.go` 加：发送带 context_files 落库、回显不含 content_base64 | `handler/conversation_test.go` |
| agent | `pi_test.go` 加：fake pi 把 stdin 行 dump 出来，断言 prompt 帧含 `images` / 不含（两种） | `internal/agent/pi_test.go:636` 的 `printenv` 模式 |
| daemon | `context_files_test.go` 改：任务级落在 `<task-id>/`、不删其他子目录、项目级仍写根目录、重试幂等；加：image 复核降级、`dropped` 透传 | `internal/daemon/context_files_test.go` |
| daemon | `prompt_files_test.go` 改：简报路径含 `<task-id>`、大小、图片标注；降级的不标注 | `internal/daemon/prompt_files_test.go` |
| desktop main | `ipc.test.ts`：`readContextImage` 路径逃逸抛错、不存在返回 null、超限抛错 | `desktop/src/main/` |
| renderer | `composer-attachments.test.ts`：payload 形状、上限、降级 | `features/conversations/` |
| renderer | `ConversationView.test.tsx` 加一条 wiring：带附件发送 → `sendMessage` 收到 `context_files` 含 `kind` | 现有 wiring 用例模式 |
| kit | `ChatComposer.test.tsx` 三条 | `non-ui-kit-react` |

## 8. 执行顺序

kit 先行（阻塞 pin bump），其余按依赖：

1. **kit 0.10.0**（`attachments` / `onPaste` / `onDrop` / `accessoryWidth`）→ push → hash
2. nontica bump pin → `pnpm install` → `tsc --noEmit`
3. Go：`protocol.Kind` → handler 校验 + 路由 → `agent.ImageContent` + `promptFrame` → daemon 落盘分目录 + 图片复核 + 简报扩展 → `piUserMessageText` → `make sqlc`（本任务无新 query，预期无 diff）
4. desktop main/preload IPC
5. renderer：纯函数 → hook → 组件 → ConversationView 接线 → 气泡
6. 规范与文档：`component-guidelines.md` §附件插槽、`database-guidelines.md` `kind` 语义 + 落盘布局、`README.md` 五处路径、CLI flag 帮助、NewIssueDialog hint、`protocol.ts` / `client.ts` 注释
7. 手动验收 AC12


## 9. 实现期修正（worker / reviewer 发现，已采纳）

| # | design 原文 | 实际 | 原因 |
|---|---|---|---|
| 1 | `clipboard.readImage()` | `clipboard.read()` + `ClipboardItem` + `nativeImage` | Electron 45 没有 `readImage()` |
| 2 | `promptFrame` 字段序 ID/Type/Message | ID/Message/Type | 对齐 `map[string]string` 的字母序键序，AC8 逐字节一致才成立 |
| 3 | `writePromptFiles` 在 `StartTask` 前 | 在 `writeContextFiles` 后 | 简报需要 `dropped` |
| 4 | `[图片]` 占位追加到每个 image part | 只在 content 为空时兜底 | 落库的用户行必须与 `task.prompt` 一致，否则合成轮与转录轮渲染不一致（reviewer #9） |
| 5 | daemon 侧无尺寸上限 | `maxContextFileWriteBytes` / `maxContextImageWriteBytes` | daemon 不信任 wire shape（reviewer #3） |
| 6 | 图片复核只查魔数 | png/jpeg/gif 加 `image.DecodeConfig` | "签名 + 垃圾"魔数能过、解码不能（reviewer #2） |
| 7 | 历史缩略图从 store 的 task 取 | 从 replay DTO 取（`ConversationTurnMessages.context_files` + `.cwd`）；运行中的一轮从 store 的 `Task` 取 | 对话 turn 的 task 不在 WS 快照里（`hide_conversations: true`） |
| 8 | `readFileBase64` 的 `maxBytes` 由 renderer 决定 | main 侧 `Math.min(requested, MAX_IMAGE_BYTES)` | 与 `readLog` 的 clamp 模式一致（reviewer） |
| 9 | `readContextImage` 不校验 `cwd` | 要求 `nodePath.isAbsolute(cwd)` | 相对 cwd 会相对 main 进程的 cwd 解析（reviewer） |
| 10 | `formatBytes` 新写 | 复用 `features/tasks/usage-summary.tsx` | 仓库已有 |
| 11 | 缩略图 hook 两态 | 三态（读取中 / 读不到 / data URL） | 读取中要占位，避免气泡高度跳动 |
| 12 | 32 MiB 只有 N+1 侧测试 | 补 N 侧（6×5 + 2 MiB） | 边界要两侧都有（reviewer #15） |
