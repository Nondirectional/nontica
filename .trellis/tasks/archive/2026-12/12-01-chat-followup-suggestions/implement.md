# Implementation plan: Chat follow-up suggestions

Ordered checklist. Each step ends green on its own validation command
before the next starts. Rollback point = end of each step (one commit).

## Steps

### 1. Schema + agent switch (backend)
- [x] `pkg/db/migrations/012_followup_suggestions.up.sql` / `.down.sql`
      (agent.followup_suggestions bool default false; task.followup_suggestions
      jsonb; task.followup_suggestions_at timestamptz).
- [x] `pkg/db/queries/agent.sql`: add `followup_suggestions` to
      CreateAgent INSERT + UpdateAgent `COALESCE(sqlc.narg(...))`.
- [x] `pkg/db/queries/task.sql`: `SetTaskFollowupSuggestions` (UPDATE … WHERE
      conversation_id IS NOT NULL AND status='completed' RETURNING *),
      `ListConversationTasksTail(conversation_id, limit)`.
- [x] `sqlc generate` — commit `pkg/db/generated`.
- [x] `internal/handler/agent.go`: `followup_suggestions` in
      createAgentRequest / updateAgentRequest / create params / update
      params; `newAgentResponse` emits it.
- [x] `cmd/nontica/agent.go`: `--followup-suggestions` /
      `--followup-suggestions-disabled` on create + update (mutually
      exclusive) + list marker.
- [x] Tests: `TestAgentFollowupSuggestionsAPI` (mirror
      `TestAgentExtensionsInheritPiAPI`), `TestBuildAgentUpdateBodyFollowupSuggestions`.
- Validate: `go build ./... && go vet ./... && golangci-lint run ./...`;
  `DATABASE_URL=… go test -race -count=1 ./internal/handler/ ./cmd/... -run 'Followup'`.

### 2. Claim carries the switch
- [x] `internal/protocol/messages.go`: `ClaimedTask.AgentFollowupSuggestions
      bool json:"agent_followup_suggestions,omitempty"`.
- [x] `internal/handler/daemon.go` buildClaimedTasks: set from
      `agent.FollowupSuggestions`.
- [x] Test: extend `TestClaimCarriesConversationID` pattern —
      `TestClaimCarriesAgentFollowupSuggestions`.
- Validate: `go test -race ./internal/handler/ -run Claim`.

### 3. Daemon endpoints + event (server)
- [x] `internal/handler/followup.go` (new): `DaemonFollowupContext`
      (GET /api/daemon/tasks/{id}/followup_context) and
      `DaemonFollowupSuggestions` (POST /api/daemon/tasks/{id}/followup_suggestions).
- [x] `internal/protocol/messages.go`: `FollowupSuggestion`,
      `UIFollowupSuggestionsPayload`, `EventUIFollowupSuggestions`.
- [x] `cmd/server/main.go`: register the two routes in the `/api/daemon` group.
- [x] `internal/handler/notifier.go`: `NotifyFollowupSuggestions(workspaceID,
      taskID string, items []protocol.FollowupSuggestion)` +
      noopNotifier; `fakeNotifier` in `ui_ws_test.go`.
- [x] `internal/handler/conversation.go`: `conversationTaskMessages.FollowupSuggestions
      []protocol.FollowupSuggestion json:"followup_suggestions,omitempty"`
      filled from `task.FollowupSuggestions` in `ConversationMessages`.
- [x] Tests (`internal/handler/followup_test.go`, DB-backed): context 404 for
      non-conversation task; context excerpt contains last turns in order with
      用户/助手 roles and respects the 6-turn / 6000 / 12000 caps; POST 400
      (4 items, label 41 chars, prompt empty, prompt 2001 chars, `null`);
      POST 409 (running task, failed task, non-conversation task); POST 200
      twice = latest wins; `fakeNotifier` recorded the event with the task's
      workspace; replay carries `followup_suggestions` and omits when NULL.
- Validate: `go test -race ./internal/handler/ -run 'Followup|ConversationMessages'`.

### 4. Daemon generation (daemon)
- [x] `internal/daemon/client.go`: `FollowupContext(ctx, taskID)`
      (`*protocol.FollowupContextResponse`) and `ReportFollowupSuggestions(ctx,
      taskID, items)`; protocol types.
- [x] `internal/daemon/followup.go` (new): `followupInstruction` const,
      `writeFollowupInstruction()`, `followupPrompt(excerpt)`,
      `parseFollowupSuggestions`, `normalizeFollowupSuggestions`,
      `runFollowupSuggestions`.
