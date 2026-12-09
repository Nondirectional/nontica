# Design — 发布地基：版本号注入与三端兼容闸门

对应 `prd.md` R1–R7。本文只写技术设计；需求与验收以 PRD 为准。

## 0. 一句话架构

```
                 git tag "0.2.0"（唯一来源）
                       │ git describe --tags --exact-match --dirty ──┬─ "0.2.0"
                       │                                            └─ 其他一切 → "dev"
      ┌────────────────┼──────────────────────────────┐
      ▼                ▼                              ▼
 ldflags -X        ldflags -X                   set-version.mjs → package.json
 internal/version  internal/version              electron-vite define __VERSION__
 (nontica CLI /    (nontica-server /             check-bin-version.mjs 机械校验
  daemon)           nontica-migrate)
      │                │
      │ X-Client-Version 头 + daemon_version 字段      ▼
      └───────────────▶│ DaemonVersionGate（426）  /api/health {service,version,min_client_version,…}
                       │ heartbeat ack {latest_daemon_version}  ──▶ desktop 远程模式横幅
                       ▼
                 agent_runtime.daemon_version（展示用）
```

三条铁律：
1. **闸门只看请求头**（`X-Client-Version`），落库字段只用于展示。
2. **`dev` 永远放行**，不可解析一律视为未知而非过旧。
3. **新 daemon 遇 426 等待不退出**；旧 daemon 的重试风暴由 server 侧日志限流兜底。

## 1. `internal/version`（Go）

```go
package version

var (
    Version = "dev"  // -X nontica/internal/version.Version=…
    Commit  = ""     // -X nontica/internal/version.Commit=…
)

type V struct{ Major, Minor, Patch uint64 }

// Parse 严格接受 x.y.z：三段非负整数，无前缀 / 预发布 / build metadata / 前后空白 / 前导零。
func Parse(s string) (V, bool)
func Compare(a, b V) int
func (v V) String() string
func String() string { if Version == "" { return "dev" }; return Version }   // 供 --version
func Line(name string) string  // "nontica 0.2.0 (commit abc1234)" / "nontica dev"
```

- 实现不引第三方 SemVer 库：严格 `x.y.z` 手写 20 行，规则简单到不需要依赖；`golang.org/x/mod/semver` 会接受 `v` 前缀与预发布，与 D1「纯三段」冲突。
- 前导零（`01.2.0`）拒绝：避免 `Parse("01.2.0") == Parse("1.2.0")` 导致两个字符串比较相等但展示不同的歧义。
- 上限：每段 `uint64`，`strconv.ParseUint` 溢出即拒绝。

## 2. 构建注入

### 2.1 Makefile

```make
VERSION ?= $(shell git describe --tags --exact-match --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null 2>/dev/null || echo unknown)
LDFLAGS := -X nontica/internal/version.Version=$(VERSION) -X nontica/internal/version.Commit=$(COMMIT)

GOBUILD := $(GO) build -ldflags '$(LDFLAGS)'
```

- `--exact-match`：HEAD 不在 tag 上 → 非零退出 → `dev`。`--dirty`：有未提交改动 → 输出带 `-dirty` 后缀——**但这仍然是一个成功退出**，所以要在 shell 里再加一道判断：
  ```make
  VERSION ?= $(shell v="$$(git describe --tags --exact-match --dirty 2>/dev/null)" || v=; case "$$v" in ''|*-dirty) echo dev;; *) echo "$$v";; esac)
  ```
  这样三种「非发布」情形统一成 `dev`。
- `build:` / `build-cli` / `build-server` / `build-migrate` / `build-desktop` 全部改用 `$(GOBUILD)`。`go test` / `go vet` / `sqlc` / `migrate` 不动（测试里 `Version` 保持 `dev`）。
- `VERSION` 用 `?=` 允许调用方覆盖（`make build-cli VERSION=0.2.0`），供无 git 环境（如 CI 容器 checkout）使用。

