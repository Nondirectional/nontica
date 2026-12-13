# Quality Guidelines (desktop/)

> Toolchain, build/packaging pitfalls, testing rules and review-derived rules for the Electron app. Everything under "Gotchas" cost real debugging time during the Electron UI task — read before touching build config.

## Toolchain

```bash
pnpm -C desktop install            # first time; needs network to codeload.github.com for @non/ui
pnpm -C desktop exec tsc --noEmit  # type gate (includes @non/ui sources)
pnpm -C desktop test               # vitest, jsdom
pnpm -C desktop build              # main/preload → out/**/*.cjs, renderer → out/renderer
make build-desktop                 # Go → desktop/bin/{nontica-server,nontica,nontica-migrate}
pnpm -C desktop dev                # electron-vite dev (needs a display)
pnpm -C desktop dist               # electron-builder → desktop/release/ (Linux AppImage)
```

Node 22 / pnpm 12. Go toolchain PATH for `make build-desktop`: `export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin`.

## Build & packaging gotchas

1. **`"type": "module"` + Electron main** → the main/preload bundles must be emitted as **`.cjs`** (`electron.vite.config.ts`), and `package.json#main` points to `out/main/index.cjs`. Emitting `.js` makes Electron load main as ESM and die with `ReferenceError: module is not defined in ES module scope`. Vitest imports the `.ts` sources directly, so unit tests cannot catch this — verify with a real Electron run (`ELECTRON_RUN_AS_NODE=1 out/.../electron` or `pnpm dev`).
2. **Electron download cache** (`@electron/get`): the cache directory name is `sha256(<download base URL>)`, not the filename's hash. A mismatch logs `Cache miss` and re-downloads ~110 MB on every `dist`, which can hang on a flaky GitHub CDN link. Diagnose with `DEBUG='@electron/get:*'`; fix by placing the verified zip (checked against `SHASUMS256.txt`) into the expected directory. `electronDownload.checksums` in `electron-builder.yml` keeps even a cache hit offline.
3. **`@non/ui` is source-direct** (no `dist`): it must be Vite-consumed, `optimizeDeps.exclude` + paired `include` are mandatory, and a commit-hash pin is immutable and proxy-free to install (verified with an isolated `--store-dir`, no proxy, `--frozen-lockfile`).
4. **CSP**: `connect-src` is open by scheme (`ws://*:* http://*:* https://*:* wss://*:*`), defined in `main/csp.ts` and mirrored into `index.html` (a test locks them together). Header-based narrowing was tried and does not work on a `file://` page: Chromium intersects header and meta policies, so a header can never widen the meta. Scripts remain `'self'`; a WebSocket/HTTP target outside the scheme list is blocked by design, anything inside is gated by the server's token.
5. **App icon**: the repo has no icon asset, so electron-builder logs `default Electron icon is used`. Intentional; adding one is a separate art task.
6. **Linux desktop integration**: `desktopName` + `linux.syncDesktopName: true` are required so the window can be re-associated with its `.desktop` entry (affects tray "show window" on some DEs).
7. **Window Controls Overlay** (12-05-integrated-titlebar): `titleBarOverlay` is what enables the overlay — `titleBarStyle: 'hidden'` alone leaves `env(titlebar-area-*)` empty, on macOS too, so `titleBarOptions()` always passes it (mac needs only `height`; `color` / `symbolColor` are win32/linux). `win.setTitleBarOverlay` throws `Titlebar overlay is not enabled` unless WCO is on, and `Could not parse color as CSS color` on a bad colour — main always derives colours from `overlayOptions(theme)` instead of hand-written values. Linux caption-button width follows the GTK theme (≈118px on Adwaita) and some themes (Yaru) put the buttons on the **left** — never hardcode the safe area, use the `env()` formulas in `components/shell/titlebar-safe-area.ts`. jsdom's cssstyle rewrites `env()` / `calc()` when read back via `el.style.*`, so tests assert `getAttribute('style')` fragments or the pure function's return value. The real rendering cannot be verified without a display (see §Testing rules).

## Process-level acceptance (not part of `pnpm test` by default)

`src/main/supervisor.integration.test.ts` spawns the real `nontica-server` / `nontica` / `nontica-migrate` binaries from `desktop/bin/` and needs Postgres. It is gated:

```bash
NONTICA_ACCEPT=1 pnpm -C desktop test supervisor.integration   # 7 tests: AC2 / AC3± / AC4 / AC12 / no-leak / yaml
```

