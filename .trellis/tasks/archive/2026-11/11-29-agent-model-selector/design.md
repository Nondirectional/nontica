# Design — agent 模型选择器

## 1. 总体

```
┌──────────── daemon（执行机） ────────────┐        ┌──────── server ────────┐        ┌──────── desktop ────────┐
│ modelProbeLoop                           │        │                        │        │                        │
│   pi --mode rpc --no-session --offline   │        │ POST /api/daemon/      │        │ realtimeStore          │
│      --no-extensions                     │        │      heartbeat         │        │   .runtimes[i].models  │
│   stdin: {"type":"get_available_models"} │        │   {runtime_id,         │        │        ▲               │
│   stdout: response.data.models[]         │ ──▶    │    models?: […]}  ────────▶  │  ui:runtime / snapshot │
│                                          │        │   UpdateRuntimeModels  │        │        │               │
│   比对 modelsJSON 相同 → 不带 models     │        │   notifyRuntimeHeartbeat──────▶│  model-options.ts      │
└──────────────────────────────────────────┘        └────────────────────────┘        │   Select searchable   │
                                                                                         │   AgentDialog /        │
                                                                                         │   NewTaskDialog        │
                                                                                         └────────────────────────┘
```

三层各自职责：
- **daemon** 负责"知道有哪些模型"：周期探测 pi，结果缓存为 `modelsJSON`，心跳时只在变化时携带。
- **server** 负责"存下来并发出去"：`agent_runtime.models` JSONB，心跳时写入，DTO 带出；agents 接口做成员校验。
- **desktop** 负责"让用户选"：按 runtime 过滤选项，可搜索下拉，哨兵值表达"留空"。

## 2. 线协议（`internal/protocol/messages.go`）

```go
// RuntimeModel is one model a runtime's pi reports through the RPC
// get_available_models command. The selector handed to pi is Provider + "/" + ID.
type RuntimeModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	API           string   `json:"api"`
	Reasoning     bool     `json:"reasoning"`
	ContextWindow int64    `json:"context_window"`
	MaxTokens     int64    `json:"max_tokens"`
	Input         []string `json:"input,omitempty"`
}

// Selector is the pi --model value for this model.
func (m RuntimeModel) Selector() string { return m.Provider + "/" + m.ID }
```

`DaemonHeartbeatRequestPayload` 新增：

```go
	// Models is the runtime's current pi model list, sent only when it changed
	// since the last accepted heartbeat. Empty = unchanged.
	Models []RuntimeModel `json:"models,omitempty"`
```

WS 心跳复用同一结构体但不填 `Models`（见 D2）。

`protocol.RuntimeModel` 的 JSON 标签就是桌面端 `RuntimeModel` 的契约（`type-safety.md`：wire 与 `shared/protocol.ts` 同一提交内同步）。

## 3. daemon

### 3.1 探测（`internal/daemon/pi_models.go`，新文件）

```go
// piModelLister runs one pi RPC process and returns the models it reports.
// Kept behind an interface so tests never spawn a real pi.
type piModelLister interface {
	ListModels(ctx context.Context, executable string) ([]protocol.RuntimeModel, error)
}

func (d *Daemon) probeModels(ctx context.Context) ([]protocol.RuntimeModel, error) {
	listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return d.models.probe(listCtx, d.cfg.PiExecutable)
}
```

