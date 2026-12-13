# Cross-Layer Thinking Guide

> **Purpose**: Think through data flow across layers before implementing.

---

## The Problem

**Most bugs happen at layer boundaries**, not within layers.

Common cross-layer bugs:

- API returns format A, frontend expects format B
- Database stores X, service transforms to Y, but loses data
- Multiple layers implement the same logic differently

---

## Before Implementing Cross-Layer Features

### Step 1: Map the Data Flow

Draw out how data moves:

```
Source → Transform → Store → Retrieve → Transform → Display
```

For each arrow, ask:

- What format is the data in?
- What could go wrong?
- Who is responsible for validation?

### Step 2: Identify Boundaries

| Boundary              | Common Issues                     |
| --------------------- | --------------------------------- |
| API ↔ Service         | Type mismatches, missing fields   |
| Service ↔ Database    | Format conversions, null handling |
| Backend ↔ Frontend    | Serialization, date formats       |
| Component ↔ Component | Props shape changes               |

### Step 3: Define Contracts

For each boundary:

- What is the exact input format?
- What is the exact output format?
- What errors can occur?

---

## Common Cross-Layer Mistakes

### Mistake 1: Implicit Format Assumptions

**Bad**: Assuming date format without checking

**Good**: Explicit format conversion at boundaries

### Mistake 0: Wire Envelope Drift (nontica: ui:* frames)

The Go side owns the frame, the TS side owns the mirror, and **nothing compiles them together**. A payload emitted as the bare DTO while the client reads `payload.<entity>` is exactly a format-A-vs-format-B bug that type-checks on both sides. Real case (12-08): `HubNotifier.NotifyConversationUpserted` broadcast the raw `conversationResponse` while `shared/protocol.ts` declared `UIConversationPayload{conversation}` — the store's `upsertConversation(undefined)` threw inside the ws client's `handleFrame`, the error vanished (no listener), and the UI silently needed a refresh. Guards: every `ui:*` frame gets (1) a payload struct in `internal/protocol/messages.go`, (2) the HubNotifier wrapping it, (3) the mirror in `shared/protocol.ts`, (4) one hub-level frame test that dials a real hub and decodes the wire bytes. Fake-notifier tests assert Go structs and cannot catch this.

### Mistake 1b: 新的 daemon → server 上报路由没先说清「best-effort 还是终态」

nontica 的 daemon→server 上报有两条完全不同的可靠性契约，先选一条再动手：

- **终态**（complete / fail / cancel-ack）：进 `~/.nontica/workspaces/.pending-terminal-reports/` outbox，必须送达、可重放、`IsPermanent` 语义与 426 闸门按 `backend/quality-guidelines.md` §Errors 办。
- **装饰性/可丢**（如 `POST /tasks/{id}/context_usage` 的上下文采样、`conversation_title`、`followup_suggestions`）：一次失败即丢 + 限流/debug 日志，不重试、不进 outbox、绝不改变任务终态；老 server 的 404 就是「本版本没有这个功能」，不是错误。

判断依据：丢掉这条数据会不会影响任务状态机或审计？会 → 终态；只会让 UI 少一次刷新 → 装饰性。写反了会得到两种坏结果之一：把装饰数据塞进 outbox（重放风暴 / 脏 outbox），或把终态当装饰（静默丢任务）。配套要求：装饰性上报的回调不能跑在 stdout reader 这种不能被阻塞的 goroutine 上（`internal/agent/pi.go` 必须 `go func()` 派发）。

### Mistake 1c: 「REST 首屏 + 帧推送」的数据，配套的模块级状态没有随 workspace 一起清

当一份数据同时有「REST 读首屏」和「WS 帧更新」两个来源时（`context_usage`、命令目录），往往还需要第三块东西：**不在 store 里的协调状态**——节流表、「帧还没到」的回落定时器、帧先于列表到达时的暂存表。它们是模块级的（不是服务端数据，不该进 store），但它们的**生命周期必须和 store 里那张 map 完全一致**：`setCurrentWorkspace` / `reset` 清 map 时，这些也要清。

