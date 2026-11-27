# Research — @non/ui 接入要点与缺口

来源：`/home/non/Projects/non-ui-kit`（v0.5.0，commit 46274ef）README / template / `src/index.ts` 实读；2026-11-26。

## 包形态

- name `@non/ui`，React 19 peer，**源码直出**（`exports.": "./src/index.ts"`），无 dist → 消费方必须是 Vite，`tsc` 会把包内 `.ts` 纳入类型检查。
- 子路径导出：`@non/ui/theme/preload`（`applyStoredTheme`，零依赖防白闪）、`@non/ui/tokens.css`、`@non/ui/llms.txt`。
- 分发：git tag（`github:Nondirectional/non-ui-kit#vX.Y.Z`）。**远端当前无任何 tag**（`git ls-remote` 核实），使用前必须先 `git push --tags`。本地联调 `file:../../non-ui-kit`，但 pnpm 对 `file:` 是安装时快照，改库后需 `rm -rf node_modules && pnpm install`。

## 消费方必配（缺一即裸奔 / 无样式 / 弹层不可点）

1. `vite.config.ts`：

```ts
optimizeDeps: {
  exclude: ['@non/ui'],
  include: [
    '@radix-ui/react-dialog', '@radix-ui/react-dropdown-menu', '@radix-ui/react-popover',
    '@radix-ui/react-select', '@radix-ui/react-slot', '@radix-ui/react-switch',
    '@radix-ui/react-tabs', '@radix-ui/react-tooltip', 'react-remove-scroll',
  ],
}
```

`include` 必须与 `exclude` 成对：否则 Radix DismissableLayer 双实例 → Dialog 内的 Select/Popover 不可点。

2. `src/renderer/index.css`：

```css
@import 'tailwindcss';
@import '@non/ui/tokens.css';
@source '../../../node_modules/@non/ui/src';   /* 路径相对 index.css；pnpm 下实际位置以 node_modules 解析为准 */
```

3. `index.html`：bundle 前按 `localStorage['theme']` 给 `<html>` 挂 `.dark`（见 `template/index.html`）。
4. 根部挂 `ConfirmProvider` / `ToastProvider` / `TooltipProvider`（缺 TooltipProvider 时 Tooltip 直接抛错）。

## Electron 下的额外注意

- `sandbox: true` + `contextIsolation` 下，@non/ui 的 Radix 组件纯渲染进程运行，无 Node 依赖，可直接用。
- Tailwind v4 `@source` 指向 `node_modules` 内路径：Electron 打包后 asar 内不含 `node_modules` 源码也无妨——Tailwind 在**构建期**扫描生成 CSS，运行期只需产物 CSS。
- `import.meta.env.DEV` 在包内使用（Select searchable 开发警告）；electron-vite 需保留该 define。

## 本任务会用到的组件（已核实存在）

| 需求 | 组件 | 备注 |
|---|---|---|
| 任务列表 | `DataTable`、`Column`、`Pagination`、`EmptyState`、`Badge`、`StatusDot` | `DataTable` 受控优先；排序用 `sort`/`onSortChange` |
| 筛选 | `FilterBar` | 需看其 props 形状再定是否适配「状态 tab」 |
| 布局 | `PageHeader`、`NavItem`、`SplitPane`、`Disclosure`、`Tabs`、`Card*` | `SplitPane` 左右分栏，列表 + 详情 |
| 表单 | `AppDialog`、`FormField`、`Input`、`Textarea`、`Select`/`SelectItem` | 目录选择器无组件 → IPC `dialog.showOpenDialog` + 只读 `Input` |
| 反馈 | `useToast`、`useConfirm`、`Banner` | steer 成功 toast；cancel 二次确认 |
| 数据展示 | `JsonView`（result / tool input-output）、`InlineCode` | `DiffView` 本期不用 |
| 主题 | `useTheme`、`ThemeToggle`、`applyStoredTheme` | key 用默认 `'theme'` |
| 图标 | `Icon*` 35 个 | 用前查 `llms.txt` 确认名称 |

## 已确认缺口（需要时升级组件库，D1 允许）

1. **虚拟列表 / 日志流**：无。首期用 CSS `content-visibility` + 最近 500 条策略；若卡顿，在 non-ui-kit 新增 `VirtualList`（泛型、受控 `itemHeight` 或可变高）并发 tag。
2. **工具调用行 / 消息流专用件**：无，属业务组件，放 `desktop/src/renderer/features/tasks/`，不进组件库。
3. **目录选择器**：Electron 专有，不进组件库。

## 升级组件库的操作顺序

1. 在 non-ui-kit 改动 → `pnpm test`（含 `llms.test.ts` 双向锁：`src/index.ts` 新导出必须登记到 `llms.txt`）→ `pnpm typecheck`。
2. 升 `package.json` version、补 `CHANGELOG.md` → 提交 → `git tag vX.Y.Z && git push origin vX.Y.Z`。
3. nontica `desktop/package.json` 改为 `github:Nondirectional/non-ui-kit#vX.Y.Z` → 重装 → `tsc --noEmit` 验证。
