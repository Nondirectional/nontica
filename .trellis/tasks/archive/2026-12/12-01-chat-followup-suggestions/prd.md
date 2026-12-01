# Chat follow-up suggestions

## Goal

After each completed assistant turn in a conversation, generate up to three suggested follow-up prompts (label + prompt) and render them as clickable pills under the reply, with a pending skeleton while generating and replay support when the conversation is re-opened — ported from Multica's chat quick actions.

## Decisions

- D1 (user, 2026-12-01): OFF by default; enabled per agent via an agent-level switch, same pattern as `extensions_inherit_pi`.
- D2: "Regenerate (换一批)" is deferred out of the MVP (scope change from the seeded description). A later task can add it on the same storage shape.
- D3: One generation per turn, latest wins, no history.

## Requirements

### Agent switch
- R1 Agent field `followup_suggestions` (bool, default false). Editable in the desktop agent dialog and via CLI (`--followup-suggestions` / `--followup-suggestions-disabled`). API round-trip: create echoes it; PATCH absent keeps the value; PATCH changes it.
- R1b The workspace agent (nino) follows the same switch; nothing is on by default.
- R1d The switch is read at claim time: a toggle that lands mid-conversation takes effect from the next claimed turn. Stored suggestions are never deleted by turning the switch off.

### Generation
- R2 Trigger: a conversation turn (task with conversation_id) reaches terminal state `completed`, and the agent switch was on at claim time. Failed / cancelled / timeout turns never get suggestions. Every completed turn is generated for (not latest-only).
- R3 Output: 0..3 items `{label, prompt}`. Labels: non-empty, ≤40 chars, in the conversation's language. Prompts: non-empty, ≤2000 chars, diverse (not rephrasings of each other). Near-duplicates removed, invalid items dropped. Parser tolerates a ```json fence and prose around the JSON; both `{"suggestions":[…]}` and a bare array are accepted. Valid JSON with zero valid items = "generated, nothing suggested"; unparseable output = failure (R5).
- R5 Failures are silent and non-fatal for the turn: pi error, timeout or unreadable JSON writes nothing, emits no event, never changes the turn's status. The client's pending skeleton clears after a bounded wait.
- R6 Cost control (one extra model call per completed turn, opt-in): same model as the turn; thinking forced off; no tools, extensions, skills or MCP; no session file is read or written; input = the last few turns of the conversation (text only, char-capped); bounded by a timeout.
- R7 Tail turns: older turns keep their suggestions and remain clickable in replay.

### Delivery and display
- R4 Clicking a suggestion submits its `prompt` as a normal user message (exactly as if typed; send immediately, full prompt shown in tooltip). While a live turn is streaming, every suggestion strip is inert.
- R8 Live delivery: a new workspace event carries task_id + the suggestions array; broadcast after commit.
- C1 Replay: the conversation replay response includes each turn's stored suggestions so re-opening a conversation shows them with no extra request. Older clients/servers stay compatible (extra fields are ignorable).
- R9 Safety: the generation run is daemon-side (the server never calls a model), does not count against agent/runtime concurrency, does not touch the conversation's pi session file, and is tracked so daemon shutdown waits/kills it.

## Acceptance Criteria

- [ ] AC1 Agent switch round-trips through the API: default false; create with true echoes true; PATCH absent → unchanged; PATCH false → false. (R1)
- [ ] AC2 CLI flags produce the correct create/update bodies. (R1)
- [ ] AC3 Agent dialog shows the switch (default off) and only sends it in the PATCH body when changed. (R1)
- [ ] AC4 Generation happens only for completed conversation turns whose agent had the switch on at claim time; a failed/cancelled turn or switch off → no run. (R2, R1d)
- [ ] AC5 The one-off run is launched with: no session, thinking off, the turn's model, no MCP/extensions/skills, an instruction file on disk, and the server-rendered excerpt as prompt. (R6)
- [ ] AC6 Parser table tests: fenced JSON, prose around JSON, bare array, empty, invalid items, duplicates, over-limit lengths, >3 items. (R3)
- [ ] AC7 Daemon endpoint validates (≤3, length limits, trimmed) → 400 on invalid; 409 when the task is not a completed conversation turn; idempotent (latest wins); broadcasts the event after commit. (R8, R5)
- [ ] AC8 Replay response carries `followup_suggestions` per turn; omitted when none stored. (C1)
- [ ] AC9 A generation failure (pi error / bad JSON / report error) never changes the turn's status and emits no event. (R5)
- [ ] AC10 Strip renders: nothing when no suggestions and not pending; skeleton while pending; pills otherwise; inert while busy; click → sendMessage(prompt) with the same 409 handling as the composer. (R4)
- [ ] AC11 Pending skeleton is seeded when a turn the client watched streaming completes with the agent's switch on; it clears on event arrival or at the deadline. (R5)
- [ ] AC12 Re-opened conversation shows stored suggestions from replay without extra requests; existing ConversationView selectors (`div[data-turn=assistant] + div`) still hold. (C1)
- [ ] AC13 Quality gates pass: go build/vet/lint + `go test -race`; desktop test + tsc.

## Out of scope (MVP)

- Regenerate (换一批) button/endpoint; global switch; suggestions in history/list pages; server-side AI calls; token usage accounting for the generation run; per-conversation override of the agent flag.

## Notes

- Technical design (daemon one-off pi run, JSONB column on task, two daemon endpoints, new UI event, client store) lives in design.md; execution plan in implement.md.