- [x] `internal/daemon/daemon.go` handleTask tail: after `finishTask`, when
      `result.Status == completed ∧ task.ConversationID != "" ∧
      task.AgentFollowupSuggestions` → `taskWG.Add(1)`,
      `go d.runFollowupSuggestions(...)`, tracked as `"<taskID>:followup"`.
- [x] Tests: parser table test (fence, prose around, bare array, empty,
      invalid items, duplicates, >3); normalize limits; `runFollowupSuggestions`
      end-to-end with a fake backend returning a canned `Result.Output` and an
      `httptest` server serving the context + capturing the POST body
      (`opts.SessionPath == ""`, `ThinkingLevel == "off"`, `Model == task.Model`,
      no MCP/extensions/skills); failure cases drop silently (bad JSON, GET 404,
      POST 500, pi error); no run for failed/cancelled/non-conversation/switch-off.
- Validate: `go test -race ./internal/daemon/ -run 'Followup'`.

### 5. Desktop
- [x] `shared/protocol.ts`: `FollowupSuggestion`, `UIFollowupSuggestionsPayload`,
      `ConversationTurnMessages.followup_suggestions?`, `Agent.followup_suggestions?`,
      event const + `UIServerFrame` entry.
- [x] `store/realtime.ts`: `followupSuggestions` / `followupPending` maps +
      `setFollowupSuggestions` / `markFollowupPending` + `getFollowupSuggestions(taskId)`
      (returns a stable cached object `{suggestions, pending}` via
      `getSnapshot('followup:<id>', …)`); cleared in `setCurrentWorkspace`,
      `removeProject`, `removeWorkspace`, `reset`; kept in `applySnapshot`.
- [x] `store/hooks.ts`: `useFollowupSuggestions(taskId)` — `useSyncExternalStore`
      + a `setTimeout` that re-reads at the deadline.
- [x] `realtime/ws.ts`: `EventUIFollowupSuggestions` → `store.setFollowupSuggestions`.
- [x] `features/conversations/FollowupSuggestionsStrip.tsx` (new): props
      `{taskId, disabled}`; heading「接下来可以问」, pills (Button secondary sm,
      truncate, Tooltip = prompt), skeleton (`aria-busy`, 3 pulse pills).
- [x] `ConversationView.tsx`: render the strip inside each `<li>` after
      `TaskTranscriptView` / `RoundSegmentsView`; pending seed effect on
      `activeId` change (prev active completed → `markFollowupPending(prevId,
      Date.now()+75_000)` when the conversation agent's
      `followup_suggestions` is on); `disabled={busy || sending}`.
- [x] `features/agents/AgentDialog.tsx` + `AgentCapabilities.tsx`:
      `FollowupSuggestionsSwitch`「后续提问建议」+ FormState/diff/create body.
- [x] Tests: `FollowupSuggestionsStrip.test.tsx` (hidden / skeleton / pills /
      inert / click → onPick(prompt)); `realtime.test.ts` (set/mark/clear on
      workspace switch); `ws` test (frame → store); `ConversationView.test.tsx`
      (replay suggestions render; click → `sendMessage` with prompt; 409 →
      warning toast; busy → disabled); `AgentDialog.test.tsx` (switch present,
      create sends true, edit diff-only patch).
- Validate: `cd desktop && pnpm test && pnpm typecheck`.

### 6. Full gate + docs
- [x] `go build ./... && go vet ./... && golangci-lint run ./...`
- [x] `DATABASE_URL=… go test -race -count=1 ./...`
- [x] `cd desktop && pnpm test && pnpm typecheck`
- [x] Manual smoke (opt-in): enable the switch on an agent → send 2 turns →
      pills appear ≤ ~75s after the 2nd reply; click one → it is sent as a
      message; reopen the conversation → pills still there; disable the
      switch → next turn has none, old ones remain.
- [x] Spec updates: `.trellis/spec/backend/…` (daemon one-off run pattern,
      claim-time flag semantics, JSONB task column), `.trellis/spec/frontend/component-guidelines.md`
      §Conversation view (strip + pending seed rule).
- [x] Commit in step order: `feat(db): …`, `feat(server): …`, `feat(daemon): …`, `feat(desktop): …`.

## Review gates
- After step 3: server contract (endpoints + event + replay field) reviewed
  against design §3/§5/§6 before the daemon consumes it.
- After step 4: daemon `ExecOptions` table (design §4) verified by test.
- After step 5: pending-seed rule + stick-to-bottom behaviour reviewed.

## Rollback
- Each step is one commit; `git revert` restores the previous behaviour. The
  `down` migration drops both columns; an old daemon ignores the new claim
  field and never runs generation.

## Context manifests
- `implement.jsonl`: backend spec index, frontend spec index, component
  guidelines (Message stream / Conversation view), this design.md.
- `check.jsonl`: same + the test file names above.