### 2.2 `scripts/deploy.sh`

新增函数，三处交叉编译统一调用：

```bash
# compute_version / compute_ldflags：与 Makefile 规则一致（deployment-guidelines 要求
# deploy.sh 的每个用户可见字符串走 info/ok/warn/die；本函数只 echo 值）。
compute_version() {
  local v
  v="$(git describe --tags --exact-match --dirty 2>/dev/null)" || v=""
  case "$v" in ''|*-dirty) echo dev;; *) echo "$v";; esac
}
compute_ldflags() {
  printf -- '-X nontica/internal/version.Version=%s -X nontica/internal/version.Commit=%s' \
    "$(compute_version)" "$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
}
```

- `cmd_deploy`（254-255 行）：两条 `go build` 加 `-ldflags "$(compute_ldflags)"`。
- `deploy_daemon`（442 行）：`-ldflags='-s -w'` 改为 `-ldflags "-s -w $(compute_ldflags)"`。
- `deploy_daemon` 在编译前 `info "版本：$(compute_version)"`，让操作者一眼看到「这次推的是 `dev` 还是 tag」。
- **注意 UTF-8 `$var（` 规则**（deployment-guidelines）：新函数内所有 `$var` 后接中文的地方用 `${var}`。
- `wait_daemon_registered` 的核对：成功匹配 `daemon registered` 行后，若本地 `VERSION != dev`，再 `grep "daemon_version=<VERSION>"` 同一行（R7.4 要求 daemon 注册日志带 `daemon_version` 字段，见 §4.2）；`dev` 构建跳过。不匹配 → `warn`（不 die：daemon 已注册可用，版本不符属于「推错了二进制」，由人判断是否 `ROLLBACK=previous`）。

### 2.3 `--version` 三端一致

| 二进制 | 实现位置 | 方式 |
|---|---|---|
| `nontica` | `cmd/nontica/main.go` `newRootCmd` | `root.Version = version.String()` + `root.SetVersionTemplate("nontica {{.Version}}\n")`；commit 非空时 `Version` 填 `version.Line("nontica")` 的完整串。cobra 自动提供 `--version` 与 `version` 子命令 |
| `nontica-server` | `cmd/server/main.go` `main()` 第一行 | `if isVersionFlag(os.Args[1:]) { fmt.Println(version.Line("nontica-server")); return }` |
| `nontica-migrate` | `cmd/migrate/main.go` `main()` 第一行 | 同上，名字 `nontica-migrate` |

`isVersionFlag` 放 `internal/version`（`func IsVersionFlag(args []string) bool`：任一元素为 `--version` 或 `-v` 即真；`-v` 是为了和 `docker run image --version` 习惯一致）。**必须在 `config.Load()` / `flag.Parse()` 之前**，这样 `DATABASE_URL` 未设也能输出版本（AC4）。

## 3. 协议变更（`internal/protocol/messages.go`）

```go
type DaemonRegisterRequest struct {
    DaemonID      string                  `json:"daemon_id"`
    DeviceName    string                  `json:"device_name"`
    CLIVersion    string                  `json:"cli_version"`              // pi 版本，不变
    DaemonVersion string                  `json:"daemon_version,omitempty"` // 新
    Runtimes      []DaemonRegisterRuntime `json:"runtimes"`
}

type DaemonHeartbeatAckPayload struct {
    RuntimeID           string   `json:"runtime_id"`
    Status              string   `json:"status"`
    ServerCapabilities  []string `json:"server_capabilities,omitempty"`
    CancelTaskIDs       []string `json:"cancel_task_ids,omitempty"`
    RuntimeGone         bool     `json:"runtime_gone,omitempty"`
    LatestDaemonVersion string   `json:"latest_daemon_version,omitempty"` // 新
}
```

