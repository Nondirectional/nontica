# State Management (desktop/renderer)

> One external store, fed only by WebSocket events. HTTP is for writes. There is no polling anywhere (decision D2), and no React state library.

## The one store: `RealtimeStore` (`store/realtime.ts`)

- Maps: `tasks`, `runtimes`, `agents`, `issues`, `projects`, `workspaces`, plus `messagesByTask`; plus a `wsState: 'connecting' | 'open' | 'reconnecting'` and `currentWorkspaceId: string | null` (since 11-29-workspace-project).
- Consumers use `useSyncExternalStore(store.subscribe, store.getSnapshot)` through the hooks in `store/hooks.ts` — never `useState` for server data.
- **Never read a store field with a bare getter during render** (`realtimeStore.getSelectedTaskId()`, `getLogOpen()`, …). A direct getter is a one-time read: the component captures the first-render value and never re-renders when the field changes, even though the store notified its subscribers. Every field a component renders must come from a `use*` hook in `store/hooks.ts` (`useSelectedTaskId`, `useLogOpen`, `useWsState`, …); bare getters are fine only inside event handlers / effects, where a one-time read is what you want. This bug shipped as "clicking a task row does nothing" (2026-11-27) — `selectTask()` worked, nothing was listening.
- **Selector results are cached by revision**: the store bumps an internal `rev` on every change and memoises selector output in a `Map<string, {rev, value}>`, so `getTasks()` returns the *same array reference* until the data actually changes. Consequences:
  - A new hook must select through the store's cached getters (`getTasks`, `getRuntimes`, …), not build a fresh array/`filter` inline, or every store change re-renders the consumer.
  - `Map`s are replaced (not mutated) on change so reference equality is meaningful.

## Event → store mapping (`ui:*` frames, `shared/protocol.ts`)

| Frame | Store method | Semantics |
|---|---|---|
| `ui:snapshot` | `applySnapshot({workspace_id, tasks, runtimes, agents, issues, projects})` | **Replaces** the `tasks` / `runtimes` / `agents` / `issues` maps (reconciliation). Always the first frame after connect; it does **not** clear `messagesByTask`. `issues` is optional on the payload (older servers omit it → empty map). **A frame whose `workspace_id` is not the current selection is dropped whole** (the stale packet from around a switch). `projects` is reconciled *per workspace*: rows of the snapshot's workspace are replaced, other workspaces' rows are kept (the map is cross-workspace — see §Workspaces below) |
| `ui:task` | `upsertTask(task)` | by `id`; the payload is the complete row, no client-side diffing |
| `ui:runtime` | `upsertRuntime(rt)` | by `id` |
| `ui:agent` | `upsertAgent(agent)` | by `id` |
| `ui:agent_deleted` | `removeAgent(id)` | deletion is always an explicit frame |
| `ui:issue` | `upsertIssue(issue)` | by `id`; fired on create / field update / **derived status change** |
| `ui:issue_deleted` | `removeIssue(id)` | also clears `selectedIssueId` if it pointed at the deleted row |
| `ui:messages` | `appendMessages(taskId, msgs)` | merge by `seq`, sorted ascending; a later frame with the same `seq` overwrites (idempotent replay) |

| `ui:workspace` / `ui:workspace_deleted` | `upsertWorkspace(ws)` / `removeWorkspace(id)` | **global** frames (arrive on every workspace socket): the workspace list is cross-workspace metadata the switcher needs. `removeWorkspace` also drops that workspace's projects. Deleting the *current* workspace is handled in `realtime/ws.ts` `handleFrame`: `switchWorkspace(store, '')` clears the persisted selection so the app re-enters onboarding |
| `ui:project` / `ui:project_deleted` | `upsertProject(p)` / `removeProject(id)` | **global** frames. The dialog / selector re-resolves on the next render when the selected project disappears |

### Workspaces (since 11-29-workspace-project)

