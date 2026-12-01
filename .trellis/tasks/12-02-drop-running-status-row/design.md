# Design — drop the agent_start 'running' status row

Lightweight-plus task: two small code changes (one Go line, one TS fold rule) plus
tests. Design notes are short because the scope is; everything here exists so the
implementer does not have to re-derive the decisions.

## 1. Backend — remove the producer (R1) and make it testable (R2)

### Change

`internal/agent/pi.go` `Execute`, the event `switch` (`pi.go:435-480`):

```go
case "agent_start":
    trySend(msgCh, Message{Type: MessageStatus, Content: "running"})
```

→ delete the `trySend`. Keep an explicit `case "agent_start":` with a comment so the
reader knows the event is deliberately silent (the idle watchdog already refreshes
`lastActivity` per parsed record at `pi.go:411`, independently of forwarded messages —
the status row was never what kept a long-running turn alive).

### Testability

The `switch` is inline inside `Execute`, so a unit test cannot feed it an
`agent_start` event. Options considered:

- **Extract the whole switch** into `handlePiEvent(evt) []Message` — big refactor
  (the branch mutates `output`, `textBuffer`, `finalStatus`, …) for a two-line fix;
  rejected.
- **A helper that always returns nil / a control-event table** — pins nothing real
  and is a smell; rejected.
- **Source-level guard test** — chosen. The daemon's forward path
  (`taskMessageFromAgent`, `daemon.go:990`) is pure but never filters, so the pin
  belongs in `internal/agent` next to the branch it guards.

Concretely: delete the `trySend` line (R1) and add
`TestPiAgentStartForwardsNoMessage` in `internal/agent/pi_test.go`: it reads `pi.go`,
isolates the `case "agent_start":` branch (text between it and the next `case`),
and asserts it contains no `trySend(msgCh`. It is a lint-shaped test, but it is the
only thing that actually fails when someone re-adds the row, and it documents the
decision where the next editor looks. ~15 lines, no production refactor.

Trade-off: a source-grep test is brittle to formatting; acceptable because the
branch is 1–3 lines and the failure message tells the developer exactly what to do.

## 2. Frontend — status rows are a fallback for an empty round (R3)

### Rule

In `round-layout.ts` `layoutRounds`, per round:

> Keep `status` activities **only if, at the end of the round, the round has no
> thinking / tool / text activity AND `round.result === ''`.** Otherwise drop them.

Keyed on **both** other activities and `result`. The `result` part is essential:
a tool-less round (D4) puts all its text in `result`, so `[user, status "running",
text "hi"]` — the screenshot's exact shape — has no non-status *activity* at all;
keying on activities alone would leave the `running` row in place and the bug
unfixed.

### Implementation

Two-pass, no new allocations in the hot path:

1. During the fold, record `statusIndices: number[]` (indices into
   `round.activities`) instead of changing the push.
2. After the item loop: if `statusIndices.length > 0 && (round.activities.length >
   statusIndices.length || round.result !== '')` → remove those entries
   (`round.activities = round.activities.filter((_, i) => !drop.has(i))`).

`current` (the text/thinking merge cursor) is unaffected: status never touched it
before (`case 'status'` does not assign `current`), and dropping the rows
post-hoc does not change merge results.

### Cases

| Input (one round)                              | activities after       | result      |
|------------------------------------------------|------------------------|-------------|
| `user, status "running", text "hi"` (screenshot) | `[]`                 | `"hi"`      |
| `status "已开始执行", text "ok"` (old test :155)  | `[]`                 | `"ok"`      |
| `thinking "t", status "s", tool use, text "r"`  | `[thinking, tool]`    | `"r"`       |
| `status "a", status "b"` (pi died before content) | `[status a, status b]` | `""`      |
| `user, tool use, status "running", tool result` | `[tool]`              | `""`        |

### What does not change

- `pair-tool-calls.ts` union — `status` stays a `StreamItem` kind (R4).
- `ActivityRollup.tsx` — `activities.length === 0 → null` already (`:36`); header
  still renders for status-only rounds.
- `error` rows — still extracted to `errors[]`, untouched.
- `ConversationView.nodeKey` — `${rounds}:${last.activities.length}:${result?1:0}`;
  dropping a status changes `activities.length` for legacy turns, which is fine
  (replay turns carry `nodeKey: ''`; only the live turn uses it, and the live turn
  no longer receives the row at all after R1).

### Test fixtures affected

- `round-layout.test.ts:155` `collects status rows as status activities` —
  rewritten to the new rule (`[status, text]` → `[]`); a sibling case pins the
  status-only round (`[status a, status b]` → both kept).
- `MessageStream.test.tsx:153-180` (windowing) — 25 status rows + a tool row would
  collapse to 1 row under R3. The fixture becomes **alternating `thinking` / `text`**
  rows (`i % 2`), because 25 consecutive `thinking` deltas merge into ONE activity
  (same-kind merge) — alternating kinds keeps one row per `步骤 i`; the tool row
  stays as anchor, all numeric assertions (15 / 共 26 条 / 26) unchanged.

## 3. Compatibility / rollout

- No protocol or DB change. Old rows stay in `task_message` as `type='status'`; they
  are simply folded away at render time.
- Daemon and server can be upgraded in any order: the daemon simply stops sending
  one row type; the server already accepts any `type` string.
- Rollback = revert the two files; no data to undo.

## 4. Tests to add

- `internal/agent/pi_test.go`: `TestPiAgentStartForwardsNoMessage` (source guard).
- `desktop/src/renderer/src/features/tasks/round-layout.test.ts`: rewrite `:155`
  for row 2 of the table, add `it` blocks for rows 1, 3 and 4.
