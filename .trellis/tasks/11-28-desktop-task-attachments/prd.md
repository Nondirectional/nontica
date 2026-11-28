# 桌面端新建任务对话框：上下文文件附件选择

## Goal

`NewTaskDialog` 增加「上下文文件」区：用户选择若干本机文件（系统文件选择器多选 / 拖放到对话框），列表显示 path + size 可逐个移除；提交时随 `POST /api/tasks` 的 `context_files` 发送 base64 内容。渲染进程是 sandbox，文件字节由 **新增 IPC `nontica:readFileBase64`** 从 main 读取。

## Background

- server / CLI / 协议 / 详情页展示在 `11-28-task-context-files` 已全部落地（单文件 ≤ 1 MiB、≤ 20 个、总 ≤ 8 MiB；path 为 `<cwd>/.nontica/context/` 下的相对路径；响应只回 `{path,size}`）。
- `CreateTaskInput.context_files?: CreateTaskContextFile[]` 类型已有（`desktop/src/renderer/src/api/client.ts:40-54`），**但 `createTask()` 方法体没有把 `context_files` 放进请求体**（`:114-126`）——这是本任务要补的第一个缺口。
- 渲染进程 `sandbox: true / contextIsolation / nodeIntegration: false`，无法读文件；preload `NonticaBridge` 只有 `selectDirectory`（`desktop/src/preload/index.ts:9-33`），main 只有 `nontica:selectDirectory` handler（`desktop/src/main/ipc.ts:54-60`），没有读字节的能力。`IPC_CHANNELS`（`ipc.ts:75`）只是文档性数组，未被引用。
- `@non/ui` 没有 FileUpload / Dropzone / Chip / Tag，也没有 Paperclip / Trash 图标；有 `IconPlus`、`IconX`、`IconFileText`、`Badge`、`InlineCode`、`IconButton`、`FormField`。
- `NewTaskDialog.test.tsx` 当前**没有** mock `window.nontica`（只在 `App.test.tsx` 里有 bridge 对象）。

## Requirements

- R1 **IPC**：
  - `desktop/src/shared/types.ts` 新增 `ReadFileResult = { path: string; size: number; contentBase64: string }`（或错误联合，见下）；
  - `NonticaBridge` 新增 `selectFiles(options?: { defaultPath?: string }): Promise<string[]>`（取消 → `[]`）与 `readFileBase64(path: string): Promise<ReadFileResult>`；
  - main `ipc.ts` 新增两个 `ipcMain.handle`：`nontica:selectFiles`（`dialog.showOpenDialog({ properties: ['openFile','multiSelections'] })`）、`nontica:readFileBase64`（`fs/promises.readFile` → `toString('base64')`，失败 `throw new Error(\`read ${path}: ${message}\`)` 经 IPC 原样透出到渲染端；**读取前校验 `stat.size <= 1 MiB`**，超限直接 throw `文件超过 1 MiB`，避免把大文件读进内存再拒绝）；两者都走 `guard(getWindow())`；
  - `IPC_CHANNELS` 数组补两项（保持文档一致）。
- R2 **纯逻辑 `context-attachments.ts`**（`features/tasks/`，无 JSX）：
  - `interface ContextAttachment { sourcePath: string; path: string; size: number }`（`sourcePath` 本机绝对路径，`path` 发给 server 的相对路径）；
  - `attachmentTargetPath(sourcePath: string, cwd: string): string`：文件在 cwd 之下 → 相对 cwd 的路径（保留子目录结构，`a/b/c.md` → `a/b/c.md`）；否则 → `basename`（与 CLI `readContextFiles` 行为一致）；
  - `mergeAttachments(existing, incoming, { maxCount = 20 })`：按 `path` 去重（同 path 保留已有，不重复），超 20 个时截断并返回 `dropped: number`；
  - `formatBytes` 复用 `usage-summary.ts`（已是导出）。
