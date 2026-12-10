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
      types.ts                 IPC-facing types: SupervisorState/Reason/Status, DesktopConfig, LogLine, ResolvedTheme, …
      urls.ts                  tokenFromWsUrl / hostLabel — shared by main and renderer
    main/                      ---------- Node process (supervisor, tray, IPC) ----------
      index.ts                 app lifecycle, single-instance lock, createWindow
      tray.ts                  BrowserWindow (webPreferences), tray menu, hide-on-close
      window-options.ts        PURE: titleBarOptions(platform) / overlayOptions(theme) — frameless + WCO colours
      supervisor.ts            process supervisor (state machine, spawn, health wait, stop order)
      supervisor-logic.ts      PURE functions: resolveBin, classifyHealthProbe, STATE_TRANSITIONS, backoffDelayMs, RingLog
      config.ts                ~/.nontica/desktop.json read/write (0600), renderDaemonYaml
      config-merge.ts          config patch merge (pure, unit-tested)
      remote.ts                remote-client URL builders (buildRemoteUrls, remoteCspOrigins) + re-export of shared/urls
      csp.ts                   CSP_POLICY constant — the single source for index.html's meta (tested)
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
        store/hooks.ts         useTasks/useMessages/useRuntimes/useAgents/useIssues/useWsState/useOnline (no useTask / useSelectedTaskId since 12-03-remove-tasks-view)
        store/providers.tsx    Confirm/Toast/Tooltip providers
        store/status-labels.ts supervisor state → Chinese label
        features/tasks/        business widgets: MessageStream, ActivityRollup, Markdown, UsageTable + the run helpers (task-status, failure-reason, …) — the standalone TaskList / TaskDetail / NewTaskDialog were removed by 12-03-remove-tasks-view; runs live in features/issues/RunBlock,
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
- **preload** is the single bridge. `contextBridge.exposeInMainWorld('nontica', bridge)` where `bridge: NonticaBridge` is a typed whitelist (`getStatus`, `onStatus`, `restart`, `quit`, `selectDirectory`, `selectFiles`, `readFileBase64`, `pathForDroppedFile`, `getConfig`, `saveConfig`, `readLog`, `setTheme`, plus the read-only `platform` string). To add a capability: extend `NonticaBridge` + `shared/types.ts`, add an `ipcMain.handle` in `ipc.ts`, then the preload method — in that order.
- CSP in `renderer/index.html` is **defined once** in `main/csp.ts` (`CSP_POLICY`; `csp.test.ts` asserts the meta equals it): `default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws://*:* http://*:* https://*:* wss://*:*`. `connect-src` is open **by scheme**, deliberately (11-26-desktop-remote-client): on Electron 45 the `file://` page does fire `onHeadersReceived`, but Chromium intersects a header policy with the meta policy, so a header can only narrow and the meta would still have to list every remote origin — unworkable for a client that dials whatever the user typed. Scripts stay `'self'`; the real boundary is the server's `HUMAN_TOKEN` (forced on non-loopback binds). Do not add `*` to any other directive. `remoteCspOrigins()` in `main/remote.ts` is the hook for a future narrowing header.

## IPC channel naming

`ipc.ts` uses one namespace with a colon separator; main→renderer events use the same namespace.

| Channel | Direction | Payload |
|---|---|---|
| `nontica:getStatus` | renderer→main (invoke) | → `SupervisorStatus` |
| `nontica:status` | main→renderer (send) | `SupervisorStatus` |
| `nontica:getConfig` / `nontica:saveConfig` | invoke | `PublicDesktopConfig` / `DesktopConfigPatch` → `PublicDesktopConfig \| null` |
| `nontica:readLog` | invoke | `tail` → `LogLine[]` |
| `nontica:selectDirectory` | invoke | `defaultPath?` → `string \| null` |
| `nontica:selectFiles` | invoke | `defaultPath?` → `string[]`（取消 → `[]`） |
| `nontica:readFileBase64` | invoke | `path` → `ReadFileResult{path,size,contentBase64}`；> 1 MiB / 非文件 / 不可读 → reject（文案原样透到渲染端） |
| `nontica:restart` / `nontica:quit` | invoke | — |
| `nontica:setTheme` | invoke | `'light' \| 'dark'` → `void`；非 mac 调 `win.setTitleBarOverlay(overlayOptions(theme))`，其他输入静默忽略（12-05-integrated-titlebar） |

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

**Remote-client mode** (`desktop.json` `mode: "remote"` + `remote_url`, since 11-26-desktop-remote-client): the supervisor spawns nothing and `SupervisorStatus` carries `mode: "remote"`, `state: "remote"`, and URLs from `buildRemoteUrls(remote_url, human_token)` (`main/remote.ts`: http→ws, https→wss, `/api/ws[?token=]`). `applyConfigDefaults` turns `mode: "remote"` with an empty `remote_url` back into local hosting — never let the UI say 远程 while dialling loopback. URL helpers shared by main and renderer live in `shared/urls.ts` (`tokenFromWsUrl`, `hostLabel`); the renderer must not import from `src/main`.

**Rule: every dial the desktop itself makes goes through `connectableHost(cfg.bind_addr)`** — `probeHealth(port, host)`, `portListening(port, host, timeout?)`, `waitHealth(port, host)`, and the `server_url` written into `desktop-daemon.yaml`. The first implementation left these four on `127.0.0.1` and a server bound to a ZeroTier IP was unreachable from its own supervisor (`refused` → spawn → `health-timeout` → `degraded`). Kernel-local routing means a specific IP still never leaves the machine.

`parseConfigPatch` validation for `bind_addr` (`isListenAddress`): non-empty, no whitespace, no scheme, **no port / path / CIDR** — `host:80`, `example.com/path`, `0.0.0.0/0`, `[::1]:8080` are rejected because `connectableHost` would otherwise build `http://host:80:8080`. `applyConfigDefaults` trims a hand-edited value. Tests: `config-merge.test.ts` (IPv6 bare/bracketed accepted, six rejected shapes), `supervisor-logic.test.ts` (`connectableHost` table + URL builders), real-binary check of the full `bind_addr=<ZT IP>` path recorded in the task's `implement.md`.

### File bytes never enter the renderer directly (since 11-28-desktop-task-attachments)

- The renderer is sandboxed (`contextIsolation`, no Node). Anything that needs filesystem bytes
  goes `preload method → ipcRenderer.invoke → ipc.ts handler → fs`, never a `<input type=file>`
  `.text()` read or a Node polyfill. The renderer only ever holds `{path, size, contentBase64}`.
- Drag-and-drop paths come from `webUtils.getPathForFile(file)` **in the preload**
  (`pathForDroppedFile`); Electron ≥ 32 removed `File.path`, and `webUtils` is not exported to
  the renderer process. The preload returns `''` on failure so the caller can skip the entry.
- `ipc.ts` enforces size caps with `stat()` **before** reading (`MAX_CONTEXT_FILE_BYTES`,
  mirrored from the server) and throws plain `Error`s with the user-facing Chinese message;
  Electron forwards the message verbatim as the rejected invoke promise, so the renderer toasts
  `err.message` without mapping.
- `IPC_CHANNELS` in `ipc.ts` is documentation only (nothing imports it); keep it in sync when
  adding a channel, but do not start importing it as a source of truth without also moving the
  preload literals.
