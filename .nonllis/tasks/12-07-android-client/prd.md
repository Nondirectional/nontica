# Android 客户端（远程控制器）：父任务

## Goal

让用户在 Android 手机上以**纯远程控制器**的身份控制一台已经跑着 nontica（server + daemon 同机，`daemon autostart` 常驻）的目标机：看 issue、发评论起 run、看实时消息流、验收 / 打回、取消、对话、管项目与 agent。不引入 relay，不在手机上托管任何本地进程。

本任务是 `11-26-remote-control`（Desktop 远程客户端）的续篇——当时明确把 Mobile 列为 Out of Scope，现在补上 Android 这一块。

## Background（已确认事实）

- 用户定位（D1）：**只是远程控制器**，不含本地 server / daemon。
- 用户决定（D2）：**暂无 iOS 计划**。
- 现有服务端对「远程客户端」零改动即可用：
  - HTTP：`HumanCORS()` 已挂在人类 API 组与 WS 路由上，`HumanAuth` 读 `Authorization: Bearer`（`cmd/server/main.go:108-140`）。
  - WS：`HumanAuthWS` 接受 `?token=`，握手前 Origin 校验只放行回环 / `file://` / **无 Origin 的非浏览器客户端**；workspace 作用域路由 `/api/workspaces/{wid}/ws`（`cmd/server/main.go:120-124`）。
- 现有 desktop renderer 是 React 19 + `@non/ui` + Tailwind v4，其中**平台无关、可原样复用**的纯 TS 层：
  - `desktop/src/shared/protocol.ts`（Go 线协议类型，`shared/protocol.ts` ↔ Go DTO 的契约由 `.nonllis/spec/frontend/type-safety.md` 约束）
  - `desktop/src/renderer/src/api/client.ts`（520 行，HTTP 写操作 + 少量 bootstrap 读）
  - `desktop/src/renderer/src/store/realtime.ts`（924 行，WS 状态机，`useSyncExternalStore` 单一数据源）
  - `desktop/src/renderer/src/realtime/ws.ts`（重连 / 订阅 / pong）
  - `desktop/src/shared/urls.ts`（`tokenFromWsUrl` / `hostLabel` / `wsUrlFor`）
- renderer 与 Electron 的耦合只有一个入口 `window.nontica`，集中在：`App.tsx`（状态/主题/重连）、`features/connection/ConnectionSettings.tsx`（配置读写）、`api/client.ts:510,514`（`getStatus`）、`realtime/ws.ts:154`（`onStatus`）。
- renderer 对鼠标的依赖很轻：`onContextMenu` 仅 `features/issues/IssuesPage.tsx` 1 处（另有 `features/shared/bulk-selection.tsx` 的批量选择）；拖放只在 `ProjectDialog.tsx` / `NewIssueDialog.tsx`（附加上下文文件）；`title=` 文字提示 21 处；没有「hover 才能操作」的核心路径。
- `@non/ui`（0.8.0，源码直出、peer 只有 react/react-dom）**已带移动端形态**：`tokens.css:139` 的 `<768px` bottom-sheet 媒体查询，`Dialog.tsx` 用 `max-md:` 实现同形态。
- 项目里没有 Android / 移动端基础：仓库只有 Go + `desktop/`（Electron）。
- 项目 spec 层：`backend` / `frontend`（后者目前只覆盖 `desktop/`）。
- **开发机工具链（2026-12-07 实测）**：macOS 27（Apple Silicon）、JDK 21（sdkman Temurin 21.0.9）、Homebrew 可用；**未安装 Android SDK / platform-tools(adb) / Android Studio / Gradle**。磁盘余量约 190 GiB。含义：T1 必须先装 SDK（`brew install --cask android-commandlinetools` + `sdkmanager "platforms;android-36" "build-tools;36.0.0" "platform-tools"`），Gradle wrapper 入库后无需全局 Gradle；真机验收（T5）需要 USB 调试或无线调试的 Android 设备。
- 原生 OkHttp WebSocket 请求**不带 Origin 头**，按 `internal/uiws` 现有规则属于「无 Origin 的非浏览器客户端」直接放行；HTTP 走 `Authorization: Bearer`，与 CLI 同路径。服务端**预计零改动**（T1 用真实 server 联调时最终确认）。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | Android 端只做**远程控制器**（连 `remote_url` + `human_token`），不托管 server / daemon | 用户 |
| D2 | 暂无 iOS 计划；选型不必为 iOS 优化，但也不应主动堵死 | 用户 |
| D3 | 单人使用，沿用静态 `HUMAN_TOKEN`，不做登录 / JWT / 多用户（沿用 `11-26-remote-control` D3） | 继承 |
| D4 | 父任务持有需求集、技术路线、子任务映射与跨子任务 AC；子任务独立交付、独立验收、独立归档；父任务一般不是实现目标 | 用户 / workflow |
| D5 | **技术路线 B：原生 Kotlin + Jetpack Compose**（否决 Capacitor 复用 renderer 与 React Native）。UI 零复用；`desktop/src/shared/protocol.ts` 与 `api/client.ts` / `store/realtime.ts` 作为**行为参考实现**逐功能移植，不共享代码 | 用户 |
| D6 | 单人项目、仓库现有 Go + `desktop/` 两个工具链：Android 工程放在仓库内新目录 `android/`，不另建仓库 | 待确认（Q2） |

## Requirements（跨子任务汇总；细节落在各子任务 prd）