真实实现 `rpcModelProbe`：
- `exec.LookPath(executable)` → 失败返回 `pi executable not found: …`。
- `cmd.Cancel` 对整个进程组发 SIGKILL（与 `pi.go` 的 no-op `Cancel` 不同：探测没有需要优雅释放的状态，而 no-op 会让 `sleep 30` 跑满 30s）；另起一个 goroutine 在 `ctx.Done()` 后等待 `WaitDelay` 再关闭 stdout/stderr，防止脱离进程组的后代持有 stdout 让读循环永久阻塞。
- `cmd := exec.CommandContext(ctx, path, "--mode", "rpc", "--no-session", "--offline", "--no-extensions")`；`cmd.Dir` 设为 `os.TempDir()`，避免 pi 读取项目级配置（`--no-extensions` 已禁用扩展，但 cwd 仍影响 `AGENTS.md` 等发现）；`cmd.Env = os.Environ()`；`configureProcessGroup(cmd)`。
- 取 `StdoutPipe` / `StderrPipe`，stderr 复制到 logger（`[pi:models] ` 前缀）；`cmd.Start()` 后向 stdin 写 `{"type":"get_available_models"}\n` 并 **关闭 stdin**（pi 在 EOF 时退出；不关会常驻）。
- 逐行读 stdout，跳过空行；每行 `json.Unmarshal` 到私有的 `rpcModelFrame{Type, Command, Success, Error, Data{Models []piRPCModel}}`，命中 `Type=="response" && Command=="get_available_models"` 即记录结果；其它帧（扩展 UI 请求等）忽略。
- **pi 的键名是 camelCase**（`contextWindow` / `maxTokens`，pi 1.6.1 实测），而线协议/桌面端是 snake_case。因此解码目标是私有的 `piRPCModel`（camelCase tag），再显式映射到 `protocol.RuntimeModel`；绝不能把 pi 输出直接 unmarshal 进协议类型（`TestRPCModelProbeDecodesRealPiKeys` 是 golden fixture）。`Success==false` 时把 pi 返回的 `error` 文本带进错误，优先于退出码。
- 读到 EOF 后 `cmd.Wait()`；若没拿到结果 → `pi did not report models`。
- 结果按 `Provider, ID` 排序后返回，保证同样输入产生同样的 JSON（D3 的字节比对依赖这一点）。

### 3.2 状态与循环（`internal/daemon/daemon.go`）

Daemon 新增字段：

```go
	models     piModelLister            // 默认 rpcModelProbe{}，测试注入 stub
	modelsMu   sync.Mutex
	modelsJSON []byte                   // nil = 尚未成功探测/上报
	modelsSent bool                     // 当前 modelsJSON 已被 server 接受
	modelsCond chan struct{}            // 探测完成/重注册时唤醒刷新 loop（容量 1）
```

- `setModels(models []protocol.RuntimeModel)`：序列化 + 排序后的 JSON，若与 `modelsJSON` 字节相等则只返回 false；否则替换，`modelsSent=false`，返回 true。
- `pendingModels() []byte`：`modelsJSON != nil && !modelsSent` 时返回**原始字节**，否则 nil。心跳 `tick()` 把它 unmarshal 成切片传给 `client.Heartbeat(ctx, runtimeID, models)`。
- `markModelsReported(raw []byte)` 是 compare-and-set：只有当 `raw` 与当前 `modelsJSON` 字节相同时才置 `modelsSent=true`，这样探测循环在发送与 ack 之间存入的新列表不会被旧 ack 清掉。**`gone` ack 不调用它**：server 在 gone 分支返回前不写任何东西，而重注册会拿到新的 runtime id，其行必须仍然收到列表。多 runtime 下每个 runtime 各自确认。
- 启动流程 `run()`：在 `registerWithRetry` 成功后 `go d.modelProbeLoop(ctx)`。`modelProbeLoop`：
  1. 立即探测一次；成功 → `setModels`；失败 → `logger.Warn("probe models failed", "error", err)`（R1：不清空）。
  2. `ticker := time.NewTicker(d.cfg.ModelsRefreshInterval)`；`select` 等 `ticker.C`、`modelsCond`（`reregister` 成功后 `notifyModelsProbe()` 非阻塞写）、`ctx.Done()`。
- `reregister()` 成功分支追加 `d.notifyModelsProbe()`。
- 多 runtime：daemon 目前只有一个 pi runtime；`pendingModels` 对每个 runtime 心跳都返回同一列表，第一个成功的心跳把 `modelsSent` 置 true，后续 runtime 不再重复上报（server 对每个 runtime 都写同一份数据是正确的，因为 pi 配置在机器级别）。

