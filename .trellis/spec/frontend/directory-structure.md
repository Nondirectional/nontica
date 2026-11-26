# Directory Structure (desktop/)

> Layout and process boundaries of the Electron app. `desktop/` is a standalone package (its own `package.json`, `"type": "module"`, not a Go module and not a pnpm workspace member).

```
desktop/
  electron.vite.config.ts      three outputs: main (.cjs), preload (.cjs), renderer (ESM)
  electron-builder.yml         appId dev.nontica.desktop, extraResources bin → resources/bin, Linux AppImage
  vitest.config.ts             jsdom + src/renderer/src/test/setup.ts; alias @shared → src/shared
  bin/                         gitignored; filled by `make build-desktop` (nontica-server, nontica, nontica-migrate)
  out/  release/               gitignored build outputs
  src/
    shared/                    ---------- imported by BOTH main and renderer ----------
      protocol.ts              wire types mirroring Go DTOs (Task, Message, Runtime, Agent, UI frame types)
      types.ts                 IPC-facing types: SupervisorState/Reason/Status, DesktopConfig, LogLine, …
    main/                      ---------- Node process (supervisor, tray, IPC) ----------
      index.ts                 app lifecycle, single-instance lock, createWindow
      tray.ts                  BrowserWindow (webPreferences), tray menu, hide-on-close
      supervisor.ts            process supervisor (state machine, spawn, health wait, stop order)
      supervisor-logic.ts      PURE functions: resolveBin, classifyHealthProbe, STATE_TRANSITIONS, backoffDelayMs, RingLog
      config.ts                ~/.nontica/desktop.json read/write (0600), renderDaemonYaml
      config-merge.ts          config patch merge (pure, unit-tested)
      log.ts                   desktop.log writer
      ipc.ts                   ipcMain.handle for every `nontica:*` channel; pushes `nontica:status`
    preload/index.ts           the ONLY file allowed to import electron's ipcRenderer; exposes window.nontica
    renderer/
      index.html               CSP meta; theme anti-flash script
      src/
        main.tsx  App.tsx  index.css (@non/ui wiring: tokens.css + @source)
        api/client.ts          HumanApi — HTTP writes + bootstrapping reads
        realtime/ws.ts         RealtimeClient — WS connect/reconnect/subscribe
        store/realtime.ts      RealtimeStore + pure helpers (sortTasks, mergeMessages, maxSeq)
        store/hooks.ts         useTasks/useTask/useMessages/useRuntimes/useAgents/useWsState/useOnline
        store/providers.tsx    Confirm/Toast/Tooltip providers
        store/status-labels.ts supervisor state → Chinese label
        features/tasks/        business widgets: TaskList, TaskDetail, MessageStream, NewTaskDialog, Markdown,
                              pair-tool-calls, task-status, prompt-summary, relative-time
        components/LogDrawer.tsx
        test/setup.ts
```

## Process boundary (security baseline)

Defined in `src/main/tray.ts` `createWindow` — do not relax:

```ts
webPreferences: { preload, contextIsolation: true, nodeIntegration: false, sandbox: true, spellcheck: false }
```

- **main** owns processes and files; it never imports business logic and never imports renderer code.
- **renderer** owns business state; it reaches main only through `window.nontica` and reaches the server only over HTTP/WS at the URL main hands it in `SupervisorStatus` (`httpUrl` / `wsUrl`). The server is normally loopback; a specific `bind_addr` (ZeroTier / LAN IP) makes that URL non-loopback — see §Server address below.
- **preload** is the single bridge. `contextBridge.exposeInMainWorld('nontica', bridge)` where `bridge: NonticaBridge` is a typed whitelist (`getStatus`, `onStatus`, `restart`, `quit`, `selectDirectory`, `getConfig`, `saveConfig`, `readLog`). To add a capability: extend `NonticaBridge` + `shared/types.ts`, add an `ipcMain.handle` in `ipc.ts`, then the preload method — in that order.
- CSP in `renderer/index.html`: `default-src 'self'; connect-src 'self' ws://127.0.0.1:* ws://localhost:* http://127.0.0.1:* http://localhost:*`. Any new remote origin must be added there explicitly. **As of 11-26-server-expose this still lists loopback only** — a `bind_addr` of a specific IP yields a non-loopback `wsUrl` that the CSP blocks; the remote-client task (11-26-desktop-remote-client, R6) owns making `connect-src` follow the configured origin. Do not widen it ad hoc.

