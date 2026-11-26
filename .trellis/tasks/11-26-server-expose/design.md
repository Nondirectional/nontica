# Design — 服务端安全暴露

## 1. 边界

只改 `internal/config/config.go`、`cmd/server/runtime_sweeper.go`（一行）、`desktop/src/main/{config-merge,supervisor,supervisor-logic}.ts` 与 README。不碰中间件、handler、SQL、迁移。

## 2. Go 配置（`internal/config/config.go`）

```go
const (
	defaultBindAddr                     = "127.0.0.1"
	defaultPort                         = 8080
	defaultRuntimeStaleSeconds          = 150
	defaultRuntimeReconnectGraceSeconds = 900 // was 150: ZeroTier blips must not fail running work
	defaultRunningStaleSeconds          = 150 // new: daemon died → task collected within this
)

type Config struct {
	DatabaseURL                  string
	BindAddr                     string
	Port                         string
	DaemonToken                  string
	HumanToken                   string
	RuntimeStaleSeconds          float64
	RuntimeReconnectGraceSeconds float64
	RunningStaleSeconds          float64 // new
}

// IsLoopbackBind reports whether addr only accepts connections from this
// machine. Wildcards ("0.0.0.0", "::", "") and unparseable values are NOT
// loopback: the server would be reachable from elsewhere, so it must require
// a token.
func IsLoopbackBind(addr string) bool {
	if addr == "" {
		return false
	}
	if ip := net.ParseIP(addr); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func Load() (Config, error) {
	cfg := Config{
		// ... existing env reads ...
		RunningStaleSeconds: envFloat("RUNNING_STALE_SECONDS", defaultRunningStaleSeconds),
	}
	if cfg.DatabaseURL == "" {
		return cfg, errors.New("DATABASE_URL is required")
	}
	if !IsLoopbackBind(cfg.BindAddr) && cfg.HumanToken == "" {
		return cfg, fmt.Errorf("BIND_ADDR %q is not loopback; set HUMAN_TOKEN to expose the server", cfg.BindAddr)
	}
	return cfg, nil
}
```

> `localhost` / 主机名返回 false 是有意的：Go 的 `net.Listen` 对 `localhost` 可能解析到非回环地址（取决于 `/etc/hosts`），保守起见要求 token。README 注明「请填 `127.0.0.1` / `::1`，不要填 `localhost`」。
>
> 括号：不剥。`[::1]`、`[[::1]]`、`]::1[`、`[127.0.0.1]`、`[::]` 一律 **false**（与 implement.md 风险文件「`net.ParseIP("[::1]")` 失败 → false」的口径一致；实现初稿用 `strings.Trim(addr, "[]")`，审查指出过宽后改为直接 `net.ParseIP`）：带括号的 BIND_ADDR 在 `net.Listen` 里会得到 `[[::1]]:8080` 并报 `missing port`，让它在这里就失败比在 `Listen` 处失败清楚得多。desktop 侧 `connectableHost` 对 `[::]` 的回落与 Go 侧无关（那是 TS 自己的配置写法，真正传给 server 的 env 是 `[::]`，Go 侧会要求 token）。

## 3. 切断一个参数两用的链路（`cmd/server/runtime_sweeper.go`）

```go
// :84  unchanged
ReconnectGraceSecs: cfg.RuntimeReconnectGraceSeconds,
// :107  was cfg.RuntimeReconnectGraceSeconds → now the dedicated knob
RunningStaleSecs:   cfg.RunningStaleSeconds,
```

## 4. desktop（TS）

`config-merge.ts`：`bind_addr` 默认 `'127.0.0.1'`；patch 校验 = 非空、无空白、无 scheme（`http://` 开头 → null）。

`supervisor-logic.ts`：

```ts
/** Host a client on this machine can connect to for the given bind address. */
export function connectableHost(bindAddr: string): string {
  if (bindAddr === '' || bindAddr === '0.0.0.0' || bindAddr === '::' || bindAddr === '[::]') {
    return '127.0.0.1'
  }
  if (bindAddr.includes(':') && !bindAddr.startsWith('[')) {
    return `[${bindAddr}]` // bare IPv6 literal → bracketed
  }
  return bindAddr
}

export function buildHttpUrl(bindAddr: string, port: number): string {
  return `http://${connectableHost(bindAddr)}:${port}`
}

export function buildWsUrl(bindAddr: string, port: number, humanToken: string): string {
  const base = `ws://${connectableHost(bindAddr)}:${port}/api/ws`
  return humanToken ? `${base}?token=${encodeURIComponent(humanToken)}` : base
}
```

调用方：`supervisor.ts` 的 `emit()` / `getStatus()` 与 `supervisor.integration.test.ts` 同步改签名。

**本机连接地址统一走 `connectableHost`（审查 B1 修正）**：初稿只让 `spawnServer` 的 `BIND_ADDR` 与状态里的 URL 跟随 `bind_addr`，而 `portListening` / `probeHealth` / `waitHealth` / `spawnDaemon` 的 `server_url` 仍写死 `127.0.0.1`——`bind_addr` 填具体 IP（如 ZeroTier 地址）时 server 只听该 IP，回环探测永远 `refused` → 15s `health-timeout` → `degraded`，prd AC5 不可达。修正后这四处都用 `connectableHost(cfg.bind_addr)`：通配地址回落环、具体地址直连。daemon 走具体 IP 仍是本机内核本地路由（不出网卡），不违反父任务 D4。

## 5. 运行时行为矩阵

| BIND_ADDR        | HUMAN_TOKEN | `Load()` | 可达范围       |
| ---------------- | ----------- | -------- | -------------- |
| `127.0.0.1`      | （空）      | OK       | 仅本机         |
| `::1`            | （空）      | OK       | 仅本机         |
| `10.147.17.10`   | （空）      | error    | —              |
| `localhost`      | （空）      | error    | —              |
| `10.147.17.10`   | `x`         | OK       | ZeroTier 网段  |
| `0.0.0.0`        | `x`         | OK       | 所有网卡       |
| `0.0.0.0`        | （空）      | error    | —              |

## 6. 兼容与回滚

- 默认值变化只有一处：`RUNTIME_RECONNECT_GRACE_SECONDS` 150 → 900。仅影响 runtime 掉线后任务被判失败前的时间窗，可由 env 覆盖。
- `localhost` 作为 BIND_ADDR 现在需要 token（之前不需要），README 注明。
- 回滚 = revert，无数据迁移。

## 7. 实现后的修正（2026-11-27，来自 trellis-check 独立审查）

- **本机连接地址统一走 `connectableHost`**（见 §4 末段）：初稿 probe / daemon 写死回环，`bind_addr` 填具体 IP 时必然 `health-timeout`。AC5 用真实二进制复测通过。
- **`IsLoopbackBind` 不剥括号**（见 §2 注）：初稿 `strings.Trim(addr, "[]")` 让 `[[::1]]`、`]::1[` 也判 true；现只认裸字面量。
- **`parseConfigPatch` 拒绝带端口 / 路径 / CIDR 的 `bind_addr`**：新增 `isListenAddress()`，否则 `connectableHost('host:80')` 会拼出 `http://host:80:8080`。
- `applyConfigDefaults` 对手编文件里的 `bind_addr` 也 trim（Go 侧 `envOr` 不 trim，带空格会被 `Load()` 拒，两边保持一致）。
- 启动日志 `HUMAN_TOKEN is empty … (loopback only)`，避免在新规则下误导。
- 详细 AC 证据与审查处置表见 `implement.md`「验收记录」。