- `daemon_version` 放请求级而非 runtime 级：一个 daemon 一个二进制，一个 daemon 目前只有一个 pi runtime；放请求级避免 `DaemonRegisterRuntime` 再加字段。
- `omitempty` 保证：新 daemon → 旧 server（旧 server 忽略未知字段，Go `encoding/json` 默认行为）；旧 daemon → 新 server（字段缺省 → NULL）。
- 心跳 ack 两处构造点都要填 `LatestDaemonVersion`：HTTP `handler/daemon.go:149-154`（ok 分支；`gone` 分支不填——runtime 已删，提示升级无意义）与 WS `daemon_ws.go:112-117`。`gone` 分支不填也避免旧 daemon 的 `runtime_gone` 路径多出无意义字段。

## 4. 数据层

### 4.1 迁移 `018_runtime_daemon_version`

```sql
-- up
ALTER TABLE agent_runtime ADD COLUMN daemon_version TEXT;
-- down
ALTER TABLE agent_runtime DROP COLUMN IF EXISTS daemon_version;
```

- 可空、无默认：旧行与旧 daemon 的行都是 NULL，与「未知」语义一致。
- 不加索引：只做展示，不做过滤。
- `make sqlc` 后 `db.AgentRuntime.DaemonVersion` 为 `pgtype.Text`。

### 4.2 `UpsertAgentRuntime`

```sql
INSERT INTO agent_runtime (daemon_id, provider, device_name, cli_version, daemon_version, status, last_seen_at, max_concurrent_tasks)
VALUES (@daemon_id, @provider, @device_name, @cli_version, @daemon_version, 'online', now(), @max_concurrent_tasks)
ON CONFLICT (daemon_id, provider) DO UPDATE
SET device_name = EXCLUDED.device_name,
    cli_version = EXCLUDED.cli_version,
    daemon_version = EXCLUDED.daemon_version,
    …
```

- 旧 daemon 不发字段 → handler 传 `pgtype.Text{Valid:false}` → `EXCLUDED.daemon_version = NULL` → 覆盖为 NULL。这是**期望行为**：降级 daemon 后展示也应回到未知。
- `handler.DaemonRegister`（`internal/handler/daemon.go:58-64`）构造 Params 时加 `DaemonVersion: textPG(req.DaemonVersion)`。
- `runtimeResponse` / `newRuntimeResponse`（handler.go:309-337）加 `DaemonVersion *string \`json:"daemon_version,omitempty"\``；CLI `runtimeView` 加同名字段 + `DAEMON` 列；desktop `Runtime` 类型加 `daemon_version?: string | null`。

## 5. server 闸门

### 5.1 `config.Config`

```go
type Config struct {
    …
    MinDaemonVersion     string // NONTICA_MIN_DAEMON_VERSION
    LatestDaemonVersion  string // NONTICA_LATEST_DAEMON_VERSION
    MinClientVersion     string // NONTICA_MIN_CLIENT_VERSION
    LatestClientVersion  string // NONTICA_LATEST_CLIENT_VERSION
}
```

`Load()` 对四个值调用 `envVersion(key) (string, error)`：空 → `""`；非空 → `version.Parse` 失败则 `fmt.Errorf("%s: %q is not x.y.z", key, raw)`。**校验在 Load 而非中间件**：错字导致 server 起不来，而不是静默变成「不检查」（D8）。

### 5.2 中间件 `DaemonVersionGate`

```go
// internal/middleware/daemon_version_gate.go
func DaemonVersionGate(min string, log *slog.Logger) func(http.Handler) http.Handler
```

挂载（`cmd/server/main.go:236` 之后）：

```go
r.Route("/api/daemon", func(r chi.Router) {
    r.Use(appmw.DaemonAuth(cfg.DaemonToken))          // 先鉴权：未鉴权请求 401，不泄露闸门配置
    r.Use(appmw.DaemonVersionGate(cfg.MinDaemonVersion, slog.Default()))
    …
})
```

决策表：

