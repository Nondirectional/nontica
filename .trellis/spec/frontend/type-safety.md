# Type Safety (desktop/)

> TypeScript `strict`, no `any` in app code, and the wire contract lives in one place: `src/shared/`.

## The wire contract: `shared/protocol.ts`

- `Task`, `Message`, `Runtime`, `Agent` and the `ui:*` frame payload types mirror the Go response structs (`internal/handler/handler.go` `taskResponse` / `messageResponse` / `agentResponse` / `runtimeResponse`, `internal/protocol/messages.go` `UISnapshotPayload` / `UIMessagesPayload` / `UISubscribePayload`). JSON tags are the contract — when a Go field changes, update this file in the same commit.
- Nullable timestamps and JSON columns arrive as `string | null` / `unknown`; narrow them at the edge (`typeof x === 'string'`, `isToolMessage`), never non-null-assert.
- `shared/types.ts` holds IPC-facing types (`SupervisorState`, `SupervisorReason`, `SupervisorStatus`, `DesktopConfig`, `PublicDesktopConfig`, `DesktopConfigPatch`, `LogLine`). `PublicDesktopConfig` is the **redacted** shape shown to the renderer (no token plaintext; `has_*` booleans only) — the renderer must never see `daemon_token` / `human_token`.

## Boundaries where data is `unknown`

| Boundary | Where it is validated |
|---|---|
| IPC `saveConfig(patch)` | `config-merge.ts` `patchDesktopConfig(cfg, patch: unknown)` returns `null` on any bad field; `clampPort`, `clampMaxConcurrent` coerce |
| IPC `readLog(tail)` / `selectDirectory(defaultPath)` | `ipc.ts` type-guards the argument before use |
| HTTP responses | `api/client.ts` `HumanApi` — `ApiError` carries status + server message |
| WS frames | `realtime/ws.ts` switches on `type` and narrows payloads with `typeof` guards |
| `@non/ui` props | compile-time (kit ships types) |

## Rules

- `import type` for type-only imports (`verbatimModuleSyntax`); no `require()` in renderer/main ESM files (preload and main are bundled to `.cjs` but still written as ESM).
- Prefer `readonly` arrays and discriminated unions (`StreamItem`, `TaskStatusView`) over boolean flags.
- Numeric clamps return the fallback on `NaN`/non-finite — never `NaN` into a URL or a port.
- `env.d.ts` declares `window.nontica: NonticaBridge`; the renderer imports the interface from `preload/index.ts` as a type only. Adding a bridge method without adding it to `NonticaBridge` is a compile error — keep it that way.

## Testing types

- `tsc --noEmit` is the gate and includes `@non/ui` sources. `*.test.ts(x)` files are type-checked too, so test fixtures must satisfy the real wire types (use the factories in `src/renderer/src/test/setup.ts` or small inline builders).
