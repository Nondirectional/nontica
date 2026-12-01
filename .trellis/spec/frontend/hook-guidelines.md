# Hook Guidelines (desktop/renderer)

> Hooks are thin adapters over the external store, the WS client, and `window.nontica`. Business logic stays in pure `.ts` modules.

## Store hooks (`store/hooks.ts`)

`useTasks`, `useTask(id)`, `useMessages(taskId)`, `useRuntimes`, `useAgents`, `useIssues`, `useWsState`, `useOnline`, the conversation hooks `useConversations` / `useConversation(id)` / `useSelectedConversationId` / `useActiveConversationTurn(convId)` (since 11-29-agent-chat), and the workspace hooks `useWorkspaces` / `useCurrentWorkspace` / `useCurrentWorkspaceId` / `useCurrentProjects` / `useProject(id)` (since 11-29-workspace-project) are all `useSyncExternalStore(realtimeStore.subscribe, selector)`. `useCurrentProjects` selects through the cached getter `getCurrentProjects` — never inline `getProjects().filter(…)` (new array per call → render storm).

- Selectors must return **stable references** (see State Management → cached getters). Do not write `useSyncExternalStore(sub, () => tasks.filter(…))` inline — it returns a new array every call and triggers an infinite-loop warning / re-render storm.
- `useTask(null)` / `useMessages(null)` return `null` / `[]` without subscribing to a map entry — use them for "no selection" rather than conditionally calling the hook.
- Read server data only through these hooks or the `realtimeStore` getters; do not copy store data into component `useState` (it goes stale on the next frame).

## Effects and IPC subscriptions

- `window.nontica.onStatus(cb)` returns an unsubscribe function — always return it from `useEffect` so a remount (strict mode double-invoke, Ctrl+R) does not leak listeners.
- Async effects: `let cancelled = false` guard around `await` before calling `setState`; cancel in-flight work in cleanup where an API exists.
- Prefer event-driven updates over timers. If a relative timestamp must tick (`relative-time.ts`), scope the interval to the visible component and clear it on unmount.

## WS client lifecycle (`realtime/ws.ts`)

- `connectRealtime(url, store, opts?)` is created from `App.tsx`'s two-effect split (12-01-cold-start-persisted-workspace-init): the **status effect** (keyed on `status?.httpUrl`) runs the first `getStatus()`, registers `window.nontica.onStatus` (one subscription at any time), subscribes the store, aligns the HTTP client and registers `onRealtimeRedial`; the **selection effect** (keyed on `[workspaceId]`) is pure socket lifecycle and calls `connectForWorkspace(status, workspaceId)` — dialing must not depend on the selection changing, because a cold start with a VALID persisted id never re-runs `[workspaceId]` (that old placement left the app with no socket and an unaligned HTTP client). The URL comes from the status (`index.ts` starts the supervisor before creating the window so that first status is already the real mode/URL); call `.close()` on teardown — it also unwinds the status subscription. Guard the async `getStatus()` with `cancelled`/component-scope `closedRef` flags so StrictMode's double invoke cannot leave a second client alive.
- HTTP writes go through `getApi()`, whose `HumanApi` derives `Authorization: Bearer` from `tokenFromWsUrl(status.wsUrl)` (`shared/urls.ts`). There is deliberately no second token channel; the token reaches the renderer only inside `wsUrl`. Every failed request records its status in the module-level error store (`useLastApiErrorStatus`); `retarget` resets it.
- The client is given the `RealtimeStore` directly and mutates it through `applySnapshot` / `upsert*` / `appendMessages` — components never talk to the socket.
- Resubscription on reconnect reads `store.lastSeq(selectedTaskId)`; when the selected task changes, call `client.subscribe(taskId, lastSeq)` from the effect that tracks selection. Implemented in App.tsx since 11-30-fix-task-detail-message-replay: the `[selectedTaskId]` effect fires `client.subscribe(selectedTaskId, realtimeStore.lastSeq(selectedTaskId))` (no frame on deselect — ui:subscribe is a stateless one-shot replay server-side); the client records the last subscribed task id and the snapshot branch replays `subscribedTaskId ?? store.getSelectedTaskId()`, covering the startup race where the task is picked before the socket exists.
- Do not swallow `onerror`: the reconnect path is driven by `onclose` (which always follows), and the attempt counter is the only backoff state. Never set `wsState` to `open` anywhere but `onopen`.

## Forms and dialogs (`features/tasks/NewTaskDialog.tsx`)

- Controlled inputs only; validation is a pure function of form state (prompt required, `provider/model` free text, thinking level from the fixed set `off|minimal|low|medium|high`).
- Submit is `async` → call `HumanApi.createTask`, then close on success and surface `ApiError.message` inline on failure; the list updates itself via the ensuing `ui:task` frame (no manual refetch, no optimistic insert).
- Directory picking goes through `window.nontica.selectDirectory(defaultPath)` (native dialog); the field stays editable by hand. The task / issue dialogs **have no cwd field any more** since 11-29-workspace-project: the directory is `project.root_path`, so `useContextAttachments(project?.root_path ?? '')` and the「选择文件」default path both derive from the selected project.
- Context files go through `window.nontica.selectFiles()` / `readFileBase64()` (file bytes are read in main, see directory-structure.md). Read **at add time** and keep the base64 in a `Map<path, body>` next to the list; submit maps the list onto `context_files` and omits the key entirely when empty. One failing read is toasted (`${sourcePath}：${message}`) and skipped — `Promise.allSettled`, never `all`.
- Relative target paths come from `attachmentTargetPath(sourcePath, cwd)` (`context-attachments.ts`): under cwd keep the sub-tree, otherwise basename — the same rule as the CLI's `--context`, so a file lands in the same place regardless of client.
- `window.nontica.*` resolves to `any` under the project tsconfig (the global `Window` augmentation is not picked up for method calls); annotate callback params explicitly (`(file: ReadFileResult) => …`), as `App.tsx` does, instead of relying on inference.

## Toast / confirm

- `useToast` for action acknowledgements (已发送 after steer); `useConfirm` for destructive actions (cancel). Both are hooks under their providers — call them at the top level of the component, not inside callbacks.
