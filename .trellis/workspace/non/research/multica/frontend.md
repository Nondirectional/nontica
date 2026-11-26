# Multica 前端与跨端架构调研

## 1. Monorepo 结构

`pnpm@10.28.2` workspace（`apps/*` + `packages/*`）+ `turbo@2.5`。依赖版本统一走 `pnpm-workspace.yaml` 的 `catalog:`（React 19.2.3、Next 16.4.5、TanStack Query 5、zod 4、zustand 5、Base UI 1.3）。

| Workspace | 职责 | 允许依赖 |
|---|---|---|
| `packages/core` | 无 UI 逻辑层：API client、zod schema、Query hooks、共享 Zustand store、realtime、paths、i18n | 禁 `react-dom`/UI 库/`next/*`/`process.env`/Web Storage |
| `packages/ui` | 纯视觉原语与设计 token，无业务逻辑 | 禁 `@multica/core` |
| `packages/views` | web/desktop 共享页面与业务组件 | `views -> core + ui`；禁定义 store、禁 `next/*`/`react-router-dom` |
| `apps/web` / `apps/desktop` | 框架路由与平台适配 | 可依赖 views/core/ui/ee |
| `apps/collab` | Yjs 协同服务（Node） | 仅复用 views 的 editor codec |
| `apps/mobile` | 独立 Expo 客户端 | 仅 core 的纯模块子路径 |

关键做法：**共享包不编译**，`package.json` 的 `exports` 直接指向 `.ts/.tsx`（如 `packages/core/package.json` 中 `"./api/client": "./api/client.ts"`），由消费方编译——Next 用 `transpilePackages: ["@multica/core","@multica/ui","@multica/views","@multica/ee"]`（`apps/web/next.config.ts`），desktop 由 electron-vite/Vite 打包（`apps/desktop/electron.vite.config.ts`）。好处是零 build 编排、跳转即源码；代价是 knip 只能靠 app 侧入口判定存活（`knip.jsonc` 注释详述）。

Turbo 编排要点（`turbo.json`）：`build` 依赖 `^build + mdx + typegen`；`typecheck` 依赖 `^typecheck`；`test` 仅依赖 `^cache-inputs`（哈希透传任务，避免把三次 tsc 拖进测试）；`lint` 无依赖边（非 type-aware）；`globalEnv` 显式列出 `NEXT_PUBLIC_API_URL`、`NEXT_PUBLIC_WS_URL` 等，防止环境变化命中旧缓存。各包再用 `turbo.json` 的 `tasks.test.inputs` 声明跨包测试输入（如 views 读 web/desktop 源码与 `docs/theming.md`）。

## 2. packages/core

目录按领域切分（`issues/ inbox/ chat/ runtimes/ agents/ projects/ squads/ skills/ autopilots/ billing/ docs/ editor/ realtime/ paths/ platform/ i18n/`），每个领域固定四件套：`queries.ts`（queryOptions + key 工厂）、`mutations.ts`、`ws-updaters.ts`、`stores/`。

**API client**（`packages/core/api/client.ts`，约 6650 行单类）：`ApiClient` 构造 `(baseUrl, {logger,onUnauthorized,identity,getToken})`；`authHeaders()` 注入 `Authorization: Bearer`、`X-Workspace-Slug`、`X-CSRF-Token`、`X-Client-Platform/Version/OS`；`fetchRaw` 加 `X-Request-ID`、`credentials:"include"`、CSRF 403 单次重试、401 时比对"发请求时的凭证"再 `sessionExpired()`、统一抛 `ApiError{status,body,retryAfterMs}`。跨工作区写用 `workspaceHeader({workspaceId})` 显式覆盖 slug。模块级单例 + Proxy：`setApiInstance()` / `api.listIssues(...)`（`api/index.ts`）。

