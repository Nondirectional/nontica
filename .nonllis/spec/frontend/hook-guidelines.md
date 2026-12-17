# Hook Guidelines (desktop/renderer)

> Hooks are thin adapters over the external store, the WS client, and `window.nontica`. Business logic stays in pure `.ts` modules.

## Store hooks (`store/hooks.ts`)

`useTasks`, `useMessages(taskId)`, `useRuntimes`, `useAgents`, `useSelectedAgentId` (since 12-09-agents-master-detail — bound to the arrow-property getter `getSelectedAgentId`, bump on its own `agentSelection` revision), `useSelectedProjectId` (since 12-10-projects-master-detail, same shape on `projectSelection`), `useIssues`, `useWsState`, `useOnline`, the conversation hooks `useConversations` / `useConversation(id)` / `useSelectedConversationId` / `useActiveConversationTurn(convId)` (since 11-29-agent-chat), and the workspace hooks `useWorkspaces` / `useCurrentWorkspace` / `useCurrentWorkspaceId` / `useCurrentProjects` / `useProject(id)` (since 11-29-workspace-project) are all `useSyncExternalStore(realtimeStore.subscribe, selector)`. `useCurrentProjects` selects through the cached getter `getCurrentProjects` — never inline `getProjects().filter(…)` (new array per call → render storm).