- `currentWorkspaceId` is **client-held state** persisted in `localStorage['nontica.workspace_id']`; the server never picks a workspace implicitly (PRD W7/W8). `setCurrentWorkspace(id)` writes the storage, replaces `tasks` / `messagesByTask` / `agents` / `issues` / `selectedTaskId` / `selectedIssueId` with empty values and **keeps** `projects` (other workspaces' rows) and `runtimes` (global, W3). `''` normalises to `null` (the deleted-workspace path back into onboarding).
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
- `maxSeq(messages)` — `lastSeq(taskId)` on the store is what the WS client sends as `after_seq` when resubscribing.

### Issues: what the store holds vs. what is fetched on demand (since 11-28-issue-layer)

The store keeps only the `issue` rows (`issues` Map) and `selectedIssueId`. The **run list of an
issue is not in the store**: `IssueDetail` fetches `GET /api/issues/:id` (which embeds `runs`)
and refetches whenever `useTasksRevision()` changes — i.e. on every `ui:task` / snapshot. That
keeps the WS payload small (the task frames already stream in) while the detail pane stays
current. Guard: a response for an issue the user has already left is dropped, never `setRuns`.
`openIssue(id)` = switch `view` to `'issues'` **and** select, used by the TaskDetail → issue link.

### Conversations (since 11-29-agent-chat)

- Store holds `conversations: Map<id, Conversation>` (current workspace only — `upsertConversation` drops a frame whose `workspace_id` differs) and `selectedConversationId`. `getConversations()` sorts by `updated_at` desc; `getActiveConversationTurn(convId)` finds the first task with `conversation_id === convId` in `queued|dispatched|running` (cache key `conversation-turn:<id>`, kind `tasks`) — the "busy" state is **derived from the task map**, never stored.
- Conversations are **not in `ui:snapshot`** (only `ui:conversation` upserts). `ConversationsPage` loads `GET …/conversations` once per workspace (`setConversations(list)` replaces the unarchived rows and keeps archived ones), then live frames keep it current. Archiving = `removeConversationFromList` → `archived: true`, the row stays (replay still works) and the selection is kept so `ConversationView` can show「对话已归档」.
- `setCurrentWorkspace` clears conversations + selection together with the other workspace-scoped maps.
- Replay is REST (`conversationMessages(id, after?)`), not WS, and **tail-first** (since 11-30-fix-conversation-replay-truncation): the server answers with the LATEST window up to 5000 rows; when `truncated=true` the view offers 「加载更早消息」 at the top and pages strictly older-wards with `after=next_after` until `truncated=false`. `ConversationView` stitches the merged replay turns with the **live** turn (`useMessages(activeId)`, the same WS-replayed source every task detail uses — see §Reconnect) and re-fetches replay only when the active turn id changes (`[conversation.id, activeId]`), so a finished turn's final text comes from the server, not from the streaming buffer. The refetch **merges** into the loaded turns (`features/conversations/replay-pages.ts` `mergeTasks`/`mergeMessages`: by `task_id` in front, dedup by `seq`) instead of replacing them — already-paged older history and the pagination cursor survive a refetch; only the pagination loop itself clears the cursor when a page answers `truncated=false`. A failed page keeps everything as it was (toast, retry with the same cursor; pages never overlap).
- **Row-less turns stay visible** (since 12-01): the replay carries a turn that ended before its first transcript row (`messages: []` plus `prompt` / `failure_reason` / `error` — a missing `project.root_path` fails the task before pi starts). `ConversationView`'s `turns` builder used to `continue` on `messages.length === 0`, which made a failed send vanish and the view fall back to「发一条消息开始对话」; now a `failed` / `cancelled` row-less turn is pushed with `synthesized = promptOnlySegment(prompt)` and the note line shows `error` (`data-testid="conversation-turn-note"` / `conversation-turn-error`); a **completed** row-less turn is still skipped (nothing to show). `mergeTasks` must spread the newer turn and merge only `messages`, or `prompt` / `error` are lost whenever the same turn arrives in two pages.


- **Follow-up suggestion pills** (since `12-01-chat-followup-suggestions`): the store owns two more per-task maps — `followupSuggestions: Map<taskId, FollowupSuggestion[]>` (live source, filled by the `ui:followup_suggestions` frame via `setFollowupSuggestions(taskId, list)` and seeded from replay rows by `seedFollowupSuggestions(turns)`, which writes ONLY ids absent from the map so a live event is never overwritten) and `followupPending: Map<taskId, deadlineMs>` (`markFollowupPending`/`clearFollowupPending`; the deadline is ABSOLUTE epoch ms, so a remount never restarts the wait — Multica's MUL-5149 lesson). `setFollowupSuggestions` also clears that task's pending entry: the frame (even an empty `[]` = generated, nothing suggested) resolves the skeleton. Maps are copy-on-write and cleared wherever `messagesByTask` is cleared for workspace-scoped data (`setCurrentWorkspace`, `removeProject` cascade, `removeWorkspace` current-workspace path, `reset`) but **survive `applySnapshot`** like transcripts. `useFollowupSuggestions(taskId)` returns `{suggestions, pending}` through cached per-task selectors (`followup:<taskId>` / `followup-pending:<taskId>`, rev kind `followup`); `pending` re-renders exactly at the deadline via a `setTimeout` on `deadline - Date.now()`, driven by the pure helper `isFollowupPending(deadline, now)`.

## Reconnect / resume (`realtime/ws.ts`)

- Backoff: `backoffDelayMs(attempt)` in `main/supervisor-logic.ts` — 1 s × 2 per attempt, capped at 30 s, ±20 % jitter; reset to 0 on `onopen`.
- On every (re)connect the server sends `ui:snapshot` unprompted; the client then resubscribes **the task it last `subscribe()`d**, falling back to the currently selected task: `ui:subscribe {task_id, after_seq: store.lastSeq(taskId)}` (full history when nothing is cached locally). Since 11-30-fix-task-detail-message-replay the selection change itself also subscribes — `App.tsx`'s `[selectedTaskId]` effect calls `client.subscribe(id, lastSeq)` — so the snapshot path is the reconnect / startup-race backstop, not the only replay trigger. Before that fix replay fired ONLY on snapshot, so a task clicked after connect showed 「暂无消息」 forever: live `ui:messages` reaches every socket via `BroadcastToWorkspace` regardless of subscription, which is why running tasks looked fine and finished ones were blank.
- **Workspace agent bootstrap** (since 11-29-workspace-default-agent): right after `applySnapshot`, `maybeBootstrapNino()` checks the store for an agent with `system_key === 'nino'`; when absent it calls `POST /api/agents/nino` (`getApi().bootstrapNino()`), guarded by an in-flight flag so a reconnect storm sends one request, and `upsertAgent`s the answer locally (the server also broadcasts `ui:agent` on creation — the local upsert is idempotent). Failures are swallowed silently; the next snapshot without Nino retries. This is a one-shot write, not polling (D2 holds).
- The client closes and reconnects when main reports a server restart (via `onStatus`). Since 11-26-desktop-remote-client a `wsUrl` **different** from the tracked base → `retarget(workspaceWsUrl(status.wsUrl, store))` (close the old socket first — `closedByUs = true` — so no double dial, cancel any pending backoff timer, reset `wsEverOpened`, forget the last HTTP error). Since 12-01-cold-start-persisted-workspace-init the same-URL path is **edge-triggered**: `serverChanged()` fires only on a non-live → live transition (live = `running` / `degraded` / `remote`); a live → live re-emit must NOT kick the socket — identical `running` pushes used to interrupt the handshake, causing a 7–9 ms connected/disconnected churn in the server log. A non-live push re-arms the edge. The manual redial is an explicit channel instead: ConnectionSettings' 「重新连接」 calls `requestRealtimeRedial()` (`realtime/ws.ts`) after `restart()` resolves (not in the failure branch), App retargets the live client through its `onRealtimeRedial` registration — in remote mode the supervisor only re-emits the identical state, so the status edge would never fire.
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
- Component-level unit tests do not cover wiring. `App.test.tsx` renders the real `<App />` (mocked `window.nontica` + `connectRealtime`, real store / `@non/ui` / the same `ConfirmProvider → ToastProvider → TooltipProvider` stack as `main.tsx`) and asserts the list → detail path. When you add a store-driven cross-component interaction, extend that file rather than only testing the leaf component — 203 green tests missed a dead `selectedTaskId` because none crossed the list → detail boundary.
- **A spec rule without a wiring test is a rule waiting to be violated.** `hook-guidelines.md` has required "subscribe from the effect that tracks selection" since 11-26; the effect never existed and 500+ green tests did not notice (11-30-fix-task-detail-message-replay). When a guideline names a data-flow edge (store field → effect → client call), add the test that crosses that edge — here `App.test.tsx` asserts `client.subscribe(id, lastSeq)` on `selectTask` — and when you read a spec bullet that prescribes code, `grep` for it before assuming it is there.
- Actions (create / cancel / steer) call `HumanApi` and let the resulting `ui:*` frame update the store — do not optimistic-write server data.
- UI-only state that more than one component needs (selected task, log drawer, main view
  `view: 'tasks' | 'agents'`) lives on the store next to the server data, with a `use*` binding
  (`useView`). There is no router; `App` renders the task `SplitPane` or `AgentsPage` from
  `view`, and switching never tears down the WS client or the selected task.