## IPC channel naming

`ipc.ts` uses one namespace with a colon separator; main→renderer events use the same namespace.

| Channel | Direction | Payload |
|---|---|---|
| `nontica:getStatus` | renderer→main (invoke) | → `SupervisorStatus` |
| `nontica:status` | main→renderer (send) | `SupervisorStatus` |
| `nontica:getConfig` / `nontica:saveConfig` | invoke | `PublicDesktopConfig` / `DesktopConfigPatch` → `PublicDesktopConfig \| null` |
| `nontica:readLog` | invoke | `tail` → `LogLine[]` |
| `nontica:selectDirectory` | invoke | `defaultPath?` → `string \| null` |
| `nontica:restart` / `nontica:quit` | invoke | — |

## File locations (runtime)

| What | Path | Notes |
|---|---|---|
| User config | `~/.nontica/desktop.json` | mode `0600`; written with `mode: 0o600` **and** `chmod` afterwards (an existing file keeps its old mode otherwise) |
| Generated daemon config | `~/.nontica/desktop-daemon.yaml` | rendered by `renderDaemonYaml(cfg, serverUrl)`, passed via `--config` |
| Desktop log | `~/.nontica/desktop.log` | `[server]` / `[daemon]` / `[migrate]` prefixed lines; `RingLog` keeps the last 500 in memory for `readLog` |
| Binaries (dev) | `<repo>/desktop/bin/<name>` | `resolveBinDir` walks up to `go.mod` or uses `NONTICA_REPO` |
| Binaries (packaged) | `process.resourcesPath/bin/<name>` | `electron-builder.yml` `extraResources` |

`REQUIRED_BINARIES = ['nontica-server', 'nontica', 'nontica-migrate']`; any missing → supervisor `unavailable` (the UI tells the user to run `make build-desktop`), never a crash.

## Server address: `bind_addr` and `connectableHost` (since 11-26-server-expose)

`desktop.json` gained `bind_addr` (default `'127.0.0.1'`). It is passed to the server as `BIND_ADDR`, and the Go side refuses non-loopback without `HUMAN_TOKEN` (backend spec §Listener exposure), so the desktop config pairs it with `human_token`.

```ts
// supervisor-logic.ts
export function connectableHost(bindAddr: string): string
//   '' | '0.0.0.0' | '::' | '[::]' → '127.0.0.1'      (wildcard: local clients use loopback)
//   bare IPv6 (contains ':', not starting '[') → `[addr]`  (URL / connect() spelling)
//   anything else (IPv4, hostname, '[fd00::1]') → unchanged
export function buildHttpUrl(bindAddr: string, port: number): string   // http://<connectableHost>:<port>
export function buildWsUrl(bindAddr: string, port: number, humanToken: string): string // …/api/ws[?token=]
```

**Rule: every dial the desktop itself makes goes through `connectableHost(cfg.bind_addr)`** — `probeHealth(port, host)`, `portListening(port, host, timeout?)`, `waitHealth(port, host)`, and the `server_url` written into `desktop-daemon.yaml`. The first implementation left these four on `127.0.0.1` and a server bound to a ZeroTier IP was unreachable from its own supervisor (`refused` → spawn → `health-timeout` → `degraded`). Kernel-local routing means a specific IP still never leaves the machine.

`parseConfigPatch` validation for `bind_addr` (`isListenAddress`): non-empty, no whitespace, no scheme, **no port / path / CIDR** — `host:80`, `example.com/path`, `0.0.0.0/0`, `[::1]:8080` are rejected because `connectableHost` would otherwise build `http://host:80:8080`. `applyConfigDefaults` trims a hand-edited value. Tests: `config-merge.test.ts` (IPv6 bare/bracketed accepted, six rejected shapes), `supervisor-logic.test.ts` (`connectableHost` table + URL builders), real-binary check of the full `bind_addr=<ZT IP>` path recorded in the task's `implement.md`.
