# Quality Guidelines

> Code standards and review checklist for nontica (Go). Everything here was learned the hard way during `pi-scheduler-mvp`; see "Review findings that became rules" at the end.

---

## Toolchain

```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin   # Go 1.26.9 is not on the default PATH
go build ./... && go vet ./... && golangci-lint run ./...   # gate: 0 issues
DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./...
```

- `.golangci.yml` enables `errcheck`, `govet` (incl. `shadow`), `staticcheck`, `ineffassign`, `unused`. Do not add `//nolint` without a one-line reason.
- Go must be installed from `https://golang.google.cn/dl/` (go.dev times out from this network). `GOPROXY=https://goproxy.cn,direct`, `GOSUMDB=sum.golang.google.cn` are persisted via `go env -w`.
- Any `go install` / `go get` inside an automated run needs an explicit `timeout` and must **not** pipe through `| tail` (a silent 5 minutes trips the no-output watchdog).

---

## Project layout

```
cmd/server          HTTP + WS server (chi), runtime sweeper
cmd/nontica         CLI: daemon start | daemon autostart | task … | agent … | runtime list
cmd/migrate         embedded SQL migrations runner
internal/protocol   wire types shared by server and daemon (JSON tags are the contract)
internal/handler    HTTP handlers (human API + daemon API); no business transactions here
internal/service    transactional task state machine (claim, retry, fail)
internal/daemonws   WebSocket hub (zero DB access; heartbeat logic injected)
internal/uiws       human-side WebSocket hub (GET /api/workspaces/{wid}/ws; zero DB access, snapshot/subscribe injected, per-workspace fan-out)
internal/daemon     the machine agent: poll loop, pi execution, outbox, cancel watcher
internal/agent      Backend interface + pi RPC implementation (stdlib only)
pkg/db/queries      sqlc sources      pkg/db/generated  sqlc output (committed)
```

Dependency direction: `handler → service → db`; `daemonws` must not import `handler` (inject `HeartbeatHandler` instead); `uiws` likewise takes a `SnapshotFunc` / `SubscribeHandler` instead of importing `handler`. `internal/agent` must stay import-free of the rest so it can be tested alone.

---

## Attribution (license requirement)

Multica is Apache-2.0 + additional conditions (Multica License). Internal use is free, but condition (c) requires retaining notices. Therefore:

- Every file ported from Multica carries a header like
  `// Adapted from multica server/internal/daemon/wakeup.go (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.`
- Original files (handlers, CLI, tests) need no header.
- `README.md` and `LICENSE` both state "基于 multica" with the link. Keep it that way.

---

## Conventions

### Errors and status codes (daemon API)

| Situation | Response | Daemon action |
|---|---|---|
| claim generation mismatch / cancel requested before start | 409 `task claim is stale` / `task cancel requested` | drop the task, release the slot (optionally cancel-ack) |
| complete/fail/cancel-ack on an already-terminal task | **200** + current row | delete the outbox record (idempotent) |
| 4xx other than 408/429 | permanent | outbox counts toward quarantine (3 rejections ≥ 10 min) |
| **426** `daemon version <v> is too old` + `Retry-After` + `X-Nontica-Min-Daemon-Version` (since 12-09-release-version-foundation) | permanent, **but handled before the outbox**: `doJSON` returns `*upgradeRequiredError`, `IsPermanent` is true, `postJSONRetry` does **not** fast-retry | register / claim / WS-dial paths **wait `Retry-After` (default 60s) and retry, never return, never exit** — see §版本与兼容闸门 |
| 5xx / network | transient | retry with backoff |

Never make a 409 mean "permanent failure" for a terminal report; that was the cancel-ack wedge. Never make a 426 reach the outbox either: it is not a per-task verdict, it is the server refusing the daemon as a whole.

### Cancellation semantics

- **Two-phase**: `cancel_requested_at` first, `cancelled` only after the daemon acks. The status stays `running` while pi is being killed so the UI never shows "cancelled" with a live process.
- Any retry path must check `cancel_requested_at IS NULL`; a cancelled task must never spawn a retry child.
- When the daemon itself shuts down (SIGTERM), interrupted tasks are reported as `failed(runtime_recovery)` — retryable — **not** `agent_error`.

### Process handling (pi)