| `min` | `X-Client-Version` | 结果 | 日志 |
|---|---|---|---|
| 空 | 任意 | 放行 | 无 |
| 非空 | 缺失 / `dev` / 不可解析 | 放行 | warn（同原始值 60s 一条） |
| 非空 | `Compare(v, min) >= 0` | 放行 | 无 |
| 非空 | `Compare(v, min) < 0` | **426** `{"error":"daemon version <v> is too old; minimum is <min>"}` + `Retry-After: 60` | warn（同 `<v>` 60s 一条） |

- **426 Upgrade Required**：语义精确（RFC 7725），且不在 `IsPermanent` 的「4xx 全部 permanent」语义之外——daemon 侧需要特殊处理它，用一个独立状态码比复用 400 / 403 清晰。
- **限流实现**：`sync.Map[string]*int64`（key → 上次打印 unix 秒），无 goroutine、无 ticker；条目上限：被拒版本字符串的数量天然有限（一个集群只会同时存在少数几个旧版本），不做淘汰。
- `Retry-After: 60`：告诉新 daemon 多久后再试；daemon 侧解析它（§6.2）。
- **WS 握手**：chi 中间件对 `GET /api/daemon/ws` 同样生效，426 在 upgrade 之前返回；daemon 的 `websocket.Dialer.DialContext` 会在 `resp.StatusCode == 426` 时返回 err（gorilla 对非 101 返回 `ErrHandshakeBadStatus`，但 **`resp` 非 nil**，可读状态码——现有代码 wakeup.go:204-207 已经在用这个模式处理 404/501）。

### 5.3 `Health`

```go
type healthResponse struct {
    Status             string `json:"status"`
    Service            string `json:"service"`                        // 恒 "nontica"
    Version            string `json:"version"`
    MinClientVersion   string `json:"min_client_version,omitempty"`
    LatestClientVersion string `json:"latest_client_version,omitempty"`
}
```

- 503 分支**不变**（`{"error":"database unavailable"}`）：desktop `supervisor-logic.test.ts:42` 依赖这个形状判 foreign。
- `service` 键名：不用 `app`（与 `package.json.name` / electron `app` 对象混淆）、不用 `name`（太泛）。`service` 与 deployment-guidelines 里 compose service 的用词一致。
- CORS：`/api/health` 已在 `HumanCORS()` 之后（main.go:117），远程 desktop 跨域请求不受影响。

### 5.4 启动日志

`run()` 在 `config.Load()` 之后：`slog.Info("nontica server starting", "version", version.Version, "commit", version.Commit, "min_daemon_version", cfg.MinDaemonVersion, …)`。空值原样打空串，不省略键——排障时「四个都是空」要一眼可见。

## 6. daemon 侧

### 6.1 `ErrUpgradeRequired`

```go
// internal/daemon/client.go
var ErrUpgradeRequired = errors.New("daemon upgrade required")

type upgradeRequiredError struct {
    Version    string        // 服务端要求的最低版本（从 body 文案或 Retry-After 旁路）
    Message    string        // 服务端 error 文案原样
    RetryAfter time.Duration // 缺省 60s
}
func (e *upgradeRequiredError) Error() string { return "server requires daemon >= " + e.Version + ": " + e.Message }
func (e *upgradeRequiredError) Unwrap() error { return ErrUpgradeRequired }
```

- `doJSON`（client.go:~300-335，所有请求的汇合点）在 `resp.StatusCode == 426` 时构造该错误并返回。
- `IsPermanent`：426 落在 `[400,500)` 且不是 408/429 → permanent = true。`postJSONRetry` 已经对 permanent 错误不重试（client.go:265-281），所以 R4.3「claim 对 426 不做 3 次快速重试」**自动满足**，只需在 `pollLoop` 的 `claim tasks failed` 分支前加 `errors.Is(err, ErrUpgradeRequired)` 判断。
  - **as-built 修正**：上面这段推理错了——`doJSON` 在通用非 2xx 分支**之前**就返回 `*upgradeRequiredError`，它不是 `*requestError`，`IsPermanent` 对它返回 **false** → `postJSONRetry` 会快速重试 3 次。实现时 `TestPostJSONRetry_426SingleRequest` 抓到了这一点，`IsPermanent` 增加了 `errors.As(err, &up) → true` 的显式判定（两行）。规则：**任何在 `doJSON` 通用分支之前返回的专用错误类型，都要同步考虑 `IsPermanent` 的语义**。