### 3.3 client（`internal/daemon/client.go`）

```go
func (c *Client) Heartbeat(ctx context.Context, runtimeID string, models []protocol.RuntimeModel) (*protocol.DaemonHeartbeatAckPayload, error) {
	body := protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID, Models: models}
	var ack protocol.DaemonHeartbeatAckPayload
	if err := c.postJSON(ctx, "/api/daemon/heartbeat", body, &ack); err != nil {
		return nil, err
	}
	return &ack, nil
}
```

`wakeup.go` 的 WS 心跳构造 `protocol.DaemonHeartbeatRequestPayload{RuntimeID: id}` 不变（`Models` 为 nil → `omitempty` 不出现）。

### 3.4 配置（`internal/daemon/config.go`）

两个结构体各加 `ModelsRefreshInterval time.Duration \`yaml:"models_refresh_interval"\`` / 解析态 `string`；`DefaultModelsRefreshInterval = 5 * time.Minute`；空值回退默认。README 配置表加一行。

## 4. 存储（`pkg/db`）

`005_runtime_models.up.sql`：

```sql
-- 005_runtime_models.up.sql
-- agent_runtime.models: the pi model list the daemon probed on that machine
-- (RPC get_available_models). '[]' = unknown (old daemon / probe failed).
ALTER TABLE agent_runtime ADD COLUMN IF NOT EXISTS models JSONB NOT NULL DEFAULT '[]';
```

`005_runtime_models.down.sql`：`ALTER TABLE agent_runtime DROP COLUMN IF EXISTS models;`

`runtime.sql` 追加：

```sql
-- name: UpdateRuntimeModels :exec
-- Written from the daemon heartbeat when the reported list changed. The
-- caller only sends models on change, so this runs at most once per refresh.
UPDATE agent_runtime SET models = @models::jsonb WHERE id = @id;
```

sqlc 生成后 `db.AgentRuntime.Models []byte`、`UpdateRuntimeModelsParams{Models []byte; ID pgtype.UUID}`。复用 `make sqlc`（本机无 `sqlc` 二进制时用 `go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate`）。

## 5. server handler

### 5.1 心跳持久化（`internal/handler/daemon.go` `DaemonHeartbeat`）

```go
	row, touchErr := h.DB.TouchRuntimeHeartbeat(ctx, runtimeID)
	…（gone 分支不变）
	if len(req.Models) > 0 {
		raw, err := json.Marshal(req.Models)
		if err == nil {
			if _, err := h.DB.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{Models: raw, ID: row.ID}); err != nil {
				slog.Warn("update runtime models", "err", err, "runtime_id", req.RuntimeID)
			} else {
				row.Models = raw
			}
		}
	}
	if modelsUpdated {
		h.notifyRuntimeUpserted(row)   // 绕过 30s 节流，列表只在变化时到达，不应被延迟
	} else {
		h.notifyRuntimeHeartbeat(row)
	}
```

`models` 写失败只 Warn：心跳本身仍然成功（与 cancel 列表查询失败的处理一致）。`notifyRuntimeUpserted` 同时刷新节流时间戳，紧随其后的普通心跳不会重复推送。

### 5.2 DTO（`internal/handler/handler.go`）

```go
type runtimeResponse struct {
	…（原字段）
	Models []protocol.RuntimeModel `json:"models"`
}

func decodeRuntimeModels(raw []byte) []protocol.RuntimeModel {
	models := []protocol.RuntimeModel{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &models)
	}
	return models
}
```

`newRuntimeResponse` 填 `Models: decodeRuntimeModels(rt.Models)`。`ui:snapshot`（`ListAgentRuntimes`）与 `ui:runtime`（register / heartbeat）都走这一函数，无需改 notifier。

### 5.3 agents 校验（`internal/handler/agent.go`）