- Selectors must return **stable references** (see State Management → cached getters). Do not write `useSyncExternalStore(sub, () => tasks.filter(…))` inline — it returns a new array every call and triggers an infinite-loop warning / re-render storm.
- Revision hooks (`useTasksRevision`, `useSnapshotRevision`, `useCommentsRevision`, `useConversationsRevision` — the last since 12-06-archived-conversations-refresh) are the refetch signals for REST-backed data that is **not** in the store (issue runs, the 已归档 Tab). Bind them to a `realtimeStore` arrow-property getter (`getConversationsRevision`), never a fresh closure. Pick the revision whose bump matches the data's write path: `snapshotRevision` only moves on (re)connect, so a list that must follow `ui:conversation` frames (archive / restore) has to depend on `conversationsRevision`, not `snapshotRevision` — depending on the wrong one was exactly the 12-06 bug (the archived Tab showed its mount-time list forever).
- `useMessages(null)` returns `[]` without subscribing to a map entry — use it for "no selection" rather than conditionally calling the hook. (A `useTask(id)` hook and the `selectedTaskId` selection were removed by 12-03-remove-tasks-view: runs are read from the issue's `runs` list, not from a store selection.)
- Read server data only through these hooks or the `realtimeStore` getters; do not copy store data into component `useState` (it goes stale on the next frame). **One sanctioned exception: an editable form seeded from a store row** — `features/settings/ModelPanel.tsx` seeds `toolModel` from `useCurrentWorkspace()` and re-seeds only on `workspaceId` change, keeping an explicit `baseline` (the last saved value) so an incoming `ui:workspace` frame cannot overwrite what the user is typing. Same family as `AgentForm`'s keyed remount: the draft wins until save.

## Effects and IPC subscriptions

- `window.nontica.onStatus(cb)` returns an unsubscribe function — always return it from `useEffect` so a remount (strict mode double-invoke, Ctrl+R) does not leak listeners.
- Async effects: `let cancelled = false` guard around `await` before calling `setState`; cancel in-flight work in cleanup where an API exists.
- Prefer event-driven updates over timers. If a relative timestamp must tick (`relative-time.ts`), scope the interval to the visible component and clear it on unmount.

## WS client lifecycle (`realtime/ws.ts`)

- `connectRealtime(url, store, opts?)` is created from `App.tsx`'s two-effect split (12-01-cold-start-persisted-workspace-init): the **status effect** (keyed on `status?.httpUrl`) runs the first `getStatus()`, registers `window.nontica.onStatus` (one subscription at any time), subscribes the store, aligns the HTTP client and registers `onRealtimeRedial`; the **selection effect** (keyed on `[workspaceId]`) is pure socket lifecycle and calls `connectForWorkspace(status, workspaceId)` — dialing must not depend on the selection changing, because a cold start with a VALID persisted id never re-runs `[workspaceId]` (that old placement left the app with no socket and an unaligned HTTP client). The URL comes from the status (`index.ts` starts the supervisor before creating the window so that first status is already the real mode/URL); call `.close()` on teardown — it also unwinds the status subscription. Guard the async `getStatus()` with `cancelled`/component-scope `closedRef` flags so StrictMode's double invoke cannot leave a second client alive.
- HTTP writes go through `getApi()`, whose `HumanApi` derives `Authorization: Bearer` from `tokenFromWsUrl(status.wsUrl)` (`shared/urls.ts`). There is deliberately no second token channel; the token reaches the renderer only inside `wsUrl`. Every failed request records its status in the module-level error store (`useLastApiErrorStatus`); `retarget` resets it.
- The client is given the `RealtimeStore` directly and mutates it through `applySnapshot` / `upsert*` / `appendMessages` — components never talk to the socket.
- Before the initial Issue details arrive, defer sends that depend on a historical Agent. Explicit choices and record-only comments remain available. Keep the last known runs visible during a same-Issue refresh so the Agent and engine stay stable while posting. On a write conflict reporting `session_unrecoverable`, retain the draft, refresh the session and offer manual restart.
- Return `requestTaskSubscribe(task.id)` directly from the expansion effect. Calling it without returning its cleanup leaks replay targets across collapses. The client replays the union of expanded runs and the selected live turn from contiguous `store.lastSeq(taskId)`.
- `useExecutionSession` keys reads by workspace and conversation or Issue × Agent. Use snapshot revision, related WS upserts, activity and catalog changes to refresh. Ignore late results and heartbeat timestamp churn. A missing session (404) is normal. POST restart with the generation shown and re-read even after a conflict (409). Key the confirmation by target and invalidate it when the generation changes.
- Do not swallow `onerror`: the reconnect path is driven by `onclose` (which always follows), and the attempt counter is the only backoff state. Never set `wsState` to `open` anywhere but `onopen`.

## Forms and dialogs (`features/issues/NewIssueDialog.tsx`)

- Controlled inputs only; validation is a pure function of form state (title required, thinking level from the fixed set `off|minimal|low|medium|high`).
- Submit is `async` → call `HumanApi.createIssue`, then close on success and surface `ApiError.message` inline on failure; the list updates itself via the ensuing `ui:issue` frame (no manual refetch, no optimistic insert).
- The issue dialog **has no cwd field any more** since 11-29-workspace-project: the directory is `project.root_path`, so `useContextAttachments(project?.root_path ?? '')` and the「选择文件」default path both derive from the selected project.
- Context files go through `window.nontica.selectFiles()` / `readFileBase64()` (file bytes are read in main, see directory-structure.md). Read **at add time** and keep the base64 in a `Map<path, body>` next to the list; submit maps the list onto `context_files` and omits the key entirely when empty. One failing read is toasted (`${sourcePath}：${message}`) and skipped — `Promise.allSettled`, never `all`.
- Relative target paths come from `attachmentTargetPath(sourcePath, cwd)` (`context-attachments.ts`): under cwd keep the sub-tree, otherwise basename — the same rule as the CLI's `--context`, so a file lands in the same place regardless of client.
- `window.nontica.*` resolves to `any` under the project tsconfig (the global `Window` augmentation is not picked up for method calls); annotate callback params explicitly (`(file: ReadFileResult) => …`), as `App.tsx` does, instead of relying on inference.

## Toast / confirm

- `useToast` for action acknowledgements (已发送 after steer); `useConfirm` for destructive actions (cancel). Both are hooks under their providers — call them at the top level of the component, not inside callbacks.