- It runs against the real dev database by default (`NONTICA_ACCEPT_DSN`), on port `NONTICA_ACCEPT_PORT` (default 18090), with an isolated `HOME` so `~/.nontica/desktop.json` is not touched. **Never run it against a HOME whose `desktop.json` you care about.**
- Without `NONTICA_ACCEPT=1` it reports `skipped` — that is the expected state of a plain `pnpm test`.
- **Known stale (12-09)**: since 11-29-workspace-project the runtime list lives at `GET /api/workspaces/{id}/runtimes`; `thisDaemonOnline` now resolves a workspace first, but the suite still has scaffolding races on macOS (`waitPortFree` sees the previous case's server before it exits → AC3/AC4/AC12 fail with `expected true to be false`; `afterAll` deletes the isolated HOME so the daemon log is gone). Treat a red run as "inspect by hand": start `desktop/bin/nontica-server` + `nontica daemon start --foreground --config` under a scratch `HOME` and read `~/.nontica/desktop.log` — the `daemon registered … daemon_version=<v>` line and the health body are the two facts that matter. Do not delete the suite; fix the port-free wait when next touched.

## Testing rules

- Co-locate tests as `<name>.test.ts(x)` next to the source; pure logic (status views, pairing, config merge, transitions, backoff) is tested without rendering.
- Component tests use `@testing-library/react` + jsdom; mock `window.nontica` and `WebSocket` (see `realtime/ws.test.ts`), never the kit components themselves. Replacing **only** a kit hook via `vi.mock('@non/ui', async (importOriginal) => ({ ...actual, useToast: () => ({…}) }))` is the established exception (agent / connection / settings tests): the components stay real, the assertions move from the toast DOM to the `vi.fn()` spies.
- **A test must fail when the code it names is deleted.** Before keeping a regression case, ask what turns red if the guard / branch is removed. Known trap: React 18+ makes `setState` on an unmounted component a silent no-op, so「unmount, resolve, assert nothing rendered / nothing threw」passes with an alive guard deleted — lock such rules on the hook (`useAlive.test.tsx`) or on a still-mounted parent (`AgentsPage.test.tsx`), or assert the **exception** (the toast / module-channel call that must still happen). See component-guidelines §Alive guard on a leaf panel.
- **A fixture sized from the constant under test must not carry absolute expectations.** If a fixture loops `for i = 1..LIMIT + 10` and then asserts absolute values (「the newest hidden row is 步骤 10」,「15 rows = 7 + 8」), the expectations only hold for the one value of `LIMIT` the author had in mind — change the constant and the fixture silently rescales while the absolute numbers go stale (caught in `12-12-activity-window-5`: the「newest 15 rows」fixture became 16 rows at window 5, so「newest 5」and「everything minus a bit」were nearly the same set and the row numbers meant nothing). Rule: either derive **every** expectation from the constant (`toHaveLength(LIMIT)`, `共 ${LIMIT + 10 + 1} 条`), or make the fixture a **fixed** size well above the limit and pin the constant in the same test (`expect(LIMIT).toBe(5)`) next to the absolute numbers. And do not re-derive absolute expectations by reasoning from the fixture — print the real DOM once and copy the values.
- **Boundary cases of a threshold need their own tests.** A「collapse when length > N」feature needs three fixtures: `N` (no collapse, no button), `N + 1` (collapse + button, the oldest row gone), and a large one. A single large fixture cannot tell `>` from `>=` or spot an off-by-one slice — in `12-12-activity-window-5` the `>` → `>=` mutation survived the whole pre-existing suite.
- **A shared component's contract test does not cover its call sites' prop wiring.** A new interaction must also be asserted through at least one real entry point: `RunBlock.test.tsx` mocks `MessageStream` entirely and `ConversationView.test.tsx` only asserted `[data-turn-status]`, so wiring `running` wrong — or dropping it — left all 900+ tests green when `12-13-activity-auto-collapse` began folding finished rounds around that prop. The fix added one ConversationView case (completed replayed turn → `[data-activity-fold]`, process rows absent when collapsed, expand restores them).
- Tests that need real shiki must import it for real (`highlighter.test.ts`); a mock hid the "root export has no grammars" bug.
- `supervisor-logic.test.ts` must cover every `STATE_TRANSITIONS` edge, including the two that were missing once (`migrating → starting-daemon`, `stopped → db-unreachable`) — add a case whenever you add an edge.
- Headless caveat: there is no display in CI/dev-container, so GUI interactions (AC6/7/8/10/11 click-paths) are verified manually; do not claim them from unit tests.
- **The kit theme store is module-level and cached per storage key** (`@non/ui` `useTheme.ts`: `readSetting`
  runs once when `getStore(key)` first creates the store; later `localStorage` writes are not re-read, and
  `setTheme` updates that cached store). Consequences for tests: (a) clearing `localStorage['theme']` in
  `beforeEach` does **not** reset the theme — it only removes the persistence — so ordinary component tests
  must not assert「which option is initially checked」based on a storage value they just wrote; assert
  click-driven behaviour instead. (b)「A stored value is reflected on first mount」needs a **fresh module
  graph**: `vi.resetModules()` in `beforeEach` + `await import('@non/ui' / './GeneralPanel' /
  '@testing-library/react')` *after* seeding `localStorage` — and because RTL is re-imported too, take
  `screen` / `cleanup` from that same dynamic instance and call `cleanup()` per test (no auto-cleanup
  from the static import). Each fresh `@non/ui` copy also registers one never-removed `matchMedia` change
  listener on the setup stub — harmless for a 3-case file, do not scale that pattern to dozens of cases.
  Reference: `GeneralPanel.stored-theme.test.tsx`.
  (c) **The module cache makes a test file order-dependent unless the `beforeEach` moves the store, not the DOM.**
  Clearing `localStorage[...]` and removing the `<html>` class / attribute leaves the cached store on its current
  value, so a case that clicks the *currently stored* option is a no-op (Radix does not fire `onValueChange` for
  an already-checked item) and the assertion reads whatever `beforeEach` just cleared. Such a case passes only in
  the default order (12-10 review caught one in「主题色」; the older「主题」cases in `GeneralPanel.test.tsx` have the
  same latent flaw). Rule: in a file that shares a module-level store, `beforeEach` must **set** the store to a
  known non-default, non-target value (`act(() => setAccentColor('red'))` / `act(() => setTheme('dark'))`), and
  every case must click something that is not currently checked. Verify with
  `vitest run <file> --sequence.shuffle --sequence.seed=<n>` for a few seeds before keeping a new case.

## Review findings that became rules

1. A unit test drove the supervisor via source imports and passed while the real app crashed at module load — **always exercise the bundled output under real Electron once per milestone**.
1a. **pnpm `post<script>` hooks do not run when the script fails** (pnpm 11 with `enablePrePostScripts: true`, verified 12-09): a "restore file X in postdist" plan silently leaves X rewritten on every failed dist. Put cleanup in an orchestrator (`scripts/dist.mjs` spawns the steps and restores in a tail block) and keep the post hook only as an idempotent second guard.
2. shiki registered through the package root silently degraded to plain `<pre>` — subpath imports + a real-shiki test.
3. Health check accepted any `{"status":"ok"}` with extra fields and reused a foreign nginx-fronted service as "nontica" — exact-shape match, `foreign` → `port-in-use`. **Since 12-09-release-version-foundation the rule is two-tier** (`supervisor-logic.ts isNonticaHealth`): a body carrying the `service` identity key is nontica iff `service === 'nontica'`; a body without it falls back to the original exact-shape rule, so the quant-web-shaped foreign service (`{"status":"ok","version":"0.1.0","db":{…}}` — no `service`, has `version`/`db`) is still rejected. Never widen the fallback (e.g. "ignore unknown keys") — the whole point of the identity key is to stop guessing. The server side of the contract: `GET /api/health` 200 = `{status, service:"nontica", version, min_client_version?, latest_client_version?}`, 503 = `{"error":"database unavailable"}` byte-for-byte (backend quality §版本与兼容闸门).
4. Missing transition edges froze the supervisor in `migrating` forever — transitions are table-driven and exhaustively unit-tested.
5. `pnpm install` from a fresh clone hung on GitHub — pin `@non/ui` by commit hash; cold install verified without proxy.

## Other conventions worth keeping

- UI language Simplified Chinese; labels centralised (`task-status.ts`, `status-labels.ts`, `STATE_LABELS`, `REASON_MESSAGES`).
- Binary resolution: dev = `<repo>/desktop/bin`, packaged = `process.resourcesPath/bin`; missing → `unavailable`, never crash.
- Graceful stop order: daemon SIGTERM → ≤35 s → SIGKILL, then server SIGTERM → ≤10 s; tray 退出 is the only path that stops services (closing the window just hides it, D7).
- Config file is `0600`; tokens are never handed to the renderer.