抽一个纯函数便于单测：

```go
// validateAgentModel checks that model is one of runtime's reported models.
// Runtimes without model information (older daemon, failed probe) skip the check.
func validateAgentModel(runtime db.AgentRuntime, model string) error {
	if model == "" || len(runtime.Models) == 0 {
		return nil
	}
	for _, m := range decodeRuntimeModels(runtime.Models) {
		if m.Selector() == model {
			return nil
		}
	}
	return errors.New("model must be one of the runtime's available models")
}
```

- `CreateAgent`：在既有 `GetAgentRuntime` 成功后调用 `validateAgentModel(runtime, req.Model)` → 400。
- `UpdateAgent`：既有 runtime 检查拿到 `runtime` 行后，若 `params.Model.Valid || params.ClearModel` 或 runtime 发生变化（`params.UnsetRuntime || params.RuntimeID.Valid`），则需要校验的 model 取 `params.ClearModel ? "" : params.Model.String`，runtime 取 `params.UnsetRuntime ? (零值，跳过) : runtime`；若 model 没变但 runtime 变了，先 `GetAgent` 读当前 model 再校验（避免 PATCH 只改 runtime 时把非法组合写进去）。校验在 `UpdateAgent` 写库**之前**，400 时不写库。
- 注意：PATCH 重新发送**与当前值相同**的 `model` 也算 `modelChanged`（按出现而非按 diff），因此列表收缩后这种 PATCH 会 400。桌面端 `diffAgentForm` 只发送变化字段所以不受影响；直接调 API 的调用方需要不发送未变字段。`"[]"` 或非法 JSON 的 `models` 列视为无模型信息，跳过校验。

## 6. 桌面端

### 6.1 类型（`desktop/src/shared/protocol.ts`）

```ts
export interface RuntimeModel {
  id: string
  name: string
  provider: string
  api: string
  reasoning: boolean
  context_window: number
  max_tokens: number
  input?: string[]
}
export interface Runtime { …; models?: RuntimeModel[] }
```

### 6.2 纯函数（`desktop/src/renderer/src/features/agents/model-options.ts`，新文件）

```ts
export const INHERIT_MODEL = '__inherit__'

export interface ModelOption { value: string; label: string; disabled?: boolean }

export function modelSelector(m: RuntimeModel): string
export function formatContextWindow(n: number): string       // 400000 → "400K"
export function modelLabel(m: RuntimeModel, source?: string): string  // "gpt-5 · GPT-5 · 400K" (+ " · macbook")
export function modelOptions(runtimes: Runtime[], runtimeId: string): ModelOption[]
export function modelBelongsTo(m: string, runtimes: Runtime[], runtimeId: string): boolean
export function toModelValue(v: string): string   // INHERIT_MODEL → ''
export function fromModelValue(m: string): string // '' → INHERIT_MODEL
```

`modelOptions` 规则：
- `runtimeId` 非空 → 只取 `runtimes.find(r => r.id === runtimeId)?.models ?? []`。
- 否则取所有 `status === 'online'` 的 runtime 的并集，按 `value` 去重；在线 runtime 多于一个时 `source = runtimeLabel(rt)`（从 `AgentsPage.tsx` 移到 `model-options.ts` 并由 `AgentsPage` 反向 import，消除现有循环依赖）。
- 标签必须是单一字符串（`@non/ui` searchable Select 的过滤依赖 `children` 为纯文本）。

### 6.3 `AgentDialog.tsx`

- `import { INHERIT_MODEL, modelOptions, modelSelector, toModelValue, fromModelValue, modelBelongsTo } from './model-options'`。
- Runtime Select 的 `onValueChange`：`const next = v; set('runtimeId', next); if (form.model !== '' && !modelBelongsTo(form.model, runtimes, next)) set('model', '')`。
- 模型 FormField：