- `Version` 字段解析：body 文案 `daemon version X is too old; minimum is Y` 不可靠；改为 server 在 426 响应里加头 `X-Nontica-Min-Daemon-Version: <min>`，daemon 读头。头缺失时 `Version = "unknown"`，日志仍可读。

### 6.2 `registerWithRetry`（daemon.go:265-281）

```go
func (d *Daemon) registerWithRetry(ctx context.Context, version string) error {
    upgradeLogged := false
    for {
        resp, err := d.client.Register(ctx, d.registerRequest())
        if err == nil { …; return nil }
        var up *upgradeRequiredError
        if errors.As(err, &up) {
            if !upgradeLogged {
                d.logger.Error("daemon version rejected by server; waiting for upgrade",
                    "daemon_version", version.String(), "minimum", up.Version, "retry_after", up.RetryAfter,
                    "hint", "upgrade with `make deploy-daemon`, or ask the server operator to lower NONTICA_MIN_DAEMON_VERSION")
                upgradeLogged = true
            }
            if err := sleepWithContext(ctx, up.RetryAfter); err != nil { return err }
            continue
        }
        d.logger.Error("register daemon failed; retrying", "error", err)
        if err := sleepWithContext(ctx, d.cfg.PollInterval); err != nil { return err }
    }
}
```

- **不返回错误**：返回会让 `Run` 退出 → systemd `Restart=on-failure` 拉起 → 再 426 → 风暴。等待是正确行为。
- `upgradeLogged` 去重：60s 一次的心跳级重试，日志只打一次；server 放宽 `min` 后下一次注册成功，`daemon registered` 行照常出现。
- `Run` 在 `registerWithRetry` **之后**才启动 heartbeat / pollLoop / wakeup goroutine（daemon.go:184-200），所以注册阶段被 426 时不会有其他 goroutine 在敲门。

### 6.3 `pollLoop` claim 路径（daemon.go:536-545）

```go
claim, err := d.client.ClaimTasks(pollerCtx, runtimeIDs, len(slots))
if err != nil {
    releaseSlots(slots)
    var up *upgradeRequiredError
    if errors.As(err, &up) {
        // 闸门在运行中途拧紧：同样等待，不退出（pollLoop 返回 = daemon 主循环结束）
        if !d.upgradeWaitLogged { d.logger.Error(…同上…); d.upgradeWaitLogged = true }
        if err := sleepWithContextOrWakeup(pollerCtx, up.RetryAfter, wakeup); err != nil { return }
        continue
    }
    …现有 warn + PollInterval…
}
```

- 场景：daemon 已注册（min 当时为空或它够新），server 后来把 `min` 拧到比它高。此时心跳也会 426（心跳失败只 warn，daemon.go:440-444，已是无害的）。claim 路径是唯一需要改的——否则每 5s 一条 warn。
- `upgradeWaitLogged` 放 `Daemon` 字段，`sync/atomic.Bool` 或在现有 `d.mu` 下。

### 6.4 WS 握手 426（wakeup.go:204-209）

```go
if resp != nil && resp.StatusCode == http.StatusUpgradeRequired {
    return 0, &upgradeRequiredError{Version: resp.Header.Get("X-Nontica-Min-Daemon-Version"), Message: "websocket handshake rejected", RetryAfter: parseRetryAfter(resp.Header)}
}
```