**API 兼容**：所有 UI 消费的 JSON 过 zod + `parseWithFallback(data, schema, fallback, {endpoint})`（`api/schema.ts`）——失败只 warn 不抛，返回兜底值；schema 刻意宽松（枚举用 `z.string()`），保证旧桌面端能读新后端。

**Query key**：workspace 作用域一律带 `wsId`，前缀键用于失效、全键用于 options：

```ts
issueKeys.all(wsId) = ["issues", wsId]
issueKeys.list(wsId)               // 失效前缀（不带排序）
issueKeys.listSorted(wsId, sort)   // 实际 key
```
（`packages/core/issues/queries.ts`）

**QueryClient 默认**（`query-client.ts`）：`staleTime: Infinity`、`gcTime: 10min`、`refetchOnWindowFocus: false`、`refetchOnReconnect: true`、`retry: 1`；inbox 单独 503+Retry-After 退避策略。数据新鲜度几乎完全交给 WebSocket。

**Zustand stores**（约 50 个，全部"客户端状态"）：auth、workspace/theme、issues（view-store、selection、draft、sidebar-tree、sub-issue-display、recent-issues…）、inbox（filter/selection）、chat（store、recent-context）、projects/tab-store、issue-views（active/edit/rename）、agents/squads/skills/autopilots 的 view-store、modals、command-bar、shortcuts、search-index、voice、navigation(rail-order)。只有 auth/workspace store 可直接调 `api.*`。

**平台适配器**：`StorageAdapter{getItem,setItem,removeItem,keys?}`（`types/storage.ts`）+ `platform/storage.ts` 的 SSR 安全 `defaultStorage`；`createPersistStorage()` 包成 zustand `StateStorage`；workspace 命名空间 `createWorkspaceAwareStorage`。导航适配器在 views：`NavigationAdapter{push,replace,back,pathname,searchParams,hash,openInNewTab?,getShareableUrl,prefetch?,canGoBack?,forward?}`（`packages/views/navigation/types.ts`）。`CoreProvider`（`platform/core-provider.tsx`）一次性初始化 api/authStore/chatStore/sessionRenewal，再套 `QueryProvider → I18nProvider → WSProvider`。

**paths**：`paths.ts` 用 builder 生成全部 URL（`paths.workspace(slug).issueDetail(issueRouteRef(issue))`），品牌类型 `IssueRouteRef` 强制用 `MUL-123` 而非 UUID；另含 `tab-presentation.ts`、`spaces.ts`、`route-icons.ts`、`reserved-slugs.ts`。

**i18n**：`core/i18n` 提供 `createI18n(locale, resources)`（`initAsync:false`、`useSuspense:false`，保证 SSR/CSR 一致）+ `LocaleAdapter` 持久化；语言包在 `packages/views/locales/{en,zh-Hans,zh-Hant,ko,ja,fr,es,ru}.ts`，按 namespace 聚合为 `RESOURCES`；切语言靠整页 reload。

## 3. 实时与状态

`WSClient`（`api/ws-client.ts`）：URL 只带 `workspace_slug` + `client_*` 查询参数；token 不进 URL，连上后以首帧 `{type:"auth",payload:{token}}` 发送（cookie 模式跳过），服务端回 `auth_ack`。重连指数退避 1s→30s、±20% 抖动、无限重试；`onReconnect` 回调触发。

`WSProvider`（`realtime/provider.tsx`）以 `useSyncExternalStore` 订阅 URL 驱动的当前 slug，slug 变化即断开重建；guest 不建 socket，改为 30s 轮询可见查询；同时用 `collabUrlFromWsUrl()` 把 `…/ws` 推导为 `…/collab`。

