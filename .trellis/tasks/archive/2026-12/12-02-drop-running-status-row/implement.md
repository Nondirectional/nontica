# Implement — drop the agent_start 'running' status row

Ordered checklist. Each step is independently verifiable; validation commands are
run from the repo root unless stated otherwise.

## 0. Pre-flight

- [ ] `git status` — confirm only `desktop/electron.vite.config.ts` is dirty (not
      ours; leave it alone). `.trellis/tasks/12-02-drop-running-status-row/` is the
      task dir.
- [ ] Baseline: `go test ./internal/agent/... ./internal/daemon/...` and
      `cd desktop && npm test -- round-layout` pass before any edit.

## 1. Backend — remove the producer (R1)

- [ ] `internal/agent/pi.go` `case "agent_start":` (currently `:442-443`): delete the
      `trySend(msgCh, Message{Type: MessageStatus, Content: "running"})` line; keep
      the `case` with a one-line comment explaining the event is deliberately silent
      (protocol boundary; watchdog refreshes `lastActivity` per parsed record at
      `pi.go:411`, independent of forwarded rows).
- [ ] `go build ./...` and `go vet ./internal/agent/` pass.
- [ ] AC1: `rg -n 'Content: "running"' internal/` → no matches.

## 2. Backend — guard test (R2, design §1)

- [ ] `internal/agent/pi_test.go`: add `TestPiAgentStartForwardsNoMessage`.
      - Read `pi.go` via `os.ReadFile("pi.go")` (test lives in the same package dir).
      - Locate `case "agent_start":`, take the text up to the next `\n\t\tcase ` (or
        end of switch); assert `!strings.Contains(branch, "trySend(msgCh")`.
      - Failure message: `agent_start must not forward a transcript row; it rendered as a meaningless「执行过程 · 共 1 条 / running」block in every tool-less turn (12-02-drop-running-status-row)`.
      - Also assert the `case "agent_start":` label was actually found (so a rename
        cannot silently make the test vacuous).
- [ ] `go test ./internal/agent/ -run 'TestPi' -v` → new test passes; temporarily
      re-add the `trySend` locally to confirm it fails, then remove again.

## 3. Frontend — status rows are a fallback (R3, design §2)

- [ ] `desktop/src/renderer/src/features/tasks/round-layout.ts` `layoutRounds`:
      - Track `statusIndices: number[]` in `case 'status'` (push the index the
        activity is about to occupy).
      - After the per-bucket item loop (before `current = null` / next bucket): if
        `statusIndices.length > 0 && (round.activities.length > statusIndices.length
        || round.result !== '')`, filter those indices out. The `result` clause is
        mandatory (design §2): the screenshot's turn is a tool-less reply whose only
        activity is the status row.
      - Update the file header + the `case 'status'` comment: status rows are kept
        only for an empty round (no other activity, no result).
- [ ] `desktop/src/renderer/src/features/tasks/round-layout.test.ts`:
      - **Rewrite** `collects status rows as status activities` (`:155`): the 11-30
        expectation (`[status, text]` → `[status]`) is superseded by R3 — assert
        `[]` and rename it accordingly (e.g. `drops a status row next to a reply`).
      - add `drops a legacy "running" status row once the round has a result` —
        `[user, status "running", text "hi"]` → `activities: []`, `result: "hi"`.
      - add `drops a status row interleaved with real work` —
        `[thinking "t", status "s", tool_use]` → kinds `['thinking','tool']`.
      - add `keeps every status row of an empty round` —
        `[status "a", status "b"]` → `['status','status']`.
- [ ] `MessageStream.test.tsx:153-180` (`collapses the activity list to the newest
      15 rows…`) builds 25 status rows **plus a `tool_use`** → after R3 the round
      has a real activity, so all 25 status rows are dropped and the test's
      premise (a 26-row list to collapse) disappears. Rewrite that test's fixture
      to **alternating `thinking` / `text`** rows (`i % 2`) + the tool row: 25
      consecutive `thinking` deltas merge into ONE activity (same-kind merge), so
      alternating kinds is what keeps one row per `步骤 i`. Windowing numbers stay
      identical (collapsed 15, header 共 26 条, expanded 26). Note this fixture
      change in the commit message.
- [ ] `cd desktop && npm run typecheck && npm test` pass (AC5 frontend half).

## 4. Validation gate (AC5)

- [ ] `go test ./...` from repo root.
- [ ] `cd desktop && npm run lint` (if present) — no new warnings in touched files.
- [ ] Dispatch `reviewer` via `acp_delegate` with the task context (per AGENTS.md:
      check → reviewer, not trellis-check).

## 5. Manual check (AC6)

- [ ] Restart the dev daemon + renderer; send "Hi" in a conversation; confirm a
      tool-less reply shows **no**「执行过程」block; open an **old** conversation and
      confirm legacy turns no longer show「执行过程 · 共 1 条 / ⓘ running」.

## 6. Finish (Phase 3)

- [ ] Spec update (`.trellis/spec/backend/quality-guidelines.md:77` message-kinds
      bullet: note `agent_start` forwards no row; frontend
      `component-guidelines.md:31-33`: status is fallback-only).
- [ ] Commit **only**: `internal/agent/pi.go`, `internal/agent/pi_test.go`,
      `round-layout.ts`, `round-layout.test.ts`, `MessageStream.test.tsx`
      (fixture rewrite, step 3), the two spec files, and the task dir.
      **Exclude `desktop/electron.vite.config.ts`.**

## Rollback points

- After step 1: revert `pi.go` (one hunk).
- After step 3: revert `round-layout.ts` + its test; the backend change is
  independently shippable (R1 alone fixes new turns).

## Risky files

- `internal/agent/pi.go` — the event loop is the heart of the pi backend; touch
  only the `agent_start` branch.
- `MessageStream.test.tsx:153-180` — the windowing test builds 25 status rows + 1
  tool row and asserts the collapsed window; R3 drops all 25 status rows, so the
  fixture must become thinking rows (step 3), not just an expectation tweak.
