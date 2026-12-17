# State Management (desktop/renderer)

> One external store, fed only by WebSocket events. HTTP is for writes. There is no polling anywhere (decision D2), and no React state library.

## The one store: `RealtimeStore` (`store/realtime.ts`)

- Maps: `tasks`, `runtimes`, `agents`, `issues`, `projects`, `workspaces`, plus `messagesByTask`; plus a `wsState: 'connecting' | 'open' | 'reconnecting'` and `currentWorkspaceId: string | null` (since 11-29-workspace-project).
- Consumers use `useSyncExternalStore(store.subscribe, store.getSnapshot)` through the hooks in `store/hooks.ts` — never `useState` for server data.
- **Never read a store field with a bare getter during render** (`realtimeStore.getSelectedIssueId()`, `getLogOpen()`, …). A direct getter is a one-time read: the component captures the first-render value and never re-renders when the field changes, even though the store notified its subscribers. Every field a component renders must come from a `use*` hook in `store/hooks.ts` (`useSelectedIssueId`, `useLogOpen`, `useWsState`, …); bare getters are fine only inside event handlers / effects, where a one-time read is what you want. This bug shipped as "clicking a task row does nothing" (2026-11-27) — `selectTask()` worked, nothing was listening.
- **Selector results are cached by revision**: the store bumps an internal `rev` on every change and memoises selector output in a `Map<string, {rev, value}>`, so `getTasks()` returns the *same array reference* until the data actually changes. Consequences:
  - A new hook must select through the store's cached getters (`getTasks`, `getRuntimes`, …), not build a fresh array/`filter` inline, or every store change re-renders the consumer.
  - `Map`s are replaced (not mutated) on change so reference equality is meaningful.

## Event → store mapping (`ui:*` frames, `shared/protocol.ts`)

| Frame | Store method | Semantics |
|---|---|---|
| `ui:snapshot` | `applySnapshot({workspace_id, tasks, active_turns?, runtimes, agents, issues, projects})` | **Replaces** the `tasks` / `runtimes` / `agents` / `issues` maps (reconciliation). Always the first frame after connect; it does **not** clear `messagesByTask`. `issues` is optional on the payload (older servers omit it → empty map). **A frame whose `workspace_id` is not the current selection is dropped whole** (the stale packet from around a switch). `projects` is reconciled *per workspace*: rows of the snapshot's workspace are replaced, other workspaces' rows are kept (the map is cross-workspace — see §Workspaces below) |
| `ui:task` | `upsertTask(task)` | by `id`; the payload is the complete row, no client-side diffing |
| `ui:runtime` | `upsertRuntime(rt)` | by `id` |
| `ui:agent` | `upsertAgent(agent)` | by `id` |
| `ui:agent_deleted` | `removeAgent(id)` | deletion is always an explicit frame; also clears `selectedAgentId` if it pointed at the deleted row (since 12-09-agents-master-detail) |
| `ui:issue` | `upsertIssue(issue)` | by `id`; fired on create / field update / **derived status change** |
| `ui:issue_deleted` | `removeIssue(id)` | also clears `selectedIssueId` if it pointed at the deleted row |
| `ui:comment` | `upsertComment(issueId, comment)` (since 12-03-issue-as-thread) | `{workspace_id, issue_id, comment}`; dropped when `workspace_id` ≠ current; merged by `id` into `commentsByIssue` (new row wins), sorted `created_at, id`; bumps rev `comments` |
| `ui:messages` | `appendMessages(taskId, msgs)` | merge by `seq`, sorted ascending; a later frame with the same `seq` overwrites (idempotent replay) |

| `ui:workspace` / `ui:workspace_deleted` | `upsertWorkspace(ws)` / `removeWorkspace(id)` | **global** frames (arrive on every workspace socket): the workspace list is cross-workspace metadata the switcher needs. `removeWorkspace` also drops that workspace's projects. Deleting the *current* workspace is handled in `realtime/ws.ts` `handleFrame`: `switchWorkspace(store, '')` clears the persisted selection so the app re-enters onboarding |
| `ui:project` / `ui:project_deleted` | `upsertProject(p)` / `removeProject(id)` | **global** frames. The page / selector re-resolves on the next render when the selected project disappears; `removeProject` also clears `selectedProjectId` if it pointed at the deleted row (since 12-10-projects-master-detail) |

### Workspaces (since 11-29-workspace-project)