```tsx
<FormField label="模型" htmlFor="agent-model" hint="provider/id；留空继承 runtime 默认">
  <Select
    id="agent-model"
    searchable
    aria-label="模型"
    value={fromModelValue(form.model)}
    onValueChange={(v) => set('model', toModelValue(v))}
    disabled={options.length === 0 && form.model === ''}
  >
    <SelectItem value={INHERIT_MODEL}>继承 runtime 默认</SelectItem>
    {options.map((o) => <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>)}
    {form.model !== '' && !inOptions(form.model) && (
      <SelectItem value={form.model}>{`${form.model}（当前值，不在列表中）`}</SelectItem>
    )}
  </Select>
</FormField>
```

- `options` 用 `useMemo` 依赖 `runtimes, form.runtimeId`。列表为空且无当前值时在 hint 位置显示"runtime 未上报模型列表"。
- `diffAgentForm` / 提交逻辑不变（`form.model` 仍是 `'' | 'provider/id'`）。

### 6.4 `NewTaskDialog.tsx`

- `const runtimes = useRuntimes()`；`const agent = agents.find(a => a.id === agentId)`；`options = useMemo(() => modelOptions(runtimes, agent?.runtime_id ?? ''), …)`。
- 第一项文案"跟随 agent"；提交 payload `model: toModelValue(modelValue)`；成功后重置为 `INHERIT_MODEL`。无当前值且列表为空时禁用并提示"暂无 runtime 上报模型列表"。

### 6.5 测试

- `model-options.test.ts`：按 runtime 过滤、并集去重、来源标注、哨兵转换、`modelBelongsTo`。
- `AgentDialog.test.tsx`：把两处 `fireEvent.change(getByLabelText('模型'))` 改为 combobox 交互（`click(combobox)` → `click(getByRole('option', {name: …}))`）；新增：切换 runtime 清空不属于新 runtime 的 model；不在列表中的当前值保留为选项；runtime 无模型时禁用。
- `NewTaskDialog.test.tsx`：'carries the model field through submit' 改为通过下拉选择 `magpie/auto`（需先 `realtimeStore.applySnapshot({ tasks: [], runtimes: [runtimeWithModels], agents: [], issues: [] })` 并在 afterEach 清空）。
- Go：`pi_models_test.go` 用 `t.TempDir()` 写 `#!/bin/sh` 脚本模拟 pi（输出一行噪音帧 + 一行 response 帧）验证解析；超时 / 无输出 / `success:false` 返回错误；`TestValidateAgentModel` 纯单测覆盖 R4 三个分支；DB 测试覆盖 `UpdateRuntimeModels` 往返与 `decodeRuntimeModels`。

## 7. 风险

| 风险 | 缓解 |
|---|---|
| pi 进程在 RPC 模式下不退出（stdin 未关） | 写入命令后立刻 `Close` stdin；`WaitDelay` + ctx 超时双保险 |
| 不同 pi 版本 response 字段变化 | 只依赖 `id/name/provider/api/reasoning/contextWindow/maxTokens/input`，这些在 `Model` 对象文档中稳定；解析失败保留旧列表 |
| `modelsJSON` 比对因 map 顺序不稳定而误判变化 | 探测结果先按 `Provider,ID` 排序再序列化 |
| 心跳 200 但 server 写库失败导致 `modelsSent` 提前置 true | 下一次周期探测（≤5m）会重新比对并重发；可接受 |
| `@non/ui` searchable Select 对非字符串 children 退化为不过滤 | 选项标签用模板字符串；单测断言选项可被过滤 |
| 旧 daemon 升级后首次心跳前 UI 看不到模型 | 探测在注册成功后立即执行，通常在下一次心跳（≤15s）内带出；写入后用 `notifyRuntimeUpserted` 立即推送，不受 30s 心跳节流影响 |
| pi 的 `success:false` 只给退出码 | 优先使用 pi 帧里的 `error` 文本 |
| 心跳 200 但 ack 为 `gone` | 不标记已上报；列表留给重注册后的新 runtime id |