`taskWakeupLoop`（wakeup.go:126-180）现有逻辑：`connectedFor < 10s` → 指数退避（上限 60s），`errWakeupUnsupported` → 打一次 warn 并退化为纯 HTTP 轮询。对 `ErrUpgradeRequired`：**打一次 Error 后走同样的退避重拨**（不返回——返回会结束 wakeup goroutine，但 pollLoop 仍在，所以其实无害；但保持重拨可以在 server 放宽后立刻恢复唤醒通道）。

### 6.5 软提示（wakeup.go:337-344）

```go
func (d *Daemon) handleHeartbeatAck(ack protocol.DaemonHeartbeatAckPayload) {
    if ack.RuntimeGone { … }
    for _, taskID := range ack.CancelTaskIDs { … }
    d.noteUpgradeAvailable(ack.LatestDaemonVersion)
}

// noteUpgradeAvailable 以 (self, latest) 去重；dev 构建不提示。
func (d *Daemon) noteUpgradeAvailable(latest string) {
    if latest == "" { return }
    self, ok := version.Parse(version.Version)
    if !ok { return }                       // dev / 未注入
    l, ok := version.Parse(latest)
    if !ok || version.Compare(self, l) >= 0 { return }
    key := version.Version + "→" + latest
    d.upgradeNoteMu.Lock(); defer d.upgradeNoteMu.Unlock()
    if d.upgradeNoteKey == key { return }
    d.upgradeNoteKey = key
    d.logger.Info("daemon update available", "current", version.Version, "latest", latest)
}
```

- 双通道（HTTP + WS）都会调到 `handleHeartbeatAck`，去重在此处统一处理。
- 不读 `ServerCapabilities`：本任务不扩 capabilities 协商（11-26 design.md:261 留白保持）。

## 7. desktop

### 7.1 `desktop/src/shared/version.ts`（纯函数，vitest）

```ts
export const APP_VERSION: string = typeof __VERSION__ === 'string' ? __VERSION__ : 'dev'
export function parseVersion(s: string): [number, number, number] | null   // 与 Go Parse 同规则
export function compareVersion(a, b): number
export function clientUpgradeNotice(self: string, min: string): string | null
//   self 或 min 不可解析 → null；compare(self,min) >= 0 → null；否则 '桌面端过旧（当前 <self>），请升级到 ≥ <min>'
```

- `__VERSION__` 声明：`declare const __VERSION__: string` 放 `src/shared/version.ts` 顶部 + `src/renderer/src/env.d.ts`（若已有 vite-env.d.ts 则追加）。electron-vite 对 main / preload / renderer 三段都支持 `define`，配置里三段都加 `define: { __VERSION__: JSON.stringify(process.env.NONTICA_VERSION ?? 'dev') }`。
- `APP_VERSION` 在模块加载时求值一次；vitest 下 `__VERSION__` 未定义 → `'dev'`（`typeof` 守卫）。

### 7.2 `isNonticaHealth` 改身份法（`supervisor-logic.ts:90-94`）

```ts
export function isNonticaHealth(body: unknown): boolean {
  if (typeof body !== 'object' || body === null) return false
  const rec = body as { status?: unknown; service?: unknown; db?: unknown; version?: unknown }
  if (rec.status !== 'ok') return false
  if ('service' in rec) return rec.service === 'nontica'   // 新 server：身份键说了算
  return rec.db === undefined && rec.version === undefined  // 旧 server：M1 排除法，原样保留
}
```

- 那台机器上的异己服务 `{status:'ok',version:'0.1.0',db:{…}}`：无 `service` → 走旧规则 → 含 `version` → foreign ✔。
- 新 server：`{status:'ok',service:'nontica',version:'0.2.0',…}` → `'service' in rec` → `=== 'nontica'` ✔。
- 伪造 `{status:'ok',service:'other'}` → foreign ✔（新增测试）。
- `supervisor-logic.test.ts:36-58` 现有断言一个不改。

