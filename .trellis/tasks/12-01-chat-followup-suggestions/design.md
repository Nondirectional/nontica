# Design: Chat follow-up suggestions

Ported from Multica's chat quick actions (follow-up pills under the assistant
reply). The generation path is daemon-side and session-free; the server only
renders the input, validates and stores the result, and pushes it to the UI.

## 1. Architecture

```
turn completes (handleTask → finishTask)
   └─ status=completed ∧ conversation turn ∧ agent.followup_suggestions (at claim)
        └─ go runFollowupSuggestions(task, workDir)        [daemon, outside concurrency slots]
             ├─ GET  /api/daemon/tasks/{id}/followup_context     → {conversation_id, prompt}
             ├─ d.backend.Execute(ctx, prompt, ExecOptions{no session, thinking off, …})
             ├─ parse + normalize ≤3 {label, prompt}
             └─ POST /api/daemon/tasks/{id}/followup_suggestions  → UPDATE task … RETURNING *
                                       └─ Notifier.NotifyFollowupSuggestions → ui:followup_suggestions
```

Three properties, and why:

- **Daemon-side.** The server never runs pi (it has no pi, no runtime user,
  no model credentials). The daemon already owns the pi lifecycle.
- **Session-free.** The run uses `--no-session`: nothing is appended to the
  conversation's `conversation-<id>.jsonl`, so the transcript replay, the
  auto-title and the next turn's context stay untouched. The input is a
  server-rendered excerpt (§3), not the session file.
- **Non-blocking.** The run is launched after `finishTask` and tracked in
  `taskWG` + `processPIDs` (key `"<taskID>:followup"`) like any task process,
  so `waitForTaskCleanup` waits for it and `killTrackedProcesses` can kill it
  on shutdown. It does not touch `activeTasks` or the slot semaphore, so it
  never delays the next claim.

## 2. Data model

Migration `012_followup_suggestions`:

```sql
-- up
ALTER TABLE agent ADD COLUMN IF NOT EXISTS followup_suggestions BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE task   ADD COLUMN IF NOT EXISTS followup_suggestions JSONB;
ALTER TABLE task   ADD COLUMN IF NOT EXISTS followup_suggestions_at TIMESTAMPTZ;
-- down
ALTER TABLE task   DROP COLUMN IF EXISTS followup_suggestions_at;
ALTER TABLE task   DROP COLUMN IF EXISTS followup_suggestions;
ALTER TABLE agent  DROP COLUMN IF EXISTS followup_suggestions;
```

- `agent.followup_suggestions` — the opt-in switch (D1). Read **at claim
  time** into `protocol.ClaimedTask.AgentFollowupSuggestions`; a toggle that
  lands mid-conversation takes effect from the next claimed turn (R1d).
- `task.followup_suggestions` — `[{label,prompt}]` JSONB or NULL (NULL =
  never generated; `[]` = generated, nothing suggested). One generation per
  turn, latest wins (D3).

Queries (`pkg/db/queries/task.sql`):

```sql
-- name: SetTaskFollowupSuggestions :one
UPDATE task
SET followup_suggestions = @followup_suggestions::jsonb, followup_suggestions_at = now()
WHERE id = @id AND conversation_id IS NOT NULL AND status = 'completed'
RETURNING *;
```

The WHERE clause is the 409 rule (AC7): a non-conversation task or a
non-completed task matches zero rows.

`ListConversationTasks` already selects `*`, so the replay reads the new
column with no extra query. `sqlc generate` after editing.

## 3. Excerpt rendering (server)

`GET /api/daemon/tasks/{id}/followup_context` →
`{"conversation_id": "<uuid>", "prompt": "<text>"}`.

- Query: new `ListConversationTasksTail(conversation_id, limit)` — the latest
  `limit` tasks of the conversation, newest first.
- Fill newest→oldest while `len(tasks) ≤ 6`, per-field ≤ 6000 chars and total
  ≤ 12000 chars; then reverse to chronological order.
- Each turn: `用户: <task.prompt>` then `助手: <text>` where `<text>` is the
  concatenation of the turn's `task_message` rows with `type='text'`,
  fallback `task.result->>'output'`.
