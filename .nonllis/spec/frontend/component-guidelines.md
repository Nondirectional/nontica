# Component Guidelines (desktop/renderer)

> `@non/ui` is the only UI kit (decision D1). If it lacks a widget, change the kit repo (`/home/non/Projects/non-ui-kit`) and release a new commit/tag — do not fork a one-off copy here.

## `@non/ui` — mandatory wiring (missing any of these yields an unstyled or broken app)

- `package.json` pins the kit by **git commit** (`github:Nondirectional/non-ui-kit#<40-hex>`); pnpm-lock holds the `codeload…tar.gz` URL plus a `sha512` integrity. Bumping = change the hash, `pnpm install`, verify `tsc --noEmit` (the kit ships raw `.ts`, so it is type-checked together with the app).
- `renderer/src/index.css`: `@import 'tailwindcss'; @import '@non/ui/tokens.css'; @source <path to node_modules/@non/ui/src>;` — the `@source` lets Tailwind v4 see class names used inside the kit.
- `electron.vite.config.ts` renderer: `optimizeDeps.exclude: ['@non/ui']` paired with `include: [radix packages the kit uses, react-remove-scroll]`. Exclude without include → two copies of Radix DismissableLayer → dialogs' Select/Popover become unclickable.
- **Every package the kit imports at module top level must be a direct dependency of `desktop/` and listed in `optimizeDeps.include` + `resolve.dedupe`** (currently `react-markdown`, `remark-gfm`, `rehype-highlight`, and `dedupe: ['react', 'react-dom']`). The kit is `exclude`d, so its barrel (`src/index.ts`) is source-transformed at request time and **every top-level `import` in every re-exported module runs**, even for components the app never uses (the app imports only from the `'@non/ui'` barrel). Since kit 0.6.0 that barrel pulls `rehype-highlight → lowlight → highlight.js/lib/core`, which is **CJS**; Vite only performs CJS interop during pre-bundling, so an un-prebundled chain reaches the browser as `module.exports = …` and dies with `SyntaxError: The requested module '…/highlight.js/lib/core.js' does not provide an export named 'default'` — a blank window with the error only in the terminal, not in DevTools. Why `include` alone was not enough: pnpm's strict layout means a package that is only a transitive dep of the kit is **not resolvable from the project root**, so Vite logs `Failed to resolve dependency: rehype-highlight, present in client 'optimizeDeps.include'` and silently skips it (the same line for `@radix-ui/*` / `react-remove-scroll` is pre-existing noise — those still work because request-time resolution uses the kit's realpath under `.pnpm/node_modules`). Rule: `pnpm add <pkg>` first, then `include`, then confirm `desktop/node_modules/.vite/deps/_metadata.json` lists it. Vitest cannot catch this (it imports `.ts` sources with its own resolver) — only `pnpm -C desktop dev` with a zero `(client)` error count does.
- Roots: `ConfirmProvider`, `ToastProvider`, `TooltipProvider` are mounted in `store/providers.tsx`; `useConfirm` / `useToast` only work under them (Tooltip throws without its provider).
- Theme: the anti-flash script in `index.html` sets `.dark` on `<html>` from `localStorage['theme']` before the bundle runs. The runtime switch is kit `useTheme()` / `setTheme()` under the same default key; the only UI for it is the 设置页「通用」module's `GeneralPanel` (since 12-10-settings-general-theme) — see §Settings page. **Accent colour is a second, orthogonal dimension** (since 12-10-settings-theme-color): `<html data-accent="<key>">` from `localStorage['accent']` (default `purple` = the kit's `tokens.css` values, byte-identical), driven by the in-app `features/settings/useAccentColor.ts` store (same shape as kit `useTheme`, the kit has no accent API) and overridden by the `[data-accent]` rules in `index.css`. The anti-flash script reads **both** keys. Palette literals live in exactly two places — `features/settings/accent-palettes.ts` (the table) and `index.css` (the `[data-accent]` block) — plus the hand-copied key list in the inline `index.html` script; `accent-palettes.test.ts` locks all three to each other by text. See §Settings page → GeneralPanel.
- **`Button` since kit 0.7.1 is `inline-flex items-center justify-center gap-1.5 shrink-0 whitespace-nowrap`** (same base as `IconButton`). In a flex row a Button is never the side that gives way: put `min-w-0 flex-1` on the sibling `Input` (pattern: `ProjectForm.tsx` root_path row — the kit `Input` carries `w-full`, which `flex-1`'s `flex-basis: 0%` overrides; `min-w-0` lifts the long-path min-content). Never pass `shrink` / `grow` / `basis-*` / `inline-block` / `block` / `justify-*` / `whitespace-*` through `className`: the kit's `cn()` is a plain join (no tailwind-merge), so a same-group clash is decided by Tailwind's stylesheet order, not by call-site intent — `flex-1` keeps `flex-basis: 0%` but its `flex-shrink: 1` loses to `shrink-0` (the button collapses to its padding). Layout classes that are safe: `w-full`, `max-w-full`, margins, `ml-auto`. A label that must truncate goes in `<span className="truncate">` inside the button (`FollowupSuggestionsStrip.tsx`: the span's `overflow: hidden` makes the button's min-content 0, so `max-w-full` still truncates despite `shrink-0`). `gap-1.5` applies between **every** child, so icon + label buttons (`<IconPlus size={14} />` + text) get a 6px gap with no extra class — do not add `ml-1.5` / `mr-1.5` to the icon.

## `ChatComposer` 的框内附属插槽 `accessory`（kit 0.9.0，since 12-13-context-usage-ring）

- `ChatComposerProps.accessory?: ReactNode` 渲染在**输入框内右下角、发送/停止按钮左侧**（kit 内部 `absolute bottom-2 right-12 flex items-center`，DOM 顺序先于按钮，不用 z-index）。传 falsy 时容器不渲染，DOM/类串与 0.8.0 逐字一致。
- **插槽宽度上限 32px**：右内距按有无 accessory 查表（无 → `pr-12`，有 → `pr-20` = 48px 起 + 32px 插槽）。塞更宽的东西会压到输入文本，kit 不知道你的实际宽度——超宽是消费方责任。
- **`pb-10` 永远不要动**：`CHROME_PX = 50`（pt 8 + pb 40 + border 2）把底内距写死进 `min-h`/`max-h` 行数查表（`ChatComposer.tsx` 的 `ROW_PX`/`CHROME_PX`），改 pb 会让高度档位与真实高度错位；要新的纵向位置只能改 kit 并同步那套数学。
- **不要在 nontica 侧绕过它**（wrap 一层 `relative` + 自己 `absolute`，或用 `textareaProps.style.paddingRight` 硬撑内距）：`cn()` 是纯 join、kit 明文禁止消费者覆盖内距，这种写法会成为永久例外，且 `IssueDetail.test.tsx` 的 `composerArea.childElementCount === 1` 结构断言会被 wrapper 打破。要新插槽就改 kit 仓库 + bump commit pin（pin 流程见 `frontend/quality-guidelines.md` §Build & packaging gotchas 3）。
- 现成用法：`components/ContextRing.tsx`（28px SVG 环 + 圆心整数百分比，`data-testid="context-ring"`、未知值 `data-percent=""`）；对话页 `ConversationView` 传 `scopeLabel="本对话"`，issue 页 `IssueDetail` 传当前 composer agent 名（环跟着 Agent chip 切换）。

## `ChatComposer` 的附件能力（kit 0.10.0，since 12-13-conversation-attachments）

kit 0.10.0 给 `ChatComposer` 加了 4 个可选 prop，全部向后兼容（不传时 DOM / 类名 / 行为与 0.9.0 逐字一致）：

| prop | 语义 | 陷阱 |
|---|---|---|
| `attachments?: ReactNode` | 渲染在 `relative` 容器**第一个子节点**、textarea 之前，正常流撑高外层 | **falsy 才不渲染**。传一个永远 truthy 的空 fragment 会留下一个空 wrapper，改变容器子节点数（`IssueDetail.test.tsx` 有 `composerArea.childElementCount === 1` 这类结构断言）。判空后再传：`attachments={list.length > 0 ? <Chips/> : undefined}` |
| `onPaste?` / `onDrop?` | 透传到原生 textarea；与 `textareaProps.onPaste` 同名属性**都调用、显式 prop 先** | 消费方自己决定 `preventDefault()`。纯文本粘贴**不要** preventDefault，否则文字进不了输入框 |
| `accessoryWidth?: number` | accessory 存在时右内距 = `48 + width`；`32/64/96` 走 Tailwind 字面量（`pr-20/28/36`），其他值走内联 `paddingRight` | 默认 32。**放入比 32px 宽的内容就必须传**，否则文字被压住。对话页放了 📎（32）+ ContextRing（28），传 `64` |

- **不要**为了塞附件去 wrap `ChatComposer`、或通过 `textareaProps.style.paddingRight` 改内距（§accessory 的禁令同样适用）。kit 缺的能力就去 kit 仓库加 prop + bump pin。
- `onPaste` 只读 `.files` 是够的：Chromium 对粘贴位图同时填 `items` 与 `files`。`files` 为空 → 交回 kit（普通文本粘贴）。有文件但 `pathForDroppedFile` 全空（截图没有磁盘路径）→ 退到 `readClipboardImage()`。
- 附件 chip 条是 **nontica 业务组件**（`features/conversations/ComposerAttachments.tsx`），不是 kit 的：缩略图格式（≤256px JPEG data URL）、上限、降级规则都是业务决策。kit 只提供插槽。

## 历史消息里的附件（since 12-13-conversation-attachments）

- **对话 turn 的 task 不在 WS 快照里**（`ui_ws.go` 快照带 `hide_conversations: true`，注释明说 conversation turns 走自己的端点）。所以历史气泡的附件**只能**从 replay DTO 取：`ConversationTurnMessages.context_files` + `.cwd`。不要写"从 store 的 task 按 taskId 取"——那个 task 根本不在 store 里。
- 运行中的那一轮不在 replay 里，它的附件从 store 的 `Task` 取（`active?.context_files` / `active?.cwd`）；两处都要接线，否则「发送后到本轮结束前」气泡下方是空的。
- 一个 turn = 一个 task，所以附件按 turn 挂在 `StitchedTurn` 上、经 `RoundSegmentsView` 透传到 `UserBubble`，**不改 `Message` / `task_message` 契约**。合成轮（queued / 早退失败）与真转录轮走同一个 `RoundSegmentsView`，所以一条接线覆盖两条路径。
- 回显视图只有 `{path, size, kind}`，内容不出服务端。缩略图经 `window.nontica.readContextImage({cwd, taskId, path})` 从 `<cwd>/.nontica/context/<taskId>/<path>` 读，读不到（文件被清 / 旧 server 无 `cwd`）→ 退化成文件 chip（`data-fallback="true"`），不报错。
- 缩略图 hook 是**三态**（`string | null | undefined` = 读取中 / 读不到 / data URL），不是两态：读取中要渲染同尺寸占位，否则气泡高度会跳。
- CSP 只允许 `data:`，不允许 `blob:`（`main/csp.ts`）：缩略图用 `canvas.toDataURL`，不要 `toBlob` + `URL.createObjectURL`。
- **原图不进 DOM**：composer 的 `contentBase64` 只进 payload，预览用缩略图；气泡要显示原图时在用户点击后按需读（`loadContextImageOriginal`）。

## 斜杠命令菜单（`features/composer/`，since 12-13-composer-slash-commands）

- **触发只有行首**（prd D2）：`features/composer/slash-commands.ts` 的 `parseSlashCommand(value, caret)` 只在「从本行行首到 `/` 之间只有空格 / Tab」且光标落在片段内（`start < caret <= end`）时命中。行中的 `/` 是普通文本——否则输入 `路径 /Users/x` 就弹菜单。这个判定、过滤 / 排序（内置 → prompt → skill → 扩展，去重时内置优先）、`applyCompletion`（补 `/name ` 并把光标放在尾空格后）全是纯函数，**不要在 JSX 里重写一遍**。
- **Enter / Tab / ↑↓ 在 `onKeyDownCapture` 里截获**，Escape **不** `stopPropagation()`、也不 `preventDefault()`：`@non/ui` 的 `ChatComposer` 把 `textareaProps` 经 `Textarea` 的 `...rest` 透传到**同一个** `<textarea>`，kit 自己的 `handleKeyDown`（Enter → `onSubmit`）挂在 bubble 阶段。React 合成事件 capture 先于 bubble，所以 `preventDefault() + stopPropagation()` 是「菜单开着时 Enter 只补全、不发送」的唯一机制；删掉任何一个，`ConversationView` / `IssueDetail` 的 wiring 用例立刻变红（已做 mutation 验证）。Escape 只关菜单，让 Radix 的 DismissableLayer（document capture）继续拿得到这个键——理由与 §`FloatingMenu` 完全相同。菜单组件自己**不挂**任何 `window` / `document` 监听。
- **`@non/ui` 不改**：需要的两个扩展点（`accessory` 插槽、`textareaProps` 透传）kit 已经给了。菜单渲染在 composer 外层容器的 `relative` 里，`absolute bottom-full` 向上弹（同 `components/FloatingMenu.tsx` 的方向），不用 Radix、不用 portal，最多 `max-h-64 overflow-y-auto`。**不要**为了定位去 wrap 输入框或改 kit 的内距（§accessory 那一节的禁令同样适用）。
- 高亮 / 打开状态由 `useSlashCommandMenu` 持有（`activeIndex` 跟查询词绑定，查询一变回到第一行；Esc 用 `dismissedKey = start:end:query` 记住「这个片段别再弹」，片段一变立刻恢复）。菜单组件是**纯展示 + 回调**（不碰 store / api），所以它的契约测试不需要任何 mock；而「输入 `/` → Enter 不发送」这条边必须在 `ConversationView.test.tsx` 与 `IssueDetail.test.tsx` 里各有一条真渲染 `ChatComposer` 的 wiring 用例——组件级测试覆盖不到 prop 接线（quality-guidelines §Testing rules）。`IssueDetail` 的 `/note` 用例还要锁住「补全后 `issue-note-hint` 出现、body 以 `/note` 开头」（服务端剥前缀 = 不触发 run）。
- 命令目录的 store 侧规则见 `state-management.md` §Command catalog；探测 / 节流 / 15 s 回落住在 `features/composer/command-requests.ts`。

## Where components live

| Kind | Location | Examples |
|---|---|---|
| Generic, reusable, no nontica concepts | the kit (`@non/ui`) | `DataTable`, `SplitPane`, `AppDialog`, `Select`, `StatusDot`, `Badge`, `Disclosure`, `JsonView`, `useConfirm`, `useToast` |
| Nontica business widget | `renderer/src/features/tasks/` | `MessageStream`, `ActivityRollup`, `Markdown`, `UsageTable` (run presentation shared by issues / conversations; the standalone task widgets were removed by 12-03-remove-tasks-view) |
| Nontica business widget | `renderer/src/features/agents/` | `AgentsPage` (master-detail), `AgentForm`, `agent-form.ts`, `agent-list.ts` |
| Nontica business widget | `renderer/src/features/projects/` | `ProjectsPage` (master-detail, since 12-10-projects-master-detail), `ProjectForm`, `project-form.ts`, `project-list.ts` |
| Nontica business widget | `renderer/src/features/settings/` + `renderer/src/features/connection/` | `SettingsPage` (the 设置页, master-detail over a `SECTIONS` registry), `ConnectionPanel` (the 连接 section's detail — not a dialog since 12-10-settings-master-detail) |
| Nontica business widget | `renderer/src/features/issues/` | `IssuesPage`, `IssueDetail`, `CommentTimeline`, `RunBlock`, `NewIssueDialog` |
| App chrome | `renderer/src/components/` | `LogDrawer` |
| Pure presentation logic | a `.ts` sibling next to the widget, no JSX | `task-status.ts`, `pair-tool-calls.ts`, `prompt-summary.ts`, `relative-time.ts`, `context-attachments.ts`, `failure-reason.ts`, `usage-summary.ts`, `issues/issue-status.ts` |

Keep JSX files thin: put status derivation, pairing, summarising, and formatting into the `.ts` siblings so they stay unit-testable without rendering.

## Message stream (`features/tasks/MessageStream.tsx`)

The daemon persists **one row per pi delta** for `text` (`internal/agent/pi.go` forwards every `text_delta` as its own `Message`; `thinking` is **one row per LINE** since `12-09-run-load-more-count` — each row keeps its trailing `\n`, see backend quality §Message kinds), so the raw `Message[]` is unusable as a transcript. Grouping happens in the renderer, never in the store/daemon (decision E1 of `11-27-chat-transcript`; round layout since `11-30-activity-rollup-result-split`) — E1's "renderer groups, store/protocol/DB keep raw rows" is unchanged; only the daemon's thinking granularity moved, and the renderer's separator-free join makes both granularities display identically:
- `round-layout.ts` `layoutRounds(messages: Message[], options?: { running?: boolean }): RoundSegment[]` runs `pairToolCalls(messages)` **once over the whole window first** (keeps the order-free `call_id` pairing), buckets the items per round (a `user` item opens a new round; a leading round without one keeps `user: null`, E4), then folds each bucket into an **ordered block list** (since `12-09-activity-rollup-thinking-tail`): `RoundSegment.blocks: (ActivityBlock | TextBlock)[]` in time order, where `ActivityBlock { kind: 'activity'; activities: Activity[] }` is one contiguous process stretch (thinking / tool / tool_group / status) and `TextBlock { kind: 'text'; content; range; final: boolean }` is one contiguous text stretch; `final === true` is the round's reply (at most one, the last text block). `Activity` is `thinking | tool | tool_group | status` — **there is no `text` activity any more**: intermediate text is a `final: false` TextBlock rendered as Markdown *between* the process stretches, so one round reads「text → 执行过程 → text → 执行过程 → final reply」in time order instead of one rollup followed by one result. Fold rules: `thinking` / `tool` close the open text block (they are its boundaries) and append to the current activity block (block tail is thinking → `content += delta`); **`status` / `error` never close the text block** (stream-level events); consecutive text deltas concatenate into ONE block with **no separator** (deltas are verbatim slices) as long as `final` is unchanged, and the block is placed by the result anchor — the round's **last tool item**: text at `i > lastToolIndex` is `final: true`, earlier text is `final: false`; a tool-less round puts ALL its text in one `final: true` block (pure-text round, D4). A text block that was the reply *becomes* intermediate when a later tool arrives: same object key, only `final` flips. **`status` is only an empty round's fallback (since `12-02-drop-running-status-row`)**: after the fold, every status row is dropped as soon as `roundHasWork` — any activity block still has a non-status activity, or any text block is non-empty — a tool-less round's reply text is a text block, not an activity, so keying on activities alone would leave a legacy「running」row as the round's only row; a status-only round still shows its status lines — **except the trailing round of a running turn** (since `12-02-streaming-status-flash`): `options.running` (the owning task's `status === 'running'`, a different signal from `streaming`) also drops them while the round has neither a result nor any other activity, because that is the window between the user bubble and the first text delta where a legacy `running` row would otherwise flash the「执行过程 · 共 1 条」block and vanish on the first delta (`trailingAndRunning = running === true && isLastRound`; drop when `roundHasWork || trailingAndRunning`; `statusIndices` is a `Map<ActivityBlock, number[]>` so the filter is per stretch). **After the drop, activity blocks left empty are pruned** (text blocks never are): otherwise a status-only stretch would count as a block in `nodeKey` and render as an empty rollup; the prune only ever removes a stretch that held nothing but dropped status rows, so a finished status-only round (no drop) keeps its block. Non-trailing rounds and finished turns keep the fallback: a finished turn with nothing but a status row has nothing else to show. Old persisted `running` rows therefore disappear at render time without a DB migration. `error` rows are extracted to `errors` (order kept) so the activity window can never scroll a failure away (AC4). End-of-round order is fixed: status drop → prune → group → derive. **Consecutive same-tool calls are grouped per activity block, after the status drop** (since `12-02-group-consecutive-tool-calls`; a TextBlock between two runs is itself the separator, so a group never crosses it): `groupConsecutiveTools(activities)` collapses every run of ≥2 consecutive `tool` activities with an equal `tool` name (both `null` counts as equal) into ONE `{ kind: 'tool_group'; id; tool; tools: ToolActivity[] }` (`ToolActivity` = the extracted `tool` branch; a run of exactly 1 stays `tool`, so a lone call never shows `×1`); thinking / status rows and a different tool name all end a run, and a group never crosses a user boundary because grouping runs per round and per block. Grouping must stay **after** the status filter or a dropped status row would split what is really one run. A `tool` activity's `id` is `use.call_id ?? result.call_id ?? use.id ?? result.id` — the pairing key first, because a `tool_result` can arrive **before** its `tool_use` and an id that flips with arrival order would change the group's React key and remount the row mid-stream. Derived convenience fields on `RoundSegment` (filled once at end of round, single source `layoutRounds`): `activities` = all activity blocks flattened, `result` / `resultRange` = the last `final: true` text block's `content` / `range` (`''` / `null` when none; found with a backward loop — tsconfig lib is ES2022, no `Array.prototype.findLast`). `TurnRange` = `{firstSeq, lastSeq, firstAt, lastAt}` for the hover stamp; `promptOnlySegment(prompt)` is the queued-turn fallback (`blocks: []`).
- `pair-tool-calls.ts` must know every non-tool message kind **before** its unknown→status fallback: `StreamItem` is `{kind:'text'|'thinking'|'status'|'error'|'user', message}` | `{kind:'tool', use, result}`. Adding a message type on the daemon side without extending this union makes it render as a grey status activity — and, since 12-02, one that is dropped from any round with real content (easy to miss: the symptom is a vanishing row, not a grey line).
- `TaskTranscriptView({ messages, streaming?, running? })` (memoized on the messages reference — the store caches it — **and** on `running`) lays out with `{ running }` and renders one `RoundSegmentView` per round: user bubble (right-aligned `bg-accent-soft`, `data-testid="user-bubble"`) → `segment.blocks.map(...)`: an activity block → `<ActivityRollup activities>` (key `a-${activities[0]?.id ?? index}` — the first activity's id, call_id-stable for a tool), a text block → `<AssistantBlock>` (key `t-${range.firstSeq}`), which is the SAME container for intermediate text and the final reply (`message-item group py-1.5` + hover seq stamp + `<Markdown>`, `data-turn="assistant"`) — deliberately **no visual distinction** between the two (D3 of 12-09: the cursor is the only marker of「this is the reply」; if that is ever wanted, add a class on `AssistantBlock` by `block.final`, nowhere else) → error rows (danger + `IconAlertTriangle`, `data-activity="error"`, after every block, outside the window). **A round is LIVE while it is the trailing round of a running task (`running === true && last`), and FINISHED otherwise (12-13-activity-auto-collapse)**: a live round renders `segment.blocks` in time order with an `<ActivityRollup>` per stretch; a finished round splits its blocks at the LAST `final` text block (the result) — everything before it (intermediate prose AND every process stretch) goes into ONE `<RoundProcessFold>` (`data-activity-fold`, header「执行过程 · 共 N 条」+ 展开 / 收起, **collapsed by default**) and only the result stays visible, followed by the error rows. The fold component mounts only when the round is finished, so a live round that finishes mounts it collapsed — that IS the automatic fold — and a user's later expand survives stream re-renders (the round key is stable, so `open` is kept). Expanding the fold replays the pre-result blocks in time order with `<ActivityRows>` (no header, no window — a user's single expand is the whole process, D2); its「共 N 条」counts only the rows the fold holds (`tool_group` = one), NOT `segment.activities`. **A block AFTER the result is not process**: `final` is only the last TEXT block, and a no-tool round that emits text then thinking really yields `[text(final), activity(thinking)]` — those trailing blocks render after the result in time order (windowed `ActivityRollup` / plain `AssistantBlock`), never silently dropped. A round with nothing before its result (pure-text round, user-only round) renders no fold header. `RoundSegmentsView({ rounds, streaming?, running? })` renders pre-laid-out rounds directly with the same `live` rule (ConversationView's queued-turn fallback; `running` omitted ⇒ every round finished); its round key is the user bubble's `firstSeq`, falling back to the first block's identity (text `firstSeq` / activity id) for a leading user-less round — never the array index, which shifts when the 50-round window grows and would remount (and re-fold) the round. **Stable keys are what keep a user's open / closed Disclosure choices across the stream**: `layoutRounds` rebuilds every object on each messages change, so a key that flips with arrival order would remount the row and lose its state — a text block demoted from reply to intermediate keeps `t-${firstSeq}` and only loses the cursor (DOM node kept, selected text not lost).
- `ActivityRollup` (`features/tasks/ActivityRollup.tsx`) takes ONE activity block and collapses it to the newest `ACTIVITY_WINDOW` rows (5 since `12-12-activity-window-5`; was 15) with a header「执行过程 · 共 N 条」 and 展开全部 / 收起 (ghost sm Button, only when the block has more rows than the window); the window and the count are per block — a round with three stretches shows three headers. **Since `12-13-activity-auto-collapse` this component only renders LIVE rounds** (the trailing round of a running task): a finished round is folded at round level (`RoundProcessFold` in `MessageStream.tsx`) and expands through `ActivityRows` — the same rows WITHOUT the header and WITHOUT the window (D2). `ActivityRows` is exported for that and is also what the live rollup renders internally; a folded round's expanded rows live under `[data-activity-fold]`, NOT `[data-activity-list]`. Each row is `data-activity="thinking|tool|tool_group|status"` (no `text` since 12-09) + per-kind icon (`IconBrain` / `IconPipeline` / `IconPipeline` / `IconInfo`) + one-line summary and expands via Disclosure: thinking/status → pre-wrap full text, tool → INPUT/OUTPUT detail (JsonView / output pre / 已截断 / 无结果 / 无调用 badges — migrated from the old ToolRow). **Thinking's summary is its LAST non-empty line** (`thinkingSummary(content)`: split on `\n`, first `trim() !== ''` line from the back, `truncate(…, 60)`; all-blank → `''`) so a streaming reasoning trail shows where pi currently is instead of its first line; the expanded body is still the full text. `status` keeps `summarizeForList` (whitespace-collapsed, 60 chars) and tools reuse `toolCallSummary`. A `tool_group` row (`ToolGroupRow`) is an **uncontrolled** `Disclosure` (`defaultOpen = tools.some(t => t.result === null)`, D5) whose summary reads「`bash` `×3` `ls -la · rg foo · cat bar.ts`」— tool name (fallback `'工具调用'`), `Badge variant="neutral"` with the count, then the member summaries with their leading tool name stripped (`stripToolName`), joined ` · `, truncated to 60; members without an argument contribute nothing (no dangling ` · `, no empty span). Group badges roll the members up: any `output_truncated` → 已截断, any `result === null` → 无结果. Expanded, it renders `tools.map(ActivityRow)` inside a nested `<ol>`, so every member keeps `data-activity="tool"` and its own INPUT/OUTPUT Disclosure. The window and「共 N 条」count **groups, not members**. Because the row is keyed by the group id (= first member's `call_id`-stable id) the user's manual open/closed choice survives stream re-renders; the default only applies on a real mount, so a group that opened while pending **stays open** after its results arrive (R3 — deliberately not auto-collapsed, so a user reading the output is not yanked). Tests must count **direct children** of the list (`[data-activity-list] > ol > [data-activity]`): jsdom keeps a closed `<details>`'s content in the DOM, so a descendant selector over-counts once groups exist. The kit `Disclosure` wraps the expanded children in its own content `<div>`, so a test that targets the expanded body must use a descendant selector (`details div.whitespace-pre-wrap`), not `details > div`. Text rows are gone from the list, so a「many rows」fixture alternates thinking / tool (distinct `tool` names, distinct `call_id`s — a `call_id` reused by a later row is paired away by `pairToolCalls` and silently drops a row).
- Streaming cursor: `RunBlock` (issue timeline) / `ConversationView` pass `streaming={task.status === 'running'}`; the transcript forwards it **only to the last round and only if its result is non-empty** (a trailing tool row or user bubble means pi is not generating text), and `RoundSegmentView` passes it on **only to the `final: true` text block** — intermediate text blocks never carry a cursor (D5 of 12-09). Consequence: when a later tool demotes the current reply to an intermediate block, `result` becomes `''` and the cursor disappears until the next text starts; that is intended, no timer / hysteresis. `running` (same value, also passed by `ConversationView` for the live turn as `turn.running`) is the layout-time signal above; the two names are deliberately distinct — `streaming` means "draw a cursor", `running` means "the turn is still in flight, so a status-only trailing round is still empty". When the task finishes, `running` flips to false with the same `messages` array and the memo comparator re-lays out, so a status-only finished turn gets its block back. `Markdown` renders `<span class="streaming-cursor">` styled by the kit's `markdown.css`; its memo compares `content` **and** `streaming`.
- `toolCallSummary(tool, input)` renders the collapsed tool line (tool name + first string argument, ≤ 60 chars); `output_truncated` renders a visible 已截断 marker.
- Long histories: only the latest **50 rounds** render (`WINDOW_STEP_ROUNDS`, since `12-09-run-load-more-count` — was 500 raw messages) and the window is **cut on a round boundary**, never mid-round; older ones load on demand with a「加载更早的 N 轮」button (N = hidden ROUNDS) and CSS `content-visibility: auto` — no virtual list yet (known trade-off, upgrade the kit if a real task makes it crawl; a single legacy round holding thousands of per-delta thinking rows still renders whole — accepted). **Why rounds, not rows or blocks**: the row count was inflated 1–2 orders of magnitude by per-delta thinking rows (a run with 2 visible rounds read「前 4000 条」), and counting blocks/activities needs `layoutRounds` — an O(n) pass WITH tool pairing over the full array on every streaming delta just to size the window, a perf regression. `features/tasks/round-window.ts` (pure, unit-tested): `roundStarts(messages: Message[]): number[]` = index of every round's FIRST message — a `user` row opens a round, `i === 0` opens unconditionally so a leading non-user stretch is its own round (same bucketing as `layoutRounds`; the two are equivalent on every real input because pi emits `turn_end` only after all `tool_execution_end`s, so a `tool_result` never sorts after the next `user`); `visibleRoundSlice(messages, visibleRounds): Message[]` = `messages.slice(starts[max(0, starts.length − max(1, visibleRounds))])` — `max(1, …)` defends against 0/negative capacity, `[]` stays `[]`. `MessageStream` holds `visibleRounds` as a window **capacity**, not an offset: streaming appends push new rounds in at the tail and the oldest fall out on their own, so `hiddenRounds = roundStarts(messages).length − roundStarts(visible).length` (derived from bucket counts, not `total − capacity`) grows naturally exactly like the old row count did; `taskId` change resets it to 50, a same-task reconnect replay does NOT shrink it (the store only merges by `seq`, and a user who expanded the window meant it). `roundStarts` runs twice per messages change (inside `visibleRoundSlice` and for `hiddenRounds`) — O(n), allocation-free, n ≤ a few thousand, accepted. Tests: `round-window.test.ts` (AC5: `[user, thinking×3, user, text]` → `[0, 4]`, `[thinking, user]` → `[0, 1]`, `[]` → `[]`, 51/60 rounds → 50, capacity 0), `MessageStream.test.tsx` (51 rounds →「加载更早的 1 轮」→ click → button gone + 51 bubbles; a 600-row round in 2 rounds → NO button; 60 rounds → top bubble is round 11's, button reads 10).
- Auto-scroll stays the hand-rolled `autoScroll` state + `useLayoutEffect` pin (pause when > 80 px from the bottom, 回到底部 button). The kit's `useStickToBottom` uses `scrollTo({behavior:'smooth'})`, which queues animations under high-frequency deltas — deliberately not used. The **outer** scrollers do use the hook, structural re-stick only: ConversationView (deps `turns.length` + `lastNodeKey`; the live turn's `nodeKey` is `${rounds.length}:${last.blocks.length}:${last.result !== '' ? 1 : 0}` — **block** count since 12-09, because a new text block is a structure boundary exactly like a new process stretch) and, since 12-04-issue-detail-chat-layout, the `IssueDetail` timeline (deps `comments.length` + `lastCommentId` + `runs.length` + a `runs.map(status).join(',')` signature + `expandedRunId` — all primitives, constant array length, as the hook's `useLayoutEffect(…, deps)` requires). **Never put an expanded run's `messages.length` in those deps**: every streamed delta would re-stick the outer scroller, the exact animation-queue pattern above; the nested `MessageStream` follows its own deltas with `autoScroll` (known limit, nested scroll is a separate task). The hook keeps stuck state in a ref, so the view mirrors it (`const [stuck, setStuck] = useState(true)`, `handleScroll` → `stick.onScroll(e); setStuck(stick.isStuck())`) to show 回到底部; the button is a **sibling** of the scroller inside a `relative` wrapper, `submit()` calls `jumpToBottom()` first so speaking from a scrolled-up state still shows the user's bubble. **The user-triggered restore (回到底部 click, send) never calls the hook's `stick()` alone** (since 12-15-fix-jump-to-bottom): it goes through `features/tasks/scroll-to-bottom.ts` `jumpScrollToBottom(el, stick.stick)` = write `el.scrollTop = el.scrollHeight` **first**, then `stick()`. Why both: the hook's `stick()` animates with `scrollTo({behavior:'smooth'})`, and (1) every frame of that animation emits a `scroll` event whose distance is still > threshold, so `onScroll` flips the private `stuckRef` back to false — the button re-appears mid-flight and only vanishes on the last frame; (2) the animated target is the `scrollHeight` captured at click time, which under streaming is already stale when the animation lands → distance > threshold → stuck false, button stays, follow off — **one click did not reach the bottom, users had to click twice or three times**. The direct `scrollTop` write lands synchronously (no frames), and the subsequent `stick()` finds the container already at the bottom so the smooth call produces no scroll frame — it is there only to set `stuckRef = true`, which the write alone cannot do (the ref is private, and a `scroll` event fires only when the position *changes*, so a container that is already at the bottom — within the 80 px window, or a send from the bottom — would leave `stuckRef` false and the next structural change would not follow). Tests must stub `scrollTop` **writable** on the scroller (a getter-only `Object.defineProperty` throws in strict mode) and assert both the write (`scrollTop === scrollHeight`) **and** that a later structural change re-sticks through the hook (count `scrollTo` calls after the click — the click itself calls `stick()` once, so a bare `toHaveBeenCalled()` is vacuous); the mutation「revert to `stick()` only」and「drop `stick()`」each turn two tests red (ConversationView, IssueDetail). Both scrollers repeat the same button — extracting it is a listed follow-up, not done. **Conversation switch initial pin (since 12-16-switch-conversation-scroll-bottom)**: `ConversationView` remounts per conversation (`ConversationsPage` `key={effective.id}`), and its FIRST replay commit (`replay !== null`, guarded by a ref so refetches don't re-fire) also goes through `jumpScrollToBottom` + `setStuck(true)` before paint — the hook's own smooth re-stick on the same commit starts at `scrollTop = 0`, its intermediate `scroll` events flip `stuckRef` false and its target height is stale once async layout finishes (same root cause as 12-15). One test seeds exactly that intermediate frame (`fireEvent.scroll` while the replay is still pending) and then asserts `scrollTop === scrollHeight`, the button gone, and a later structural change still re-sticks (`scrollTo` count grows).

## Markdown / code highlighting

- `index.css` imports the kit's `markdown.css` right after `tokens.css` (table / blockquote / task-list typography + `.streaming-cursor`), but the renderer keeps its own shiki `Markdown.tsx` (copy button, language label, theme following, CSP-neutral). Do not switch to the kit's `Markdown` (react-markdown + rehype-highlight) without re-solving those four.
- **`markdown.css` sets `.markdown-body pre { background: var(--code-bg) }` with `--code-bg: #0d1117` in both themes.** shiki's highlighted `<pre>` carries inline `background-color` and wins, but the plain `<pre>` fallback (first render before the async highlighter resolves, or an unknown language) has none, and the kit rule (specificity 0,1,1) beats the `bg-surface-hover` utility (0,1,0) → every code block flashes dark on a light page and a block still being generated stays dark. The fallback therefore carries the `markdown-code` class and `index.css` `@layer components` has `.markdown-body pre.markdown-code { background-color: var(--surface-hover); color: var(--fg-muted) }`. Keep the override if you touch either file.
- `shiki` is loaded through per-language / per-theme subpath imports (`@shikijs/langs/<lang>`, `@shikijs/themes/<theme>`), bundled as lazy chunks. Registering through the package root does **not** work (root exports name lists, not grammar objects) and the failure is silent — `highlighter.test.ts` locks the 6 languages (js, ts, bash, json, go, python), light + dark themes, and asserts the produced HTML contains only `pre/code/span`.

## Copy and icons

- All UI copy is Simplified Chinese. Status text must come from `taskStatusView` / `STATE_LABELS` / `REASON_MESSAGES` so wording stays consistent across list, detail, and tray.
- Kit icons are named `Icon*` and exported from `@non/ui`; check the kit's `llms.txt` for the exact export before importing. The kit has **no gear / cog icon** (37 icons as of kit 0.8.0): the rail's 设置 button and the「连接」module row share `IconSliders`, and「通用」uses `IconMonitor` (the kit's own「跟随系统」glyph). Want a real gear? Add it to the kit first (§`@non/ui` rule above), do not draw one here.

## Styling rules

- Tailwind utility classes + kit design tokens only; no inline `style=` except for genuinely dynamic values (e.g. a computed pane width, the GeneralPanel accent swatches' `--swatch-*` candidates — see §Settings page), no raw hex colours. The only sanctioned homes for accent colour literals are `features/settings/accent-palettes.ts` and the `[data-accent]` block of `index.css`.
- Respect `.dark` (use `dark:` variants); never hardcode a light-only colour.
- Layout skeleton (since 11-29-desktop-ui-layout, Multica-style): `App.tsx` renders
  `flex h-screen` → [`AppRail` 56px `bg-sidebar`] + [column: `WindowToolbar` 40px drag strip
  (runtime `StatusDot`, supervisor `Badge`, WS state, global actions) → banners → `MainCanvas`
  (rounded `bg-surface` card, `m-2`, `ring-1 ring-border`)]. Inside the canvas a master-detail
  view is `SidebarPanel | content column`; since 12-09-agents-master-detail the Agents page is
  master-detail too (see §Agents master-detail), and since 12-10-projects-master-detail so is Projects
  (see §Projects master-detail) — **every data view is master-detail now**; there is no single-column
  `PanelHeader + scrollable body` page left. Shell pieces live in `components/shell/`, are presentational (the parent owns
  `useSidebarState(storageKey)` so it can also render `SidebarCollapsedBar`), and never import
  the realtime store. The one allowed inline `style=` here is the sidebar's pixel width.
  **Canvas branch order (since 12-10-settings-master-detail)**: `App.tsx` tests `view === 'settings'`
  **first**, then `showOnboarding`, then `workspaceId === null`, then the data views. The 设置页
  reads / writes only the desktop config through `window.nontica`, so it needs no workspace; a dead
  remote token can leave the server with no workspace to list, and the settings page is then the one
  self-service way out (the old dialog sat outside the canvas and got this for free). Switching to any
  other view hands the canvas back to onboarding as usual. `AppRail`'s settings entry stays in the
  bottom tool group (设置是工具而非内容, next to 日志) — it is a plain `IconButton` with
  `aria-pressed={settingsActive || undefined}` + a conditional `bg-accent-soft text-accent`, never a
  fifth tab. A page that must work without a workspace goes into that first branch; a page that
  reads store data must not.
- Integrated title bar (12-05-integrated-titlebar): the window is frameless (`titleBarStyle: 'hidden'` +
  `titleBarOverlay`, options in `main/window-options.ts`) and the native window buttons overlay the
  right end of the 40px `WindowToolbar` strip. The drag strip spans the full window width: the
  toolbar `<header>` is `.app-drag`, and so is the `AppRail` `Brand` square (the rail itself is
  not draggable below that strip). Every interactive child stays `.app-no-drag`. Never mount a
  `onContextMenu` on a `.app-drag` element — Electron surfaces the system window menu there.
- Window Controls Overlay safe area (12-05-integrated-titlebar): `components/shell/titlebar-safe-area.ts`
  is the single source for the `env(titlebar-area-x|width)` formulas — the env origin is the
  **window** left edge while the toolbar's own left edge is `RAIL_WIDTH` (56px) in, so the
  formulas are `100vw`-relative, never container-`100%`. The toolbar uses them as `padding`
  (never `margin`) via inline `style` (a genuinely dynamic value — allowed, like the sidebar width);
  `LogDrawer` starts at `top-10` (below the strip) so its close button clears the window buttons.
  When WCO is off (dev browser, plain
  `titleBarStyle: 'default'`) the fallbacks collapse to the pre-12-05 spacing (left 12px / right
  8px). The overlay colours are **not** CSS: the renderer reports `useTheme().resolvedTheme`
  through `window.nontica.setTheme` and main calls `win.setTitleBarOverlay(overlayOptions(theme))`
  (hex tokens live only in `main/window-options.ts`, locked to `@non/ui` `tokens.css` by a test).
  macOS keeps the native traffic lights (`trafficLightPosition: { x: 68, y: 13 }`, clear of the
  `Brand` square) on the **left**, so `titlebar-area-x` ≈ 134 there and the status block is
  deliberately pushed right by the left formula — not a bug, do not "fix" it to 12px.
- Sidebar preference (`{ width, collapsed }`) is device-level UI state → `localStorage` under
  `nontica.sidebar.<view>`; parse / clamp / drag-release logic is pure in `sidebar-prefs.ts`.
  Viewport ≤ 899px forces the fold (not persisted). `.app-drag` / `.app-no-drag` utilities
  (`index.css`) mark Electron drag regions — every interactive child of a drag region needs
  `app-no-drag`.
- Page titles and the primary create action go in the shell `PanelHeader` (h-12, `IconButton`
  with an `aria-label`), not in a `PageHeader` inside the page body; page bodies are scroll
  containers (`min-h-0 flex-1 overflow-auto`).
- **Light sidebar lists** (`features/issues/IssuesPage.tsx` list, `features/conversations/ConversationList.tsx`; the rule comes from 11-30-simplify-task-list-ui, the task list it was written for was retired by 12-03-remove-tasks-view): the
  sidebar is too narrow for a multi-column `DataTable`; a row is one `<button>` = `
  `<StatusDot state={taskStatusView(task).dot} label={status.label} />` + single-line
  `truncate` summary, classed like the kit's `NavItem` (`text-xs`, `rounded-md px-2 py-1.5`,
  `text-fg-muted hover:bg-surface-hover hover:text-fg`, selected `bg-accent-soft text-accent`).
  The selected row sets `aria-current="true"` itself — the row owns its highlight, so there is
  no `index.css` `tr:has(button[data-task-selected])` rule any more (deleted with the table).
  Information that no longer has a column (status label / agent / `#attempt` / created time)
  goes into the row `title` so it stays reachable on hover; `StatusDot` already renders an
  `sr-only` label, so the status text never needs to be visible inline.
- **Multi-select row shape** (since 12-02-archive-bulk; `ConversationList.tsx`; the task list that shared it was removed by 12-03-remove-tasks-view): HTML
  forbids a `<button>` inside a `<button>`, so when a list gains checkboxes the row becomes
  `<li>` → [`<Checkbox>` when `selecting`] + the **unchanged** inner `<button aria-current
  data-<kind>-selected>`. Never move `aria-current` / `data-task-selected` onto the `<li>` or the
  Checkbox — the existing row tests and the selected-row styling key on the inner button. The
  Checkbox is the kit `Checkbox` (Radix wrapper, root is a `<button>`, controlled `checked` /
  `onCheckedChange` / `disabled`) with `aria-label="选择任务 <summary>"`; on the **active** Tabs it is
  `disabled` for non-terminal tasks (`isTaskSelectable(task, tab)` in `task-status.ts` — the server
  would 409 anyway, D2), on the 已归档 Tab it is always enabled. Conversations have no gate (a busy
  conversation is the server's 409 and the bulk loop reports it as 跳过).
- **`useBulkSelection` + `BulkActionBar`** (`features/shared/bulk-selection.tsx`): one hook per list
  (`{mode, selected: ReadonlySet<K>, enter, exit, toggle, selectAll(ids), clear, isSelected}`; the Set
  is copy-on-write so `isSelected`/`selected` are stable references) and one bar (`Checkbox` 全选 →
  「已选 n 项」 → `Button` 「归档 (n)」/「恢复 (n)」 disabled at 0 or while busy → `IconButton` 退出多选;
  testids `bulk-action-bar` / `bulk-select-all` / `bulk-action` / `bulk-cancel`). The 多选 toggle is an
  `IconButton` with `aria-pressed` beside 新建 in **both** `SidebarPanel.actions` and
  `SidebarCollapsedBar.actions`; the `selecting` flag is owned by the page (`App` for tasks,
  `ConversationsPage`) and the Set by the list. **Switching Tabs exits multi-select** (`bulk.exit()` +
  the guarded `onToggleSelecting()` in `onValueChange`), because the action label differs per Tab
  (归档 vs 恢复) and a stale Set would act on rows the user can no longer see.
- **Radix Tabs fires `onValueChange` TWICE per pointer click** (`@radix-ui/react-tabs` 1.2.x: the
  Trigger's `mousedown` handler calls `focus()` first — automatic activation → `onValueChange` — then
  activates itself → second `onValueChange`). With React batching both run before a re-render, so any
  side effect beyond `setState` executes twice against the **same stale closure**: an `onToggleSelecting()`
  flip-flops back and the mode "revives". This reproduces in a real browser, not only in jsdom.
  Rule: a Tabs `onValueChange` that does more than set state must be idempotent — both lists keep a
  `lastFilterRef = useRef(filter)` and `return` early when `next === lastFilterRef.current` before
  running side effects (`ConversationList.tsx`). A test that enters multi-select, ticks a
  row and switches Tab must assert the bar is gone (it would fail without the guard).
- **Archived Tab** is a separate data source, not a filter over the store (archived rows are not in the
  store — `state-management.md` §Archived rows): `ConversationsPage`'s 已归档 Tab (`useArchivedConversations`)
  is a REST page with 「正在加载…」 / `EmptyState` 「没有已归档的对话」; conversation Tabs 活跃/已归档. Toast
  copy: full success 「已归档 n 条」/「已恢复 n 条」, partial 「归档 n 条，跳过 m 条」/「恢复 n 条，跳过 m 条」.
  Archive is initiated **only** from the list (no per-row or detail-pane archive button, D8). Tasks have no
  archive UI any more since 12-03-remove-tasks-view — the CLI `task archive` / `task restore` and
  `DELETE /api/tasks/{id}` + `POST …/restore` remain; an archived run simply leaves the store and the issue
  timeline (`GET /api/issues/:id` no longer lists it). Archive / restore frames are still routed by
  `realtime/ws.ts` (`removeTaskFromList`).

## Execution engines and sessions

- An omitted engine on legacy rows means Pi. Use the conversation, turn or task provider for history. Never relabel a conversation from the Agent’s current provider. Use the session’s machine and model for image capability, with same-engine catalog entries only. An omitted session model means runtime default even after Nino switches.
- Configure `providers` and `codex_executable` in local mode. Only a missing list defaults to Pi. An invalid explicit list disables the managed daemon until corrected. Keep human credentials out of daemon YAML and environment. Scope a saved bearer to its target. Entering remote mode keeps the local credential private in `local_human_token`, changing remote URLs drops the old bearer, and returning restores the local one.
- Ordinary Agent engines are fixed. For Nino, send `{provider: 'codex'}` to restore saved selectors. Sending the previous engine’s model by default can overwrite the destination. Only explicit reset adds `model: '', thinking_level: '', runtime_id: ''`. After a live catalog change block invalid new selections in create and edit forms, while preserving unchanged historical selectors for unrelated edits.
- Show actual and bound machines separately. A queued target alone does not prove the machine has run this thread. Show manual YOLO file and network access, disabled idle Codex automation, and actionable blockers. `credentials_required` means the server needs distinct nonempty human and daemon tokens. Confirm a restart only on an idle Codex session, preserving transcript history.

## Settings form: one create / edit component, diff-only PATCH (`features/agents/AgentForm.tsx`)

- Since 12-09-agents-master-detail the agent form is **an embedded settings form, not a dialog**:
  `AgentForm` takes `mode: 'create' | 'edit'` + `agent: Agent | null` + `runtimes` + `onSaved(agent)`
  (+ `onCancel` in create mode, `onDelete?: (agent) => Promise<void>` in edit mode) and is
  mounted by `AgentsPage` with a key combining Agent ID and provider / `key="new"`. A switch therefore **remounts** and
  `useState(() => formFromAgent(agent))` re-primes — there is deliberately **no `[open, entity]`
  effect**: an unrelated `ui:agent` frame (e.g. an agent replayed because its runtime changed status)
  would re-prime the form under the user's fingers and drop the half-typed input. Keyed remount
  is the only re-priming moment. (The dialog shape this replaced kept an effect keyed on
  `[open, entity]`; that was correct for a dialog that is reused across rows, and is wrong here.)
- **A response that lands after the form unmounted is dropped — except the toasts.** `AgentForm` keeps
  an `alive` ref (since 12-10 the shared `useAlive()` from `features/shared/useAlive.ts`); `handleSubmit`'s
  `.then` and `.finally` return early
  when it is `false`, and `handleDelete`'s reset does too. Otherwise a save still in flight while the
  user clicked 新建 would call `onSaved` → the page's `setCreating(false)` → the half-filled create form
  unmounts and its input is lost (regression test: `AgentsPage.test.tsx`「a save response that lands after
  the user switched to 新建 is dropped」). The `.catch` **does** still toast: the error is global
  feedback and the user should learn the save failed even after leaving the row (test:「a 4xx that lands
  after the user left the row still toasts」). Same shape as the keyed remount: unmounted = out of date
  for local state, not for the rest of the app.
- Create posts the whole form. Edit sends **only the fields that differ from the loaded entity**
  (`diffAgentForm(initial, current)` in `agent-form.ts` returns a `Partial`), because the server's
  PATCH is pointer-semantics: absent = unchanged, `''` = clear / unbind. Sending an untouched empty
  field would wrongly "clear" it. An empty diff disables the submit button (and「放弃更改」)
  instead of firing a no-op request.
- Validation is local and pure (`parseMaxConcurrent`): name non-blank after `trim`, numbers
  parsed with an explicit regex so `"1.5"` / `""` are rejected, not coerced. Server 4xx
  messages are toasted verbatim (`ApiError.message`) and the form stays as it was. On success
  the form **re-baselines from the server's response** (`formFromAgent(response)` for both
  `initial` and `form` — the server may normalise fields, and using the submitted form as the
  baseline would re-send the normalised values on the next save), toasts「agent 已保存」/
  「agent 已创建」and calls `onSaved(response)`; the list updates via the `ui:agent` frame (and,
  for create, the page's immediate `upsertAgent(response)` — see §Agents master-detail), never an
  optimistic write built from the form.
- The header is a `shrink-0` row (same height / padding as `PanelHeader`, so it lines up with the
  collapsed bar above it) and the fields scroll in their **own** `min-h-0 flex-1 overflow-y-auto`
  container (`max-w-3xl` inside) — not `sticky`, because the scroller is a sibling, not an ancestor.
  Actions: 「放弃更改」(`disabled={!dirty || submitting}`, `setForm(initial)`) + 保存 / 创建; in edit
  mode the page-injected delete `IconButton variant="danger"` sits at the far end behind a
  divider. The delete-in-flight `disabled` state is **local to the form** (`onDelete` returns the
  request Promise) — a page-level flag would disable the next row's button after a switch.
- `FormField` with `required` renders the label as `名称*`; tests must match with
  `getByLabelText(/^名称/)` (exact `'名称'` fails).
- **Skills** remain editable in `AgentCapabilities.tsx`. Compare the parsed list of trimmed paths so a trailing blank line alone leaves the form clean. Validation errors disable submit.
- Since 12-17-agent-inheritance the four legacy response fields (`mcp`, `mcp_enabled`, `mcp_inherit_pi`, `extensions_inherit_pi`) stay out of form state, validation and both request bodies. Pi inheritance is fixed by the server. When testing an edit, load an old Agent with invalid MCP data and verify that changing the name still submits only `{name}`.
- **Enum fields backed by runtime data (model, since 11-29-agent-model-selector)** use the kit's
  `Select` with `searchable` (Popover + filtered listbox; trigger `role="combobox"`, options
  `role="option"`). The kit **ignores `''` when committing a selection** (both the plain and
  the searchable path), so a `<SelectItem value="">` can never be picked as "clear": use the
  sentinel `INHERIT_MODEL` (`features/agents/model-options.ts`) and map at the boundary
  (`fromModelValue` / `toModelValue`); the form state and the wire value stay `''` = inherit.
  In `searchable` mode every option's `children` must be a **single string** (template literal
  is fine, JSX is not) or the kit stops filtering that item. Options come from
  `modelOptions(runtimes, runtimeId, provider)` — a runtime-bound form lists that runtime's models, an
  unbound one the union of online runtimes for that engine with a source suffix — and any select that can
  change the runtime (runtime Select in `AgentForm`) must clear a picked
  model the new runtime does not list (`modelBelongsTo`). A stored model missing from the list is kept as an option labelled
  `（当前值，不在列表中）` so opening the form never silently rewrites it.
  Tests drive it as `click(getByRole('combobox', { name }))` → `click(await findByRole('option', { name: <label> }))`;
  the option's accessible name is the label, the value is the selector.

## Agents master-detail (`features/agents/AgentsPage.tsx`, since 12-09-agents-master-detail)

- Same skeleton as Issues / Conversations: `SidebarPanel` (`useSidebarState('nontica.sidebar.agents')`,
  its own width / fold preference) on the left, the selected agent's **embedded `AgentForm`** on the right,
  `SidebarCollapsedBar` over the right column when folded. The create `IconButton aria-label="新建 agent"`
  is passed to **both** `SidebarPanel.actions` and `SidebarCollapsedBar.actions` (always rendered, like
  对话). There is no table and no dialog any more.
- **List row** (`AgentRow`): one `<button>` per agent, two lines — name (`text-sm font-medium`) +「工作区」
  `Badge` for `system_key`; `<projectLabel> · <model ?? 继承 runtime>` muted, with the bound runtime's
  `StatusDot` at the end (`runtimeDot`: unbound `unknown`, online `on`, offline `off`; the sr-only label
  carries the runtime name +「（离线）」). The row owns its highlight: `aria-current="true"` +
  `data-agent-selected` + `bg-accent-soft text-accent` as a **conditional class string** (not the
  `aria-current:` variant — nothing else in the renderer uses it). The name span carries no `text-fg`
  so the selected `text-accent` inherits. `title={agentRowTitle(…)}` lists everything the narrow
  sidebar cannot show (project / model / thinking / runtime / concurrency / updated) on separate lines.
  The row omits capability badges. The form on the right contains the Skills editor.
  Pure derivations (`sortAgents`, `projectLabel`, `projectNameOrNull`, `runtimeDot`, `agentRowTitle`) live
  in `agent-list.ts` and are unit-tested without rendering.
- **Selection lives in the store** (`selectedAgentId`, `selectAgent`, `useSelectedAgentId`) on its own
  revision key `agentSelection`: `selectAgent` bumps only that key, so choosing a row does not invalidate
  the `agents` cache and every `useAgents()` consumer stays un-re-rendered (contrast `selectIssue`, which
  bumps `issues` — that recompute is pre-existing and deliberately not copied). The page **derives** the
  effective selection — the stored id if it is still in the sorted list, else the first row — and never
  writes the fallback back (a delete / filter must not silently move the user's choice).
  `applySnapshot` (reconnect) does **not** clear the selection, like issues / conversations; `removeAgent`
  clears it when it pointed at the deleted row, `setCurrentWorkspace` clears it with the other
  selections. In create mode (`creating`, page-local state) the list highlights **nothing** — the「新建 agent」
  header and the un-highlighted list tell the same story.
- **Create lands immediately from the response.** `handleSaved(agent)` calls `realtimeStore.upsertAgent(agent)`
  **before** `selectAgent(agent.id)`: the `ui:agent` frame may not have arrived, and without the local upsert
  the derived selection would fall back to the first row for one render (a visible flash). This is the
  same sanctioned shape as `WorkspaceSwitcher`'s create → `upsertWorkspace` (write the server's final
  object after a successful request, never a value built from the form); the later frame is an idempotent
  upsert of the same row. Edit goes through the same `handleSaved` (the upsert is a no-op-equivalent
  replace, the selection is already there).
- **Delete belongs to the page.** The form header only renders the button; the page's `remove(agent)` runs
  the `useConfirm` copy, `deleteAgent`, the success toast and the 409-verbatim error toast, and returns the
  request Promise so the form can hold its delete button `disabled` while it is in flight (that state is
  form-local — see §Settings form). The row leaves via the `ui:agent_deleted` frame, never a local write.
- Known limit (PRD out of scope): switching rows with unsaved edits discards them without a prompt.

## Projects master-detail (`features/projects/ProjectsPage.tsx`, since 12-10-projects-master-detail)

- **Same skeleton as Agents, one-for-one.** `SidebarPanel` (`useSidebarState('nontica.sidebar.projects')`) +
  `<ul aria-label="项目 列表">` on the left, the selected project's **embedded `ProjectForm`** on the right,
  `SidebarCollapsedBar` over the right column when folded, create `IconButton aria-label="新建项目"` in **both**
  `actions` slots. The table, the `ProjectDialog` and the read-only「指令」`Disclosure` strip at the bottom of the
  old page are gone. Pure derivations live in `project-list.ts` (`defaultAgentLabel`, `projectRowTitle`) and the
  form logic in `project-form.ts` (`ProjectFormState`, `formFromProject`, `diffProjectForm`) — the same split as
  `agent-list.ts` / `agent-form.ts`. **Do not look for a page-local sort**: the list is `useCurrentProjects()` in the
  store's own `sortProjects` order (`created_at` desc) — unlike `sortAgents`, which is page-side.
- **List row (`ProjectRow`)**: one `<button>` per project, two lines — name (`text-sm font-medium`) +「指令」
  `Badge variant="neutral"` when `instruction !== ''`; the second line is the **root path** (`font-mono`,
  truncated). **No `StatusDot`**: a project has no online / offline semantics (unlike an agent's runtime), so
  nothing sits at the row end. `title={projectRowTitle(…)}` carries name / root path / default agent /
  指令有无 / context-file count / updated on separate lines. The default-agent name, the file count and the
  updated time are **title-only** — the form on the right is their full view.
- **Selection** is `selectedProjectId` on the store (own revision key `projectSelection`, `selectProject`,
  `useSelectedProjectId`), derived the same way as the agent selection (stored id if still in the current
  workspace's list, else the first row; never written back). `applySnapshot` keeps it, `removeProject` /
  `setCurrentWorkspace` clear it. `creating` is page-local; in create mode the list highlights nothing.
- **`ProjectForm` is keyed by `project.id` / `"new"`** and re-primes only through the remount (`useState(() =>
  formFromProject(project))`) — the dialog-era `[open, project]` effect is gone for the reason in §Settings form.
  `useAlive()` guards `.then` / `.finally`; the `.catch` toast is not guarded. `onDelete` is optional: no
  `onDelete` → no delete button (the page always passes it; the form is safe without).
- **Create and edit both `upsertProject(response)` in the page's `handleSaved`**, then `selectProject`. Create
  needs it for the usual no-flash reason; **edit needs it too** because the keyed form takes its initial value from
  the `project` *prop*, and `selected` is derived from the store — without the upsert a「save → switch row →
  switch back」remounts the form on the **old** object and the next diff is computed against a stale baseline.
- **The context-file contract is unchanged from the dialog era and is a data-loss guard**: the API echoes
  `{path, size}` only, so the picker starts **empty** on edit, and `context_files` is sent **only when the user
  touched the picker** (`filesTouched`: add / remove / drop, including a drop that added nothing) — as a whole-list
  replacement (remove-all sends `[]`). An untouched edit must never carry the key; the「已保存 N 个文件（…），本次
  不改动则保持不变」hint is the read-only view of the saved list. Consequence that the dialog got for free from
  unmounting: **after a successful save the form re-baselines the file state too** — `savedFiles` from the
  response, `filesTouched` back to `false`, `files.reset()` — or the next save would resend the list just
  committed (regression test: `ProjectForm.test.tsx`「a successful save re-baselines … re-arms the picker」).
  There is deliberately **no per-file removal of saved files** (the client has no content to resend for the
  siblings — a server contract limit, PRD D1).
- Validation / copy / field ids are unchanged from the dialog (`project-name` / `project-agent` /
  `project-root-path` / `project-instruction` / `project-context-files` / `project-dropzone`); the one
  visual change is the instruction `Textarea` at `rows={10}` (was 5 in the dialog) — the same height as
  `AgentForm`'s, since both fields hold the same kind of text (`--append-system-prompt` material) and an embedded
  form has the width for it. The dialog
  footer's「任务与 issue 的 cwd 来自项目根目录」became the root-path field hint. `FormField required` renders
  `名称*` — match with `getByLabelText(/^名称/)`.

## Settings page (`features/settings/SettingsPage.tsx`, since 12-10-settings-master-detail)

- **Settings is a view, not a dialog.** `'settings'` is an `AppView` / `ShellView` member; the rail's
  bottom `IconButton aria-label="设置"` calls `onOpenSettings` and `App` does `realtimeStore.setView('settings')`
  (the rail itself never imports the store). The 401 / unreachable connection banner's「打开连接设置」
  enters the same view but targets the「连接」module (see §Entry intent below) — the banner's wording is kept
  because it names the problem, not the destination. There is no `settingsOpen` state and no `AppDialog` for
  settings any more; leaving the page = clicking another view.
- **One registry is the whole extension point.** `SECTIONS: readonly SettingsSection[]`
  (`{ key, title, icon, render }`) drives both the left list and the right detail. Adding a settings
  module = appending one entry — no switch statement, no new route, no store field. The active key is
  page-local `useState` seeded from `SECTIONS[0]`; the module selection is deliberately **not** on the
  store (a revision key nobody reads — its only reader is this page). Registry order as of
  12-11-conversation-title-tool-model:「通用」first (= the default), then「模型」, then「连接」.
- **Entry intent: `initialSection` is a one-shot seed, and the mount is forced by a key** (since
  12-10-settings-general-theme). `SettingsPage({ initialSection?: string })` reads the prop **only** as the
  `useState`初值 — never in an effect — and an unknown key falls back to `SECTIONS[0]` (the row highlight
  compares against the *resolved* `active.key`, so the fallback row is highlighted too). Because a seed is
  only read at mount, `App` owns「which module did the user ask for」as page-local state
  `{ section?: string; seq: number }` behind one `openSettings(section?)` callback: `seq` increments on
  **every** entry click and is the `<SettingsPage key>` (forced remount), `section` becomes the seed —
  rail → `openSettings()` (「通用」), banner → `openSettings('connection')`. Why a counter and not
  `key={section ?? 'general'}`: the user may already be on the settings view (`setView('settings')` is a
  same-value no-op, no remount) **and** may have switched modules by hand inside the page, where the
  intent is unchanged (`undefined → undefined`) — only a changing key re-seeds. Rule: 「入口说了算」— clicking
  an entry always lands on the module that entry names. The seed setter and `setView` must stay in the
  **same event handler** (React batching makes the first render of the remounted page read the new value;
  deferring the seed to a `setTimeout` leaves the old module selected — `App.test.tsx`
  「AC7 robustness」/「R6: the rail 设置 entry …」turn red). Both remount cases are harmless to state:
  「通用」has nothing unsaved and「连接」already re-primes on every entry.
- **`GeneralPanel` (`features/settings/GeneralPanel.tsx`) is the 通用 section's detail** (since
  12-10-settings-general-theme): no props, two bands only — the `h-12` title row and the
  `min-h-0 flex-1 overflow-y-auto` field area (`max-w-3xl` inside) — and **no bottom action bar**: three
  bands are not a law, the `h-12` bar exists to hold a panel's own submit actions and this panel has
  none. Content: one「主题」`RadioGroup` (`aria-label`, three rows `RadioGroupItem id="general-theme-<value>"`
  + `<label htmlFor>`), bound straight to kit `useTheme()` (`value={theme}`) — picking an option applies
  at once (`localStorage['theme']` + `<html>.dark`, the same key as the anti-flash script), there is no
  draft / dirty / 保存 and the panel never touches `window.nontica` (the title-bar overlay follows through
  `App`'s existing `resolvedTheme` effect). `onValueChange` narrows the Radix `string` by looking it up in
  the options table instead of `as ThemeSetting`, so an unknown value is dropped rather than asserted.
- **主题色 (`GeneralPanel`'s second RadioGroup, since 12-10-settings-theme-color)** — six preset palettes
  in `features/settings/accent-palettes.ts` (`ACCENT_PALETTES`: `key` / `label` / `light` / `dark`, each
  `{ accent, accentFg, accentSoft }`), `aria-label="主题色"`, rows `RadioGroupItem id="general-accent-<key>"`
  + `<label htmlFor>` whose text is the Chinese name preceded by an `aria-hidden` `span.accent-swatch`
  (the state is never colour-only). Selection applies at once through `setAccentColor` → `localStorage['accent']`
  + `<html data-accent>`; `onValueChange` narrows with `isAccentColor` (same rule as the theme group).
  **Mechanism, not components**: every accent utility (kit + app, incl. the `/N` alpha variants, which
  compile to `color-mix(in oklab, var(--accent) N%, transparent)`) reads `var(--accent*)`, so overriding the
  three custom properties on `<html>` recolours the whole app with zero component edits — never add a
  `data-accent` variant to a component. **Cascade** (verified on the built `out/renderer/assets/index.css`):
  kit's `:root {…}` / `.dark {…}` token blocks are single-selector top-level rules (0,1,0) and `index.css`
  is `@import`ed after `tokens.css`, so the light rule `[data-accent='x']` (0,1,0) wins by source order and
  the dark rule **must** be `[data-accent='x'].dark` (0,2,0) to beat `.dark`. Keep these rules **outside any
  `@layer`** — the kit tokens are unlayered, and a layered rule loses to an unlayered one regardless of
  specificity. **The swatch is the one place that may carry candidate colours inline**: only the selected
  palette equals `--accent`, so each swatch sets `style={{ '--swatch-light': …, '--swatch-dark': … }}`
  (typed `CSSProperties & { '--swatch-light': string; '--swatch-dark': string }` — a bare literal fails
  TS2353) and `index.css` `.accent-swatch` / `.dark .accent-swatch` picks one; `style={{ background }}` with
  a literal is still forbidden. **Storage contract** (`useAccentColor.ts`): missing or invalid → `purple`,
  and **never written back** (opening the page must not write storage); `purple` itself is an ordinary,
  persistable choice; `data-accent` is always present (the default is mounted too, so the DOM always
  states the current value). Not on `RealtimeStore` (device-level UI preference, one reader — same family
  as `theme` / sidebar width). Orthogonal to the theme: never touches `.dark`, `localStorage['theme']` or
  `nontica:setTheme`; the title-bar overlay uses only `--bg` / `--fg-muted`, so it does not follow accent.
  **No `applyStoredAccentColor` export on purpose**: the kit's `applyStoredTheme` earns its existence by being
  importable from `@non/ui/theme/preload`; the inline `index.html` script here cannot import anything, so the
  anti-flash logic is a hand copy and a zero-caller export would only masquerade as its source of truth.
  `getStore()`'s first-run `applyToDocument(readSetting())` is the in-bundle fallback. **Contrast is enforced, not
  promised**: `accent-palettes.test.ts`「every palette meets WCAG AA 4.5:1」computes accent-fg-on-accent and
  accent-as-text-on-surface in both modes (kit `Button` / `Tabs` selected state are normal-weight small text, so the
  3:1 large-text exception does not apply) — a palette that fails goes red (the first teal / orange did).
  **Adding a 7th palette** = one row in `accent-palettes.ts` + one light / one dark rule in `index.css` + the
  key in the inline `index.html` list — `accent-palettes.test.ts` goes red until all three agree (it compares per
  selector per property, so a value swap between palettes or an `--accent` / `--accent-fg` swap is caught too). Tests: `accent-palettes.test.ts` (table shape,
  紫 ↔ kit `tokens.css`, the three-way text lock), `useAccentColor.test.ts` (first-load echo / no write-back /
  setter side effects / privacy-mode throw, all under `vi.resetModules` + dynamic import),
  `GeneralPanel.test.tsx`「主题色单选」(DOM contract: attribute + storage + aria + orthogonality) and
  `GeneralPanel.accent.test.tsx` (stored-value echo, the `resetModules` file). jsdom does not load
  `index.css`, so「the variable actually changed」is verified on a real run only — tests assert the
  attribute, which is the CSS rule's sole input.
- **`ModelPanel` (`features/settings/ModelPanel.tsx`) is the 模型 section's detail (since
  12-11-conversation-title-tool-model)** and the **only settings module that reads the realtime store**:
  `useCurrentWorkspace()` + `useRuntimes()` feed `modelOptions(runtimes, '')` (the Agents form's
  `features/agents/model-options.ts` — the `INHERIT_MODEL` sentinel is the「留空」choice because kit
  `Select` ignores `''`). Three bands like `ConnectionPanel` (it has a real submit: 保存). The **canvas-branch
  rule still holds**: with no current workspace the panel renders a disabled state plus
  「先选择一个工作区」 and never blocks entering 设置; `view === 'settings'` stays tested before onboarding.
  Save sends **only** `{ tool_model }` (`''` clears the column server-side, absent key keeps it) via
  `getApi().updateWorkspace(ws.id, …)`; the new row arrives through the `ui:workspace` frame, so there is no
  optimistic write and `baseline` (the last saved value) is what disables 保存 until the form is dirty.
  A saved selector that **no online runtime offers** is flagged with a warning `Banner` but stays savable —
  the machine that actually runs the turn makes the final call (backend `D3`: skip, never fall back to the
  turn's model). `useAlive()` guards the in-flight save only (toast is global). Tests: `ModelPanel.test.tsx`
  (save body `{tool_model}`, `""` clear, unknown-selector warning, no-workspace degraded state, failure toast)
  and `SettingsPage.test.tsx` / `App.test.tsx` pin the three-row registry order.
- **Skeleton**: `SidebarPanel` (`useSidebarState('nontica.sidebar.settings')`, its own width / fold
  preference) with `<ul aria-label="设置模块">` of single-line rows (`icon` + title, the §Light sidebar
  list row classes, `divide-y divide-border`), `aria-current="true"` + `data-settings-selected` on the
  selected row; right column `relative flex min-w-0 flex-1 flex-col overflow-hidden` with
  `SidebarCollapsedBar title="设置"` when folded. No `actions` slot (nothing to create), and no empty
  state — the registry is non-empty at module load, which is a compile-time fact, not runtime state.
- **`ConnectionPanel` (`features/connection/ConnectionPanel.tsx`) is the 连接 section's detail**: the old
  `ConnectionSettings` dialog with the `AppDialog` removed and no props. Three bands, same shape as
  `AgentForm`: an `h-12` title row (lines up with `PanelHeader` / the collapsed bar), a
  `min-h-0 flex-1 overflow-y-auto` field area (`max-w-3xl` inside), and an `h-12` bottom action bar holding
  what used to be the dialog footer (重新连接 / 保存). There is **no 关闭 button and no close call** — a page
  has no close semantics. Keep the existing field IDs (`conn-mode` / `conn-remote-url` / `conn-token`). Test both modes in `ConnectionPanel.test.tsx`.
- **Re-priming is the mount.** The `getConfig()` effect has `[]` deps and the `cancelled` guard: the panel
  is remounted on every entry to the settings page, so each entry re-reads the config and unsaved edits
  are lost — the same「reload on every open」the dialog had, not a regression. Do not add an
  `[open, …]`-style effect here (see §Settings form on why that shape is wrong for embedded forms).

## Alive guard on a leaf panel: what is and is not testable (`features/shared/useAlive.ts`, since 12-10-settings-master-detail)

- `useAlive()` is the one implementation of the「drop responses that land after unmount」ref
  (`AgentForm` and `ConnectionPanel` both use it; do not re-inline a `useRef(true)` + cleanup). Ref, not
  state: it is written in an effect cleanup and must not re-render. The effect sets `true` first so a
  StrictMode setup → cleanup → setup re-arms it — without that, every response after the first frame is
  dropped as「unmounted」and the symptom is「保存成功但界面没反应」in dev only.
- **Two deliberate exceptions, never guarded**: toasts (global feedback — the user who navigated away
  must still learn the save failed) and module-level channels such as `requestRealtimeRedial()` (an action
  the user clicked must complete). Guarding those is the realistic over-correction: put the `alive` check
  **after** the toast calls and leave the redial call outside it.
- **> Warning: on a component whose whole subtree unmounts, the local-state half of the guard is not
  observable in jsdom.** React 18+ makes `setState` on an unmounted component a silent no-op — no throw,
  no `console.error`, no render. A test shaped like「unmount, resolve the promise, assert the DOM does not
  show X / nothing threw」passes with the guard **deleted** (verified in the 12-10 review: three such cases,
  all green with `alive` removed). Do not write them — they claim protection that does not exist.
  - The rule is locked where it **can** fail: `useAlive.test.tsx` asserts the ref itself (`true` mounted,
    `false` after unmount, re-armed under `StrictMode`), and call sites are kept in shape by review.
  - A call site **is** integration-testable only when the guarded callback changes a still-mounted
    parent's state — `AgentForm.onSaved` → `AgentsPage.setCreating` (`AgentsPage.test.tsx`「a save response
    that lands after the user switched to 新建 is dropped」is the one real regression test of this rule).
  - For a leaf panel, test the **exceptions** instead: `ConnectionPanel.test.tsx`「a save response landing
    after unmount still toasts」and「…still requests the redial」fail the moment someone moves those calls
    inside the guard.

## File attachments in a form (`features/tasks/useContextAttachments.ts`, since 11-28-desktop-task-attachments)

- The state and IPC live in the `useContextAttachments(cwd)` hook (shared by the new-item dialogs;
  today only `NewIssueDialog` uses it — `NewTaskDialog` was removed by 12-03-remove-tasks-view); the **JSX block is per dialog** and is built from `FormField` + a
  dashed-border `div` (drag-over highlight from the hook's `dragOver`) + a `secondary` Button for
  the native picker. The list is a plain `<ul aria-label>` of `IconFileText` + `InlineCode` path +
  muted size + `IconButton aria-label="移除 <path>"`. Do not copy a dropzone in from elsewhere —
  if a reusable one is wanted, add it to the kit (then both dialogs drop their copy).
  `contextFilesPayload(attachments, bodies)` is the only place that shapes the
  `{path, content_base64}` array the API expects.
- Only the **relative target path** is shown (what the agent will see under
  `.nontica/context/`); the absolute source path is kept on the entry for the IPC call and for
  error toasts.
- Drop handling: `onDragOver` must `preventDefault()` or the browser navigates to the file;
  `onDrop` reads `dataTransfer.files` through `pathsFromDrop(files, window.nontica.pathForDroppedFile)`.

## Master-detail pages (`features/issues/IssuesPage.tsx`, since 11-28-issue-layer)

- The master-detail skeleton: `SidebarPanel` left = list, right = detail (`SidebarCollapsedBar`
  over the detail when folded), `EmptyState` when the selection is empty. Rows are full-width
  `<button>`s that carry their own selected state — `aria-current="true"` + `data-<kind>-selected`
  + `bg-accent-soft text-accent` classes (see “Light sidebar lists” under Styling rules). Do **not**
  reintroduce `DataTable` cells or `index.css` `:has()` row hacks here.
- Selection lives in the store (`selectedIssueId`), not in component state, so cross-reference
  entry points (`realtimeStore.openIssue` — e.g. a future run → issue link) can land on the right row.
  Since 12-03-remove-tasks-view there is no `TaskDetail` calling it; the Issues view is the default view
  and the only place a run is inspected. When the stored selection is
  missing or points at a deleted / filtered-out issue, the page falls back to the first row of
  the **sorted** list; the fallback is derived at render time and is never written back to the
  store (otherwise filtering would silently move the user's selection).
- **Explicit close ≠ deleted selection.** `selectIssue(null)` sets `issueDetailClosed`; the
  page honours it (empty pane) and only falls back to the first row when the selection was
  cleared *by a delete*. Without the flag the X button is a no-op.
- `IssueDetail` is keyed by issue id (`<IssueDetail key={selected.id}>`) so a switch resets
  composer / expanded / submitting state for free. Its run fetch is latest-wins (sequence
  counter + current-id ref); the fetch callback must not depend on context values like `toast`
  (use a ref) — a new identity per render re-runs the effect, and the effect's `setRuns` then
  loops the render.
- `@non/ui` `Select` swallows `''` on the Radix path, so "不指定" must be a sentinel value
  (`NO_AGENT` / `agentIdFromSelect` / `agentIdToSelect` in `features/agent-select.ts`, shared by
  `NewIssueDialog` and the `IssueDetail` composer since 11-29-workspace-default-agent),
  mapped back to `''` on submit — never `<SelectItem value="">`. This matters exactly when a value is
  pre-selected: the dialog auto-selects the workspace agent, so the user must be able to switch back to
  不指定 (regression test: `NewIssueDialog.test.tsx` "lets the user switch back from Nino to 不指定" —
  the case moved there from the removed `NewTaskDialog.test.tsx`).

- **Row-end hover actions (since 12-04-row-hover-archive-cancel-button):** list rows (issues, conversations)
  end in a hover-revealed icon button, not a timestamp. Pattern (`IssuesPage.tsx` `RowActionIcon`, mirrored in
  `ConversationList.tsx`): the row wrapper carries Tailwind `group`; the action sits as a **sibling** of the
  row `<button>` (never nested — HTML forbids button-in-button; clicking it must not select the row) with
  `opacity-0 transition-opacity group-hover:opacity-100`. In `ConversationList` the `<li>` is a constant
  `group flex items-center` (the selecting branch keeps its Checkbox spacing), and the row `<button>` is
  `min-w-0 flex-1` so the action stays right-aligned. Click contract: **no confirm dialog, no optimistic
  store write** — `await` the API call, toast「已取消 issue」/「已重新打开」/「已归档」/「已恢复」 on success,
  surface `ApiError.message` directly (409 `issue has active runs` reads fine as-is), and reuse the
  `ToggleRow.toggle` busy-guard (`useState` + `.finally` reset). The row then updates itself: issues via the
  `ui:issue` frame, conversation archive/restore via the `ui:conversation` frame (§ Archived rows in
  state-management). In selecting mode row actions are not rendered (the bulk toolbar owns the row).
  Icons come from the `@non/ui` barrel; the kit has no archive/rotate icon, so the standing mapping is
  取消=`IconX`, 归档=`IconInbox`, 恢复/重新打开=`IconArrowUp`. Tests assert via `getByTitle`, the suppressed
  modes via `queryByTitle('…') === null`, and "no timestamp" via a regex over the relative-time formats.

### Conversation view (`features/conversations/`, since 11-29-agent-chat)

- `ConversationsPage` (master-detail like `IssuesPage`): `SidebarPanel` 'nontica.sidebar.conversations' + `ConversationList` + `ConversationView key={effective.id}` (keyed so per-conversation state resets on switch). Effective selection = selected non-archived ?? first non-archived. The create `IconButton aria-label="新建对话"` (and the 多选 toggle) live in the header `actions` slot of both `SidebarPanel` and `SidebarCollapsedBar` and are **always rendered** — the 12-03-issue-as-thread R3.1 gate (hidden while the workspace had projects, plus an issue hint) was reverted by 12-03-restore-new-conversation-entry because the user's workflow is a project-bound conversation first, then `create_issue` from inside it; `NewConversationDialog` defaults to `projects[0]` when projects exist (else workspace level).
- **List grouping + selected row** (since `12-12-conversation-list-selected-group`): rows are grouped by project via the pure `features/conversations/conversation-groups.ts` (`groupConversations(rows, projects)` → `{key, title, rows}[]`; order = `useCurrentProjects()` newest-first → a single `未知项目` bucket for ids not in the project list → `工作区` for `project_id === null`; empty groups never appear and rows are never re-sorted inside a group). Group keys are strings (`project:<id>` / `unknown` / `workspace`) and double as the React key, the `aria-controls` id (`conversation-group-<key>`) and the persisted fold identifier. Each group header is a local `GroupHeader` **`<button aria-expanded>`** with a chevron and a live row count; a folded group must **stop rendering** its `<ul>`, which is why `@non/ui` `Disclosure` (native `<details>`) is the wrong tool here — a closed `<details>` keeps its children in the DOM: invisible to a browser, still queryable and clickable by tests and `querySelector`. Folds live in `useCollapsedGroups` under `nontica.conversations.collapsedGroups.<workspaceId>` (device-level preference, written on every toggle; the 活跃 and 已归档 tabs share it because the user folds a *project*; the workspace scope exists because `unknown` / `workspace` keys carry no workspace id and would otherwise leak A's folds into B). Rows carry no project badge any more — the header names the project.
  The highlight follows the **effective** selection: `ConversationsPage` passes `effective?.id` down as `ConversationList.selectedId` (`effective` = stored non-archived selection ?? most recently active conversation, i.e. **not** necessarily the first visual row once rows are grouped). Keep that prop as the single source — reading `selectedConversationId` inside the list silently loses the fallback case (the original bug: right pane open, no row highlighted). A new `selectedId` also **unfolds** the group holding it (an effect keyed on the selection alone, so the user can still fold that group afterwards without it springing back) — otherwise the fallback conversation can sit in a folded group and the highlight is invisible. Highlight is the row `<button>` itself: `aria-current="true"` + kit NavItem colours `bg-accent-soft text-accent` / `text-fg-muted hover:bg-surface-hover hover:text-fg` **plus `shadow-[inset_2px_0_0_var(--accent)]`** for the accent bar (inset shadow, not a border, so the row never shifts size); `data-task-selected` stays as a test anchor only, and `index.css` keeps no `[data-*]` rule. `IssuesPage.SelectCell` uses the same classes. Known limits: an archived row is not selectable (archived rows live in the tab-local REST state, not the store — D8), so 已归档 never shows a highlighted row; and 全选 / `BulkActionBar.total` / the bulk action are computed from the **unfolded** rows only (`ConversationList.selectableRows`: `groups.filter(g => !isCollapsed(g.key)).flatMap(g => g.rows)`) — a folded group is deliberately out of reach for a batch archive (archiving is not undoable, so acting on rows the user cannot see is the wrong trade); rows keep their checkbox state across a fold, they just stop counting and stop being acted on until unfolded again.

- `ConversationView` renders `<ol aria-label="对话消息">` of `StitchedTurn {taskId, status, createdAt, nodeKey, messages, synthesized, streaming, running}` — finished turns from REST replay, the active turn from the store (`useMessages`), both through the shared `TaskTranscriptView` (exported from `MessageStream.tsx`) so round layout / tool pairing / markdown stay identical to the task detail; the queued-turn fallback renders `promptOnlySegment(prompt)` through `RoundSegmentsView`. `useStickToBottom` from `@non/ui` keeps the stream pinned (deps `turns.length` + `lastNodeKey` = live-turn structure identity `${rounds}:${lastActivities}:${result}`); a failed/cancelled turn gets a `conversation-turn-note`.
- **Project-less conversations** (since `11-30-projectless-conversation`): `Conversation.project_id` / `Task.project_id` are `string | null`. `NewConversationDialog` offers a fixed first option「工作区对话（不选项目）」(sentinel `WORKSPACE_LEVEL = '__workspace_level__'`, local to the dialog — `@non/ui` `Select` swallows `''` like `NO_AGENT` / `NO_PROJECT`) and defaults to it when the workspace has **no** project (else to `projects[0]`), so a fresh workspace reaches the create button; submit maps the sentinel to `project_id: null`. Since 12-12 the list has no per-row badge at all: workspace-level rows land in the `工作区` group header (project rows under their project name); `ConversationView` keeps its「工作区对话」header badge. `useProject(null)` already returns null. Issues keep requiring a project (`NewIssueDialog`; `NewTaskDialog` was removed by 12-03-remove-tasks-view).
- `ChatComposer` (from `@non/ui`) handles Enter = send / Shift+Enter = newline / IME; the view only supplies `busy={active !== null}`, `onStop` → `cancelTask(active.id)`, and maps 409 `conversation is busy` to `toast.warning('上一条消息还在处理，请等它结束')` instead of a red error. Since kit 0.8.0 the send/stop control is an icon-only round button (`aria-label` = `labels.send` / `labels.stop`, so `getByRole('button', { name: '发送' })` still works) anchored `absolute bottom-2 right-2` in the `relative` wrapper that also contains the textarea (a sibling of it, not a child — `button.parentElement === textarea.parentElement`, so never query `within(textarea)`), the textarea is `field-sizing-content` (row height assumed = dense `text-sm` 20px), starts at `minRows` (2) and scrolls internally past `maxRows` (5) — pass those props, never try to override `min-h-*` / `max-h-*` through `textareaProps.className` (no tailwind-merge).
- Testing: jsdom lacks `Element.scrollTo` (called by `useStickToBottom`). Since 12-04-issue-detail-chat-layout `test/setup.ts` installs a global no-op (`Object.defineProperty(Element.prototype, 'scrollTo', { writable: true, configurable: true })`, guarded by `typeof … !== 'function'`), so any view rendering a stick-to-bottom scroller works out of the box; per-test `beforeEach` stubs (as this file still has) are harmless and an instance-level `scrollTo = vi.fn()` still overrides for call assertions — but since 12-15-fix-jump-to-bottom it only covers the hook's **automatic** re-stick (layout effect); the 回到底部 click and send write `scrollTop` directly, so those paths need the writable `scrollTop` stub + re-stick call count described in §Message stream; `instanceof ApiError` only works with the class exported by the **mocked** `../../api/client` module.
- **Follow-up suggestion strip** (since `12-01-chat-followup-suggestions`): `features/conversations/FollowupSuggestionsStrip.tsx` renders inside each conversation `<li>` AFTER the transcript, only for `status === 'completed'` turns — never under a failed / cancelled / queued / live turn. States: nothing when the task has no suggestions and is not pending; a skeleton (`aria-busy`, three `animate-pulse` pills matching `size="sm"` height, `sr-only`「正在生成后续提问建议…」) while `followupPending` says so; otherwise muted heading「接下来可以问」+ one `Button variant="secondary" size="sm"` per suggestion, label truncated, wrapped in the kit `Tooltip` whose label is the **full prompt** (the user has never seen the text a click will send — learn-then-commit), `disabled={busy}` (a streaming turn makes every strip inert). Click = the view's ordinary `handleSend(prompt)` path, so the 409 busy toast comes for free. The pending deadline lives in the store (`FOLLOWUP_PENDING_MS = 75_000` > the daemon's 60 s run), seeded by `ConversationView` when the turn it watched streaming completes with the conversation's agent flag on — never persisted server-side, so a reopened conversation shows no stale skeletons. Pills never break the stick-to-bottom: the skeleton occupies the same height the pills replace. The agent switch (「后续提问建议」) lives in `AgentCapabilities.tsx` next to the other two gates, diffed like `extensions_inherit_pi` (sent only when flipped). Regenerate (换一批) is out of the MVP by design; the storage shape (`task.followup_suggestions` JSONB + `_at`) already supports it.

### Workspace & project UI (since 11-29-workspace-project)

- **The project is required; cwd no longer exists as a field.** `NewIssueDialog` (and, until 12-03-remove-tasks-view, `NewTaskDialog`) has a
  `项目` `Select` (sentinel `NO_PROJECT = '__no_project__'` exported from `features/tasks/context-attachments.ts` since 12-03-remove-tasks-view
  for the "nothing picked" value — same reason as `NO_AGENT`: `@non/ui` `Select` swallows `''`). An effect
  keyed on `[open, projectId, projects]` auto-picks `projects[0]` while `projectId === ''`, so the only way to
  reach the「请选择项目」guard is a workspace with **no** project (placeholder「暂无项目」, hint「先在「项目」页创建一个项目」).
  Tests seed a project through `setCurrentWorkspace` + `upsertProject` (or `projects: [project()]` on the
  snapshot) — a dialog test without one never reaches submit.
- **`WorkspaceSwitcher`** (`components/shell/`) is a plain popover list (the kit has no menu): outside click closes
  it via a `pointerdown` listener on `window` scoped to `open`. Create → `createWorkspace` → `upsertWorkspace`
  locally **and** `onSwitch(ws.id)` immediately (the server also broadcasts `ui:workspace`, but "create then
  land in it" must not wait for the frame). Delete goes through `useConfirm` with copy that names the cascade.
  It receives `onSwitch` from `App` (which calls `switchWorkspace(store, id)`) — the component never touches
  the socket itself.
- **`FloatingMenu`** (`components/`, since 12-04-issue-composer-floating-mode-bar) is the reusable
  upward-opening menu the kit lacks (used by the IssueDetail agent chip; do not add Radix
  DropdownMenu for it). Controlled `open` / `onOpenChange`, selection stays with the caller
  (`items[].selected` + `onSelect(value)`), `anchor` is the trigger element rendered as-is —
  `aria-controls` and the focus ref are injected with `cloneElement`, and a `ref` already on the
  anchor is **merged**, not replaced. It renders `role="menu"` + `menuitemradio` (`aria-checked`,
  `IconCheck` slot kept with `invisible`), `absolute bottom-full mb-2` inside a `relative` root —
  no portal, callers mount it in a fixed dock; the menu is at least the anchor's width through the
  one sanctioned inline style (`--floating-menu-anchor-width`, set from
  `getBoundingClientRect().width` on open). Dismiss rules, in this order of precedence:
  **focus moving outside** (`document` `focusin`, WorkspaceSwitcher / Radix DismissableLayer
  precedent — Tab away, or a dialog autofocus-ing into itself) closes **without** refocusing the
  anchor; **Escape** is handled on the **document bubble phase** and only when
  `!event.defaultPrevented`; outside `pointerdown` on `window` closes; any other close refocuses
  the anchor. Why bubble, not capture: Radix `DismissableLayer` (kit `Dialog` / `Select` /
  `Popover`) listens on the **document capture phase** and dismisses when the key is not yet
  prevented, calling `preventDefault()` itself (`react-dismissable-layer` `handleKeyDown`). A
  window-capture listener with `stopPropagation()` — the first draft — made a `useConfirm` dialog
  opened while the menu was open impossible to close with Escape (the key never reached Radix), and
  a window-capture listener with `preventDefault()` was just as bad (Radix saw `defaultPrevented`
  and stood down). Listening on the bubble phase after Radix's capture is the only ordering in
  which the upper layer wins and the menu simply stays out of the way; `IssueDetail.test.tsx` has
  the wiring test (menu open → 打回 → Escape closes the dialog). Never `stopPropagation()` in a
  document/window-level Escape handler. Known limits (deliberate): no autofocus of the first item,
  no arrow-key navigation, `role="combobox"` + `role="menu"` is practical ARIA chosen for
  continuity with the kit `Select` tests — swap for a kit menu widget when one exists.
- **`OnboardingPage`** replaces the whole canvas while `workspacesLoaded && workspaces.length === 0`.
  One input, one button; on success `setCurrentWorkspace` + `getApi().setWorkspaceId` — `App`'s `[workspaceId]`
  effect (pure socket lifecycle, see below) dials the socket through `connectForWorkspace` once a status is
  available. There is deliberately no workspace socket before a selection exists (the socket
  URL carries the id; the server has no implicit workspace, W8), so `showOnboarding` must **not** depend on
  `wsState === 'open'` — it never would be.
- **`App`'s two-effect split (12-01-cold-start-persisted-workspace-init)**: the status effect (keyed on
  `status?.httpUrl`) unconditionally registers `window.nontica.onStatus`, runs the first `getStatus()` +
  `sync`, subscribes `realtimeStore`'s `handleSnapshot`, aligns `getApi().setWorkspaceId` with the persisted
  selection, and registers `onRealtimeRedial`; the selection effect (keyed on `[workspaceId]`) is **pure
  socket lifecycle** (`connectForWorkspace` / close). The split exists because a cold start with a VALID
  persisted id never changes `workspaceId` — when these registrations lived inside the `[workspaceId]`
  effect, that cold start had no socket, no status subscription, and an unaligned HTTP client (every page
  threw `未选择 workspace`). `connectForWorkspace` / `sync` are stable component-scope callbacks reading
  `statusRef` / `clientRef` so both effects share them; the torn-down flag (`closedRef`) lives at component
  scope too, since the client can be created from either effect.
- **Where the first workspace list comes from**: `App.tsx` has a one-shot effect keyed on `status?.httpUrl`
  that calls `getApi().listWorkspaces()` (`GET /api/workspaces`) and `upsertWorkspace`s every row. It is a
  single read per server URL, not polling (D2 holds); afterwards the **global** `ui:workspace` /
  `ui:workspace_deleted` frames on any workspace socket keep the list current. The same effect reconciles a
  stale selection: a persisted `currentWorkspaceId` that is not in the list is cleared
  (`setCurrentWorkspace('')`), and the **same effect** then lands the selection itself: no selection after
  reconcile + a non-empty list → `switchWorkspace(store, list[0].id)` (the first listed workspace; an empty
  list leaves the selection cleared so onboarding takes over). Do not move this back into the store-subscribed
  `handleSnapshot` alone: that subscriber is unregistered while its own `[status?.httpUrl]` effect re-runs, which
  is exactly the window a stale-id clear opens on a cold start — the app then sat on 「选择一个 workspace」
  with no snapshot ever arriving (no socket without a selection; bug 「每次启动都没有默认的工作区」,
  2026-11-30). `handleSnapshot` keeps the same rule as the fallback for rows that arrive later as global
  `ui:workspace` frames, and **both** paths go through `switchWorkspace` — never a bare
  `setCurrentWorkspace` — because the HTTP client's `workspaceId` must flip with the store (pages call
  `getApi()` right after the first snapshot; a stale client throws `未选择 workspace`). The effect runs twice on
  a cold start
  (`status` is `null` on the first render, so `httpUrl` is `undefined` then real) — tests assert "every
  call hits the list route", not an exact call count. `App.test.tsx` stubs `globalThis.fetch` in
  `beforeEach` for this; tests that want onboarding must `realtime.reset()` (the default `seedWorkspace()`
  leaves a row in the store, which suppresses onboarding even after `setCurrentWorkspace('')`).
- **The project create / edit form is `ProjectForm`** (`features/projects/`, since 12-10-projects-master-detail; the dialog-era
  name `ProjectDialog` is gone) — see §Projects master-detail for the embedded-form rules. `root_path` is free text with an absolute-path
  hint; existence is **not** checked on the client or the server (W6) — the daemon fails the task with
  `project root_path does not exist on this runtime` if the directory is missing. The agent name lookup for
  `default_agent_id` is `defaultAgentLabel` (`project-list.ts`): unset →「工作区 agent」, a deleted agent leaves
  `default_agent_id` NULL server-side (clear-on-delete) and the agent-less window shows `—`.
- Copy: 「创建你的第一个 workspace」「请填写 workspace 名称」「请选择项目」「先在「项目」页创建一个项目」.

### Agent ⇄ project binding in the UI (since 12-08-agent-project-binding)

- `Agent.project_id?: string | null` mirrors `agentResponse.ProjectID` (`*string`, `omitempty` — the key is **absent** when unbound, never `""`). Read it as `agent.project_id ?? ''`. Binding is **information, not a permission**: no agent selector filters by project; issues / project defaults keep listing every agent (PRD D5).
- `AgentForm` owns a「所属项目」`Select` with its own sentinel `NO_PROJECT = '__none__'` (same reason as `NO_AGENT`: the kit swallows `''`). `''` is the wire value for "unbind" and goes through `diffAgentForm` **only when it changed** — an untouched unbound agent must not send `project_id: ''` on edit (create does send it; the server treats `""` as unbound). The field is `disabled` for `agent.system_key` (the workspace agent is never bound; the server would 400 `the workspace agent cannot be bound to a project`). The Agents list row's second line shows the project via `projectLabel` (`agent-list.ts`): project name when bound, `—` in the window where the project was deleted but the `ui:agent` replay has not landed, 「工作区级」when unbound — no badge (the「工作区」badge stays reserved for Nino).
- `NewConversationDialog` derives the project from the picked agent (D3): picking an agent with `project_id` sets the project Select to that project and the hint reads「已由 agent「X」带出…」; picking Nino / an unbound agent **restores** the user's own choice. That choice lives in `manualProjectId` (set by the project Select's `onValueChange`, distinct from `projectId`): restoring `manualProjectId || projects[0]?.id || WORKSPACE_LEVEL` is what makes「pick a bound agent, change my mind, switch back」land on what the user had, not on the agent's project. Reset it on successful submit next to `setAgentId('')` — the page stays mounted, so stale state would otherwise leak into the next「新建对话」. The project Select stays editable while an agent is bound: the server rejects a mismatch with 400 `agent belongs to another project`, surfaced verbatim by the existing `toast.error(err.message)`. Submit always sends `project_id` explicitly (`null` = workspace-level) plus `agent_id`; the server-side auto-derive (`{agent_id}` alone) exists for the CLI / tools, not for the desktop. The test for「switch back restores my pick」needs **three distinct projects** (default ≠ manual ≠ agent's) — with two, the assertion passes with the restore logic deleted.
- Deleting a project unbinds its agents server-side (`ON DELETE SET NULL`) and the server re-broadcasts each affected agent as `ui:agent` **before** `ui:project_deleted`; the store needs no special case — never clear `agent.project_id` in the `project_deleted` branch (two sources of truth would drift).

### System agents in the UI (since 11-29-workspace-default-agent)

- `Agent.system_key` (optional; `'nino'` = the workspace agent) is the only marker — never the name (an
  upgraded install may still call it `default`). `sortAgents` (`agent-list.ts`) pins system agents to the
  top (then `name.localeCompare`); the list row and the form header show the「工作区」`Badge`, and the
  form renders no delete button for them (the page passes `onDelete`, the form gates it on
  `!isWorkspaceAgent`). `AgentForm` disables the name `Input` for them (hint「工作区 agent 不可改名」)
  — the server also rejects a rename with 400.
- `NewIssueDialog` (and, until 12-03-remove-tasks-view, `NewTaskDialog`) auto-selects the workspace agent when it appears in the store, **including
  when the snapshot / `ui:agent` frame lands after the dialog opened**: an effect keyed on
  `[open, agentId, nino]` sets the id while `agentId === ''`. An `agentTouchedRef` (set by the user's own
  `onValueChange`, reset when the dialog closes) makes the auto-selection stand down once the user picked
  anything (including 不指定), so a later store bump never yanks the choice back. Auto-select writes `agentId`
  directly, not through `handleAgentChange`, so it cannot clear a model the user already chose.
- Copy: the Agent field hint is「留空则交给工作区 agent（Nino）」; the issue composer's inherit option
  falls back to Nino's name when the issue has no `default_agent_id`.
- Status transitions are server-derived. The UI only offers the human transitions
  (`in_review → done | open`, `done → open`, `in_progress → open`), generated from
  `issueActions(status)` in `issue-status.ts` so the buttons and the confirm copy never drift.
  **Since 12-03-issue-as-thread a follow-up run is a comment**, and the buttons render in the
  header, right after the status badge (12-04-issue-detail-chat-layout, 方案 B chat-first): a
  `Button size="sm"` per `issueActions(status)` (`open` → none), the header row 1 right side
  holds the 自动推进 `Switch` (label text + `aria-label`) and the close `IconButton`. There is
  **no** action strip above the composer any more.
  `IssueDetail` is a two-column layout under that header. Header = three rows: status +
  transition buttons / `h2` title / a `data-testid="issue-meta"` chip line (`agent · project ·
  cwd`, values only — no `<dl>` labels — `flex-wrap`, `text-xs text-fg-muted`) ending in a kit
  `Disclosure summary="详情" className="ml-auto" defaultOpen={false}` (`className` lands on the
  `<details>`) that folds the description `Markdown` (「（无）」 when blank) and the context file
  list (`IconFileText` + `InlineCode` + `formatBytes`); expanding it pushes the timeline down,
  accepted. Left column = `CommentTimeline` (member / agent / system / status_change rows, see
  state-management § Issue comment timeline) inside the stick-to-bottom scroller (see §Message
  stream for the deps rule) + composer (`createComment`, Enter to send). **Since
  12-04-issue-composer-floating-mode-bar the send mode is a floating bar, not a toolbar under the
  composer** (Multica `ComposerDock` + `InboxBar` shape): the scroller gets `pb-14` (56px, more than
  the bar's 40px line + 12px offset) and a sibling `div data-testid="issue-composer-dock"
  pointer-events-none absolute inset-x-0 bottom-3 z-20 flex min-h-10 items-center justify-center`
  holds [width-capped wrapper `pointer-events-auto flex min-w-0 max-w-[calc(100%-7rem)]
  justify-center` → `div role="toolbar" aria-label="发送模式" data-testid="issue-composer-toolbar"
  animate-nontica-fade-up … shadow-lg motion-reduce:animate-none`] and, at the right edge
  (`absolute right-3 top-1/2 -translate-y-1/2`, a positioning wrapper around the animated button so
  the keyframes' `transform` does not fight `-translate-y-1/2`), the 回到底部 button — it moved
  out of the scroller's own centre. The bar holds: the **Agent chip** (`button role="combobox"
  aria-label="Agent" aria-haspopup="menu" aria-expanded data-testid="issue-agent-chip"`; inherit
  state reads 「继承 issue · <name>」, `default_agent_id` → latest run's agent → 调度器选择, never
  inherit silently from the *previous* issue; opens a `FloatingMenu` **upward** whose first item is
  `NO_AGENT` 「继承 issue（…）」 with the description 「由 issue 的默认 agent / 调度器决定」, then one
  `menuitemradio` per agent), the **仅记录 chip** (`button aria-pressed data-testid="issue-notify-only"`,
  text 「仅记录」, toggle — not the kit `Checkbox` any more — for `notify:false`) and a two-state
  hint (`data-testid="issue-note-hint"`, `min-w-0 truncate`): `/note` prefix → 「将以 /note 发送：只记录不触发 run」,
  仅记录 → 「仅记录模式：发送后不触发 run」, **else nothing** — the 「Enter 发送 · Shift+Enter 换行」
  hint is gone from both `IssueDetail` and `ConversationView`; `ChatComposer`'s `hint` prop is unused
  everywhere (the kit omits the row when it is empty). Chips are `inline-flex h-6 shrink-0
  whitespace-nowrap rounded-md border px-2 text-xs font-medium`; muted = transparent border +
  `text-fg-muted` + `hover:bg-surface-hover` + `aria-expanded:bg-surface-hover`, active =
  `border-accent/30 bg-accent-soft text-fg`. The agent
  `run_result` row in `CommentTimeline` is borderless left-aligned `max-w-[85%]` Markdown like
  ConversationView, not a card. Right column = a 「Runs」 sidebar of `RunBlock compact` rows with
  cancel (unchanged). `POST /api/issues/:id/runs` is gone from the client (`createIssueRun`
  deleted); the server answers 404.
