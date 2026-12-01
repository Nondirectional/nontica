# Drop the agent_start 'running' status row from the transcript

## Goal

Every conversation turn currently renders a meaningless「执行过程 · 共 1 条」block whose
only row is a grey「ⓘ running」line (user screenshot 12-02: the block sits right above
the "Hi" bubble, i.e. at the tail of the previous, tool-less turn). Users read it as a
stuck spinner or a render bug. The turn transcript should only list process rows that
carry information (thinking / tool calls / intermediate text / real status notes).

## Background (confirmed by inspection)

- Source: `internal/agent/pi.go:442-443` — on every pi `agent_start` event the backend
  forwards `Message{Type: MessageStatus, Content: "running"}`. It is the **only** producer
  of `MessageStatus` in the repo (`internal/agent/agent.go:29` defines the kind);
  introduced in `264118c feat(agent): pi RPC backend`.
- Transport/persist: `internal/daemon/daemon.go:951` forwards every agent `Message`
  (`taskMessageFromAgent`, `daemon.go:990`) to `ReportTaskMessages`; the server stores
  `type='status'` rows like any other row. Nothing filters them.
- Render: `desktop/src/renderer/src/features/tasks/round-layout.ts:162-165` turns each
  `status` row into a `{kind:'status'}` activity; `ActivityRollup.tsx:36-48` renders the
  header whenever `activities.length > 0`. A tool-less round (pure-text, D4) puts all
  text in `result`, so the `running` row is the round's **only** activity → the
  "共 1 条" block.
- No consumer needs the row: the server only reads `type='text'` rows
  (`ListTaskTextMessages`, `pkg/db/queries/task_message.sql:73`, used by follow-up
  context); no daemon/handler/frontend logic keys on `content === "running"`;
  `TestPiExecuteIntegration` only checks `MessageText`.
- `status` as a **kind** stays legitimate (the kind is kept for the empty-round
  fallback); the pre-existing `round-layout.test.ts:155` and
  `MessageStream.test.tsx:156` tests assumed status is an ordinary activity and are
  adjusted by R3. The spec
  (`.trellis/spec/backend/quality-guidelines.md:77`, frontend
  `component-guidelines.md:31-33`) documents `status` / `error` as run-level stream
  events. This task removes one noisy producer, not the kind.
- Event handling is an inline `switch` inside `PiBackend.Execute`
  (`internal/agent/pi.go:435-480`); unit tests cannot feed events to it, the
  integration test is gated by `NONTICA_PI_INTEGRATION`.

## Requirements

- R1 (backend): `internal/agent/pi.go` no longer emits a `MessageStatus` row on
  `agent_start`. New turns must contain no `running` status row in the DB, the push
  stream, or the replay.
- R2 (backend test): the `agent_start` event must be pinned as "no user-visible
  message" so the row cannot be reintroduced silently. Implementation shape is a
  design choice (see design.md) — the inline switch cannot be unit-tested directly.
- R3 (frontend, legacy data, decision 12-02 — user chose the generic rule over
  exact-match `"running"` or doing nothing): a `status` row is a **fallback for an
  empty round**, not a peer of thinking / tool / text. `layoutRounds` keeps
  `status` activities only when the round has **no other activity AND an empty
  `result`**; as soon as the round owns a thinking / tool / text activity or any
  reply text, every `status` row of that round is dropped. Consequences:
  - legacy `[user, status "running", text "hi"]` → `activities: []`, result = text.
    This is **exactly the screenshot's shape** (Nino's tool-less self-introduction:
    the reply text is the result, `running` was the only activity), so the fix is
    visible in old conversations without a DB migration;
  - `[status "已开始执行", text "ok"]` → `activities: []` as well. The pre-existing
    `round-layout.test.ts:155` (`collects status rows as status activities`)
    expected `[status]` here under the 11-30 assumption that status is an ordinary
    activity; **that expectation is superseded by this task** and the test is
    rewritten (not deleted) to pin the new rule. Keying on `result` is required:
    a tool-less round puts all its text in `result`, so without it the screenshot
    case cannot be fixed;
  - `[thinking, status, text-as-activity]` → status dropped (same reasoning);
  - `[status "a", status "b"]` with nothing else (pi died before any content) →
    both kept — the user still sees *something* happened.
  The `status` **kind**, its icon and its Disclosure rendering stay as spec'd for
  the fallback case.
- R4: no protocol, DB schema, or `pair-tool-calls.ts` union change (`TaskMessage.Type`
  is a plain string; `status` stays a known kind).

## Acceptance Criteria

- [ ] AC1: `rg -n 'Content: "running"' internal/` returns nothing.
- [ ] AC2: a Go test fails if the `agent_start` branch forwards a `MessageStatus`
  (or any) message again.
- [ ] AC3: `layoutRounds([user, status "running", text "hi"])` → `activities: []`,
  `result === "hi"` (legacy row gone, no DB migration — the screenshot's shape);
  `layoutRounds([status "已开始执行", text "ok"])` → `activities: []` too (same
  shape; `round-layout.test.ts:155` rewritten accordingly);
  `layoutRounds([thinking "t", status "s", tool use])` → `[thinking, tool]`;
  `layoutRounds([status "a", status "b"])` → `[status, status]` (empty-round
  fallback still renders).
- [ ] AC4: `ActivityRollup` renders nothing for `activities: []` (already true —
  `ActivityRollup.tsx:36` — keep it covered by the MessageStream test).
- [ ] AC5: `go test ./...` and `cd desktop && npm run typecheck && npm test` pass.
- [ ] AC6: a manual "Hi" turn in the desktop app shows no「执行过程」block for a
  tool-less reply (verified on the dev server after restart).

## Out of scope

- Migrating/deleting existing `running` rows in the DB (R3 handles them at render time).
- Changing the `status` kind, its icon, or its rollup behaviour for other content.
- The unrelated uncommitted change in `desktop/electron.vite.config.ts`
  (renderer dev-server port 5173 / `strictPort`) — must be left out of this task's commit.
