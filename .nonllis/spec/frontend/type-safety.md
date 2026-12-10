# Type Safety (desktop/)

> TypeScript `strict`, no `any` in app code, and the wire contract lives in one place: `src/shared/`.

## The wire contract: `shared/protocol.ts`

- `Task`, `Message`, `Runtime`, `Agent`, `Issue`, `Workspace`, `Project`, `Conversation`, `FollowupSuggestion` (mirrors `protocol.FollowupSuggestion`; the `ui:followup_suggestions` envelope mirrors `UIFollowupSuggestionsPayload`) and the `ui:*` frame payload types mirror the Go response structs (`internal/handler/handler.go` `taskResponse` / `messageResponse` / `agentResponse` / `runtimeResponse`, `internal/handler/conversation.go` `conversationResponse`, `internal/protocol/messages.go` `UISnapshotPayload` / `UIMessagesPayload` / `UISubscribePayload` / `UIConversationPayload`). JSON tags are the contract — when a Go field changes, update this file in the same commit. **Envelope frames wrap their DTO**: `ui:conversation` / `ui:workspace` / `ui:project` arrive as `{conversation: …}` / `{workspace: …}` / `{project: …}` — a bare DTO on the wire is a server bug (12-08: the unwrapped `ui:conversation` made `payload.conversation` `undefined`, the store upsert threw silently, and the sidebar needed a refresh to show new conversations).
- Nullable timestamps and JSON columns arrive as `string | null` / `unknown`; narrow them at the edge (`typeof x === 'string'`, `isToolMessage`), never non-null-assert.
- `shared/types.ts` holds IPC-facing types (`SupervisorState`, `SupervisorReason`, `SupervisorStatus`, `DesktopConfig`, `PublicDesktopConfig`, `DesktopConfigPatch`, `LogLine`). `PublicDesktopConfig` is the **redacted** shape shown to the renderer (no token plaintext; `has_*` booleans only) — the renderer must never see `daemon_token` / `human_token`.

## Boundaries where data is `unknown`

| Boundary | Where it is validated |
|---|---|
| IPC `saveConfig(patch)` | `config-merge.ts` `patchDesktopConfig(cfg, patch: unknown)` returns `null` on any bad field; `clampPort`, `clampMaxConcurrent` coerce |
| IPC `readLog(tail)` / `selectDirectory(defaultPath)` | `ipc.ts` type-guards the argument before use |
| HTTP responses | `api/client.ts` `HumanApi` — `ApiError` carries status + server message. Every workspace-scoped path goes through the private `wsPath(suffix)` helper, which **throws** `ApiError('未选择 workspace', 0)` when `workspaceId` is null (an unscoped call after the selection was cleared is a programming error, not a 404 to swallow); `setWorkspaceId` is called by `switchWorkspace` / onboarding / the first-snapshot effect, never by components. Only `/api/workspaces` (list / create) and the delete by id are unscoped |
| WS frames | `realtime/ws.ts` switches on `type` and narrows payloads with `typeof` guards |
| `@non/ui` props | compile-time (kit ships types) |

## Rules

- `import type` for type-only imports (`verbatimModuleSyntax`); no `require()` in renderer/main ESM files (preload and main are bundled to `.cjs` but still written as ESM).
- Prefer `readonly` arrays and discriminated unions (`StreamItem`, `TaskStatusView`) over boolean flags.
- Numeric clamps return the fallback on `NaN`/non-finite — never `NaN` into a URL or a port.
- `env.d.ts` declares `window.nontica: NonticaBridge`; the renderer imports the interface from `preload/index.ts` as a type only. Adding a bridge method without adding it to `NonticaBridge` is a compile error — keep it that way.

## Testing types

- `tsc --noEmit` is the gate and includes `@non/ui` sources. `*.test.ts(x)` files are type-checked too, so test fixtures must satisfy the real wire types (use the factories in `src/renderer/src/test/setup.ts` or small inline builders).