`use-realtime-sync.ts`（2258 行）是"事件 → 缓存"的唯一中枢：新评论/活动 `setQueryData` 精确 patch（含 InfiniteData 分页合并），列表排序/汇总类走 `invalidateQueries`（`issues/ws-updaters.ts`、`inbox/ws-updaters.ts`、`chat/message-cache.ts`）；重连时按 wsId 全量失效并在结束后失效跨工作区键。乐观更新规则写在 `AGENTS.md`：仅"结果可预测、失败罕见、回滚简单、不跳页"的字段级 patch 允许乐观；创建/删除/离开必须等服务端；调用方可能卸载时用 `mutateAsync().then()` 而非 `mutate` 回调。

多 tab 模型：web 每个浏览器标签页各自一份 store（仅 appearance 等少数偏好经 `storage` 事件跨 tab 同步，`views/common/appearance-sync.tsx`）；desktop 一个窗口一个 renderer、一套 store，tab 只切换 URL 与记忆体（见 §7）。

## 4. packages/views

页面域：`inbox`、`my-issues`、`issues`（含 surface）、`issue-views`（保存的自定义视图）、`projects`、`agents`（含创建三步：new / manual / ai-session / done）、`squads`、`runtimes`、`skills`、`apps`、`autopilots`、`chat`、`docs`、`dashboard`、`settings`、`billing`、`search`、`onboarding`、`invitations`、`star-prompt`、`whats-new`、`voice`。

`issues/surface/issue-surface.tsx` 是唯一列表外壳，按 `ViewMode` 渲染 `board-view` / `list-view` / `table-view` / `swimlane-view` / `gantt-view`，统一处理 scope、筛选、批量工具栏、peek、拖拽。

Issue 详情（`issues/components/issue-detail.tsx`，数千行）：
- 左栏：标题编辑器、描述（tiptap + 协同）、时间线（`react-virtuoso`，评论 `CommentCard` + agent run `AgentRunComment` + 活动折叠 `activity-group` + `ThreadMinimap`）、底部 `ComposerDock`。
- 右栏：`ResizablePanelGroup` 可拖拽侧栏，区块来自 core 的 `ISSUE_SIDEBAR_SECTIONS`（`properties, quick_actions, wakeups, plugins, parent, relations, pull_requests, environments, deliverables, apps, execution_log, metadata`），用户可排序/隐藏（`core/issues/stores/issue-sidebar-sections-store.ts`）。
- Run 日志：`execution-log-section.tsx` + `common/task-transcript/`（`agent-transcript-dialog`、`run-timeline`、`build-steps`、`context-receipt`、`diff-highlight.ts`/`detail-surfaces.tsx` 的 `DiffDetailSurface`）。
- 子任务：`parent` / relations 区块内按 stage 分组，带 agent 运行 chip。

## 5. packages/ui

shadcn `base-nova` 风格 + **Base UI**（`components.json`，`components/ui/button.tsx` 直接 `import { Button as ButtonPrimitive } from "@base-ui/react/button"`）。设计 token 全在 `styles/`：`tokens.css`（色彩 + 语义排版 `--text-micro/caption/label/body/body-lg/title-sm/title/title-lg/display-sm/display`，每档带 `--line-height`，随 `--font-scale` 缩放）、`theme-variables.css`、`appearance.css`、`base.css`。动效常量为 `lib/motion.ts`（`UI_MOTION_DURATION 0.1/0.15/0.2s`、`UI_EASE_OUT cubic-bezier(0.23,1,0.32,1)`），规则见 `packages/ui/docs/motion.md`（≤200ms、退出短于进入、不阻塞输入、reduced motion 降级）。图标**无第三方库**：`icons/drawings/*.mjs` → `icons/glyphs.ts` → `createIcon()` 生成 `@multica/ui/icons`，缺图标必须按 skill 自绘。

## 6. apps/web

Next 16 App Router。三层 route group：`(landing)` 营销站（多语言前缀 /zh、/ko…）、`(auth)`（login、onboarding、invitations、invite/[id]、workspaces/new）、`[workspaceSlug]/(dashboard)`（全部工作区页面）。全局 `app/layout.tsx` 只做字体/主题/GA；`components/web-providers.tsx` 挂 `MotionProvider → LocaleBundle → CoreProvider → WebNavigationProvider`（`cookieAuth = !hasLegacyToken()`，identity `{platform:"web", version, os}`）。