- Always `Setpgid` + kill the whole group: SIGTERM → 2 s grace → SIGKILL. Track `Session.Pid` so a shutdown timeout can still SIGKILL.
- stdout of an RPC child must be read until EOF; closing it early makes pi die with `EPIPE` (verified on pi 1.6.0).
- Prompt goes over stdin as a `prompt` command, never argv. stdin stays open in RPC mode and is closed exactly once (`sync.Once`).
- Terminal state is `agent_settled`, not `agent_end`. A turn ending with `stopReason=error` gets a 10-minute grace window because pi retries internally with the same stopReason.
- **Message kinds** (`internal/agent/agent.go`): `text` (one `Message` **per pi delta** — the final reply's typewriter effect depends on that granularity, so never buffer it; the renderer's `round-layout.ts` re-groups the deltas), `thinking` (**one `Message` per LINE since `12-09-run-load-more-count`** — see the「Thinking 粒度」bullet right below), `tool_use` / `tool_result` (per tool call), `status` / `error` (run-level), and `user`. `user` rows are produced **only** from pi's stdout `message_start` with `role: "user"` (`pi.go` `userMessageFromStart`, content via `piUserMessageText`), never from the request side: that single hook covers the initial prompt and every steer, reports the text pi actually queued (an input handler may rewrite a steer), and a `handled` (consumed) steer correctly produces no row. `protocol.TaskMessage.Type` is a plain `string` with no whitelist anywhere on the server, so a new kind needs no protocol/DB change — but the renderer's `pair-tool-calls.ts` must learn it or it renders as a status line (see frontend component-guidelines §Message stream). **`status` has no producer since `12-02-drop-running-status-row`**: pi's `agent_start` is deliberately silent (protocol boundary only) — the idle watchdog refreshes `lastActivity` per parsed record (`lastActivity.Store` above the event switch in `pi.go`), so it never depended on a forwarded row, and a「running」row here rendered as a meaningless「执行过程 · 共 1 条」block in every tool-less turn; `TestPiAgentStartForwardsNoMessage` (source guard over the `agent_start` branch) pins that. Do not re-introduce a status row for liveness — add a dedicated signal instead. `TestPiUserMessageReported` pins the event shape (string content, `[{type:"text",text}]` content, `role=assistant` → nothing, malformed → nothing).
- **Thinking 粒度 = 每行一条（since `12-09-run-load-more-count`; 修订了本条「do not buffer here」的旧措辞——那条规则是为 `text` 的打字机效果立的，thinking 被一并带入，结果每 delta 一行、一个 run 几千行 `task_message`，而渲染层只把它们合成一两个「执行过程」块，`RunBlock` 的「加载更多（前 N 条）」动辄数千）。**
  - **Signature** (`internal/agent/pi_thinking.go`, stdlib only): `drainPiThinkingLines(buf *strings.Builder, delta string) []string` appends the delta and returns every COMPLETE line it closes, **each element keeps its trailing `\n`**; the unterminated tail stays in `buf`. `flushPiThinkingLines(buf) []string` returns that tail (non-empty only) and empties the buffer. `piThinkingLineMaxBytes = 8192`: a tail with no `\n` that reaches the cap is force-emitted at a **UTF-8-safe cut** (`piThinkingCut`: back up from byte 8192 to the nearest rune start, lower bound **1** — never 0, or the caller's loop spins forever on non-UTF-8 input), and a delta larger than the cap is cut repeatedly. Returns `nil` (not an empty slice) when there is nothing to send.
  - **Wiring in `pi.go`** (5 places, pinned by the source-guard test `TestPiThinkingDeltaBuffered`): `var thinkingBuffer strings.Builder` beside `textBuffer`; `thinking_delta` → `for _, line := range drainPiThinkingLines(&thinkingBuffer, d) { trySend(…Content: line) }`; `thinking_end` → `flushPiThinkingLines` (**the event's authoritative `content` is deliberately NOT read** — `task_message` is append-only with no update path, so a「replace with authoritative」design needs a new protocol field + renderer de-dup for a rare provider-correction case; `text_end` is ignored today for the same reason and `Result.Output` holds the authoritative copy); `turn_start` → flush **BEFORE** `output.Reset()` / `textBuffer.Reset()` (text's Reset deliberately drops its tail — final reply keeps only the last turn — and is untouched; thinking must emit the previous turn's unterminated last line first or it is lost); end of stream → flush right after `flushPiTextBuffer`. `thinking_start` / `message_end` / `agent_end` / `error` need no handler: `thinking_end` covers the block boundary (pi's Anthropic / OpenAI-completions providers emit it on `content_block_stop` / `finishBlock`, including the error path), `turn_start` and the end-of-stream flush are the safety nets.
  - **Contract**: concatenating every emitted element in order reproduces the delta stream byte-for-byte — the renderer's `round-layout.ts` joins consecutive thinking rows with NO separator, so the display is identical to the old per-delta rows. Because a new row lands every time a `\n` arrives, `ActivityRollup`'s `thinkingSummary` (last non-empty line) keeps following the live reasoning — the reason line-buffering (A2) was chosen over「one row per block」(A1), which would leave the 执行过程 empty for the whole block. `\r\n` is not special-cased (`\n` ends the line, `\r` travels; `thinkingSummary` trims).
  - **Validation / failure matrix**: delta empty → nothing; delta is legal UTF-8 (guaranteed — `json.Unmarshal` into `string` normalises every invalid sequence, verified: raw `0x80` → `c2 80`, lone surrogate → U+FFFD) → cut never splits a rune; non-UTF-8 tail (unreachable from `pi.go`, reachable from a direct call) → 1-byte chunks, loop still terminates; `msgCh` full → `trySend` drops that row (pre-existing semantics; a flush is at most ONE row because the tail is always < 8 KiB, and total row count drops by 1–2 orders of magnitude, so drops are rarer than before).
  - **Tests** (`pi_thinking_test.go`, table-driven): `"第一行\n第二"`, `"行\n\n"`, `"第三行"` → `["第一行\n"]`, `["第二行\n", "\n"]`, nil; flush → `["第三行"]`; `Join === original`. 10 000 × `"x"` → every chunk ≤ 8192, lossless; 20 000 × `"y"` → 3 chunks; `"中"`×5000 → first chunk 8190 bytes (2730 whole runes), `utf8.ValidString` per chunk; `"\x80"`×8202 → 11 chunks, terminates. The source guard must be checked by **mutation** when touched: rename the range variable (`Content: chunk}`) and swap the `turn_start` order — both must fail (the first version of the guard passed the rename because the branch's own comment contained `drainPiThinkingLines`; the guard now strips `//` comments and matches `Content: <ident>` with `piDirectSend`, and cuts a branch at the same-indent `case` **or `}`** so the inner switch's last case does not swallow the outer one).

### Execution directory (since 11-27-no-worktree)

- The agent runs **directly in `task.Cwd`** (`daemon.go` `handleTask`: `workDir := strings.TrimSpace(task.Cwd)`; empty → fail with `agent_error` / `task has no cwd`). nontica never runs `git worktree add`, never deletes a worktree or a branch, never inspects whether cwd is a repository. The former `internal/execenv` package (branch-per-task worktrees + cleanup) was removed on purpose: worktree/branch policy belongs to the user (point `cwd` at a prepared worktree) or the agent (open one itself when the instruction says so).
- `workspaces_root` therefore only hosts the terminal-report outbox (`.pending-terminal-reports/`) and logs; `task.work_dir` / `TaskResult.work_dir` keep their wire names but mean "directory pi ran in", which now always equals `cwd`.
- Cost, accepted: two concurrent tasks on the same repo see each other's edits. Do not re-introduce a daemon-side worktree layer to fix that — document it and let the caller isolate via a separate project whose `root_path` is a prepared worktree.
- **Since 11-29-workspace-project `task.cwd` is a derived snapshot**: the server fills it from `project.root_path` at insert time (`CreateTask` / `CreateIssue` / the comment-dispatch run creator `createRunFromComment`), the request bodies have **no** `cwd` field and a body that nevertheless carries the key is rejected with 400 `cwd is derived from project; send project_id instead` (silently ignoring it would make a CLI user believe an override took effect). `handleTask` additionally `os.Stat`s the directory **before** `StartTask`: a missing / non-directory `root_path` (existence is deliberately not validated at create time, PRD W6) fails with `agent_error` / `project root_path does not exist on this runtime: <path>` instead of a bare `fork/exec` error.

### Supplement delivery (since 11-28-task-observability)

- A supplement is offered to the daemon as `daemon:task_supplement_available` (`protocol.TaskSupplementAvailablePayload{TaskID}`), a **content-free hint** like `task_available` / `task_cancelled`. The daemon never takes content from the socket; it calls `POST /api/daemon/tasks/{id}/supplements/claim` to fetch pending rows (initial call right after subscribe, then on every wake).
- The per-task wake lives in `internal/daemon/wakeup.go` `taskSignal` (the former `cancelBroadcaster`, renamed because it now serves both the cancel watcher and the supplement poller): `Subscribe(taskID)` returns a single-use channel closed by `Trigger(taskID)` or `Broadcast()`. `supplementLoop` (`daemon.go`) keeps a **30s** fallback ticker (`supplementFallbackInterval`), so a lost hint costs at most one ticker period.
- Routing: `readTaskWakeupMessages` routes by `payload.TaskID`; a missing/empty task id (server could not route) falls back to `supplementSignal.Broadcast()` so every running task polls and converges. Test: `internal/daemon/wakeup.go` / `wakeup_supplement_test.go`.
- This is the same content-free-hint design as the claim/cancel paths and requires **no wire change** — only the daemon consumes the event it was already receiving but ignoring.

---
### The pi RPC prompt frame (since 12-13-conversation-attachments)

- The initial prompt is one stdin JSONL command built in `internal/agent/pi.go`. It used to be a `map[string]string`; it is now a struct because `map[string]string` **cannot carry an `images` array at all** — that type choice, not any protocol limit, was what blocked attachments.
- `{"id":…,"message":…,"type":…,"images":[…]}` — **field order is `id`, `message`, `type`, `images` on purpose.** Go marshals struct fields in declaration order while a `map[string]string` marshals keys alphabetically, so this order keeps a text-only turn byte-for-byte identical to the pre-12-13 command. `images` is `omitempty`, so it is absent (not `null`) when there are none. `TestPiPromptFrameCarriesImages/no_images` asserts on the **raw string**, not on parsed JSON — parse-then-compare would not catch a reordering.
- `agent.ImageContent{Type:"image", Data, MimeType}` is pi's own wire shape (`docs/rpc-commands.md` "With images"). It lives in `internal/agent` and the daemon maps `protocol.TaskContextFile kind=image` onto it — `internal/agent` still imports nothing else from the repo.
- Only the **initial prompt** frame carries images. The steer frame (`pi_supplement.go`) is untouched: the conversation page cannot send while a turn is running (the composer's `busy` guard plus the server's 409), so there is no steer-with-images path. pi's own `steer` / `follow_up` commands do accept `images`, so a future task can add it — the frame just has to become a struct the same way.
- `piUserMessageText` (`pi_supplement.go`) parses the `message_start` echo of the user message. It **ignores image parts** and returns `[图片]` only when the content would otherwise be empty (an image-only prompt): the transcript row must carry exactly the prompt text, because the user bubble also renders from `task.prompt` when the turn is queued or died before its first row — a `[图片]` suffix would make the two paths disagree. The non-empty fallback exists because `task_message` inserts `NULLIF(content,'')`, which would drop the row.

---
### Agent instruction & task brief delivery (since 11-27-pi-capabilities)

Contract — two `--append-system-prompt <file>` arguments, nothing else:

```go
// internal/agent/agent.go
type ExecOptions struct {
    ...
    // AppendSystemPrompts lists text files appended to Pi's system prompt via
    // --append-system-prompt, in order. Files are owned by the caller and must
    // be removed by it after the run.
    AppendSystemPrompts []string
    // Env lists extra environment variables ("KEY=VALUE") for the pi child
    // process. NONTICA_* entries may only arrive here: pi.go strips any
    // NONTICA_* variables the daemon process itself carries, so opts.Env is
    // the single sanctioned source for the run's NONTICA_* contract.
    Env []string
    // Skills are extra skill paths passed as one --skill <path> each (agent-level
    // skills stored on the agent row; absolute paths on the runtime).
    Skills []string
    // MCPExtensionPath, when set, drops --no-mcp and loads the extension at
    // that path plus the builtin MCP support it needs. The file registers the
    // agent's servers through pi.registerMcpServer. The daemon passes a path
    // unpacked from go:embed assets; per-run server config travels in Env as
    // NONTICA_MCP_SERVERS instead.
    MCPExtensionPath string
    // InheritPiMCP, when true and MCPExtensionPath is empty, also drops
    // --no-mcp: pi then connects whatever its builtin MCP extension finds in the
    // daemon user's ~/.pi/agent/mcp.json and the trusted task directory's
    // .pi/mcp.json, with the exposure those entries declare. Nontica neither
    // reads nor filters that list.
    InheritPiMCP bool
    // InheritPiExtensions, when true, drops --no-extensions: pi then loads the
    // runtime user's ~/.pi/agent/extensions and the task directory's
    // .pi/extensions, the settings 'packages' list, builtin extensions and
    // extension-implemented hooks. Enabled for all agents. --approve does not
    // imply it.
    InheritPiExtensions bool
}
```

- `buildPiArgs` order for agent tasks (`TestPiArgs`) is `--mode rpc` → session → `--approve` → explicit issue tools when applicable → non-empty `--skill <path>` entries → model → thinking → prompt files → extra args. Pi discovers user and trusted project skills, settings, prompts, MCP and extensions. Both inheritance flags are true. Omit `--no-extensions`, `--no-mcp` and explicit `-e builtin:mcp` in this mode. Keep the low-level flag branches for older servers and auxiliary processes. Never change the zero-value `ExecOptions` defaults to implement Agent policy.
- The daemon (`internal/daemon/daemon.go` `handleTask`) writes the files **after** the execution directory is resolved (see §Execution directory) and — **since 12-13-conversation-attachments — after `StartTask`, immediately after `writeContextFiles`**: `writePromptFiles(taskLog, task, briefOptions, dropped)` → `[brief.md, agent-instruction.md?]` under `os.MkdirTemp("", "nontica-prompt-")`, mode `0600`, `defer removePromptFiles(taskLog, files)`. The brief is always written (git worktree or not); the instruction file only when `task.AgentInstruction != ""`. Both cleanup helpers take the `task_id`-bound logger so a leftover is attributable. **Why the move (12-13):** the brief must know which `kind: "image"` attachments the daemon actually handed to the model (so it can say "already provided visually, do not read it again") and which it downgraded; that verdict only exists after `writeContextFiles` ran, and `writeContextFiles` must stay after a successful `StartTask` so a stale claim touches nothing. The trade is that a prompt-file write failure now lands as `running → failed(agent_error)` instead of never starting — the same shape `writeContextFiles` already had. Do not move `writePromptFiles` back in front of `StartTask` without solving the `dropped` dependency first.
- Why files instead of argv text: pi's `resolvePromptInput` reads a flag value **as a file when the string happens to name an existing path**, so instruction text passed inline could be swapped for a file's contents; a path we created is unambiguous. Why not the worktree's `AGENTS.md` (the pre-11-27 behaviour): pi loads the repo's own `AGENTS.md` from cwd and every ancestor and the old `ensureAgentsFile` returned early when one existed, so the brief vanished on exactly the repos that had conventions; `--append-system-prompt` is additive and lands **after** `project_context` in the assembled prompt (repo conventions → nontica brief → agent instruction).
- Why not `--system-prompt`: it **replaces** the whole default preamble (tool docs, safety text). Never use it for agent instructions.

#### Agent skills and Pi inheritance (12-17-agent-inheritance)

- Keep agent `skills` as an array of absolute paths on the runtime. POST/PATCH validate at most 20 trimmed paths. PATCH omission preserves the list, `[]` clears it. The CLI accepts repeated `--skill` and the desktop compares parsed lines. `ClaimedTask.AgentSkills` and the command snapshot carry paths for Pi to resolve.
- The server owns the effective configuration for **all** Agents, including existing rows and Nino. HTTP, WS snapshots and upserts expose `{"mcp":[],"mcp_enabled":true,"mcp_inherit_pi":true,"extensions_inherit_pi":true}`. Use `agentMCPSnapshot(agent.Skills)` for the response, claim and command request. Reading `agent.McpEnabled` directly would reapply historical switches. Both wire payloads must send three true flags and omit the custom server list. Check both paths with a seeded row containing false flags and a nonempty list. Keeping only the switches fixed would execute previously disabled commands.
- Pi resolves the runtime user's `~/.pi/agent/mcp.json` and trusted project’s `.pi/mcp.json`, with its own exposure settings. It also loads extensions from user and project directories, hooks, settings packages and builtins. These can run code with the runtime user's permissions. Never copy an Agent's historical servers into Pi configuration. The daemon still understands legacy server payloads. Only those may need `nontica-mcp.js` or `NONTICA_MCP_SERVERS`.
- The desktop form and CLI omit the four legacy inputs. The CLI no longer prints MCP/EXT columns. Legacy requests cannot override the fixed policy. Preserve stored server credentials on edits and never echo them. See [PATCH rules](database-guidelines.md#partial-update-with-clear-semantics-patch-endpoints).

- `ClaimedTask.AgentInstruction` (`agent_instruction`, `omitempty`) is the only wire addition; old daemons ignore it, a new daemon against an old server just runs without instructions. Config changes apply to **newly claimed tasks only** — pi's RPC surface has no command to change the system prompt of a running process (`research/pi-capabilities.md` D).
- `agentResponse.Instruction` is `*string` + `omitempty`, and NULL and `''` both render as absent (`instructionPtr`). `PATCH /api/agents/{id}` broadcasts `ui:agent` **after** the row is written, exactly like `POST`.
- End-to-end proof recipe (fake pi captures argv): point `pi_executable` at a script that appends `sys.argv[1:]` to a log file and answers the RPC `prompt` with `message_start/update/end` + `agent_end` + `agent_settled`; run the daemon with `HOME=<scratch>` so `~/.nontica/daemon.id` and the session dir are isolated. A **real** pi under an isolated `HOME` fails with `provider_auth` because credentials live in `~/.pi/agent/models.json` (there is no fallback) — set `PI_CODING_AGENT_DIR=$HOME/.pi/agent` for that process to reuse the real credentials read-only.

#### Issue runs: brief, session, tools (since 12-03-issue-as-thread)

- An issue run is a task with `issue_id` set, created only by `Handler.dispatchComment` (`createRunFromComment`, `source='api'`, `trigger_comment_id` = the member comment) or by the idle scheduler (`enqueueIssueRun`, `source='auto'`, `trigger_comment_id` = the first comment). **There is no `POST /issues/{id}/runs` any more** — the handler is a 404 tombstone pointing at `/comments`; CLI `issue run` is a hidden alias of `issue comment add`.
- **Brief**: `taskBrief` gets an `issue` branch (`briefOptions.issue`) placed after the plain-task branch — conversation turns (`ConversationID != ""`) keep their branch even when both ids are set. An issue run never sees the "scheduled" header (`taskBriefHeader`) because the agent is resuming a topic, not being handed a job; `unattended` (auto run) appends `taskBriefUnattended`. `issueToolsEnabled = (ConversationID != "" || IssueID != "") && HumanToken != ""` so issue runs get the same tools as a conversation turn.
- **Session**: `sessionPathFor` prefers `ClaimedTask.IssueSessionPath` (the server's `issue.session_ref[agent_id]`, see database-guidelines § Issue thread) → `~/.nontica/pi-sessions/<name>`. **Degrade**: `handleTask` wraps `Execute` in `executeTaskAttempt`; when `IssueSessionPath != ""` and an attempt errors, log `Warn(task_id, old_session_path, new_session_path, error)` and retry **once** with `issueDegradeSessionPath(home, task)` = `issue-<issue_id>-<agent_id>-<task_id>.jsonl`. The trigger is "Execute returned an error" — never a match on the error text (pi's messages differ by version). A first run (`IssueSessionPath == ""`) is not retried. Every terminal report carries `session_file = filepath.Base(path actually used)` through the `sessionFile` parameter of `finishTask` / `interruptedFailure`; the eight pre-`Execute` failure points send `""`.
- **Tools** (`internal/daemon/issue_tool_extension.go`): `IssueToolConfig{IssueID, TaskID}` → JS `currentIssueId` / `currentTaskId`. `run_issue` posts `POST …/issues/<id>/comments {body, agent_id}` (`body` required; `agent_id` = this run's agent), renders `Comment left on issue X` / `Run <dispatch> on issue X` from the response `dispatch` only. Self-reference (`issue_id === currentIssueId`) returns an **`isError` tool result** (`this run belongs to that issue; reply in your final message instead`) — readable guidance for the model, no recursion, no network. `create_issue`'s trailer is chosen in JS: `\n\n来源：对话 <conversationId>` for a conversation turn, `\n\n来源：run <currentTaskId>` for an issue run; the strip uses `indexOf('\n\n来源：')` so both shapes are removed before the description becomes the issue's first comment.

#### Conversations (since 11-29-agent-chat)

- **Model**: a conversation is a remembered sequence of task turns inside one project — or at the **workspace level** when `project_id IS NULL` (since `11-30-projectless-conversation`: a fresh workspace has no project yet, and that is exactly when the user wants the agent's help). `conversation(workspace_id, project_id NULLABLE, agent_id, title, archived_at)`; `task.conversation_id` (FK `ON DELETE SET NULL`); `task.project_id` is nullable too and NULL **only** for the turns of a project-less conversation. Migration 010 taught the three cross-table triggers to pass a NULL project through (`task_project_workspace_check`, `assert_conversation_project_workspace` return early on `NEW.project_id IS NULL`; `assert_task_conversation_project` accepts `c.project_id = NEW.project_id OR (both NULL)`). The agent is **fixed** at creation (`CreateConversation` → `resolveAgentForTask`: explicit → project default (skipped when `project == nil`) → Nino) and every turn is an ordinary task row with `source='api'`, `cwd = project.root_path` or, for a project-less turn, `workspaceCwd(ws.ID)` = `<workspaces root>/<workspace_id>` (`internal/handler/paths.go`; `NONTICA_WORKSPACES_ROOT` overrides `~/.nontica/workspaces`, which is also the daemon's default; without HOME and without the override the derivation fails with `ErrNoHomeDir` and the send answers 503 "workspaces root is not configured on this server" — never a silent relative-path fallback, matching the daemon's own hard error), derived by the server (the daemon never invents a cwd, it only `MkdirAll`s the one it was given, and only for a turn without a project — a project task with a missing `root_path` still fails with `project root_path does not exist on this runtime`). `conversationResponse.project_id` / `taskResponse.project_id` are `*string` (null = project-less). No second execution path.
- **Guards live inside the transaction**: `SendMessage` opens `GetConversationForUpdate` (FOR UPDATE) before `ConversationHasActiveTask`, so two concurrent sends cannot both pass the "busy" check; `ArchiveConversation` does the same before its active-task check. Relying on `tryLockPiSessionFile` (daemon-side flock) as the only guard would surface as an `agent_error` on the second turn — the server-side 409 is the contract.
- **Terminal touch**: `touchConversationByTask` (`internal/handler/conversation.go`) bumps `updated_at` and broadcasts `ui:conversation` when a turn reaches completed/failed/cancelled; it is called from `CompleteTask`, `FailTask`, `AckTaskCancelled` and the queued branch of `CancelTask`. Every failure path only logs (Warn) — a notify defect must never fail a terminal report.
- **Hidden by default**: `ListTasks` applies `hide_conversations` (`pgtype.Bool{Valid:true, Bool:true}`) unless `include_conversations` is truthy (`truthyParam`); the WS snapshot hides them too. SQL gotcha: write the predicate as `(sqlc.narg('hide_conversations')::boolean IS NOT TRUE OR conversation_id IS NULL)` — `NOT @hide::boolean` evaluates to NULL when the arg is NULL and silently returns **no rows**.
- **Replay** (`GET …/conversations/{id}/messages?after=<task_id>:<seq>`): server-side concatenation of `ListConversationTasks` (created_at order) × `ListTaskMessages`, skipping tasks newer than the cursor task; hard cap `conversationReplayLimit = 5000` rows → `truncated: true` + `next_after`. The buffer is filled newest-first and **reversed before responding, so the response is oldest-first**. **A turn with no transcript rows still participates** (since 12-01): the daemon fails a task whose `project.root_path` is missing *before* pi starts, so there is neither a user nor an assistant row; skipping such turns made a failed send vanish from the conversation and the view fall back to「发一条消息开始对话」. They cost nothing against the row cap and are not re-emitted when the cursor sits inside that very task (that page already carries every row it has). Each `conversationTaskMessages` carries `prompt`, `failure_reason` (omitempty) and `error` (omitempty) so the view can show the bubble and the reason; the client's `mergeTasks` (`replay-pages.ts`) must spread the turn and merge only `messages`, or the metadata is lost when the same turn arrives in two pages. Live turns keep using `ui:messages` + the one-shot `ui:subscribe` backfill; no conversation-level WS frame exists.
- **Issue / project tools** (`internal/daemon/issue_tool_extension.go`): generated tool-only ESM extension `nontica-issue-tools.js` (`create_issue`, `run_issue`, `create_project`, and since 12-02-project-tools-update-delete `list_projects`, `update_project`, `delete_project`; a project-less conversation registers everything **except** `create_issue` — an issue needs a `project_id` the conversation does not have, so `issueToolExtensionBody` appends the `create_issue` block only when `cfg.ProjectID != ""`; the three new project tools take a `project_id` argument (or none) instead of the conversation's, so they are registered either way and the brief's `projectless` variant lists all five) loaded via the new `ExecOptions.ExtensionPaths` (`-e <path>`, **no** `builtin:mcp`). It calls the **human** API (`/api/workspaces/{wid}/issues…`, `/projects`) with the daemon's `human_token` (`yaml:"human_token"`, env `NONTICA_HUMAN_TOKEN`; the desktop supervisor writes it). Token unset → no tools and the brief says so. `create_issue` must send `project_id: projectId` — the human API rejects an issue without it (e2e caught exactly this). `create_project` sends `default_agent_id: agentId` (the conversation's agent) so tasks under the new project default to the same agent. `create_issue` sends `default_agent_id: agentId` too (since 12-04-create-issue-inherit-conversation-agent): without it the human API stores NULL and `resolveCommentAgent` falls back issue → project → Nino, so an issue filed from a non-Nino conversation ran on the workspace agent. An explicit `agent_id` on a comment always beats the issue default, so `run_issue` (which sends `agent_id: agentId`) is unaffected either way. Tool results are plain text: the desktop has **no hash routing**, so never emit `/#/…` links (the first version did; removed 11-30). `list_projects` renders `GET …/projects` as one `id — name — root_path` line per project (`(current)` suffix on the conversation's project; an empty workspace yields `No projects in this workspace yet.`, never an empty string). `update_project` sends `PATCH …/projects/<id>` with **only the keys the model passed** (`input.x !== undefined && input.x !== null`; `instruction: ''` is a real value that clears the instruction) and never touches `default_agent_id` / `context_files` — those stay a CLI / desktop concern. `delete_project` sends `DELETE …/projects/<id>`; `callServer` turns the 204 into `null`, so the success text is built from the request id, not the response. There is deliberately **no tool-side guard against deleting the conversation's own project**: the server is the only source of truth (`DeleteProject` answers 409 `project has active tasks`, and an agent deleting its own project mid-turn is itself a running task, so that call can never succeed); a project-less conversation deleting a project that holds conversations is the intended behaviour and is covered by the tool description's confirm-and-explain warning. The pi session files under `~/.nontica/pi-sessions/` are not DB rows and survive the cascade, same as a delete from the desktop.
- **Session file** (`sessionPathFor`): conversation turns share `~/.nontica/pi-sessions/conversation-<id>.jsonl`; plain tasks keep `<task_id>.jsonl`. `CreateRetryTask` copies `conversation_id` so a retried turn resumes the same file.
- Brief prefix `[对话模式]` (two variants, tools / no tools) is prepended in `writePromptFiles`; it goes through `--append-system-prompt`, so it never appears in the session file's user message.
- **Follow-up suggestions** (since `12-01-chat-followup-suggestions`, adapted from Multica's chat quick actions): per-agent opt-in `agent.followup_suggestions` (migration 012, default **off**) read **at claim time** (`buildClaimedTasks` → `ClaimedTask.AgentFollowupSuggestions`, `omitempty`) — a toggle mid-conversation applies from the next claimed turn, and turning it off never deletes stored suggestions. Storage is `task.followup_suggestions JSONB` + `task.followup_suggestions_at` (NULL = never generated, `[]` = generated but nothing suggested; one generation per turn, latest wins). The **generation never runs on the server** (the server never calls a model): the daemon launches a one-off pi run after the turn's terminal report (see §Goroutine hygiene). Server side = two daemon endpoints + one UI frame: `GET /api/daemon/tasks/{id}/followup_context` → `{task_id, conversation_id, prompt}` (404 `task not found`; 409 `task is not a conversation turn` / `task is not completed`; `prompt` is the server-rendered excerpt — last 6 **completed** turns newest→oldest, `### 用户` = `task.prompt`, `### 助手` = concatenated `type='text'` rows (`ListTaskTextMessages`) with `result.output` as fallback, per-field cap 6000 runes with `…（已截断）`, total 12000, newest turn always included) and `POST /api/daemon/tasks/{id}/followup_suggestions` `{"suggestions":[{label,prompt}]}` → `SetTaskFollowupSuggestions` (`UPDATE … WHERE id=@id AND conversation_id IS NOT NULL AND status='completed' RETURNING *`, zero rows — unknown id, queued/failed/cancelled turn, plain task — → 409 `task is not a completed conversation turn`). A missing or `null` list → 400 `suggestions is required` (**not** the same as `[]`, the valid "generated, nothing suggested" state, which stores `[]` and broadcasts an empty frame); `> 3` items → 400 `followup_suggestions must hold at most 3 items`; a label outside 1–40 runes or a prompt outside 1–2000 runes (after TrimSpace + NUL strip) → 400 `followup_suggestions[i].label must be 1-40 characters` / `…prompt must be 1-2000 characters` (rune-based, never bytes). Valid rows go through `SetTaskFollowupSuggestions` (`UPDATE … SET followup_suggestions=@::jsonb, followup_suggestions_at=now() WHERE id=@id AND conversation_id IS NOT NULL AND status='completed' RETURNING *`) and broadcast `ui:followup_suggestions` **after** the write via `Notifier.NotifyFollowupSuggestions(workspaceID, taskID, list)`; repeat reports overwrite (latest wins) and re-broadcast. `conversationTaskMessages.followup_suggestions` rides the replay response (`omitempty`: both NULL and `[]` are omitted — the client treats "absent" as "nothing to show"). Tests: `internal/handler/followup_test.go` (excerpt + report matrix + replay + latest-wins), `ui_ws_test.go` `TestNotifyFollowupSuggestionsFrameShape` (wire envelope), `conversation_test.go` `TestClaimCarriesAgentFollowupSuggestions` (claim-time flag). The daemon-side contract is the next section's bullet.

#### Context files (since 11-28-task-context-files, two-level layout since 12-13)

- Wire: `POST /api/workspaces/{wid}/tasks`, `createTaskRequest` **and the conversation send route** (`sendMessageRequest`, since 12-13) take `context_files: [{path, content_base64, kind?}]`; stored verbatim as JSONB in `task.context_files` (same shape, so `CreateRetryTask` copies it with `INSERT … SELECT parent.context_files`); `taskResponse.context_files` and the replay DTO's `conversationTaskMessages.context_files` echo **`[{path, size, kind}]` only** (`taskContextFileView`), never content — list/detail responses must stay small. `ClaimedTask.ContextFiles []TaskContextFile` is `omitempty`; old daemons ignore it.
- **`kind`** (since 12-13-conversation-attachments): `"image"` = the entry is *also* handed to the model as a multimodal part; empty or `"file"` = a plain file. It is stored in the same JSONB (`omitempty`, so old rows read back as `""`), needs **no migration**, and is the only classifier — magic bytes are a *check*, never the source of truth (a user may attach a picture they only want the agent to `read`).
- Validation lives in `internal/handler/task_context_files.go` (`validateContextFiles`): `path.Clean`, reject empty / `.` / absolute / `..`-prefixed / duplicates; base64 must decode, file must be non-empty; `kind` must be `""` / `"file"` / `"image"`. Caps: `maxContextFileBytes = 1<<20` and `maxContextFilesTotal = 8<<20` apply to **plain files only**; `maxContextImageBytes = 5<<20`, `maxContextImagesPerTask = 8`, `maxContextImagesTotal = 32<<20` apply to images; `maxContextFilesPerTask = 20` counts both. An image must sniff (first 512 bytes) as png / jpeg / webp / gif. Every rejection is a 400 naming the offending index and path. `maxCreateTaskBodyBytes` is derived from both budgets (`images*2 + files*2 + 1 MiB`) and now bounds the conversation send route too.
- **Two-level layout on disk** (D12 of 12-13): project-level files go to `<cwd>/.nontica/context/<path>` (written in place, same path overwrites, never deleted), task-level files go to **`<cwd>/.nontica/context/<task-id>/<path>`**. Tasks run in place and share the cwd, so the pre-12-13 "wipe the whole context root" behaviour deleted the previous turn's attachments — breaking historical thumbnails and an agent's ability to re-read an earlier turn's file. `writeContextFiles` therefore only ever `RemoveAll`s the task's **own** subdirectory (idempotent on retry). `mergeContextFiles` is gone: with per-task directories a project and a task file can no longer collide, so there is nothing to merge.
- Daemon (`internal/daemon/context_files.go` `writeContextFiles(logger, workDir, task) (images, dropped, err)`): called in `handleTask` **after** `StartTask` succeeded and **before** `backend.Execute` — a stale claim or a pre-start cancel must never touch the user's directory. `task.ID` is re-validated as a safe single path segment (`.` / `..` / separators / `..` rejected; an id-less claim gets `__task__`), every path is re-validated per level, each decoded body is capped by `maxContextFileWriteBytes` / `maxContextImageWriteBytes` (mirrors the server — the daemon does not trust the wire for filesystem writes), and files are written 0644 with parents. Failure → `failed(agent_error)` with `write context files: …` and pi is **not** started. Files are **not** removed after the task.
- **Images** (`collectContextImages`): every task-level `kind: "image"` entry is read back and must (a) sniff as a whitelisted MIME and (b) for png / jpeg / gif parse with `image.DecodeConfig` — a valid signature glued to garbage is caught here, not by pi (webp has no stdlib decoder, so only its signature is checked and pi drops a broken one itself). A failing entry stays on disk as an ordinary file and is reported in `dropped`; the run does **not** fail. The survivors become `agent.ImageContent` (`internal/agent`, mapped by the daemon) → `ExecOptions.Images` → the pi `prompt` frame's `images` array. Project-level entries never participate: they are the task's environment, not this message's pictures.
- **Ordering vs the brief**: `writePromptFiles` now runs **after** `writeContextFiles` (so the brief can see `dropped`) — i.e. after `StartTask`, not before it as it used to. The guarantee that matters is unchanged (`writeContextFiles` is still strictly after a successful `StartTask`, so a stale claim touches nothing); the only new failure shape is a prompt-file write failure landing as `running → failed(agent_error)` instead of never starting, which is the same shape `writeContextFiles` already had.
- Brief: `taskContextFilesSection(task, dropped)` appends a `## Context files` block between `taskBriefHeader` and `## Task`, listing each file's absolute path (with the `<task-id>/` segment for task-level), a human-readable size, and for a delivered image `image — already provided to you visually, do not read it again`; a `dropped` image is listed without that note so the agent reads it. It tells the agent to read, not modify. No files → no section. The section reaches pi through `--append-system-prompt`; **`task.prompt` is never touched** (titles, the synthesized bubble and the CLI all keep showing exactly what the user typed).
- The app does **not** manage `.gitignore` (same principle as no-worktree): README tells the user to ignore `.nontica/` themselves.
- CLI: `nontica task create --context <path>` (repeatable, relative to `--cwd`, read and base64-encoded client-side by `readContextFiles`; a path outside `--cwd` is sent under its base name). Any read error aborts before the POST.

### Static extension assets & task-run env credentials (since 12-04-optimize-issue-tool-extension)

#### 1. Scope / Trigger

- Trigger: infra change — how nontica's in-tool extension (`nontica_run_issue` / `nontica_create_issue` / `nontica_api`) and per-agent MCP servers reach the pi process. Previously each task run rendered ~300 lines of JS into `/tmp` with the run's credentials baked into the file (readable at that path for the run's lifetime, stranded on SIGKILL). Since 12-04 the JS is a static go:embed asset unpacked once to `~/.nontica/extensions/`, and every per-run value — credentials included — travels as environment variables through `ExecOptions.Env`.

#### 2. Signatures

```go
// internal/daemon/extension_assets.go
//go:embed assets/nontica-issue-tools.js
var nonticaIssueToolsJS []byte
//go:embed assets/nontica-mcp.js
var nonticaMCPJS []byte

func ensureIssueToolExtensionPath(logger *slog.Logger) (string, error)
func ensureMCPExtensionPath(logger *slog.Logger) (string, error)
// both → ensureExtensionAsset(logger, name, content []byte) (string, error)
// unpack to ~/.nontica/extensions/<name>, mode 0644 (content is credential-free)

// internal/agent/pi.go
func filteredEnv(env []string, prefix string) []string
// used as: cmd.Env = append(filteredEnv(os.Environ(), "NONTICA_"), opts.Env...)

// internal/daemon/daemon.go — handleTask assembles:
taskEnv := []string{
    "NONTICA_SERVER_URL=", "NONTICA_TOKEN=", "NONTICA_WORKSPACE_ID=",
    "NONTICA_PROJECT_ID=", "NONTICA_PROJECT_ROOT=", "NONTICA_CONVERSATION_ID=",
    "NONTICA_ISSUE_ID=", "NONTICA_TASK_ID=", "NONTICA_AGENT_ID=",
    // plus "NONTICA_MCP_SERVERS=" + mcpServersEnvJSON(servers) only for a legacy server payload with custom servers
}
```

#### 3. Contracts

- Env keys consumed by `assets/nontica-issue-tools.js`: `NONTICA_SERVER_URL` (required, trailing `/` stripped), `NONTICA_TOKEN` (required), `NONTICA_WORKSPACE_ID` (required) — missing any of the three makes the asset **throw at load time**, so a misconfigured run fails the whole extension load instead of surfacing per-tool errors the model retries. Optional: `NONTICA_PROJECT_ID`, `NONTICA_PROJECT_ROOT` (reserved, rendered for parity), `NONTICA_CONVERSATION_ID`, `NONTICA_ISSUE_ID`, `NONTICA_TASK_ID`, `NONTICA_AGENT_ID` — empty string and missing are equivalent on the JS side.
- `NONTICA_MCP_SERVERS` (consumed by `assets/nontica-mcp.js`): JSON array of `[{"name": string, "config": {…}}]` built by `mcpServersEnvJSON` (internal/daemon/mcp_extension.go). Exposure defaults to `"direct"` (pi's mcp.json default `codemode` is deliberately overridden — these servers are what the model works with). Empty / non-array / invalid JSON → the extension registers nothing or throws; a missing `NONTICA_MCP_SERVERS` is an error only when the daemon said it would pass it (i.e. when `MCPExtensionPath` is set).
- Tool surface is exactly three names: `nontica_run_issue`, `nontica_create_issue` (registered only when `NONTICA_PROJECT_ID` is set — issue scope requires a project), `nontica_api` (action dispatcher, 11 actions since 12-04-nontica-api-agent-autorun-task-issue-actions: project — create_project / list_projects / update_project / delete_project; agent — create_agent / list_agents / update_agent / delete_agent; issue — list_issues / update_issue; run — get_task). **Never rename these without grepping the brief copy** — `internal/daemon/prompt_files.go` and desktop comments reference them.
- **Model-face field whitelist (agents)**: `agentBodyFromInput` is the single gate for create_agent / update_agent. Settable: `name` / `model` / `thinking_level` / `instruction` / `max_concurrent_tasks` / `followup_suggestions`. Legacy MCP and extension fields, skills and runtime binding stay outside the schema. **Passing any of them raises an error** — `mcp` / `mcp_enabled` / `mcp_inherit_pi` / `extensions_inherit_pi` / `skills` / `runtime_id` → `<action>: <key> is not settable through this tool` before any request. Rationale: they are trust switches, credential carriers or host path injection surfaces; a dropped key would leave the model believing it configured MCP. `thinking_level` is enum-checked on the JS side (server stores it unchecked).
- **PATCH semantics in the asset**: update_* actions send only keys that are `!== undefined && !== null`; `''` is a real value (clear model / thinking_level / instruction / description, unset default_agent_id). `cwd` on update_issue is an error (derived from the project server-side).
- **Typed-field guards**: `auto_run` / `followup_suggestions` must be real booleans; `max_concurrent_tasks` (≥ 1), `limit` (≥ 1) and `offset` (≥ 0) must be integers (`integerFromInput`: a number or a numeric string, nothing else). Coercing is silent corruption in both directions — `Boolean('false')` is `true`, `Number('')` and `Number([])` are `0`. The server 400s the bad numerics, but a string boolean converted by the JS arrives as a valid bool, so the JS gate is the only one that catches it.
- **list_issues scope copy**: the empty-result sentence names the scope the query actually had (`params.has('project_id')`), not whether the model passed it — a run inside a project is scoped to it by default.
- **run_issue reports the run**: POST comments returns `run` (the full task) whenever dispatch ≠ none; the tool text carries its id so the model can close the loop with `get_task`. No id in the response → the pre-12-04 wording is kept rather than inventing one.
- **get_task output truncation**: terminal output is cut at 4000 chars (head kept) with a marker naming where the full report lives; non-terminal tasks never render output.
- Unpack invariants: single `extensionAssetsMu` serializes both ensure calls; up-to-date file (byte-equal) is a no-op read; replacement is `CreateTemp(dir, ".nontica-*.tmp")` + `os.Rename` (atomic); the sweep at function start removes any `.nontica-*.tmp` orphan a SIGKILL could have stranded.

#### 4. Validation & Error Matrix

- missing required env (`SERVER_URL`/`TOKEN`/`WORKSPACE_ID`) → extension load throws → pi run starts with no nontica tools (task proceeds, brief still describes them — acceptable because the daemon's `config.go:230` `Validate()` already rejects an agent/task without server URL+token, so the fail-fast path is defense in depth)
- `NONTICA_MCP_SERVERS` invalid JSON → `nontica-mcp.js` throws at load → same outcome as above
- unpack failure (home unresolvable, dir unwritable) → `ensureExtensionAsset` error → `handleTask` fails the attempt with a terminal report (same treatment as the old `writeMCPExtension` errors)
- daemon process itself exports `NONTICA_*` (config overrides) → `filteredEnv` strips them; `opts.Env` is the only NONTICA_* source that reaches the child

#### 5. Good/Base/Bad Cases

- Good: task with token+issue → `ensureIssueToolExtensionPath` returns the unpacked path → argv gets `-e <path>` → `taskEnv` carries all nine scalars → model sees three `nontica_*` tools.
- Legacy server only: agent with enabled custom servers → additionally `-e builtin:mcp -e <mcp.js path>` + `NONTICA_MCP_SERVERS` env; no servers → neither the flag pair nor the env key.
- Bad (forbidden): rendering a per-run JS file into `/tmp` with credentials in its bytes; passing `NONTICA_*` via `cmd.Env = os.Environ()` append-only; logging any `NONTICA_TOKEN` value; writing `mcp.json` to the trusted task dir (cwd pollution, pi loads it automatically).

#### 6. Tests Required

- `internal/daemon/extension_assets_test.go` `TestEnsureExtensionAssets`: first unpack byte-equals the embed; drift repaired; up-to-date file untouched (sealed dir proof); no `.nontica-*` leftovers.
- `internal/daemon/extension_assets_test.go` `TestEnsureExtensionAssetsSweepsOrphanTmp`: seeded `.nontica-orphan.tmp` removed even when the asset is already up to date.
- `internal/agent/pi_test.go` `TestFilteredEnv` + `TestPiExecuteEnvIsolation`: fake pi (`printenv > dump`) must be driven to a settled session — **`Execute` is asynchronous, it returns a Session immediately; assert the dump only after `for range sess.Messages {}` + `<-sess.Result`**, or the read races the child's `printenv` and flakes.
- `internal/daemon/handle_task_extension_env_test.go`: per-run env exactness (nine scalars, precise `NONTICA_MCP_SERVERS` JSON) + the on-disk brief/extension files contain no credential substrings.
- `internal/daemon/assets_issue_tools_node_test.go`: node harness (skips without `node` in PATH) — registration counts, fail-fast on missing required env, run_issue body/bearer/guard + run-id wording per dispatch value, nontica_api action validation (11-action list), agent whitelist (each forbidden key × create/update → error + **zero fetch**), issue actions incl. empty-result scope copy, get_task rendering (non-terminal / failed / cancelled / exact 4000-char truncation), `TestAssetsIssueToolsNodeCoercionGuards` (typed fields refused with zero fetch; numeric strings still accepted), create_issue registration gate, MCP parse behavior.

#### 7. Wrong vs Correct

Wrong (pre-12-04, reverted by this task):
```go
// per task: render JS with credentials baked into bytes → /tmp file 0600, defer remove
path := writeIssueToolExtension(taskLog, cfg) // cfg carried the human token
// pi.go:
cmd.Env = os.Environ() // daemon's NONTICA_* config overrides silently ride along
```
Correct:
```go
// once per process (idempotent, mutex-guarded, atomic rename):
path, err := ensureIssueToolExtensionPath(taskLog)
// per run: values travel as env, never as file bytes:
taskEnv := buildTaskEnv(task) // KEY=VALUE strings, secrets included
// pi.go:
cmd.Env = append(filteredEnv(os.Environ(), "NONTICA_"), opts.Env...)
```

### Goroutine hygiene in the daemon

- Every task goroutine has `defer recover()` that logs the stack and reports `failed(agent_error)`; one panic must not take down sibling tasks.
- `taskWG.Add/Done`, slot release, and `activeTasks` bookkeeping all live in the same `defer` chain so panic paths still release resources.
- `consumeSession` listens on `runCtx.Done()` but gives `session.Result` a 10 s grace before declaring "backend did not finalize".
- **Follow-up suggestion runs are goroutines, not tasks** (since `12-01-chat-followup-suggestions`): when a claimed conversation turn completes with `AgentFollowupSuggestions` on, `handleTask` spawns `go d.runFollowupSuggestions(ctx, task, workDir, taskLog)` with `taskWG.Add/Done` so shutdown waits, but **no task slot is taken and `activeTasks` is untouched** (R9: one extra model call must never block the poller). `ctx` is `d.rootCtx` (fallback `context.WithoutCancel` in tests) with `followupRunTimeout = 60s`; the run registers its pid under `trackTaskProcess(task.ID+":followup")` so the shutdown killer can SIGKILL it. Every phase is bounded: `FollowupContext` GET 10s (`followupContextTimeout` — until the pid is registered, shutdown can neither kill nor wait for a hung GET), the pi run 60s, the final `session.Result` read 10s grace, the report POST 10s. Any failure is logged and **dropped** (never changes the turn, never retries; the client skeleton is the only visible state and it self-clears at the deadline). The one-off pi argv is NOT the task argv: `SessionPath` stays `""` (`--no-session` — the conversation session file is never touched), `ThinkingLevel` is forced `"off"`, and because `buildPiArgs` adds `--approve` unconditionally, the run MUST pass `ExtraArgs = helperPiArgs` (`--no-approve --no-skills --no-prompt-templates --no-tools`; shared with the 12-11 conversation-title run; last occurrence wins, `TestPiArgs` pins ExtraArgs last) — zero-valued `ExecOptions` alone still trusts project-local skills / settings and exposes all built-in tools. Model output is parsed tolerantly (`parseFollowupSuggestions`: balanced-block scan through prose and fences — a stray `[draft]` before the JSON must not break it; `{"suggestions":null}` does not decode) and normalized (trim, drop invalid, exact + near-duplicate removal via normalized-text equality or char-bigram Jaccard ≥ `followupNearDuplicateThreshold = 0.85` on label or prompt — 0.7 proved too aggressive for short CJK labels — keep first, cap 3, non-nil `[]` when nothing survives). Tests: `internal/daemon/followup_test.go` (parser/normalize tables), `internal/daemon/daemon_followup_test.go` (stub backend + httptest; flags off / not a conversation / failed result / non-JSON output / 409 context → no run or no POST; ExtraArgs asserted `reflect.DeepEqual(opts.ExtraArgs, helperPiArgs)`).
- **Conversation-title runs reuse that exact discipline** (since `12-11-conversation-title-tool-model`): when a completed conversation turn carries `ClaimedTask.ConversationNeedsTitle` (first turn, `conversation.title_state='pending'`, workspace `tool_model` set), `handleTask` runs `runConversationTitle` in the **same** helper goroutine as the follow-up run, sequentially (title first) — one `taskWG.Add`, pids tracked as `<task>:title`, `followupRunTimeout`-style bounds (`titleRunTimeout = 45s`, report POST 10s, `consumeHelperSession` grace 10s), the same `writeInstructionFile` 0600 temp-file + `cleanupTempPromptDir` contract, and `SessionPath=""` / `ThinkingLevel="off"` / `helperPiArgs`. **D3 — the tool model is the only model the run may use**: `d.hasModel(selector)` decodes the last probed `pi_models` list (`provider/id`) and returns `(available, probed)`; a miss is a Warn + skip, never a fallback to `task.Model`, and "not probed yet" gets its own Warn wording (a timing fact, not a missing model — the conversation is never retried). Output goes through `normalizeConversationTitle` (first line; strip fences / Markdown markers / quotes / a leading 「标题：」; collapse whitespace; trim trailing sentence punctuation; cap 40 runes) and is reported with `POST /api/daemon/tasks/{id}/conversation_title` `{title}` (404 old server / 409 no longer pending → drop). Every failure is silent: the server already stored the first-line fallback when the message was sent. Tests: `internal/daemon/title_test.go` (happy path + options/flags, unavailable model skips without a second Execute, failed turn generates nothing, unprobed list / non-completed run / empty output / 409 report all skip silently, title-then-follow-up model order, normalize table, `hasModel` matrix). The two helper runs share one goroutine **sequentially** (title first, then follow-up): at most one helper pi process per turn, but the combined worst case (45 s + 60 s) exceeds the daemon's 30 s shutdown grace, so a shutdown mid-title may cut the follow-up run — accepted (both are best-effort and never touch task state). A first turn that ends without completing converges `conversation.title_state` `pending → 'user'` in `touchConversationByTask` (the fallback title stays), and the report endpoint rejects any task that is not the conversation's earliest one (409, defence in depth).

### Context-window sampling over RPC (`internal/agent/pi.go`, since 12-13-context-usage-ring)

- **唯一正确的「上下文占用」是 pi 自己算的**：`{"type":"get_session_stats"}` → `response.data.contextUsage.{tokens, contextWindow, percent}`（会考虑 compaction 与尾部消息）。**不要**用 `turn_end.message.usage` 的累加值（`Result.Usage` / `task.result.usage`）当分子——那是整轮计费 token，远大于上下文窗口，做百分比是错的。
- **采样点**：首个 `agent_start`（此时 pi 已恢复会话，秒级有值）+ 每次 `turn_end`。`agent_settled` 上**不要**补采样：循环在 `supplements.isSettled()` 后立刻 `closeStdin()`，另写的命令会与关闭竞争；最后一个 `turn_end` 已经是终态估算。
- **命令写入不得阻塞 stdout reader**：采样必须 `go func(){ supplements.write(ctx, ...) }()`（`write` 内部有 8s 写截止），否则子进程 stdout 满、stdin 阻塞时会互相锁死。响应按 `type=="response" && command=="get_session_stats"` 匹配（steer/prompt 的响应靠 `id`，`piSupplementSession` 已处理）。
- **上报是 best-effort 装饰数据**，不是终态：`POST /api/daemon/tasks/{id}/context_usage`，失败（老 server 404 / 5xx / 网络）**丢弃 + debug 日志**，绝不进 outbox、绝不重试、绝不影响任务终态；`context.WithoutCancel(runCtx)` 让取消后的末次采样仍能送达。server 侧用 `now()` 打 `context_sampled_at`（不信 daemon 时钟），并把 `tokens/context_window` 的 `null` 原样落库（pi 压缩后的有效值），落库位置：`conversation` 三列 / `issue_context_usage(issue_id, agent_id)` 表。
- 反例（会在评审里被打回）：把采样写进 `ReportTaskMessages` 的 flush 通道（消息流失败重试会连带「采样要不要补发」的耦合）；在渲染层用 `agent.model → RuntimeModel.context_window` 反推分母（对话轮次 `task.model` 常为 NULL）；把 `contextUsage` 缺失当成 0%。

### Codex App Server execution

- Probe `account/read` in a neutral directory before paging through `model/list`. A missing account
  with `requiresOpenaiAuth=true` clears the old catalog. A readable model list alone cannot establish
  login. An authentication-free provider can explicitly report false. Check image support against
  the actual thread model in the acknowledged catalog.
- Each run owns one `codex app-server --listen stdio://` process group. Strip `NONTICA_*` from
  the inherited environment. Use an ephemeral thread for independent tasks. Apply the server's
  `ExecOptions.Source` to start, resume and every turn. Reject unknown sources and mismatches in
  the effective thread policy. Never use a global bypass flag.

| Source | Thread sandbox | Turn sandbox type | Approval |
| --- | --- | --- | --- |
| api, cli | danger-full-access | dangerFullAccess | never |
| auto (policy tests only) | workspace-write | workspaceWrite, networkAccess false, no extra roots | never |

- Correlate replies by request ID. Bound reverse replies and keep HTTP off the reader. Ignore
  unrelated notifications for idle timing. Correlate items by thread, turn and item ID.
  Prefer completed tool output and public summaries over duplicate deltas. Never emit raw reasoning.
  The transcript is append-only. A revised complete item replaces its contribution to the final
  result. Only a matching prefix allows appending a missing suffix to the transcript.
- Attribute cumulative token deltas to the current model, including after `model/rerouted`.
  Subtract cache reads and writes from billable input. Context samples use `last.totalTokens` and
  `modelContextWindow`. Classify structured Codex errors before falling back to message text.
  Bound UTF-8 text and failures before serialization. The terminal handler accepts 1 MiB including
  JSON escaping. Replaying an oversized payload cannot make it deliverable.
- Send `turn/steer` with `expectedTurnId` and a unique `clientUserMessageId`. Require a matching
  reply and completed userMessage with the same clientId. Retry a transient HTTP ACK failure
  within the ACK budget without repeating the steer.
- On cancellation send `turn/interrupt` and wait for the matching terminal event or the grace
  deadline. Confirm process group cleanup before acknowledging cancellation. Preserve a decided
  result while draining buffered messages even when HTTP is slow. Use the existing terminal outbox.
- Exercise local Codex with `NONTICA_CODEX_INTEGRATION=1 go test -race -count=1 ./internal/agent`.
  Keep HOME, CODEX_HOME and credentials isolated and use the loopback Responses fixture.

```go
// Wrong. Byte counts silently corrupt a revised plan.
suffix := complete[len(streamed):]

// Correct. A non-matching revision belongs only in the final result.
if suffix, ok := strings.CutPrefix(complete, streamed); ok {
    emit(suffix)
}
```

### Persistent Codex sessions

- Advertise `codex-sessions-v1` alongside `codex-app-server-v1` on registration and claim.
  Keep Pi JSONL references separate. Only the daemon needs the opaque Codex thread ID.
- For a fresh or never-submitted candidate, create a persistent thread and report `candidate`.
  Validate the actual model and turn input locally. Wait for the server to acknowledge
  `submitted` before `turn/start`. Each submission, even a repeat after a lost response,
  requires a matching live task, runtime, dispatch timestamp, generation and no cancellation.
  A submitted task cannot be replayed by automatic retry, even after a confirmed checkpoint.
- Before resuming `submitted` or `confirmed`, call `thread/read` with `includeTurns` and
  verify the returned ID and history structure. Missing or malformed responses are errors.
  A proven missing rollout or empty history requires `lost` and `session_unrecoverable`.
  Keep the original reference on transport errors and refuse to resubmit an in-progress turn.
- Confirm the current turn only with persisted items and a matching terminal turn ID.
  Bound final reads and reporting to a shared two seconds so cancellation can reap the
  process group. Preserve tighter caller deadlines. Attach failed `confirmed` or `lost`
  reports to the terminal outbox as `codex_thread`. Store no submission permits in the outbox.
  Replay before the terminal transition and check `last_task_id` to protect newer claims.
- GET `/api/workspaces/{wid}/conversations/{id}/session` or
  `/api/workspaces/{wid}/issues/{id}/sessions/{agent_id}` for status. Report
  `original_runtime_offline` without spending an attempt. Check queued model overrides
  before reporting `model_unavailable`. POST the current `generation` to the same path
  plus `/restart`. Return 409 on a stale generation, active tasks or a Pi session.
  Keep old messages, increment the generation and clear the thread, original machine
  and context sample. Retain the configured binding. Ignore older sample reports.

### Runtime routing and model lists

- `providers` defaults to `[pi]`. Reject an empty list, unknown engines and duplicates. Register each
  configured adapter separately so an unsupported Codex registration cannot block Pi. An adapter
  must provide a backend, executable probe and `modelLister.ListModels(ctx, executable)`. Pi and
  Codex ship separate adapters. Installing a CLI never enables an engine.
- `provider` on an Agent, runtime or claimed task selects the engine. Missing values in legacy
  messages mean Pi. Bindings must match the engine. Ordinary Agents keep the engine chosen at
  creation. `RuntimeModel.Provider` identifies the model vendor. Use `SelectorFor(engine)` for
  Pi's `vendor/id` or Codex's bare ID.
- Require `codex-app-server-v1` on the Codex registration and again in `ClaimTasksRequest.capabilities`.
  A downgrade can retain the same daemon ID. A version string or a runtime owned by the machine
  cannot prove the current process has an executor.
- Use a shared daemon slot pool. Rotate eligible runtime IDs after reserving slots. A Codex catalog
  must contain a valid ID and have an HTTP acknowledgement for its current contents. A pending
  change pauses only Codex claims. Keep all registered IDs in the WS subscription for cancellation.
  Recheck the route after claim and before Execute. A changed catalog uses `runtime_recovery` with
  the normal retry limit. Pi keeps its existing permissive model matching.
- Keep the cache on the registration. A `gone` response retires that registration's loops.
  Recover orphans once at daemon startup for each provider. Repeating recovery on a live
  re-registration would fail in-flight work.

```go
// Wrong: one acknowledgement can suppress a different runtime's update.
d.markModelsReported(raw)
// Correct: after matching the runtime ID and a successful non-gone HTTP reply.
rt.models.markModelsReported(raw)
```

#### Model probing

- The daemon enumerates models on the executing machine. Pi uses the local
  config of the executing machine (API keys, custom providers, `~/.pi/agent/models.json`).
  The server stores and forwards it; it never enumerates models itself.
- Probe = one short `pi --mode rpc --no-session --offline --no-extensions` process: write
  `{"type":"get_available_models"}` on stdin, **close stdin** (pi exits on EOF; without the
  close it stays alive until the ctx timeout), parse stdout lines, keep the frame with
  `type=="response" && command=="get_available_models"`, ignore everything else. 30 s ctx;
  `cmd.Cancel` SIGKILLs the process **group** (unlike `pi.go`'s no-op `Cancel` + graceful
  cleanup — a probe has no state to release, and the no-op let `sleep 30` run to completion);
  a ctx watcher closes the pipes after `WaitDelay` so a group-escaped descendant holding
  stdout cannot block the read loop forever.
- pi emits **camelCase** (`contextWindow`, `maxTokens`); the wire/desktop shape is **snake_case**
  (`context_window`, `max_tokens`). Decode into the private `piRPCModel` and map into
  `protocol.RuntimeModel`; never unmarshal pi output straight into the protocol type
  (`TestRPCModelProbeDecodesRealPiKeys` is the golden fixture for this). pi's own `error`
  text on `success:false` beats its exit status.
- Results are sorted by `(provider, id)` so identical input gives identical JSON; change
  detection is a **byte comparison** of the marshalled list (`setModels`), so the list is sent
  until acknowledged and omitted on subsequent heartbeats until it changes again.
- **Reporting rides the HTTP heartbeat only** (`DaemonHeartbeatRequestPayload.Models`,
  `omitempty`); the WS heartbeat stays models-free (design D2, one server path). The pending
  list is handed around as raw bytes: `pendingModels() []byte` → `client.Heartbeat(…, models)`
  → `markModelsReported(raw)` is a compare-and-set, and a **`gone` ack never marks** (the
  server returns before writing anything, and the replacement registration needs a fresh list). This also covers the race where the probe loop
  stores a newer list between send and ack — the stale ack cannot clear it.
- A failed probe logs `probe models failed` (Warn) and keeps the previous list (never wipe on
  failure). Refresh: at startup right after registration, every `models_refresh_interval`
  (default 5 m), and after a re-registration.
- Server: `agent_runtime.models JSONB NOT NULL DEFAULT '[]'` (migration `005`), written by
  `DaemonHeartbeat` on a nonempty list or an explicit clear (`models_changed: true` with no entries), then pushed with
  `notifyRuntimeUpserted` (bypasses the 30 s heartbeat throttle — the list arrives only on
  change, so the UI sees it immediately). `runtimeResponse.models` is **always** present,
  `[]` means no known models. An omitted list without the flag preserves the previous list.
  A successful Pi RPC with explicit `models: []` clears it. Missing or null data and failed probes
  preserve it. A failed DB write returns 500 so the pending version is retried.
- Validation: `POST/PATCH /api/workspaces/{wid}/agents` reject a `model` that the bound runtime does not list
  (`model must be one of the runtime's available models`), only when the runtime has model
  info; PATCH validates the *effective* (model, runtime) pair when either changes and only
  then. Task creation accepts Pi glob selectors. Codex dispatch matches the exact task model
  against the current runtime list. See [Task routing](database-guidelines.md#task-routing).

### Logging

- Key is `task_id` / `runtime_id` (not `task`). `slog` JSON to stderr plus `~/.nontica/daemon.log`.
- Server logs every state transition at Info: `slog.Info("task transitioned", "task_id", …, "status", …)`.
- WS disconnect and steer failures are **Warn**, not Debug: they explain most "nothing happened" reports.

---

## 版本与兼容闸门 (`internal/version`, since 12-09-release-version-foundation)

**One version, one source.** `internal/version.Version` / `.Commit` are plain vars filled by `-ldflags -X` from the **git tag** (`x.y.z`, no `v`): the Makefile (`GOBUILD`, `VERSION ?=`) and `scripts/deploy.sh` (`compute_ldflags`) use the same rule — `git describe --tags --exact-match --dirty`, anything not exactly a clean tag → `dev`. Any new `go build` line **must** go through `GOBUILD` / `compute_ldflags`; a bare `go build` is a silent `dev` binary. Tests never inject, so `Version == "dev"` in every test that does not assign it (and a test that does assign must `t.Cleanup`-restore and must not `t.Parallel`).

**`version.Parse` is stricter than semver on purpose**: exactly three digit runs, **no leading zeros**, no `v`, no `-pre`, no `+build`, no whitespace. Reason: `envVersion` accepts `NONTICA_MIN_DAEMON_VERSION` from `.env`, and a loose parser would let `v0.2.0` through as a valid floor — the floor then silently never matches anyone. Two different strings never parse to the same `V`, so `Compare` is total. The desktop mirrors the rule exactly in `desktop/src/shared/version.ts` (`VERSION_RE`); keep the two in lockstep — a divergence means a daemon the server accepts and a banner the desktop shows, or vice versa.

**`dev` always passes.** The gate (`internal/middleware/daemon_version_gate.go`) and the daemon-side hint both treat unparsable / missing as *unknown, not old*: pass + rate-limited warn (one line per raw value per 60s — old daemons retry forever, an unthrottled log would flood). Do not add a "reject dev" switch without a real multi-tenant reason; D7 rejected it.

**Middleware order is Auth → Gate.** `DaemonVersionGate` is mounted **after** `DaemonAuth` on `/api/daemon`: an unauthenticated probe gets 401 and learns nothing about whether a floor is configured. The gate reads only the `X-Client-Version` **header** (every daemon HTTP request and WS handshake carries it, `client.go applyHeaders` / `wakeup.go`); the `daemon_version` **column** (`agent_runtime`, migration 018) is display-only and is never consulted for the decision. The 426 carries `X-Nontica-Min-Daemon-Version` because the body is prose — the daemon parses the header.

**A new daemon never exits on 426.** `registerWithRetry`, the `pollLoop` claim branch and the WS dial all wait `Retry-After` and retry with a once-per-`(self, minimum)` Error log. Returning would make `Run` exit and systemd `Restart=on-failure` respawn it into a 426 storm (§Daemon autostart). The heartbeat-ack hint (`latest_daemon_version`, `omitempty`) is likewise **log-only**: it is the hook the future self-update task will replace. Any new ack field must be `omitempty` so an old daemon's decoder stays unaffected.

**`/api/health` carries an identity key, not extra fields.** `service: "nontica"` is what the desktop keys on (`supervisor-logic.ts isNonticaHealth`, two-tier: `service` present → compare it; absent → the old bare-`{"status":"ok"}` rule). The old exclusion rule ("any `version`/`db` key = foreign") is kept as the fallback for pre-12-09 servers; **never** add a key to the 503 body — `writeError(w, 503, "database unavailable")` is byte-for-byte what the desktop tests pin. Known, accepted regression: a **pre-12-09 desktop** probing a **12-09+ server** on the same machine sees `version` in the body and reports「端口被占用」instead of reusing — one AppImage swap fixes it, not worth a compatibility branch in shipped code.

---

## Testing rules

- `internal/agent` and `internal/daemon` unit tests must not need the real `pi`; the one integration test is gated by `NONTICA_PI_INTEGRATION=1`.
- DB-backed tests skip without `DATABASE_URL`; never fail a `go test ./...` on a machine without Postgres.
- Use unique `daemon_id`/`agent` names per test (timestamp suffix) and assert only on your own rows.
- `go test -race` is part of the gate; the hub and outbox both had real races caught this way.

---

## Review findings that became rules (2026-11-26)

1. Orphaned `dispatched/running` rows after a lost claim response or a fast daemon restart → added `ReclaimStaleActiveTasks` + `FailActiveTasksForRuntime` + `runtime_recovery` retry.
2. Cancelled tasks spawned retries → `cancel_requested_at IS NULL` on every retry path.
3. cancel-ack 409 wedged the outbox forever → server-side idempotent 200.
4. SIGTERM lost tasks (`agent_error`, not retried) → `runtime_recovery`.
5. No `recover` in task goroutines → one panic killed all tasks.
6. Human API unauthenticated on `:8080` → default `BIND_ADDR=127.0.0.1` + optional `HUMAN_TOKEN`; **since 11-26-server-expose `config.Load()` refuses any non-loopback `BIND_ADDR` while `HUMAN_TOKEN` is empty** (see §Listener exposure below).

7. Human-side realtime had no channel → `internal/uiws` hub + `ui:*` frames; every task/runtime/agent mutation in a handler broadcasts **after** the DB call succeeds (see §Human-side WebSocket).
8. The default agent was identified by `name == "default"` (protection broke on rename, no persona) → `agent.system_key` identity column + server constants (`internal/handler/nino.go`, since 11-29-workspace-default-agent). `DELETE` → 409 `workspace agent cannot be deleted`; `PATCH` that changes its name to a different string → 400 `the workspace agent cannot be renamed` (same-name PATCH is a no-op); instruction / model / thinking / runtime / skills stay editable. `POST /api/agents/nino` is idempotent (201 created + `ui:agent`, 200 existing); `resolveAgent` lazy-creates without broadcasting. `agentResponse.system_key` is `omitempty`; `POST/PATCH` request bodies have no `system_key` field, so a client cannot forge one.

### Workspace scoping (since 11-29-workspace-project)

- **Workspace is a namespace, not a security boundary** (PRD W2): `HUMAN_TOKEN` stays a server-level static value; no per-workspace auth / membership. Every human read/write is scoped anyway so the desktop can switch workspaces without the server ever picking one implicitly (W7/W8).
- **Routes**: `GET|POST /api/workspaces` are the only unscoped human routes; everything else hangs under `r.Route("/api/workspaces/{workspace_id}")` with `h.RequireWorkspace` (exported middleware: chi URLParam → UUID → `GetWorkspace` → 400 `invalid workspace id` / 404 `workspace not found`, `*db.Workspace` into ctx). Sub-handlers load rows with the `…InWorkspace` queries (`GetTaskInWorkspace`, `GetIssueInWorkspace`, `GetAgentInWorkspace`, `loadProjectInWorkspace`) so a cross-workspace id is **404 `<kind> not found`**, never 403 — existence is not leaked. The pre-workspace top-level routes (`/api/tasks`, `/api/issues`, `/api/agents`, `/api/runtimes`, `/api/ws`) are explicit `HandleFunc` tombstones returning 404 with a hint (AC10): the group's `Options("/*")` would otherwise make chi answer 405 for them (`cmd/server/router_test.go` `TestRemovedTopLevelRoutesAre404`). `/api/daemon/*` is untouched — runtimes are global (W3).
- **Derived agent**: `resolveAgentForTask` = explicit `agent_id` (must live in the workspace, else 400) → `project.default_agent_id` → the workspace's Nino (`ensureNino`, lazy, per workspace). A project default that points at a deleted/foreign agent falls back to Nino with a Warn log rather than 500 (`DeleteAgent` clears `project.default_agent_id` in the same tx via `ClearDefaultAgent`, so this only happens on direct DB edits).
- **Guarded cascades**: `DeleteWorkspace` / `DeleteProject` run `BEGIN; SELECT … FOR UPDATE; CountActiveTasksBy… > 0 → 409; DELETE; COMMIT`. `FOR UPDATE` on the parent conflicts with the `FOR SHARE` a concurrent `CreateTask` takes on the project row, so a task created between the count and the DELETE either lands before (and is counted) or after (and fails: the parent is gone) — it can never be cascaded mid-flight. `/api/daemon/ws` and the sweeper keep their global view; `agent_runtime` has no `workspace_id`. **Consequence for any server → daemon fan-out (12-13-composer-slash-commands):** a request that cannot be aimed at one bound, online runtime can only be broadcast to **every** connected daemon — "only this workspace's daemons" is not expressible on either side (the hub's `runtimeID == ""` means all clients, and a daemon may serve agents of several workspaces). Do not write a design that assumes a per-workspace daemon subset; size the cost of the broadcast instead (the command probe adds one 1–3 s pi process per online machine, throttled to one per 5 min per key on the desktop) and make the `dispatched` echo say what it really counts.
- **Agent ⇄ project binding (since 12-08-agent-project-binding)**: `agent.project_id UUID NULL REFERENCES project(id) ON DELETE SET NULL` (migration 017; the agent's configuration is a user asset and outlives the project — `SET NULL`, never `CASCADE`). Reads go through `GetProjectInWorkspace` (create / PATCH validation → 400 `project not found` for a foreign or missing id, same no-leak rule as the runtime) and `GetProjectForShare` + `WorkspaceID` compare (conversation derive). `CreateConversation` is the **only** place the binding has behaviour: after `resolveAgentForTask`, if the resolved agent is bound and the body carried no `project_id`, the conversation takes the agent's project (same `FOR SHARE` lock, 404 if it vanished); an explicit `project_id` that differs → 400 `agent belongs to another project` **inside the open transaction**, so nothing is inserted. `POST /tasks` and every issue path ignore the binding (`cwd` there is derived from the task's / issue's own project). `DeleteProject` reads `ListAgentsByProject` **before** `DELETE` (afterwards the FK has already nulled the column and the set is empty), then after `COMMIT` re-broadcasts each bound agent with `ProjectID` zeroed via `NotifyAgentUpserted` and only then `NotifyProjectDeleted` — the SET NULL is invisible otherwise (`ui:project_deleted` is a single frame and the desktop store would keep showing a deleted project name). The workspace agent (`system_key`) is never bound: PATCH with a non-empty `project_id` → 400 `the workspace agent cannot be bound to a project`; `""` on it is an idempotent no-op so `--project ""` does not fail.
- **CLI**: every sub-command resolves the workspace via `resolveWorkspaceRef(ctx, client, ref)` (`cmd/nontica/workspace_resolve.go`): `--workspace` beats `NONTICA_WORKSPACE`; an empty ref auto-selects when the server holds exactly one workspace and otherwise errors listing the candidates (`several workspaces exist; specify --workspace <id|name> or set NONTICA_WORKSPACE; available: a, b`) — the "single workspace auto-select" lives **only** in the client (W7, design §0.4); the server never guesses. `--project <id|name|root_path>` resolves the same way (`resolveProjectRef`; ambiguous names / paths are errors). `--cwd` is gone from `task create` / `issue create` / `issue run`.

### Archive = soft delete, undo = `POST …/restore` (since 12-02-archive-bulk)

| Method | Path (under `/api/workspaces/{workspace_id}`) | Handler | Success | Errors |
|---|---|---|---|---|
| `DELETE` | `/tasks/{id}` | `Handler.ArchiveTask` | `204` | `404 task not found`; `409 task is not terminal; cancel it first` |
| `DELETE` | `/conversations/{id}` | `Handler.ArchiveConversation` (existing) | `204` | `404`; `409 conversation has active tasks; cancel or wait for them first` |
| `POST` | `/tasks/{id}/restore` | `Handler.RestoreTask` | `200 taskResponse` | `404 task not found` (missing **or** not archived) |
| `POST` | `/conversations/{id}/restore` | `Handler.RestoreConversation` | `200 conversationResponse` | `404 conversation not found` (missing **or** not archived) |
| `GET` | `/tasks?archived=1\|0` | `ListTasks` | `200 {tasks}` | `400 archived must be 1 or 0` |
| `GET` | `/conversations?archived=1\|0` | `ListConversations` | `200 {conversations}` | `400 archived must be 1 or 0` |

- **`DELETE` means archive, never hard delete**, on both rows; the verb mirrors the existing conversation route so a client learns one convention. There is no HTTP verb for "undo delete", so restore is a `POST` on a `/restore` sub-resource (a `DELETE` body is unreliable through proxies). Repeating `DELETE` on an archived row answers **204** and pushes **no** frame — clients retry freely.
- `taskResponse` carries `archived bool` + `archived_at *string` (`omitempty`, RFC3339 — absent when active); `conversationResponse.archived` already existed. Archive and restore both re-broadcast the full row via the existing `notifyTaskUpserted` / `notifyConversationUpserted` **after** the write (hook rule holds); no new `ui:*` event. The desktop store routes an archived `ui:task` / `ui:conversation` frame to the "remove from list + clear selection" path (frontend `state-management.md` §Conversations / §Archived rows).
- **No batch endpoint by design** (PRD D6): the desktop loops the single-row routes with `Promise.allSettled` and reports `归档 n 条，跳过 m 条`; per-row pushes keep every other client in sync. Keep it that way unless a measured round-trip cost on a 200-row Tab justifies otherwise.
- Terminal-only guard for tasks lives in the SQL predicate, not just the handler (see Database §Archive layer). `ArchiveConversation` keeps its `FOR UPDATE` + active-turn guard; `RestoreConversation` needs neither.
- CLI parity: `nontica task archive|restore <id>`, `task list --archived`, `conversation restore <id>`, `conversation list --archived` (`cmd/nontica/task.go`, `conversation.go`; tests `task_test.go`, `conversation_test.go`). `task list` without the flag still prints archived rows (unset = all), `conversation list` without it still hides them (unset = active) — the flags only narrow.

### Human-side WebSocket (`GET /api/workspaces/{wid}/ws`, `internal/uiws`)

- **Per-workspace fan-out** (since 11-29-workspace-project): the handshake stores the `{workspace_id}` route param on the client (`hub.WithWorkspaceID` → `WorkspaceIDFromContext`); `BroadcastToWorkspace(wid, msg)` reaches only that workspace's clients, an empty id means every client. `SnapshotFunc(ctx, wid)` / `SubscribeHandler(ctx, wid, taskID, afterSeq)` build the snapshot from the workspace's rows only (`buildSnapshot` carries `workspace_id` + `projects`) and a subscribe for a task outside the workspace replays nothing (empty, not an error). The hub still has zero DB access. `ui:runtime` and the four workspace/project frames (`ui:workspace`, `ui:workspace_deleted`, `ui:project`, `ui:project_deleted`) are **global** (`BroadcastToWorkspace("")`) because the workspace list is cross-workspace metadata every switcher needs. Clients therefore must drop a snapshot whose `workspace_id` is not their selection (the stale packet from around a switch) — the desktop store does.
- **Hook rule**: a handler notifies through `h.Notifier` only after the row is committed, and a notify failure is logged, never returned to the caller. Task mutations call `NotifyTaskUpserted(workspaceID, newTaskResponse(row))` (every entity `Notify*` takes the row's `workspaceID` first since 11-29-workspace-project; `ReportTaskMessages` falls back to the global broadcast when the task row is already cascade-deleted); message inserts call `NotifyTaskMessages(taskID, rows)` with the rows actually returned by `CreateTaskMessages` (`:many` + `RETURNING *`, so `ON CONFLICT DO NOTHING` re-reports push nothing). The sweeper does not build DTOs — it calls `h.NotifyTasksChanged(ctx, ids...)` / `h.NotifyRuntimesChanged(ctx, ids...)`, which re-read the rows and broadcast.
- **Heartbeat throttle**: `notifyRuntimeHeartbeat` pushes `ui:runtime` immediately on status change, otherwise at most once per 30 s; never broadcast on every 5 s heartbeat.
- **Snapshot ordering**: the hub registers a client in `buffering` state under `h.mu`, renders the snapshot, queues it, then flushes the frames broadcast during rendering in order before starting the write pump. The snapshot is therefore always the first frame and no increment is lost or reordered. All reads/writes of `buffering` happen under `h.mu` (an unsynchronised write here was a real review finding). Regression tests: `TestSnapshotPrecedesFramesBroadcastDuringRender`, `TestSnapshotFirstUnderConcurrentBroadcast`.
- **Delivery semantics**: at-most-once, lossy. Per-client `sendBuffer = 64`; a full queue evicts the client (it reconnects → `ui:snapshot` → `ui:subscribe{after_seq}`). `writeWait` 10 s, `pingPeriod` 20 s, `pongWait` 60 s, `maxFrameBytes` 64 KiB. `ui:subscribe` replays `ListTaskMessages(after_seq)` in frames of ≤ 2000 rows.
- **Auth**: `appmw.HumanAuthWS` checks `Authorization: Bearer` first, then the `token` query parameter (browsers cannot set headers on `WebSocket`), and rejects with a plain 401 **before** the upgrade. Empty `HUMAN_TOKEN` disables auth, same as `HumanAuth` — but only reachable on a loopback listener because `config.Load` enforces it (next section).
- **CORS for the human API** (`internal/middleware/human_cors.go`, since 11-26-desktop-remote-client): `HumanCORS()` is mounted **before** `HumanAuth` on the human group together with an explicit `r.Options("/*")` route — without that route chi answers a preflight with 405 before any middleware runs. The packaged Electron renderer is a `file://` page: Chromium sends **no `Origin` and no preflight** from it (verified on Electron 45 against a real server), so CORS is irrelevant there; the electron-vite dev page (`http://localhost:5173`) does send `Origin` and preflights every JSON + Bearer request, and is the only client this middleware exists for. Allow-list = loopback http(s) origins, same set as `allowLocalOrigin`; a remote-client desktop is *still* a `file://` page, so the server's own address never has to be allowed. Preflights carry no `Authorization` by browser rule, which is why CORS must run first. Foreign origins get no headers (and the OPTIONS route then falls through to `HumanAuth` → 401); the browser blocks them either way. **A route outside the human group needs it too** (12-01-server-deploy): `GET /api/health` was mounted on the bare chi root without `HumanCORS()`, so the dev-mode renderer's cross-origin read of it came back without `Access-Control-Allow-Origin` and Chromium discarded it — `fetch` threw, and the desktop's connection probe reported 「无法连接到该地址」against a server that was perfectly reachable (packaged `file://` never sends `Origin`, which is why only dev mode saw it). Any new unauthenticated route the renderer reads must be wrapped `r.With(appmw.HumanCORS())`. **The connection probe** (`desktop/src/renderer/src/features/connection/probe-connection.ts`) authenticates with `GET /api/workspaces` — the one protected route with no workspace id — never `/api/runtimes`: that bare path is a 404 tombstone since 11-29 and a 404 reads as 「无法连接」(the probe's test pins the URL).
- **Origin**: `allowLocalOrigin` is the only barrier when no token is configured (cross-site WS handshakes are not subject to CORS). Admit only loopback origins (`127.0.0.1`, `localhost`, `*.localhost`, `[::1]`), `file://` (packaged Electron), and requests with no `Origin` header (CLI/tests). Do not widen it.
- **Upstream frame**: only `ui:subscribe` and `ui:pong` are accepted; every write goes over HTTP. Reuse the `protocol.Message` envelope and the `ui:` prefix; never add a field to a `daemon:*` frame from this code path.
- **Wire envelope discipline** (12-08 ui:conversation bug): every `ui:*` payload shape must be mirrored in `desktop/src/shared/protocol.ts` **as an envelope struct in `internal/protocol/messages.go`, and the HubNotifier must use that struct** — never the bare DTO. `ui:conversation` was once emitted as the raw `conversationResponse` while the desktop reads `payload.conversation` (`UIConversationPayload`), so the frame arrived, `upsertConversation(undefined)` threw silently in the ws client, and new conversations stayed invisible in the sidebar until a manual refresh. The per-frame Go-side tests assert DTO structs via `fakeNotifier`, which cannot catch a wire-shape drift — only a hub-level frame test (`TestNotifyConversationUpsertedFrameShape`) can. When adding a `ui:*` frame: (1) define the payload struct in `internal/protocol`, (2) wrap it in `HubNotifier`, (3) mirror it in `shared/protocol.ts`, (4) add one frame-shape test that dials a real hub and decodes the wire bytes.

Other conventions worth keeping: request bodies capped (`decodeJSON` 1 MiB, message batches 32 MiB), NUL stripped from every string column, tool `input` truncated to a `{"truncated":true,"preview":…}` JSON object (never cut a JSONB string mid-way), WS heartbeat handler runs with a 5 s timeout, `daemon:task_cancelled` only broadcasts when it lacks a `task_id`.

## Listener exposure (`internal/config/config.go`, since 11-26-server-expose)

Contract — one rule, one knob pair:

```go
// Load(): after the DATABASE_URL check
if !IsLoopbackBind(cfg.BindAddr) && cfg.HumanToken == "" {
    return Config{}, fmt.Errorf("BIND_ADDR %q is not loopback; set HUMAN_TOKEN to expose the server", cfg.BindAddr)
}

// IsLoopbackBind reports whether addr only accepts connections from this machine.
// Bare IP literals only: "127.0.0.1", "127.5.4.3", "::1" → true.
// "" / "0.0.0.0" / "::" / any other IP / hostnames (incl. "localhost") / anything bracketed → false.
func IsLoopbackBind(addr string) bool
```

| `BIND_ADDR` | `HUMAN_TOKEN` | `Load()` |
|---|---|---|
| `127.0.0.1` / `::1` | empty | OK (unauthenticated, loopback only — `main.go` logs `(loopback only)`) |
| `127.0.0.1` / `::1` | set | OK (authenticated) |
| `0.0.0.0` / `::` / LAN or ZeroTier IP / `localhost` / hostname | empty | **error**, exit 1 |
| same | set | OK |

- **Hostnames are deliberately not loopback** (`localhost` included): `net.Listen` resolves them via `/etc/hosts`, which may not point at loopback. README says "use `127.0.0.1` / `::1`, not `localhost`".
- **Brackets are deliberately rejected**: `net.ParseIP("[::1]")` fails, so `[::1]` / `[[::1]]` / `]::1[` → false. `net.Listen` would turn `[::1]` into `[[::1]]:port` (`missing port`) anyway; failing in `Load()` gives a message that names `BIND_ADDR`.
- **Do not "fix" `HumanAuth`/`HumanAuthWS` to be fail-closed on empty token** — desktop dev (`bind_addr=127.0.0.1`, no token) and the integration tests rely on it; the listener rule above is the guard. `DaemonAuth` is separately fail-closed by design.
- Error copy is an English key like `"DATABASE_URL is required"`; the desktop shows its own Chinese reason text.

Runtime sweeper knobs (`cmd/server/runtime_sweeper.go`) — two independent values, do not merge them again:

| env | default | feeds | meaning |
|---|---|---|---|
| `RUNTIME_STALE_SECONDS` | 150 | `MarkRuntimesOffline` + `@stale_secs` in `ReclaimStaleActiveTasks` | heartbeat age after which a runtime is offline; also the "runtime is gone" threshold for zombie reclaim |
| `RUNNING_STALE_SECONDS` | 150 | `ReclaimStaleActiveTasks.RunningStaleSecs` | a `running` task with no heartbeat for this long is a zombie → `failed`, retry allowed |
| `RUNTIME_RECONNECT_GRACE_SECONDS` | 900 | `FailTasksForOfflineRuntimes.ReconnectGraceSecs` | how long an offline runtime's tasks stay alive waiting for it to come back (ZeroTier / WAN blips must not kill work) |

History: the two sweeper calls used to share `RuntimeReconnectGraceSeconds`; a single 150 s value meant "one parameter, opposite requirements" (grace should be wide, zombie detection tight).

Tests that pin this: `internal/config/config_test.go` — `TestIsLoopbackBind` (table incl. bracketed and hostname rows), `TestLoad_BindAddrRequiresToken` (matrix rows via `t.Setenv`), `TestLoad_RunningStaleSeconds` (default / override / invalid). Add a row whenever you widen the matrix.

## Daemon autostart (`cmd/nontica/daemon_autostart*.go`, since 11-26-daemon-autostart)

Contract (see `directory-structure.md` §Platform seams for the code shape):

- `nontica daemon autostart enable [--config]` writes the login service and **does not start** it; `start` starts/restarts it now; `disable` removes the registration and **does not stop** a running daemon; `status [--json]` returns `{present?, enabled, managed?, mechanism, location?, command?, note?}` (`omitempty` on the optional keys is part of the contract — the CLI test pins it).

[ACP guardrail: output capped at 48.8KB (~1.3KB dropped). To see more, narrow the query or redirect output to a file and read the relevant slice.]