### 7.3 远程模式拉取 health（主进程）

`Supervisor.startInner` 在 `cfg.mode === 'remote'` 分支（supervisor.ts:189-195）设置 `remote` 状态后，异步 `fetch(remote.httpUrl + '/api/health', {headers: {Authorization: 'Bearer ' + token}})`（Electron 主进程用 Node 18+ 全局 `fetch`，超时 5s）：

- 成功且 `service === 'nontica'` → `this.remoteHealth = {version, min_client_version, latest_client_version}`；失败 / 超时 / 非法体 → `null`（**静默**：横幅是增强信息，不是错误状态；连接失败本身已有「无法连接到 <地址>」状态）。
- `SupervisorStatus`（`shared/types.ts:42`）新增可选字段 `remoteHealth?: {version: string; min_client_version?: string; latest_client_version?: string} | null`，`statusObject()` 在 remote 分支带上。
- 不缓存到磁盘；每次 `start()` / `restart()` 重新拉。不做定时轮询（横幅只在启动 / 重连时刷新，对本任务足够；③ 自动更新会替换这块）。

### 7.4 横幅（渲染进程）

`App.tsx` 在 `<WindowToolbar>` 之下、主内容之上插入：

```tsx
{notice && (
  <div role="status" className="… bg-warn/10 text-warn text-xs px-3 py-1 …">{notice}</div>
)}
const notice = useMemo(() =>
  status?.mode === 'remote' && status.remoteHealth
    ? clientUpgradeNotice(APP_VERSION, status.remoteHealth.min_client_version ?? '')
    : null, [status])
```

- 不阻止任何操作，不弹 Modal（D5）。
- 样式沿用 `@non/ui` 的 warn 色板（看 `WindowToolbar` / `Badge` 用了哪些 token，实现时对齐；不新造 token）。
- `latest_client_version` 本任务**不显示**（没有更新入口，显示「有新版本」却不能点是反体验）；留给 ③。

### 7.5 打包脚本

`desktop/scripts/set-version.mjs`：

```
1. v = process.env.NONTICA_VERSION ?? (git describe --tags --exact-match --dirty → ''/*-dirty → 'dev')
2. 校验 v === 'dev' || /^x\.y\.z$/
3. execSync(`npm version ${v} --no-git-tag-version --allow-same-version`, {cwd: desktop})
```

`desktop/scripts/check-bin-version.mjs`：

```
1. pkg = require('../package.json').version
2. bin = execFileSync(resolve(__dirname, '../bin/nontica-server'), ['--version']) → 首行 split(/\s+/)[1]
   （ENOENT → 提示 `make build-desktop` 后退出 2）
3. bin === pkg ? exit 0 : 打印两者并 exit 1
```

`desktop/package.json` scripts：

```json
"dist": "node scripts/set-version.mjs && node scripts/dist.mjs",
"postdist": "node scripts/restore-package-json.mjs"
```

**as-built 修正（实现时发现）**：pnpm 11 的 `postdist` **只在 `dist` 成功时运行**，失败即短路不跑——而 AC14 恰恰是失败路径。所以还原不能依赖 postdist：`scripts/dist.mjs` 作为编排器顺序 `spawnSync` 三步（electron-vite build → check-bin-version → electron-builder），**无论成败**在末尾调 `restorePackageJson()`；`postdist` 保留为成功路径的双保险（幂等，无 `.bak` 直接退出 0）。`set-version.mjs` 启动时也先 restore 一次，清上次异常退出留下的 `.bak`。对外行为（`pnpm dist`）不变。

- `--allow-same-version`：在 `0.1.0` 占位与注入值相同时 `npm version` 否则会报错。
- `pnpm dev` 不触发任何脚本；`package.json` 保持 `0.1.0`。
- `electron-builder.yml` 不改：AppImage 名已读 `package.json`。

### 7.6 内嵌二进制 ldflags

