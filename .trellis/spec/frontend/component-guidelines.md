# Component Guidelines (desktop/renderer)

> `@non/ui` is the only UI kit (decision D1). If it lacks a widget, change the kit repo (`/home/non/Projects/non-ui-kit`) and release a new commit/tag — do not fork a one-off copy here.

## `@non/ui` — mandatory wiring (missing any of these yields an unstyled or broken app)

- `package.json` pins the kit by **git commit** (`github:Nondirectional/non-ui-kit#<40-hex>`); pnpm-lock holds the `codeload…tar.gz` URL plus a `sha512` integrity. Bumping = change the hash, `pnpm install`, verify `tsc --noEmit` (the kit ships raw `.ts`, so it is type-checked together with the app).
- `renderer/src/index.css`: `@import 'tailwindcss'; @import '@non/ui/tokens.css'; @source <path to node_modules/@non/ui/src>;` — the `@source` lets Tailwind v4 see class names used inside the kit.
- `electron.vite.config.ts` renderer: `optimizeDeps.exclude: ['@non/ui']` paired with `include: [radix packages the kit uses, react-remove-scroll]`. Exclude without include → two copies of Radix DismissableLayer → dialogs' Select/Popover become unclickable.
- Roots: `ConfirmProvider`, `ToastProvider`, `TooltipProvider` are mounted in `store/providers.tsx`; `useConfirm` / `useToast` only work under them (Tooltip throws without its provider).
- Theme: the anti-flash script in `index.html` sets `.dark` on `<html>` from `localStorage['theme']` before the bundle runs.

## Where components live

| Kind | Location | Examples |
|---|---|---|
| Generic, reusable, no nontica concepts | the kit (`@non/ui`) | `DataTable`, `SplitPane`, `AppDialog`, `Select`, `StatusDot`, `Badge`, `Disclosure`, `JsonView`, `useConfirm`, `useToast` |
| Nontica business widget | `renderer/src/features/tasks/` | `TaskList`, `TaskDetail`, `MessageStream`, `NewTaskDialog`, `Markdown` |
| App chrome | `renderer/src/components/` | `LogDrawer` |
| Pure presentation logic | a `.ts` sibling next to the widget, no JSX | `task-status.ts`, `pair-tool-calls.ts`, `prompt-summary.ts`, `relative-time.ts` |

Keep JSX files thin: put status derivation, pairing, summarising, and formatting into the `.ts` siblings so they stay unit-testable without rendering.

## Message stream (`features/tasks/MessageStream.tsx`)

- Rows come from `pairToolCalls(messages)` → `StreamItem[]`: a `tool_use` and the `tool_result` sharing a `call_id` collapse into ONE expandable item (order = first appearance of the `call_id`); rows without a usable `call_id` stay standalone.
- `toolCallSummary(tool, input)` renders the collapsed line (tool name + first string argument, ≤ 60 chars).
- `thinking` rows are collapsed by default (`Disclosure`); `text` rows go through `Markdown.tsx` (`react-markdown` + `remark-gfm`); `output_truncated` renders a visible 已截断 marker.
- Long histories: only the latest 500 items render, older ones load on demand with CSS `content-visibility: auto` — no virtual list yet (known trade-off, upgrade the kit if a real task makes it crawl).
- Auto-scroll: follow the bottom unless the user scrolled up; then show a 回到底部 affordance.

## Markdown / code highlighting

- `shiki` is loaded through per-language / per-theme subpath imports (`@shikijs/langs/<lang>`, `@shikijs/themes/<theme>`), bundled as lazy chunks. Registering through the package root does **not** work (root exports name lists, not grammar objects) and the failure is silent — `highlighter.test.ts` locks the 6 languages (js, ts, bash, json, go, python), light + dark themes, and asserts the produced HTML contains only `pre/code/span`.

## Copy and icons

- All UI copy is Simplified Chinese. Status text must come from `taskStatusView` / `STATE_LABELS` / `REASON_MESSAGES` so wording stays consistent across list, detail, and tray.
- Kit icons are named `Icon*` and exported from `@non/ui`; check the kit's `llms.txt` for the exact export before importing.

## Styling rules

- Tailwind utility classes + kit design tokens only; no inline `style=` except for genuinely dynamic values (e.g. a computed pane width), no raw hex colours.
- Respect `.dark` (use `dark:` variants); never hardcode a light-only colour.
- Layout skeleton: `SplitPane` left = task list, right = detail; header shows runtime `StatusDot`, supervisor state, and WS connection state.