`proxy.ts`（Next 16 把 middleware 改名 proxy）职责：① 解析 locale 写入 `x-multica-locale` 请求头给 RSC；② 旧 URL `/issues/...` → `/{slug}/issues/...` 重定向、根路径按 `last_workspace_slug` cookie 跳转；③ 运行时反向代理 `/api`、`/v1`、`/ws`、`/collab`、`/health`、`/auth/*`、`/docs` 到 `REMOTE_API_URL`/`DOCS_URL`（`config/runtime-urls.ts` 的 `runtimeRewriteDestination`，并纠正误填 `…/api` 后缀）；④ AI 爬虫访问统计。工作区身份在 `[workspaceSlug]/layout.tsx` 中 `setCurrentWorkspace(slug, id)` 同步全局单例（并写 `last_workspace_slug` cookie）。

## 7. apps/desktop

Electron + electron-vite：`src/main`（窗口、daemon、updater、原生菜单、IPC）、`src/preload`（sandbox 化，单 CJS bundle）、`src/renderer`（React + `createMemoryRouter`）。`routes.tsx` 把 views 的页面逐条映射为 react-router 路由，平台差异页（desktop-runtimes/agents、login、settings 额外 tab）留在本层。

Tab 系统：`stores/tab-store.ts` 每个 tab 保存 `url`、`resourceKey`（仅 pathname 去重）、`pinned`、虚拟历史、`memento{scroll, view}`；`components/tab-content.tsx` 用**单个 router** 只挂载 active tab（key = tabId + mountGeneration），切换即 remount，靠 Coordinator 抓取/恢复滚动与视图记忆。非路由的一次性流程（建工作区、接受邀请、onboarding）走 `window-overlay-store.ts` 全窗浮层。`DragStrip`（`packages/views/platform/drag-strip.tsx`）是 48px `-webkit-app-region: drag` 首个子元素，跨平台安全。

Daemon：`main/daemon-manager.ts` 用内置 CLI 拉起 `multica daemon start`（启动 exec 超时 60s，5s 轮询 `/health`，auth 失效单独探测），按 profile 隔离配置/日志/PID，退出时走确认对话框；`autoStart` 默认开。更新：`main/updater.ts` 用 `electron-updater`，`autoDownload` + 退出时安装，按架构分频道（`latest-x64` / `latest-arm64`）。

## 8. apps/collab

Hocuspocus + Yjs，**仅两处**支持协同：`doc`（文档正文）与 `issue`（issue 描述）。鉴权不靠 cookie：Go 后端签发 HMAC 票据（`ticket.ts`：`base64url(payload).base64url(sig)`，含 document/workspace/actor/readOnly/exp），客户端以 `{ticket, epoch}` 作为 provider token；票据临期 60s 前要求 `reauthenticate`（close code 4401），15s 宽限否则断开。持久化经 `CollabApi`（`X-Collab-Secret`）调 `/internal/collab/{docs|issues}/{id}`，带 `base_revision` 做冲突检测；编辑静默 5s 落库、最长 debounce 上限；服务单副本（文档在内存），水平扩展需 Redis 扩展。`src/index.ts` 复用 `@multica/views/editor/schema/codec` 保证前后端 schema 一致。

## 9. apps/mobile