- R1 **连接**：填写 / 保存 server 地址与 human token，「测试连接」三态（正常 / token 无效 / 不可达）；token 不以明文落普通偏好存储；连不上 / 401 有明确提示与「打开连接设置」入口。
- R2 **实时**：所有读走 `/api/workspaces/{wid}/ws`（snapshot + `ui:*` 增量），**不做 HTTP 轮询**（沿用 desktop D2）；断线指数退避重连，回到前台 / 网络恢复后立即重连。
- R3 **workspace**：列出 / 新建 / 切换；首次无 workspace 时有创建引导；选中 id 持久化。
- R4 **Issues**：按状态筛选的列表；详情含评论时间线、run 就地展开 transcript（文本 / 思考 / 工具调用 / 结果 / 用量）、`in_review` 时验收 / 打回、取消运行中 run；发评论 = 发起 run（支持 agent / model / thinking 选择、`/note` 不触发）；新建 issue（必选项目）。
- R5 **对话**：列表 / 新建（选项目与 agent）/ 发消息 / 看流式回复与追问建议 / 改名 / 归档 / 恢复。
- R6 **项目**：列表 / 新建 / 编辑（名称、root_path、默认 agent、instruction、上下文文件）。
- R7 **Agents**：列表 / 新建 / 编辑 / 删除空闲 agent；能力项（模型、thinking、runtime、并发、skills、MCP、继承开关、追问建议）与 desktop 对齐。
- R8 **移动端适配**：触屏友好的导航（手机单栏 + 底部/抽屉导航，平板可横向扩展）；键盘弹出时输入框可见；系统返回键行为符合 Android 习惯；明暗主题跟随系统。
- R9 **打包分发**：可产出可安装的 APK（debug / release），release 需签名配置说明。

## Acceptance Criteria（父任务级：端到端）

- [ ] AC1 目标机 `daemon autostart enable` + server 以 `BIND_ADDR=<ZT IP> HUMAN_TOKEN=<token>` 运行；Android 机（ZeroTier 组网）填地址 + token → 测试连接「正常」→ 进入应用，runtime 显示在线。
- [ ] AC2 Android 上新建 issue → 发评论起 run → 详情页实时看到消息流 → 运行中取消生效 → `in_review` 后验收为 done。
- [ ] AC3 Android 上新建对话 → 发消息 → 看到流式回复与追问建议 → 点追问建议发送第二条。
- [ ] AC4 错 token → 明确「token 无效（401）」；server 不可达 → 明确「无法连接到 <地址>」；两者都能一键回到连接设置。
- [ ] AC5 应用切后台 10 分钟再回前台：WS 自动恢复，列表与桌面端一致，不出现陈旧数据覆盖新数据。
- [ ] AC6 desktop 与 Android 同时在线对同一 workspace 操作，双方都通过 `ui:*` 增量看到对方的写操作。
- [ ] AC7 产出一个 release APK，在真机（非模拟器）上完成 AC1–AC2。

## Task Map（初稿，随后续问题在 design 阶段定稿）

| 子任务 | 交付物 | 独立验收 |
|---|---|---|
| T1 工程骨架 + 数据层 + 连接设置 | Gradle/KMP-lite 工程骨架、依赖注入、Kotlinx Serialization 线协议模型、OkHttp HTTP/WS 客户端、单一 Repository/Store、导航壳、连接设置页、token 安全存储、前台恢复重连 | AC1、AC4、AC5（数据层部分） |
| T2 Issues 视图 | 列表 / 详情 / 时间线 / transcript / 发起 run / 验收打回 / 取消 / 新建 | AC2 |
| T3 对话视图 | 列表 / 新建 / 对话页 / 流式回复 / 追问建议 / 归档恢复 | AC3 |
| T4 项目 + Agents 视图 | 项目 CRUD、agent CRUD 与能力项 | 功能对齐 desktop，字段级核对 |
| T5 打包分发与真机验收 | 签名配置、release APK、README 章节、Makefile 目标 | AC5–AC7 |

依赖：T1 → {T2, T3, T4}（三者可并行，均依赖 T1 的壳与数据层）→ T5。T0（选型）已由 D5 完成，不再单列。

## Out of Scope

- 在手机上托管 server / daemon / pi。
- iOS 客户端。
- relay / 中转服务器；登录、JWT、多用户。
- TLS：ZeroTier 链路视为可信，`http://` + token；如需 TLS 由前置反代承担（沿用 `11-26-remote-control`）。
- 推送通知（FCM 等）：首期不做后台推送，实时性只在前台保证。
- 多个远程地址的 profile 切换（desktop 也只支持一个）。
- 原生分享 / 文件选择器上传上下文文件：手机上没有「项目目录」的概念，首期不做上传；项目 / issue 的上下文文件只做只读展示（`[{path, size}]`）。
- 平板专属布局（双栏持久分栏、拖拽分栏线）：只保证「可横向扩展不破版」。
- idle 自动推进（`auto_run_config`）的配置界面：只展示开关状态，不提供编辑。
- 本地日志查看（desktop 的「日志」抽屉依赖本地进程，远程控制器没有）。
- Wi-Fi / 蜂窝网络区分、流量节省提示。

## Open Questions（阻塞规划的）

- ~~Q1 技术路线~~ → D5（原生 Kotlin + Compose）。
- Q2 **功能范围首期裁剪**：R4–R7 四块视图是否首期全做，还是先 Issues + 对话、把项目 / Agents 管理留给 desktop？
- Q3 **minSdk 与技术栈版本**：Compose BOM / Kotlin 2.x / kotlinx-serialization vs Moshi / 导航（Navigation Compose vs Voyager）——多数是仓库/生态可答的工程决策，design 阶段定，仅 minSdk 需要用户给设备底线。
- Q4 **UI 主题策略**：是否要在 Compose 里复刻 `@non/ui` 的语义令牌（颜色 / 圆角 / 字号），还是直接用 Material 3 动态取色？影响 T2–T4 的组件层工作量。
