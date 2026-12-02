# Hide the status-only activity block while a round is still streaming

## Goal

While a turn is still **running** and its (trailing) round has neither a result nor any thinking / tool activity yet, a status-only round — a legacy persisted `running` row written by an older daemon, or any `status` row an older daemon still forwards — renders the ActivityRollup header「执行过程 · 共 1 条」for the few hundred milliseconds (or, when the reply never arrives, indefinitely) until the first text delta lands and `12-02-drop-running-status-row`'s fallback rule kicks in. The block then vanishes, so the user sees it flash. Treat a status-only **trailing round of a running turn** as empty while it is streaming, so nothing flashes and nothing is lost.

## Background

- `desktop/src/renderer/src/features/tasks/round-layout.ts` `layoutRounds(messages)` drops a round's status rows once the round `hasRealWork` (`activities.length > statusIndices.length || result !== ''`). A round with `[status "running"]` alone keeps the block.
- `conversations/ConversationView.tsx` lays out the live turn with `layoutRounds(liveMessages)`; `tasks/MessageStream.tsx` `TaskTranscriptView` does `useMemo(() => layoutRounds(messages), [messages])`. Both callers already know whether the task is running (`active?.status === 'running'` / the `streaming` prop that `TaskDetail.tsx` / `IssueDetail.tsx` pass as `task.status === 'running'`).
- The `streaming` flag that reaches `RoundSegmentsView` is **not** "task running": `ConversationView` sets `streaming` only when `last.result !== ''`, and `RoundSegmentsView` gates the markdown cursor on `segment.result !== ''` — so the empty-result phase we need to cover is exactly where that flag is `false`. A separate "running" signal is required.
- Status rows have had **no producer** since `12-02-drop-running-status-row`; what remains is legacy persisted data and older daemons. The rule must stay a pure render-time fallback (no data migration).

## Requirements

- **R1 — Layout option.** `layoutRounds(messages, options?: { running?: boolean })`. When `running` is true, a **trailing** round whose only activities are status rows **and** whose `result === ''` drops those status rows too (becomes an empty round: `activities: []`, `result: ''`). Non-trailing rounds and non-running turns keep today's behaviour (a finished status-only turn still shows its block — there is nothing else to show).
- **R2 — Callers pass the real running state.** `ConversationView` passes `running: active?.status === 'running'` for the live turn; `TaskTranscriptView` / `MessageStream` accept an optional `running` prop (the task's `status === 'running'`) distinct from `streaming` (cursor on a non-empty result), and `TaskDetail.tsx` / `IssueDetail.tsx` pass it. No change to the `streaming` cursor semantics.
- **R3 — Stable keys.** The live turn's `nodeKey` in `ConversationView` must still change exactly on structure boundaries (the block disappearing is a boundary — stick-to-bottom may re-fire once); `RoundSegmentView` keys must not change between the hidden and revealed states of the same round.
- **R4 — No flicker of the user bubble.** The user row of the round and the synthesized queued-turn bubble are unaffected; only the status rollup is hidden.
- **R5 — Tests.** `round-layout.test.ts`: running + `[user, status]` → `[]` activities; running + `[user, status, text "hi"]` → `[]` / `"hi"` (already true, pin it); not running + `[user, status]` → `[status]`; running + `[user, status, tool_use]` → `[tool]` (already true); running with a **non-trailing** status-only round (`[user, status, user, text]`) → first round keeps `[status]`. Component test (ConversationView or MessageStream): a running task whose only rows are `user` + `status` renders no「执行过程」header and no `data-round` activity; after a `text` row arrives the reply renders; after the task completes with no text the block is back (legacy behaviour).
- **R6 — Docs.** Frontend `component-guidelines.md` §Message stream: the status fallback rule gains the running-trailing-round clause and the `running` vs `streaming` distinction.

## Acceptance results (12-02)

- **AC1** round-layout.test.ts「drops a status-only trailing round of a running turn (AC1)」+ MessageStream.test.tsx「hides the status-only rollup of a running task (AC1)」(no「执行过程」header, no `[data-activity-list]`, no `[data-activity]`, user bubble intact). Red-test verified by the reviewer: flipping `trailingAndRunning` to false fails exactly these 2 cases.
- **AC2** 「keeps the same status-only round when the turn is not running (AC2)」+「keeps the status-only rollup when the task is not running (AC2)」(covers `running={false}` and an omitted prop). When a task finishes, `running` flips false with the same messages and the TaskTranscriptView comparator (`prev.running === next.running`) re-lays out, so the block returns.
- **AC3** Pins「running + [user, status, text] → [] / result」and「running + [user, status, tool_use] → [tool]」; RoundSegmentsView's `streaming === true && index === lastIndex && segment.result !== ''` and ConversationView's streaming derivation are byte-identical to before (reviewer check 4).
- **AC4** 「leaves a NON-trailing status-only round untouched (AC4)」: `[user, status, user, text]` + running → round 0 keeps `[status]`.
- **AC5** `npx tsc --noEmit -p tsconfig.json` No errors; vitest tasks+conversations+issues 22 files / 247 passed (baseline 239, +8 new cases, no existing case changed).
- **AC6** .trellis/spec/frontend/component-guidelines.md §Message stream: `layoutRounds` signature + running-trailing-round clause, `TaskTranscriptView({ messages, streaming?, running? })` memo contract, `running` vs `streaming` distinction in the Streaming cursor bullet, `StitchedTurn` field list.

## Non-goals

- No daemon / server / protocol change; no migration of persisted `status` rows.
- No new "thinking…" typing indicator for the empty-result phase (a separate UX task; today nothing is shown between the user bubble and the first delta, and this task keeps that).

## Acceptance Criteria

- [x] **AC1** A running turn whose last round is `[status]`-only with empty result renders **no** ActivityRollup header (unit + component test).
- [x] **AC2** The same rows for a **non-running** turn still render the block (legacy finished turn stays visible).
- [x] **AC3** The first text / thinking / tool activity of the round renders exactly as before; the markdown cursor semantics (`streaming`) are unchanged.
- [x] **AC4** Non-trailing status-only rounds are untouched.
- [x] **AC5** `tsc` clean; vitest for `features/tasks` + `features/conversations` green; existing `round-layout.test.ts` / `MessageStream.test.tsx` / `ConversationView.test.tsx` cases unchanged in count (new cases only).
- [x] **AC6** Spec updated (R6).
