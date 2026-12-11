# Frontend Development Guidelines

> Conventions for `desktop/` — the Electron app of nontica (electron-vite 6, React 19, TypeScript strict, Tailwind v4, `@non/ui`). The renderer talks to `nontica-server` over HTTP (writes) and WebSocket (`GET /api/ws`, all reads) at the URL main hands it (`SupervisorStatus.httpUrl` / `wsUrl` — loopback by default, a specific `bind_addr` otherwise); it never touches Node directly.

## Pre-Development Checklist

- [ ] Read [Quality Guidelines](./quality-guidelines.md) §Toolchain before running anything (`pnpm -C desktop …`, the `@non/ui` source-direct quirk, the headless-GUI caveat)
- [ ] Touching the main process (supervisor / IPC / tray)? Read [Directory Structure](./directory-structure.md) §Process boundary and §Security baseline — `sandbox: true` + `contextIsolation: true` are non-negotiable
- [ ] Changing how the desktop reaches the server (`bind_addr`, `mode`, `remote_url`, URLs, probes, CSP)? Read [Directory Structure](./directory-structure.md) §Server address + the CSP bullet — every local dial goes through `connectableHost`; `connect-src` is open by scheme and locked by `csp.test.ts`
- [ ] Touching task/runtime data? Read [State Management](./state-management.md) — WS events are the only source of truth, HTTP polling is forbidden (D2)
- [ ] Adding archive / restore, a 已归档 Tab, multi-select rows, or a Tabs `onValueChange` with side effects? Read [State Management](./state-management.md) §Archived rows (archived frames leave the active maps; archived rows are Tab-local REST state) and [Component Guidelines](./component-guidelines.md) §Styling rules → multi-select row shape, `useBulkSelection`/`BulkActionBar`, and the Radix Tabs double-`onValueChange` guard
- [ ] Showing a run / transcript anywhere? It must go through `features/issues/RunBlock` (the standalone Tasks view is gone since 12-03-remove-tasks-view) — read [State Management](./state-management.md) §Issue comment timeline for the subscribe channel
- [ ] Adding a UI control? Read [Component Guidelines](./component-guidelines.md) — `@non/ui` first, business widgets live under `features/`
- [ ] Touching the Agents page or the agent settings form? Read [Component Guidelines](./component-guidelines.md) §Agents master-detail + §Settings form — keyed remount instead of an effect, responses dropped after unmount, create → `upsertAgent(response)` before `selectAgent`, delete owned by the page
- [ ] Touching the Projects page or the project form? Read [Component Guidelines](./component-guidelines.md) §Projects master-detail — same skeleton as Agents (keyed remount, `useAlive`, delete owned by the page), **edit also upserts the response** (the keyed form reads its baseline from the prop), and the context-file contract (`context_files` only when the picker was touched, whole-list replace, file state re-baselined after a save) is a data-loss guard
- [ ] Adding a settings module, or any page that must work before a workspace exists? Read [Component Guidelines](./component-guidelines.md) §Settings page (the `SECTIONS` registry is the extension point) + the canvas-branch-order note under §Styling rules (`view === 'settings'` is tested before onboarding on purpose)
- [ ] Touching the accent colour, adding a palette, or writing any `--accent` override / colour swatch? Read [Component Guidelines](./component-guidelines.md) §Settings page → 主题色 (the `[data-accent]` cascade rules, the two-file literal lock incl. the inline `index.html` key list, the swatch `--swatch-*` inline exception) — never add a `data-accent` variant to a component
- [ ] Writing an in-flight request handler in a component that can unmount? Read [Component Guidelines](./component-guidelines.md) §Alive guard on a leaf panel — use `useAlive()`, never guard toasts / module channels, and do **not** write an「unmount then resolve」test for a leaf component (it passes with the guard deleted)
- [ ] Adding a menu / popover / dismissible layer, or a document/window-level `keydown` handler? Read [Component Guidelines](./component-guidelines.md) §`FloatingMenu` — Escape goes on the document **bubble** phase behind Radix's capture listener, never `stopPropagation()`, and focus leaving closes without refocusing
- [ ] Writing any hook or async effect? Read [Hook Guidelines](./hook-guidelines.md) — `useSyncExternalStore` selectors must be stable
- [ ] Read [Type Safety](./type-safety.md) — `shared/protocol.ts` mirrors the Go wire types; drift is a bug

## Quality Check

- [ ] `pnpm -C desktop exec tsc --noEmit` → 0 errors (this also type-checks `@non/ui`'s `.ts` sources because the package ships source, not `dist`)
- [ ] `pnpm -C desktop test` → all green (vitest, jsdom; 66 files / 852 tests + 7 skipped as of 12-11-conversation-title-tool-model — the skipped ones are the gated `supervisor.integration` suite, see Quality Guidelines §Process-level acceptance). Note: the run reports 1 unhandled rejection from `ConnectionPanel.test.tsx`「a save failure landing after unmount still toasts the error」(pre-existing, the test itself passes) — a *new* `Errors` line is a regression, that one is not.
- [ ] `pnpm -C desktop build` → main + preload emitted as **`.cjs`** (`out/main/index.cjs`, `out/preload/index.cjs`), renderer as ESM
- [ ] No new `ipcRenderer` usage outside `src/preload/index.ts`; every new capability is added to the `NonticaBridge` whitelist first
- [ ] UI copy is Simplified Chinese (D10); status labels come from `features/tasks/task-status.ts` / `store/status-labels.ts`, never inline strings
- [ ] `pnpm -C desktop dist` on Linux produces `release/` with `resources/bin/{nontica-server,nontica,nontica-migrate}` (after `make build-desktop`)

## Guidelines Index

| Guide | Description | Status |
|-------|-------------|--------|
| [Directory Structure](./directory-structure.md) | `desktop/src` layout, main/preload/renderer boundary, IPC channel naming, config file locations, `bind_addr` / `connectableHost` server-address rule | Filled |
| [Component Guidelines](./component-guidelines.md) | `@non/ui` usage rules, mandatory wiring, business widgets in `features/`, Markdown/shiki, Chinese copy | Filled |
| [Hook Guidelines](./hook-guidelines.md) | `useSyncExternalStore` store hooks, stable selectors, WS reconnect/subscribe effects, IPC subscriptions | Filled |
| [State Management](./state-management.md) | Single `RealtimeStore`, snapshot-replaces/upsert-by-id, `seq` dedup, supervisor state machine and transitions | Filled |
| [Type Safety](./type-safety.md) | `shared/protocol.ts` ↔ Go DTO contract, `unknown` at IPC/HTTP boundaries, no `any`, branded numeric clamps | Filled |
| [Quality Guidelines](./quality-guidelines.md) | Toolchain, build/packaging gotchas (`.cjs`, electron cache, `@non/ui` pin), testing rules, review-derived rules | Filled |