为什么容易漏：store 清自己的字段很自然；模块级状态在另一个文件里，`setCurrentWorkspace` 不知道它，而那个模块又 import 了 store（反向 import 会成环）。12-13-composer-slash-commands 的第一版就只清了 store 那一半：切走后一个在途的 15 s 回落定时器在新 workspace 的 store 里凭空写了一条 `loading` 占位，切回来 5 分钟内的探测被旧节流记录压掉——两个症状都不在 store 层，单看任何一边都测不出来。

做法：找到**唯一切换入口**（`realtime/ws.ts` 的 `switchWorkspace`——它本来就是「store + HTTP client 一起切」的那个点），在那里调用模块导出的 `clear*()`；store 不得反向 import `features/*`。测试必须跨过这条边：在切换前种一个在途定时器 / 一条节流记录，切换后断言它们不再起作用（`realtime/ws.test.ts`「switchWorkspace clears the module-level …」）。

```ts
// WRONG: 只清 store 那一半，模块级状态跨 workspace 存活
// store/realtime.ts
setCurrentWorkspace(id) { this.commandsByKey = new Map() }

// CORRECT: 切换入口同时清配对的模块级状态
// realtime/ws.ts
export function switchWorkspace(store, id) {
  clearCommandRequests()   // 节流表 / 回落定时器 / 暂存目录
  store.setCurrentWorkspace(id)
  getApi().setWorkspaceId(id)
}
```

### Mistake 2: Scattered Validation

**Bad**: Validating the same thing in multiple layers

**Good**: Validate once at the entry point

### Mistake 3: Leaky Abstractions

**Bad**: Component knows about database schema

**Good**: Each layer only knows its neighbors

### Mistake 4: Every Consumer Parses The Same Payload

**Bad**: A command reads JSONL events and casts fields inline:

```typescript
const thread = (ev as { thread?: string }).thread;
const labels = (ev as { labels?: string[] }).labels;
```

This looks local, but it means every consumer owns a private version of the
event contract. The next field change will update one command and miss another.

**Good**: Decode once at the event boundary, then export typed projections:

```typescript
if (!isThreadEvent(ev)) return false;
return ev.thread === filter.thread;
```

**Rule**: For append-only logs, JSON streams, RPC payloads, or config files,
create one owner for:

- event / payload type definitions
- type guards and normalization from `unknown`
- metadata projections used by UI commands
- reducers that replay state from the source of truth

Rendering code may format fields, but it must not redefine the payload contract.

---

## Checklist for Cross-Layer Features

Before implementation:

- [ ] Mapped the complete data flow
- [ ] Identified all layer boundaries
- [ ] Defined format at each boundary
- [ ] Decided where validation happens

After implementation:

- [ ] Tested with edge cases (null, empty, invalid)
- [ ] Verified error handling at each boundary
- [ ] Checked data survives round-trip
- [ ] Checked that consumers import shared decoders / projections instead of
      casting payload fields locally
- [ ] Checked that derived state points back to the source event identifier
      (`seq`, `id`, `version`) instead of inventing a second cursor

## When to Create Flow Documentation

Create detailed flow docs when:

- Feature spans 3+ layers
- Multiple teams are involved
- Data format is complex
- Feature has caused bugs before

---

## Event Log / Projection Boundary

Append-only logs are cross-layer contracts. A single event travels through:

```
CLI input → event writer → events.jsonl → reader → filter → reducer → display
```

### Checklist: After Adding A New Event Kind Or Field

- [ ] Add the event kind to the central event taxonomy
- [ ] Add a typed event variant or type guard at the event layer
- [ ] Add normalization helpers for array/object fields that come from
      user input or JSON
- [ ] Keep `seq` / `id` assignment in the event writer only
- [ ] Make filters and reducers consume the typed event guard, not local casts
- [ ] Make display code consume reducer output or typed events, not raw JSON
- [ ] Add at least one regression that proves history replay and live filtering
      use the same filter model

**Real-world example**: Thread channels added `kind: "thread"`, `description`,
`context`, labels, and `lastSeq`. The first implementation replayed thread
state correctly, but several commands still re-parsed event payload fields with
local casts. The fix was to make the core event layer own `ThreadChannelEvent`
and `isThreadEvent`, make `reduceChannelMetadata` the only channel metadata
projection, and make `reduceThreads` the only thread replay reducer.