Expo Router + NativeWind + RNR 组件，自带 `data/api.ts`（`fetchValidated`/`fetchValidatedWith`）、`data/schemas.ts`、自己的 QueryClient、i18n、stores。与 core 共享方式：**类型 `import type` + 纯函数/schema 的显式子路径**（如 `@multica/core/agents/derive-presence`），ESLint 禁止从 core barrel 取值导入（barrel 会连带 hooks/stores/React context）。路由 `app/(app)/[workspace]/...`：issue 详情/编辑/各类 picker sheet、runs、run/[taskId]、inbox、projects、chat-sessions、more/*。

## 10. 工程化

| 项 | 做法 |
|---|---|
| TypeScript | `typescript` 别名为 `@typescript/typescript6@6.0.2` 供 ESLint/Next/脚本用；`pnpm typecheck` 实际用 TS7 原生编译器（`@typescript/native` 提供的 `tsc`），可用 `tsc6` 显式切换；mobile 独立版本（CONTRIBUTING.md:245-250） |
| ESLint 边界 | `packages/core/eslint.config.mjs`：禁 UI 库/`next/*`、`process.env`、`localStorage`/`sessionStorage`（仅 `platform/storage.ts`、`analytics/exception-dedupe.ts`、`appearance/safe-mode.ts` 豁免）；`packages/views/eslint.config.mjs`：禁 `zustand` 的 `create/createStore`、`i18next/no-literal-string`（仅 JSX 文本）、禁整页跳转、禁圆角控件、禁系统级 reduced-motion 读取 |
| knip | 只查 `files/dependencies/unlisted`；忽略 mobile；ui 的通配 exports 由 `scripts/check-ui-wildcard-exports.mjs` 兜底 |
| 测试 | vitest（同目录 colocate，`@multica/vitest-setup/web-storage`），playwright（`e2e/`，`workers:1`，不自动起服务），views 分片跑 |
| i18n 流程 | 语言包随代码提交为 TS 模块；新增 key 需同步 8 种语言；`copy-hygiene.test.ts` + eslint 守卫；文档站 docs 的 `.zh.mdx` 同 PR 更新 |

## 11. 给"从零重实现"的建议

**值得保留的抽象**
1. Headless core（API + schema + query key + 事件归约）独立于 UI —— 这是能同时供 web/desktop/mobile 复用的根因。
2. `parseWithFallback` 的"渲染优先、降级不白屏"边界，以及 key 带 `wsId` 的命名空间约定。
3. `NavigationAdapter` + `paths` builder：即使只做 Next.js 也值得保留 paths builder（URL 即契约），adapter 可退化为一个薄 hook。
4. WS 事件 → Query 缓存（patch 优先、invalidate 兜底）+ 重连全量失效。
5. `ISSUE_SIDEBAR_SECTIONS` 这类"服务端字段 + 客户端布局"的数据驱动详情页。
6. 语义 token（`--text-*` + 单一 motion 常量）与自绘图标集：小成本换一致性。

**可以砍掉**
- 逐文件 `exports` 映射与"共享包不编译"（若单栈，直接用 workspace 包 + 一个 tsconfig project references 即可）。
- `NavigationAdapter` 的多余能力（`openInNewTab`/`openIssueInNewWindow`/`workspacesInOtherWindows`）、desktop tab 的虚拟历史与记忆体、WindowOverlay、DragStrip、`proxy.ts` 的旧 URL 迁移与 AI 爬虫统计。
- 双编译工具链（TS6 API + TS7 原生）、CSRF 双 cookie 回退、`cache-inputs` 这类 turbo 缓存补丁。
- 协同服务（首版用"编辑者锁 + 乐观并发 revision"即可，issue/文档单编辑器场景收益低）。

**MVP 页面集合（单 Next.js 即可）**：`/login`、`/{ws}/inbox`、`/{ws}/issues`（列表 + 看板两视图）、`/{ws}/issues/[id]`（描述 + 时间线 + 右栏 properties/execution_log）、`/{ws}/projects`、`/{ws}/agents`、`/{ws}/runtimes`、`/{ws}/settings`；再加一个 `/{ws}/chat` 与 `/{ws}/usage` 作为第二阶段。视图只做 list/board，跳过 table/swimlane/gantt 与自定义 saved views。