`Makefile` `build-desktop` 用 `$(GOBUILD)`，`VERSION` 在 `make` 调用那一刻确定。`pnpm dist` 独立运行时 `set-version.mjs` 自己算 git——两者在同一工作区、同一时刻，结果一致；`check-bin-version.mjs` 是这个假设的机械校验。

## 8. 兼容矩阵

| 组件组合 | 行为 |
|---|---|
| 新 server + 旧 daemon（`X-Client-Version: dev`，无 `daemon_version`） | 放行 + 限流 warn；`agent_runtime.daemon_version = NULL`；ack 多出 `latest_daemon_version` 被旧 daemon 忽略 |
| 旧 server + 新 daemon | 旧 server 忽略 `daemon_version` 字段；ack 无 `latest_daemon_version` → daemon 不提示；旧 server 没有闸门 |
| 新 server（min 空）+ 新 daemon | 一切放行，无 warn |
| 新 server（min=0.2.0）+ 新 daemon 0.2.0 | 放行 |
| 新 server（min=0.2.0）+ 新 daemon 0.1.0 | 426；daemon 打一次 Error 后每 60s 重试注册，不退出；server 每分钟一条 warn |
| 新 server（min=0.2.0）+ 旧 daemon（`dev`） | **放行**（D7）+ 限流 warn |
| 新 desktop + 新 server | health 带 `service` → nontica；远程模式拉 min → 横幅按需 |
| 新 desktop + 旧 server（本机托管，复用已有 server 场景） | health 无 `service` → 走旧排除法 → `{status:'ok'}` → nontica ✔ |
| 新 desktop + 异己服务 | 无 `service` → 旧规则 → 含 `version`/`db` → foreign ✔ |
| 旧 desktop + 新 server | 旧 `isNonticaHealth` 看到含 `version` 的体 → **foreign → 「端口被占用」** |

**最后一行是本任务唯一已知的行为回退**：旧 desktop（本机托管模式）在 8080 上探到新 server 会报「端口被占用」而不是「复用」。影响面：只发生在「旧 desktop 进程 + 新 server 已被别人拉起」的同一台机器上，而 desktop 自己内嵌的 server 是随它一起发的——实际触发条件是「用户先用 CLI `make run-server` 起了新 server，再用旧 desktop」。缓解：README「版本与兼容性」写明；desktop 的「端口被占用」状态文案本身已引导看日志；且这是 AppImage 替换即解决的一次性摩擦。不为之加兼容分支（旧 desktop 代码已发布，改不了）。

## 9. 回滚

- **server**：`ROLLBACK=previous make deploy` 恢复旧二进制；schema 只前滚——`018` 加的是可空列，旧 server 不读它，**无需 down 迁移**。四个新 env 留在 `.env` 里对旧 server 无害（旧 `config.Load` 不读）。
- **daemon**：`ROLLBACK=previous make deploy-daemon`；旧 daemon 发 `dev` → 新 server 放行。
- **desktop**：替换回旧 AppImage；`package.json` 从未被持久修改。
- **闸门本身**：把 `.env` 里 `NONTICA_MIN_DAEMON_VERSION` 清空 + `make deploy` 即关闭，无需发版。

## 10. 不做的事（与 PRD Out of Scope 对应，这里记原因）
- 不做 capabilities 字符串协商（`server_capabilities` / `X-Client-Capabilities` 保持现状）：版本号闸门已覆盖「过旧」这个唯一真实需求；capability 协商等真有不兼容的协议扩展时再做。
- 不让 `Health` 的 503 分支带 `service` 键：desktop 现有测试把 `{error:…}` 判 foreign 是基于 status code，加键无害但无收益，保持最小变更。
- 不在 desktop 本机托管模式校验内嵌 server 版本：运行时它们必然同包（R6.2 已在打包时机械校验），运行时再查是冗余。
- 不给 `agent_runtime.daemon_version` 加索引 / 过滤 API：展示字段，没有查询需求。