- R3 **UI（NewTaskDialog）**：
  - cwd 字段下新增 `FormField label="上下文文件" hint="任务开始前写入 <cwd>/.nontica/context/，agent 按需读取；单个 ≤ 1 MiB，最多 20 个"`；
  - 区块：拖放区域（`onDragOver` preventDefault + 高亮、`onDrop` 取 `e.dataTransfer.files`）+ 按钮「添加文件」（`selectFiles({ defaultPath: cwd || undefined })`）；下方列表每行 `IconFileText` + `path`（相对路径，`InlineCode`）+ size 灰字 + `IconButton aria-label="移除 <path>"`（`IconX`）；
  - 添加流程：对每个选中文件 `readFileBase64` → `attachmentTargetPath` → `mergeAttachments`；读取失败（超限 / 不存在）→ `toast.error` 单文件文案并跳过该文件，其余继续；`dropped > 0` → `toast.warning('已有 20 个文件，忽略 N 个')`；
  - 提交：`context_files = attachments.map(a => ({ path: a.path, content_base64 }))`，**内容在添加时读入并缓存在 state**（`Map<path, base64>`，不二次读盘）；无附件时**不带** `context_files` 键；成功后清空附件；
  - 拖放时 `cwd` 为空 → 用每个文件自身的目录推导不出 cwd（cwd 必填由用户填），只影响相对路径计算：`attachmentTargetPath` 在 cwd 为空时退化为 basename。
- R4 **API client**：`createTask` 请求体加 `...(input.context_files && input.context_files.length > 0 ? { context_files: input.context_files } : {})`。
- R5 **测试**：
  - `context-attachments.test.ts`：targetPath（cwd 内嵌套保留结构、cwd 外取 basename、cwd 为空）、mergeAttachments（去重、截断 + dropped 计数）；
  - `NewTaskDialog.test.tsx`：mock `window.nontica = { selectDirectory, selectFiles, readFileBase64 }`；新增用例：选择 2 个文件 → 列表显示相对路径与 size → submit payload 含 `context_files` 两项（base64 正确）；移除按钮 → 不再包含；`readFileBase64` reject → toast error 且列表无该项；无附件时 payload 不含 `context_files` 键；现有精确 payload 断言用例保持通过。
- R6 **文档**：README 桌面端段落加一句「新建任务可附加上下文文件（多选 / 拖放）」；spec `directory-structure.md` IPC 通道表补 `selectFiles` / `readFileBase64`；`component-guidelines.md` 补「附件 / 文件输入：字节经 IPC 由 main 读，渲染端只持 base64」约定。

## Decisions

| # | 决策 |
|---|---|
| D1 | **新增一条读字节 IPC，而不是让 server 收 multipart 或让渲染端用 `File.text()`**：Electron 渲染端 sandbox 下 `<input type=file>` 的 `File` 对象在 jsdom 测试里不可用且拖放拿不到绝对路径；统一走「选择器返回绝对路径 → IPC 读 base64」一条链路，测试只需 mock 两个 bridge 方法。 |
| D2 | **base64 在添加时读入并缓存**：提交时不再读盘，避免用户选完文件后又改动导致前后不一致；8 MiB 上限内的内存占用可接受。 |
| D3 | **相对路径规则与 CLI 完全一致**（cwd 内保留结构、cwd 外 basename），避免同一文件经 CLI 与桌面端得到不同落盘路径。 |
| D4 | **`IPC_CHANNELS` 只补数组不引入共享常量层**：现状 preload / main 各写字面量，本任务不扩大范围做重构；在 spec 里标注它是文档性的。 |
| D5 | **不在渲染端做 1 MiB 预检**（渲染端拿不到 size 直到 IPC 返回）：main 在读前 `stat` 校验并 throw，渲染端 toast。 |

## Acceptance Criteria

- [x] AC1 `window.nontica.selectFiles()` / `readFileBase64()` 在 preload、main、`NonticaBridge` 三处齐全；main 对 > 1 MiB 文件 throw 且不读内容；`pnpm typecheck` 通过。
- [x] AC2 对话框「添加文件」→ 2 个文件 → 列表显示相对路径与 size；submit payload 的 `context_files` 为 `[{path, content_base64}]` 两项且 base64 与 mock 一致。
- [x] AC3 移除某项后 payload 不含该项；无附件时 payload **不含** `context_files` 键。
- [x] AC4 `readFileBase64` reject → `toast.error` 含文件名，其他文件仍加入。
- [x] AC5 `context-attachments.test.ts` 全过（targetPath 三类、merge 去重 / 截断）。
- [x] AC6 README / spec 更新；`pnpm -C desktop typecheck && pnpm -C desktop test` 全绿。

## Out of Scope

- 目录选择（只选文件）、从任务详情页重新下载附件、附件预览。
- 拖放到主窗口（非对话框区域）即创建任务。
- 渲染端按类型过滤（二进制由 agent 自行判断，与 CLI 一致）。