- `currentWorkspaceId` is **client-held state** persisted in `localStorage['nontica.workspace_id']`; the server never picks a workspace implicitly (PRD W7/W8). `setCurrentWorkspace(id)` writes the storage, replaces `tasks` / `messagesByTask` / `agents` / `issues` / `selectedIssueId` / `selectedAgentId` / `selectedProjectId` with empty values and **keeps** `projects` (other workspaces' rows) but clears `runtimes` until the new snapshot. Scope the Agent, conversation and Issue pages by workspace key so late form responses cannot write into a different workspace. `''` normalises to `null` (the deleted-workspace path back into onboarding).
- **Persistence is scoped per server** (since 12-01 remote-mode fix): a workspace id is only meaningful on the server that issued it, so every write lands under both the bare key (the「last server」slot, kept for upgrade compatibility) **and** `nontica.workspace_id:<status.httpUrl>`. `App.tsx`'s status effect calls `realtimeStore.setServerScope(s.httpUrl)` on every status; a **changed** scope resets the in-memory rows, re-reads the selection from that server's slot, closes the live client (its workspace-scoped URL is stale) and flips `workspacesLoaded` back so the list effect refetches and reconciles. The bug this fixes: switching local → remote hot replayed the local server's id against the remote socket (404 → reconnect loop → 「无法连接」). `setServerScope` is idempotent; the harness must push a **new** status object (React bails on the same reference) and make `getStatus` answer with the new server too.
- **The list effect retries** (`App.tsx`, deps `[status?.httpUrl, listRetryTick, workspacesLoaded]`): a failed `listWorkspaces()` leaves `workspacesLoaded=false` and the effect re-runs on every socket state change (`listRetryTick`), so one aborted fetch (StrictMode double-invoke, a deploy recreating the container, a transient network error) no longer strands the app with an unreconciled persisted id forever. Only `workspacesLoaded === true` stops it.
- The app has **one `RealtimeClient` per workspace selection** (`App.tsx`): the socket URL is `wsUrlFor(status.wsUrl, workspaceId)` → `/api/workspaces/{id}/ws`. The selection effect (keyed on `[workspaceId]`, pure socket lifecycle since 12-01-cold-start-persisted-workspace-init) closes the client when the target URL differs (`workspaceWsUrl`) and reconnects; no selection → no socket (onboarding). `switchWorkspace(store, id)` (`realtime/ws.ts`) is the one entry point the switcher / onboarding call: it updates the store **and** `getApi().setWorkspaceId(id)` so every subsequent HTTP write is already prefixed (with the same id it does not bump the store, but the HTTP client still lands on the selection). On a cold start with a persisted id the status effect (keyed on `status?.httpUrl`) aligns `getApi().setWorkspaceId` with the selection itself — no `switchWorkspace` has run yet, and an unaligned singleton makes every page throw `未选择 workspace`.
- `getCurrentWorkspace` is cached against **both** the `currentWorkspace` and `workspaces` revisions: on a persisted-id cold start its startup lookup returns `null` before any row exists, and the list effect's `upsertWorkspace` must invalidate that null or the switcher never shows the selection.
- First snapshot with no persisted selection → `handleSnapshot` picks `workspaces[0]` (`App.tsx`); `showOnboarding = wsState === 'open' && workspaces.length === 0`.
- Hooks: `useWorkspaces`, `useCurrentWorkspace`, `useCurrentWorkspaceId`, `useCurrentProjects` (filtered by `workspace_id === currentWorkspaceId`, cached getter), `useProject(id)`.

Pure helpers (unit-tested in `store/realtime.test.ts`):

- `sortTasks` — active (`dispatched` / `running` / cancel-requested) first, then `created_at` descending.
- `sortIssues` — not closed first (`open` / `in_progress`), then `in_review`, then `done`; inside a group `updated_at` descending. The Issues list filter (`issue-status.ts` `matchIssueFilter`) is applied on top of this order.
- `mergeMessages(existing, incoming)` — dedup by `seq`, keep the incoming copy on collision, stable order.
- `lastSeq(taskId)` returns the last contiguous sequence starting at 1. For [1, 3], send `after_seq: 1`. Using 3 would permanently skip row 2. Merge replayed and live rows by sequence.

### Issues: what the store holds vs. what is fetched on demand (since 11-28-issue-layer)

The store keeps only the `issue` rows (`issues` Map) and `selectedIssueId`. The **run list of an
issue is not in the store**: `IssueDetail` fetches `GET /api/issues/:id` (which embeds `runs`)
and refetches whenever `useTasksRevision()` changes — i.e. on every `ui:task` / snapshot. That
keeps the WS payload small (the task frames already stream in) while the detail pane stays
current. Guard: a response for an issue the user has already left is dropped, never `setRuns`.
`openIssue(id)` = switch `view` to `'issues'` **and** select — the store-level cross-reference entry
point (no desktop caller since the TaskDetail → issue link went away with 12-03-remove-tasks-view; kept
because it is the one way a future run → issue link should land on the right row).

**Issue statuses & sorting (since 12-04-row-hover-archive-cancel-button):** the `IssueStatus` union in `shared/protocol.ts` mirrors the Go wire values — five since `cancelled` landed. Two `Record<IssueStatus, …>` exhaustiveness points fail compilation when the union grows, and that is the designed gate: `features/issues/issue-status.ts` (`STATUS_VIEW` label/dot/badge + `IssueFilter` tab + `matchIssueFilter` + `issueActions`, all extended together) and `store/realtime.ts` `ISSUE_RANK` (`cancelled: 3`, sinks below `done`). Status PATCHes from row actions never write the store optimistically — the server's `ui:issue` frame is the only writer, same rule as `ToggleRow`. `IssueDetail` header actions derive from `issueActions`, so `cancelled → 重新打开` appears there with zero extra code — keep it that way and never hand-roll status-specific buttons in the detail pane.

### Issue comment timeline (since 12-03-issue-as-thread)

An issue is a topic: members, agents and the system write one timeline (`issue_comment`), and a member
comment **is** the run trigger (`POST …/issues/:id/comments` → `dispatch` `queued|steered|coalesced|none`).
The store owns `commentsByIssue: Map<issueId, Comment[]>` — **not in the snapshot** (fetched per issue, like
transcripts), cleared wherever workspace-scoped maps are cleared (`setCurrentWorkspace`, `removeProject`
cascade, `reset`) but **surviving `applySnapshot`**. `mergeComments` is the single merge rule (id dedupe,
new row wins, `sortComments` = `created_at` asc then `id`): `upsertComment` (the `ui:comment` frame) and
`setIssueComments` (the `GET …/issues/:id` response, which embeds `comments[]`) both go through it, so the
"REST response lands after a live frame" race cannot drop the frame — the response is **merged into**, never
replaced over, the map (the first version's `replace` lost a frame that arrived between request and
response). There is no pending-frame queue for comments, unlike `messagesByTask`: the merge covers the same
window. `getIssueComments(issueId)` is a cached selector (rev `comments`, `EMPTY_COMMENTS` for an unknown id
so `useSyncExternalStore` keeps a stable reference); `useIssueComments(issueId)` wraps it. `IssueDetail`
refetches the issue on every `useTasksRevision()` change (runs move) with a latest-wins guard and drops
responses for an issue the user already left; after a successful `createComment` it **optimistically**
`upsertComment`s the returned row so the timeline shows it at once (the server's own `ui:comment` frame is
then deduped by id). `/note …` is sent verbatim (the server strips the prefix and implies `notify:false`);
the floating send-mode bar's 「仅记录」 chip (`<button aria-pressed data-testid="issue-notify-only">`, since 12-04-issue-composer-floating-mode-bar; a kit `Checkbox` before that, a native `<input type=checkbox>` before 12-04-issue-detail-chat-layout) sends `notify:false`.

- `CommentTimeline.tsx` renders the four row kinds (`member` bubble + dispatch receipt; `agent` = Markdown +
  link to its run; `system` = `run_error` / `run_cancelled` as a pre block; `status_change` as a centred
  divider). `runsForComment(comment, runs, comments)` (third arg = the whole timeline, to pick the earliest comment referencing a coalesced run) hangs the run whose `trigger_comment_id` is the comment **and**
  the run that lists it in `coalesced_comment_ids` (only under the earliest comment that references that run,
  so a coalesced run renders once); a `steered` comment shows only its receipt.
- `RunBlock.tsx` (status badge via `taskStatusView`, duration from `started_at ?? dispatched_at`, failure
  reason, expandable transcript, cancel for an active run; `compact` for the 「Runs」 sidebar) expands the
  transcript **without changing the app's selected task**, so it subscribes through the module-level channel
  `requestTaskSubscribe(taskId)` / `onTaskSubscribe` in `realtime/ws.ts` — the same shape as
  `requestRealtimeRedial`: `connectRealtime` registers the live client (`client.subscribe(taskId,
  store.lastSeq(taskId))`), the subscriber unsubscribes on cleanup, and a reconnect re-subscribes
  automatically in the snapshot branch.

### Conversations (since 11-29-agent-chat)

- Store holds `conversations: Map<id, Conversation>` (current workspace only — `upsertConversation` drops a frame whose `workspace_id` differs) and `selectedConversationId`. `getConversations()` sorts by `updated_at` desc; `getActiveConversationTurn(convId)` finds the first task with `conversation_id === convId` in `queued|dispatched|running` (cache key `conversation-turn:<id>`, kind `tasks`) — the "busy" state is **derived from the task map**, never stored.
- **The「新建对话」entry is always available** (since 12-03-restore-new-conversation-entry, which reverted the R3.1 gate of 12-03-issue-as-thread): `ConversationsPage` renders the create `IconButton aria-label="新建对话"` in both `SidebarPanel.actions` and `SidebarCollapsedBar.actions` regardless of how many projects the workspace has, and shows no issue hint — the user's workflow is a project-bound conversation first, then `create_issue` from inside it. `NewConversationDialog` defaults the project field to `projects[0]` when the workspace has projects, else to the workspace level, so the restored entry lands on a project conversation by default.
- Conversation list rows are **not in `ui:snapshot`**. The separate optional `active_turns` array restores queued, dispatched and running tasks into the task map. Historical messages and attachment metadata come from the selected conversation’s REST replay. `ConversationsPage` loads `GET …/conversations` on workspace change and after each snapshot. Capture the rows before loading. Keep newer live changes when the list arrives, clear a previously known selection missing from the response after an offline archive, and preserve a pending new selection until its row arrives. Archiving = `removeConversationFromList` → `archived: true`, the row stays (replay still works) **but the selection pointing at it is cleared** (since 12-02-archive-bulk; it used to be kept so `ConversationView` could show「对话已归档」— that read-only state is now only the CLI-archive defence path, reached when the user opens a conversation the CLI archived meanwhile). The frame routing lives in `realtime/ws.ts` `EventUIConversation`: `frame.conversation.archived ? store.removeConversationFromList(frame.conversation) : store.upsertConversation(conversation)` — a restore frame carries `archived: false` and therefore upserts like any other update.
- `setCurrentWorkspace` clears conversations + selection together with the other workspace-scoped maps.
- Replay is REST (`conversationMessages(id, after?)`), not WS, and **tail-first** (since 11-30-fix-conversation-replay-truncation): the server answers with the LATEST window up to 5000 rows; when `truncated=true` the view offers 「加载更早消息」 at the top and pages strictly older-wards with `after=next_after` until `truncated=false`. `ConversationView` stitches the merged replay turns with the **live** turn (`useMessages(activeId)`, the same WS-replayed source every task detail uses — see §Reconnect) and re-fetches replay when the conversation, active turn or snapshot revision changes (`[conversation.id, activeId, snapshotRevision]`), so a finished turn's final text comes from the server, not from the streaming buffer. The refetch **merges** into the loaded turns (`features/conversations/replay-pages.ts` `mergeTasks`/`mergeMessages`: by `task_id` in front, dedup by `seq`) instead of replacing them — already-paged older history and the pagination cursor survive a refetch; only the pagination loop itself clears the cursor when a page answers `truncated=false`. A failed page keeps everything as it was (toast, retry with the same cursor; pages never overlap).
- **Row-less turns stay visible** (since 12-01): the replay carries a turn that ended before its first transcript row (`messages: []` plus `prompt` / `failure_reason` / `error` — a missing `project.root_path` fails the task before pi starts). `ConversationView`'s `turns` builder used to `continue` on `messages.length === 0`, which made a failed send vanish and the view fall back to「发一条消息开始对话」; now a `failed` / `cancelled` row-less turn is pushed with `synthesized = promptOnlySegment(prompt)` and the note line shows `error` (`data-testid="conversation-turn-note"` / `conversation-turn-error`); a **completed** row-less turn is still skipped (nothing to show). `mergeTasks` must spread the newer turn and merge only `messages`, or `prompt` / `error` are lost whenever the same turn arrives in two pages.


- **Follow-up suggestion pills** (since `12-01-chat-followup-suggestions`): the store owns two more per-task maps — `followupSuggestions: Map<taskId, FollowupSuggestion[]>` (live source, filled by the `ui:followup_suggestions` frame via `setFollowupSuggestions(taskId, list)` and seeded from replay rows by `seedFollowupSuggestions(turns)`, which writes ONLY ids absent from the map so a live event is never overwritten) and `followupPending: Map<taskId, deadlineMs>` (`markFollowupPending`/`clearFollowupPending`; the deadline is ABSOLUTE epoch ms, so a remount never restarts the wait — Multica's MUL-5149 lesson). `setFollowupSuggestions` also clears that task's pending entry: the frame (even an empty `[]` = generated, nothing suggested) resolves the skeleton. Maps are copy-on-write and cleared wherever `messagesByTask` is cleared for workspace-scoped data (`setCurrentWorkspace`, `removeProject` cascade, `removeWorkspace` current-workspace path, `reset`) but **survive `applySnapshot`** like transcripts. `useFollowupSuggestions(taskId)` returns `{suggestions, pending}` through cached per-task selectors (`followup:<taskId>` / `followup-pending:<taskId>`, rev kind `followup`); `pending` re-renders exactly at the deadline via a `setTimeout` on `deadline - Date.now()`, driven by the pure helper `isFollowupPending(deadline, now)`.

### Context-window samples: derived decoration, REST first paint + frames (since 12-13-context-usage-ring)

- 「上下文已用 %」按会话采样。Pi 使用 `get_session_stats.data.contextUsage`，Codex 使用 `thread/tokenUsage/updated` 中的 `last` 和模型窗口。server 落库后广播 `ui:context_usage`，手动重开会话时写入并广播空样本。渲染层单独一张 `contextUsage: Map<key, ContextUsageSample>`，键由两个 helper 生成：`conversationUsageKey(id)`（一个对话一个会话）、`issueUsageKey(issueId, agentId)`（issue 的会话按 agent 分）。
- **两个来源合并进同一张 map**，组件不写 fallback 逻辑：REST 首屏（`Conversation.context_usage` 在 `upsertConversation` / `setConversations` 里折进 map；`IssueDetail` 的 `GET /issues/{id}` 走 `setIssueContextUsage`）与帧（`upsertContextUsageFrame`）。`useConversationContextUsage(id)` / `useIssueContextUsage(issueId, agentId)` 只读这张 map，返回存储对象本身（引用稳定，选择器安全）。
- **`sampled_at` 按数据库微秒精度去旧、`null` 覆盖**（手动重开后须接受同毫秒内较新的空采样，晚到的前一代样本不能复活）：更旧（或同 stamp）的样本丢弃；`tokens: null`（pi 刚压缩完、还没有新一轮 assistant）**仍然覆盖**旧值——保留旧数字等于显示一个已经不存在的上下文尺寸，UI 必须退回占位 `–`。这条与「幂等 upsert」相反，别照 task 的 upsert 习惯写。
- 相邻规则：workspace switch / `reset` 清空这张 map（workspace 作用域）；`ui:context_usage` 帧在 `realtime/ws.ts` 里先做 shape guard 再做 workspace guard（与 `ui:comment` 同规则），畸形帧不写不抛；`ui:snapshot` **不含**采样（首屏走 REST，重连最多等到下一次采样帧）。

### Command catalog: daemon-probed, REST first paint + frames (since 12-13-composer-slash-commands)

- 「输入框里能补全哪些 pi 命令」不是任务数据：prompt template / skill / 扩展命令的目录只存在于 **daemon 机器**上，由 daemon 起短命 pi 跑 `get_commands` 得到，server 缓存并广播。渲染层单独一张
  `commandsByKey: Map<key, CommandCatalog>`，`CommandCatalog = { commands, fetchedAt, runtimeId, piVersion, loading }`。
- **键复用 context usage 的两个 helper**：`conversationUsageKey(id)`（一个对话 = 一个 pi 会话）与 `issueUsageKey(issueId, agentId)`（issue 的会话按 agent 分）。不要另造键函数——两张表按同一个会话分组是设计前提（一个会话只有一条命令目录）。
- **两个来源合并进同一张 map**，组件不写 fallback 逻辑：REST 首屏（`features/composer/command-requests.ts` 的 `loadCommandCatalog` → `GET /commands`，`null` / 404 什么都不写）与帧（`realtime/ws.ts` 的 `EventUICommands` → `setCommandCatalog`）。`useCommandCatalog(key)` 只读这张 map。
- **`fetched_at` 去旧，相等仍覆盖**（`setCommandCatalog`）：迟到的 REST 响应不能盖掉更新的帧；同一秒的两次探测覆盖无成本。这与 `upsertContextUsage` 的「同 stamp 也丢」不同，别照抄那边。写入即 `loading: false`。
- **`loading` 不在服务端数据里**：它由模块级 `features/composer/command-requests.ts` 驱动（`requestCommands` 发起 `POST /commands/refresh` 前 `setCommandLoading(key, true)`，帧到达或 15 s 回落时置 false），和 5 分钟节流表、待用目录一起放在模块里，**不进 store**（它们不是服务端数据，也不该跨 workspace 存活）。`setCommandLoading` 在未知键上会建一条 `fetchedAt: ''` 的占位记录——`fetchedAt === ''` 就是「探测过但还没有结果」，菜单靠它区分「正在读取」与「未能读取 pi 命令」。这是本表唯一的口径约定，读写两端都要按它来。
- **帧的 guard 顺序**与 `ui:context_usage` / `ui:comment` 一致：先 shape guard（`workspace_id` / `agent_id` / `runtime_id` / `cwd` / `fetched_at` 为字符串、`commands` 是数组且每项有字符串 `name/path/source/scope/origin`，不合格直接 return 不抛），再 workspace guard；然后按 `(agent_id, project_id ?? null)` 展开成**所有匹配的对话键**（遍历 store 的 `conversations`）**加上所有 `(issue.id, 帧里的 agent_id)` 键**（遍历 `issues`）。`commands: []` 是一次合法结果（机器上确实没有自定义命令），必须落地，否则菜单会卡在「正在读取」。
- **帧先于列表到达**是常见竞态（列表是 REST 拉的）：`ws.ts` 同时把目录记进模块级 `pendingCatalog`（键 `agentId:projectId`），`loadCommandCatalog` 在 store 没命中时先取用它。**不要为此在 store 里加字段**。
- **模块级状态随 workspace 一起清**：store 的 `setCurrentWorkspace` 只能清自己持有的 `commandsByKey`，所以节流表 / 15 s 回落定时器 / `pendingCatalog` 由 `realtime/ws.ts` 的 `switchWorkspace`（唯一切换入口）调 `clearCommandRequests()` 配对清掉。不清的后果是实测过的：切走后一个在途的回落定时器会在新 workspace 的 store 里凭空写一条 `loading` 占位，切回来 5 分钟内的探测被旧节流记录压掉。store **不能**反过来 import `features/composer`（它已经 import 了 store，会成环），所以这条边的 owner 是 `switchWorkspace`，wiring 用例在 `realtime/ws.test.ts`。
- 清空与存活：workspace switch（`setCurrentWorkspace`）、`reset`、以及项目 / workspace 级联删除（`removeProject` / `removeWorkspace` 走 `dropSessionKeys`，与 context usage 共用一份键删除逻辑）都清这张 map；**`applySnapshot` 不清**（`ui:snapshot` 不含目录，重连不许把已读到的目录抹掉）。Archived 的对话 / issue 行不清目录（行还在，回到列表立刻可用）。

### Archived rows: lazy REST, never in the store's active maps (since 12-02-archive-bulk)

- **Server contract**: `ui:snapshot` carries active tasks only (`ListTasks` with `Archived=false`), `GET /tasks?archived=1` and `GET /conversations?archived=1` return the archived rows (`archived_at DESC`, cap 200 on the desktop). Archive = `DELETE …/{id}`, restore = `POST …/{id}/restore`; both re-broadcast the full row (`ui:task` / `ui:conversation`) with `archived: true|false`.
- **Archive frames remove tasks and retain flagged conversation rows.** `realtime/ws.ts` routes each upsert frame by its `archived` flag: task → `archived ? store.removeTaskFromList(id) : store.upsertTask(task)`; conversation → `archived ? store.removeConversationFromList(c) : store.upsertConversation(c)`. `removeTaskFromList` deletes the id from `tasks` (there is no task selection to clear since 12-03-remove-tasks-view; the D8 auto-close now only applies to conversations); `removeConversationFromList` keeps the row flagged `archived: true` even before the initial list arrives, preventing a stale response from restoring it, and clears a matching `selectedConversationId`. A different selection is left alone — the page needs no extra code after a bulk archive because the frames clear selection row by row. `applySnapshot` stays a wholesale replace: the server already excludes archived tasks, so the invariant "`tasks` map = active rows" holds after every snapshot.
- **The archived tab loads its own REST list.** `ConversationsPage`'s 已归档 Tab (`useArchivedConversations`) fetches over REST into `useState` with the usual async-effect cancel guard, refetching on `[workspaceId, snapshotRevision, conversationsRevision]` (since 12-06-archived-conversations-refresh; before that only `snapshotRevision` was a dep, and because `ui:snapshot` is sent once per WS connection the Tab showed the list from mount time — archive a few rows, switch to 已归档, see an empty state). `conversationsRevision` comes from `useConversationsRevision()` (`store/hooks.ts`, backed by `realtimeStore.getConversationsRevision`) and bumps on every `ui:conversation` frame and every `setConversations` — archive, restore, rename and the end-of-turn touch all trigger a refetch, which is accepted (one `GET …/conversations?archived=1` per frame). Refetch semantics: **the rows are keyed to the workspace** (`{ workspaceId, rows, loaded }`); the first load per workspace shows 「正在加载…」, a refetch inside the same workspace swaps the rows in place (no spinner, no empty-state flash), a failed refetch keeps the current rows and only toasts, a failed first load falls back to the empty state, and a workspace switch returns `[]` + `loading` until the new workspace's rows arrive (the list component is not remounted on switch, so `useState` alone would keep the previous workspace's rows — with 「恢复对话」 buttons that would 404). This is the one sanctioned exception to "server data lives in the store": the rows are not in the snapshot and the store has no archive maps, so a Tab-local REST page is the smallest mechanism. Keep archived tasks out of the task map — `getTasks()` feeds the sidebar counts and `getActiveConversationTurn`, and an archived row there would resurrect the pre-013 "ghost row" problem.
- **No optimistic writes.** The bulk action (`Promise.allSettled` over the single-row routes) only toasts a summary and exits multi-select mode; the rows disappear / reappear because the server pushes one frame per row. A failed row (409 running, 404 already restored) is counted as 跳过, never retried automatically.
- Tests: `store/realtime.test.ts` covers both frame branches (archived frame removes the row and bumps the `tasks` revision — `IssueDetail` reloads its runs from `getIssue(id)` via `useTasksRevision()`; unarchived frame still upserts) and the store methods directly, including that `upsertConversation` / `removeConversationFromList` / `setConversations` each bump the `conversations` revision (the archived Tab's refetch signal). `features/conversations/ConversationList.test.tsx` covers the Tab's refetch edges end-to-end through the real store: an archive frame makes the row appear on 已归档 without a remount, a restore frame makes it disappear, a failed refetch keeps the rows and only toasts, and a workspace switch shows 「正在加载…」 with no stale rows. The conversation branch still clears a matching `selectedConversationId`.

## Reconnect / resume (`realtime/ws.ts`)

- Backoff: `backoffDelayMs(attempt)` in `main/supervisor-logic.ts` — 1 s × 2 per attempt, capped at 30 s, ±20 % jitter; reset to 0 on `onopen`.
- After each matching snapshot, replay all expanded runs plus the selected conversation’s active turn, once per task ID. Track explicit subscriptions by reference count and return cleanup on collapse or unmount. A new selection also backfills its live turn. Ignore frames from replaced sockets. Refresh the displayed conversation’s REST transcript on snapshot revision even when the task ID is unchanged. Include the automatic first-row selection. Merge the active turn’s REST messages and attachment metadata with the WS rows. Attach files only to the initial user input, never a later steer.
- **Workspace agent bootstrap** (since 11-29-workspace-default-agent): right after `applySnapshot`, `maybeBootstrapNino()` checks the store for an agent with `system_key === 'nino'`; when absent it calls `POST /api/workspaces/{wid}/agents/nino` (`getApi().bootstrapNino()`), guarded by request identity. Discard a stale response after close, retarget or workspace change, or when a newer `ui:agent` already installed Nino. Failures are swallowed silently; the next snapshot without Nino retries. This is a one-shot write, not polling (D2 holds).
- The client closes and reconnects when main reports a server restart (via `onStatus`). Since 11-26-desktop-remote-client a `wsUrl` **different** from the tracked base → `retarget(workspaceWsUrl(status.wsUrl, store))` (close the old socket first — `closedByUs = true` — so no double dial, cancel any pending backoff timer, reset `wsEverOpened`, forget the last HTTP error). Since 12-01-cold-start-persisted-workspace-init the same-URL path is **edge-triggered**: `serverChanged()` fires only on a non-live → live transition (live = `running` / `degraded` / `remote`); a live → live re-emit must NOT kick the socket — identical `running` pushes used to interrupt the handshake, causing a 7–9 ms connected/disconnected churn in the server log. A non-live push re-arms the edge. The manual redial is an explicit channel instead: `ConnectionPanel`'s 「重新连接」 (the 设置页's 连接 section; a dialog called `ConnectionSettings` before 12-10-settings-master-detail) calls `requestRealtimeRedial()` (`realtime/ws.ts`) after `restart()` resolves (not in the failure branch), App retargets the live client through its `onRealtimeRedial` registration — in remote mode the supervisor only re-emits the identical state, so the status edge would never fire.
- `connectRealtime(url, store, opts?)` is the only way to create the client; it registers the `nontica:status` listener through `client.attachStatusChannel()`, and `client.close()` unsubscribes it. Never `void window.nontica.onStatus(...)` for the realtime client — that leaked a listener per remount. It also calls `store.resetWsEverOpened()` first: "never reached" belongs to this client, not to the store's history.
- `wsEverOpened` is sticky per target and is what separates "unreachable" (`reconnecting` and never opened) from "dropped" (`reconnecting` after an open); `connectionIssue()` in `features/connection/connection-issue.ts` turns that plus the last HTTP status into the banner. A 401 is only shown while the socket is **not** open — an open socket means the same token just authenticated. The banner text 「无法连接 … 正在重试」 therefore means *the socket never opened*, which includes a **rejected handshake** (404 unknown workspace, 401 bad token), not only a network failure; since 12-01 `ws.ts` logs `[nontica] websocket handshake failed <url without token>` to the console on every close-before-open so devtools can tell the two apart.
- **Switching the connection mode restarts the supervisor** (since 12-01): `supervisor.saveConfig(patch)` compares `patch.mode` with the live config and, when it differs, runs `restart()` itself (stop local children → `start()` → remote branch, or the reverse) before resolving. Before that a local → remote save only re-emitted status with the remote URLs while the local server/daemon children stayed alive — a hybrid state whose socket dialed the remote server with the local persisted workspace id. The dialog's toast says 「已保存并已切换到远程/本地模式」 for a mode change; a same-mode remote address edit keeps 「地址变化已即时生效」 (token edits still need 「重新连接」).
- Message dedup is mandatory because frames are at-most-once and a `ui:subscribe` replay can overlap with live `ui:messages`.

## Supervisor state machine (`main/supervisor-logic.ts`, mirrored in UI by `store/status-labels.ts`)

`SupervisorState` (`shared/types.ts`): `unavailable | stopped | migrating | starting-server | waiting-health | starting-daemon | running | degraded | db-unreachable | stopping`.

Allowed transitions (`STATE_TRANSITIONS`, enforced by `canTransition`; `supervisor.ts` logs and refuses anything else):

```
unavailable      → stopped | stopping
stopped          → migrating | db-unreachable | stopping | unavailable
migrating        → starting-server | starting-daemon | db-unreachable | degraded | stopping   # → starting-daemon = reuse existing server
starting-server  → waiting-health | starting-daemon | degraded | stopping
waiting-health   → starting-daemon | degraded | stopping
starting-daemon  → running | degraded | stopping
running          → degraded | stopping
degraded         → stopping | starting-server | migrating
db-unreachable   → stopping | migrating | starting-server
stopping         → stopped | unavailable | stopping
```

`SupervisorReason`: `no-dsn | migrate-failed | port-in-use | server-exited | daemon-exited | health-timeout`. Every non-`running` state carries a reason so the UI can show a concrete fix (`REASON_MESSAGES`), not just "degraded".

Health verdict (`classifyHealthProbe(status, body)`): a probe is nontica iff HTTP 200 **and** the body is exactly `{status: "ok"}` with no other keys (`isNonticaHealth`). Anything else that answers is `foreign` → `degraded(port-in-use)`; nothing listening is `refused` → spawn our own server. This strictness is deliberate: another local service was once mistaken for nontica because it also answered `/api/health` with `status: ok` plus extra fields.

Budgets: health wait 15 s (poll 250 ms), migrate 60 s, daemon kill grace 35 s (daemon's own shutdown grace is 30 s), server kill grace 10 s.

## Rules of thumb

- Any piece of server data rendered in the UI must arrive through the store. If you need something the WS does not carry, extend the protocol (backend + `shared/protocol.ts`) rather than adding a `setInterval` fetch.
- Derive presentation from data with pure functions in `features/tasks/task-status.ts` (`taskStatusView`, `isCancelRequested`, `isTerminalStatus`); never store derived labels in the store.
- Component-level unit tests do not cover wiring. `App.test.tsx` renders the real `<App />` (mocked `window.nontica` + `connectRealtime`, real store / `@non/ui` / the same `ConfirmProvider → ToastProvider → TooltipProvider` stack as `main.tsx`) and asserts the shell (rail → default Issues view, issue list → detail). When you add a store-driven cross-component interaction, extend that file rather than only testing the leaf component — 203 green tests once missed a dead `selectedTaskId` because none crossed the list → detail boundary (that selection no longer exists; the lesson stands).
- **A spec rule without a wiring test is a rule waiting to be violated.** `hook-guidelines.md` has required "subscribe from the effect that tracks selection" since 11-26; the effect never existed and 500+ green tests did not notice (11-30-fix-task-detail-message-replay). When a guideline names a data-flow edge (store field → effect → client call), add the test that crosses that edge — today `RunBlock.test.tsx` / `IssueDetail.test.tsx` assert the subscribe call on expand — and when you read a spec bullet that prescribes code, `grep` for it before assuming it is there.
- Actions (create / cancel / steer) call `HumanApi` and let the resulting `ui:*` frame update the store — do not optimistic-write server data.
- UI-only state that more than one component needs (selected issue / conversation / agent, log drawer, main
  view `view: 'issues' | 'agents' | …`) lives on the store next to the server data, with a `use*` binding
  (`useView`). There is no router; `App` renders the Issues / Conversations / Projects / Agents page from
  `view` (default `'issues'` since 12-03-remove-tasks-view; there is no standalone Tasks view — runs are
  inspected inside the issue timeline), and switching never tears down the WS client. `'settings'`
  (since 12-10-settings-master-detail) is a view too, but an unusual one: its page reads nothing from the
  store, and `App` renders it **before** the onboarding / no-workspace branches (component-guidelines
  §Styling rules → canvas branch order). The settings module selection is **not** on the store — it is
  page-local `useState` in `SettingsPage` seeded once from `initialSection` (the only reader is that page;
  do not add a revision key with no reader). What `App` keeps instead is the **entry intent** — which
  module the clicked entry asked for plus a per-click counter that remounts the page (component-guidelines
  §Settings page → Entry intent) — also component-local, for the same reason.
- **Agent selection (since 12-09-agents-master-detail)** `selectedAgentId` sits on the store like the issue /
  conversation selection, but `selectAgent` bumps its **own** revision key `agentSelection` (it had to be
  added to the `revs` table — `bump()` is typed `keyof typeof this.revs`), so picking a row does not
  invalidate the `agents` cache and `useAgents()` consumers do not re-render (`selectIssue` bumps `issues`
  and re-renders every `useIssues()` consumer; that is pre-existing, not the pattern to copy). The page
  derives the effective row (stored id if still listed, else the first) and never writes the fallback back;
  `applySnapshot` keeps the selection (reconnect must not kick the user to the first row), `removeAgent` /
  `setCurrentWorkspace` clear it.
- **Project selection (since 12-10-projects-master-detail)** `selectedProjectId` / `selectProject` /
  `useSelectedProjectId` mirror the agent selection (own revision key `projectSelection`, derived effective
  row, `applySnapshot` keeps it, `removeProject` / `setCurrentWorkspace` clear it). One difference in what the
  page reads: the project list is `useCurrentProjects()` — the store's cross-workspace `projects` map filtered
  to the current workspace, **already sorted** (`sortProjects`), so the page adds no sort of its own. **Add a
  new selection = add the field to `StoreShape` + `initialState` + the `setCurrentWorkspace` reset object + the
  `reset()` revs table + the `bump()` lists** — `reset()` hand-writes the whole `revs` object and `bump()` is typed
  `keyof typeof this.revs`, so a missing key is a compile error, but a selection that `setCurrentWorkspace` nulls
  out without bumping its key is not (it still works because `getSelected*` reads state directly and any
  `revisionBump()` makes subscribers re-read — the bump list is for the cached selectors and for honesty about
  what changed). The agent selection had exactly that gap from 12-09 until this task added `agentSelection` to
  the `setCurrentWorkspace` bump list alongside `projectSelection`.
- **Master-detail selection is store state even when only one page reads it** (issue / conversation / agent /
  project), so that cross-reference entry points (`openIssue`) can land on the right row and so that the
  page's derived「effective row」survives a remount. The settings-module selection is the deliberate exception
  (see §Rules of thumb below: no store field, its only reader is the page and nothing else can ever target a
  module).