- 404 when the task is missing or not a conversation turn.

The excerpt is plain text, no tool rows, no thinking rows — the model only
needs what was said, and this keeps the generation call cheap (R6).

## 4. Generation (daemon)

`internal/daemon/followup.go`:

- `runFollowupSuggestions(ctx, task, workDir)` — orchestrates §1.
- `followupInstruction` — the Chinese system-prompt text written to a 0600
  temp file (`writeFile0600` + `cleanupTempPromptDir`, same as the brief).
  Content: role (suggest what the user might ask next), hard limits (≤3 items,
  label ≤40 chars, prompt ≤2000 chars, same language as the conversation,
  distinct from each other, no repeating of the current question), output
  format (a single ```json fence with `{"suggestions":[{"label":…,"prompt":…}]}`),
  and "return `[]` when nothing useful comes to mind".
- `parseFollowupSuggestions(output string) ([]followupItem, bool)` — find the
  first balanced `{…}` or `[…]` block, accept `{"suggestions":[…]}` or a bare
  array; `false` when no JSON block decodes (= failure, R5).
- `normalizeFollowupSuggestions(items)` — trim, drop empty/over-limit, drop
  near-duplicates (same label or prompt after lowercasing + collapsing
  whitespace, or prompt containment), keep first, cap 3.
- `followupPrompt(excerpt string)` — the user prompt: excerpt + one line
  asking for the suggestions in the instructed format.

`ExecOptions` for the run (AC5):

| field | value | why |
|---|---|---|
| `SessionPath` | `""` | `--no-session`; never touches the conversation file |
| `Cwd` | the turn's `workDir` | same project context, same trust dir |
| `Model` | `task.Model` | same model as the turn (R6) |
| `ThinkingLevel` | `"off"` | cheap; pi clamps it for non-thinking models |
| `Timeout` | `60s` | bounded cost |
| `AppendSystemPrompts` | `[instruction file]` | removed after the run |
| `Skills`, `ExtensionPaths`, `MCPExtensionPath`, `InheritPiMCP`, `InheritPiExtensions` | zero values | no tools at all (R6) |
| `ExecutablePath` | `d.cfg.PiExecutable` | same pi as the turn |
| `Logger` | task logger | one log stream |

`session.Messages` is drained and discarded; only `Result.Output` is parsed.
The run never calls `StartTask`, so no transcript rows are written.

## 5. Reporting (server)

`POST /api/daemon/tasks/{id}/followup_suggestions`
body `{"suggestions":[{"label":"…","prompt":"…"}]}`

1. Decode (1 MiB cap via `decodeJSON`); `suggestions` must be an array (not
   `null`).
2. Validate: ≤3 items; each label `1..40` chars after trim; each prompt
   `1..2000` chars after trim → else `400`.
3. `SetTaskFollowupSuggestions` → 0 rows → `409 {"error":"task is not a completed conversation turn"}`.
4. Commit, then `Notifier.NotifyFollowupSuggestions(workspaceID, taskID, items)`.
5. Respond `200 {"id":…, "followup_suggestions":[…]}`.

Idempotent: a second POST overwrites (latest wins, D3). The handler is
workspace-agnostic on purpose — the daemon is authenticated by `DaemonAuth`,
the task's own `workspace_id` scopes the broadcast.

New `Notifier` method + `noopNotifier` + `fakeNotifier` in tests. The UI
frame: `ui:followup_suggestions {task_id, followup_suggestions:[…]}`.

## 6. Protocol additions

Go (`internal/protocol/messages.go`):

- `ClaimedTask.AgentFollowupSuggestions bool json:"agent_followup_suggestions,omitempty"`
- `EventUIFollowupSuggestions = "ui:followup_suggestions"`
- `UIFollowupSuggestionsPayload{TaskID string; FollowupSuggestions []FollowupSuggestion}`
- `FollowupSuggestion{Label, Prompt string}` (also used by the daemon
  client's two new methods)

TS (`desktop/src/shared/protocol.ts`): `FollowupSuggestion`,
`UIFollowupSuggestionsPayload`, `ConversationTurnMessages.followup_suggestions?`,
event const, `UIServerFrame` union entry, `Agent.followup_suggestions?`.

## 7. Conversation view

`FollowupSuggestionsStrip` (`features/conversations/FollowupSuggestionsStrip.tsx`)
is rendered inside each turn's `<li>` right after `TaskTranscriptView`, so
existing selectors (`li[data-turn-status]`) keep working. States:

- nothing — no suggestions and not pending;
- skeleton — pending (3 pulse pills, `aria-busy`), until the event or the deadline;
- pills — muted heading「接下来可以问」+ ≤3 `Button variant="secondary" size="sm"`
  with the label, truncated, `Tooltip` = full prompt; inert while a turn is
  running (`busy`) or while sending.

Click → `sendMessage(prompt)` through the same path as the composer (409 →
toast「上一条消息还在处理，请等它结束」). `useStickToBottom` deps are
unchanged: the strip is a fixed-height-ish block inside the turn, and the
replay refetch that follows a turn's completion already re-fires the stick.

## 8. Client state

`store/realtime.ts`:

- `followupSuggestions: Record<taskId, FollowupSuggestion[]>`
- `followupPending: Record<taskId, deadlineMs>`
- `setFollowupSuggestions(taskId, list)` — store + clear pending + bump
  `followup:<taskId>`; replay seeds only ids absent from the map.
- `markFollowupPending(taskId, deadlineMs)` — bump `followup-pending:<taskId>`.
- Cleared wherever `messagesByTask` is cleared (`setCurrentWorkspace`,
  `removeProject`, `removeWorkspace`, `reset`); survive `applySnapshot`.
- `useFollowupSuggestions(taskId)` → `{suggestions, pending}`; a `setTimeout`
  at the deadline flips `pending` to false.

Pending seed rule (R5): the client marks a turn pending only when it watched
that turn streaming (`activeId`) and the turn transitions to `completed` while
the conversation's agent currently has `followup_suggestions` on. Deadline
= now + 75s (run timeout 60s + delivery slack).

## 9. Agent switch UI / CLI

- `AgentDialog`: `FormState.followupSuggestions` (default false),
  `formFromAgent` `a.followup_suggestions ?? false`, `diffAgentForm` adds
  `followup_suggestions` only when changed, create body always sends it.
- `AgentCapabilities.FollowupSuggestionsSwitch` — label「后续提问建议」, hint
  「每轮回复完成后自动生成最多 3 个可点击的后续问题（每轮额外一次模型调用）」.
- CLI `cmd/nontica/agent.go`: `--followup-suggestions` /
  `--followup-suggestions-disabled` on create and update (same flag-pair
  pattern as `--extensions-inherit-pi`), mutually exclusive.

## 10. Failure modes

| case | behaviour |
|---|---|
| pi exits non-zero / `Result.Status != completed` | log, drop, no event |
| output has no decodable JSON block | drop, no event |
| context GET fails / 404 | drop, no event |
| report POST 400/409/5xx/network | log, drop; turn state unaffected |
| turn failed / cancelled / timeout | no run at all |
| daemon shuts down mid-run | context cancelled → pi killed with the other tracked processes |
| old daemon + new server | no run; client skeleton times out |
| new daemon + old server | 404 on both endpoints → dropped silently |
| complete report still in the outbox | followup report 409 → dropped (rare) |

## 11. Compatibility and rollout

- Migration adds nullable/defaulted columns only; both binaries work with the
  old schema only insofar as they don't touch the new columns (the daemon's
  followup GET/POST simply 404 on an old server).
- Extra JSON fields are ignorable by older clients.
- Rollback: `down` migration drops both columns; the daemon's `AgentFollowupSuggestions`
  is then always false → no runs.
- Attribution: new files carry a header comment crediting Multica's chat
  quick actions (backend spec rule).

## 12. Future: regenerate (换一批)

Out of MVP (D2). The storage shape supports it: add
`POST /conversations/{id}/tasks/{task_id}/followup_suggestions/regenerate`
which enqueues a followup run for the conversation's agent runtime (the
latest turn only), reusing §3–§5 unchanged.
