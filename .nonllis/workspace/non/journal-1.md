# Journal - non (Part 1)

> AI development session journal
> Started: 2026-12-10

---



## Session 1: 项目页改为左侧列表 + 右侧内嵌编辑表单
<!-- nonllis:session 1 -->

**Date**: 2026-12-10
**Task**: 12-10-projects-master-detail
**Branch**: `main`

### Summary

项目页从单列表格 + 弹窗改为与 Agents 页同构的 master-detail：左侧 SidebarPanel 列表、右侧内嵌 ProjectForm；store 新增 selectedProjectId（独立 revision key）；上下文文件契约原样保留并在保存后显式重置文件状态；评审 26 条变异测试无 blocker，3 处 should-fix 已修；tsc 0 错误、821 测试通过、build 正常。

### Decisions

- 上下文文件保持弹窗时代的契约（选择器从空开始、动了才整体替换、不逐个移除已保存文件）——API 只回 {path,size}，客户端没有内容可重发
- 列表行右端不放状态点：项目没有在线 / 离线语义，第二行直接是根目录，完整信息进 title
- 创建与编辑成功都以服务端响应 upsertProject：keyed 表单从 prop 取基线，不 upsert 则「保存→切走→切回」基于旧基线算 diff（Agents 只在 create 路径需要）
- 指令 Textarea 保持 rows=5（评审指出 rows=10 是 PRD 未声明的改动）

### Git Commits

| Hash | Message |
|------|---------|
| `2d39aa4` | feat(desktop): 项目页改为左侧列表 + 右侧内嵌编辑表单 |
| `796b85b` | docs(spec): 记录项目页 master-detail、上下文文件契约与选中状态约定 |

### Testing

- [OK] store/realtime.test.ts +3（selectProject 只 bump projectSelection / removeProject 清选中 / applySnapshot 保留、setCurrentWorkspace 清）
- [OK] features/projects/project-list.test.ts 5 例
- [OK] features/projects/ProjectForm.test.tsx 16 例（迁移原 ProjectDialog 9 例 wire 契约 + 重基线化 / 删除禁用态 / 拖放置位）
- [OK] features/projects/ProjectsPage.test.tsx 23 例（空态 / 行形状 / 选中回落 / 新建 / 卸载后响应 / 删除四类 / 折叠条）
- [OK] App.test.tsx +1（rail → 项目页 wiring，无 table / dialog）

### Status

[OK] **Completed**

### Next Steps

- 工作区有 5 处本任务之前就存在的未提交改动待用户处置：electron.vite.config.ts（strictPort）、.pi/settings.json 删除、spec/index.md、spec/backend/database-guidelines.md、spec/guides/code-reuse-thinking-guide.md
- 未保存更改时切换行 / 离开页面的拦截提示（与 Agents 一致的已知限制）
- 指令框是否加高（rows）待用户定


## Session 2: 设置页主题色切换（6 个预设色板）
<!-- nonllis:session 2 -->

**Date**: 2026-12-10
**Task**: 12-10-settings-theme-color
**Branch**: `main`

### Summary

设置页「通用 → 外观」新增「主题色」单选组（紫/蓝/青/绿/橙/红 6 个预设），选即生效、重启保留、与明暗正交；机制为 <html data-accent> + index.css [data-accent] 规则覆盖三个 accent 令牌，零组件改动；评审后修了顺序依赖用例、把 CSS 文本锁升级为逐选择器逐属性比对、删了零调用方的防闪导出、把 teal/orange 调深到 WCAG AA。

### Decisions

- 颜色字面量放渲染器（accent-palettes.ts + index.css [data-accent] 块）而不改 kit：色板选哪几个色是产品决策，kit 是通用库且无 accent 维度；作为 kit「字面量只在 tokens.css」规则的受控例外写进 spec
- 覆盖 <html> 上的三个 CSS 变量而非给组件加变体：所有 accent 工具类（含 color-mix 透明度变体）都引用 var(--accent*)，零组件改动
- 预设色板而非自定义取色器（用户拍板）：暗色 accent 不是亮色的简单调亮，人工定值才能保证明暗两模式对比度达标
- 不导出 applyStoredAccentColor：index.html 内联脚本无法 import，防闪逻辑只能是手拷，零调用方的导出会伪装成单一真源
- teal / orange 亮色 accent 评审后调深一档（#0d817b / #bf5207）以满足 WCAG AA 4.5，对比度算进测试

### Git Commits

| Hash | Message |
|------|---------|
| `6928e32` | feat(desktop): 设置页主题色切换（6 个预设色板） |
| `a296c0c` | docs(spec): 主题色约定与模块级 store 测试的顺序依赖规则 |
| `54ef4ec` | chore(task): 12-10-settings-theme-color 任务产物 |

### Testing

- [OK] pnpm -C desktop exec tsc --noEmit → 0 错误
- [OK] pnpm -C desktop test → 65 files / 847 passed / 7 skipped（gated）/ Errors 1（既有 ConnectionPanel 基线）
- [OK] pnpm -C desktop build → out/main/index.cjs + out/preload/index.cjs
- [OK] accent-palettes.test：色板表 ↔ kit tokens.css ↔ index.css ↔ index.html 三方逐选择器逐属性锁 + 对比度 ≥ 4.5 + 顶层深度检查（11 例）
- [OK] useAccentColor.test：首次加载回显 / 不写回 / setter 三副作用 / 正交 / 隐私模式（resetModules 套路，9 例）
- [OK] GeneralPanel.test 主题色单选 4 例 + GeneralPanel.accent.test 3 例（resetModules）
- [OK] 变异验证 10 组：评审指出的值互换 / 属性对调 / 丢 .dark / 进 @layer / 对比度回退等此前不红的回归现全部变红
- [OK] --sequence.shuffle seed 1/2/3/7/42：新用例全绿（剩余 1 红为 HEAD 既有的「主题」组用例）

### Status

[OK] **Completed**

### Next Steps

- window-options.ts:6 的「ONLY place hex」注释已过时（本任务新增了两个受控字面量之家），一行注释改动
- GeneralPanel.test.tsx 原「主题」组两条用例在 --sequence.shuffle 下会红（HEAD 同样，kit useTheme 缓存所致），可按 quality-guidelines §Testing rules (c) 的新规则修
- 真机验证：jsdom 不加载 index.css，「--accent 变量真的变了」与色块明暗切换只能在 Electron 里看
- .pi/settings.json 在会话开始前已是 D 状态，由用户决定 restore 或单独提交


## Session 3: 12-11 配置页工具模型（自动生成会话标题）
<!-- nonllis:session 3 -->

**Date**: 2026-12-11
**Task**: 12-11-conversation-title-tool-model
**Branch**: `main`

### Summary

设置页新增「模型」模块配置 workspace 级工具模型，对话首轮 turn 完成后由 daemon 用该模型一次性生成会话标题并覆盖首行截断兜底；用户改名不覆盖、模型缺失/失败静默保留兜底。

### Decisions

- 工具模型是 workspace 级服务端配置（workspace.tool_model），claim 时随 ClaimedTask 下发；不做本机 daemon 配置
- 标题生成时机 = 首轮 turn 完成后，复用 followup 的收尾编排点；turn 失败/取消不生成
- 执行 runtime 缺该模型时跳过（warn），绝不回退到 task.Model
- 工具模型只服务会话标题，不动 followup 建议的模型
- conversation.title_state 三态 user/pending/auto；条件 UPDATE WHERE title_state='pending' 是防覆盖唯一机制；评审后补首轮非 completed 时 pending→user 收敛，以及上报端点校验首轮

### Git Commits

| Hash | Message |
|------|---------|
| `a7f690b` | feat(backend): workspace 级工具模型配置（迁移 019 + PATCH tool_model） |
| `b3ee49b` | feat(backend): 会话标题状态机与模型标题上报端点（迁移 020 + claim 下发工具模型） |
| `b111cbf` | feat(daemon): 工具模型生成首轮会话标题（一次性 pi run + 模型可用性校验） |
| `30898c1` | feat(desktop): 设置页「模型」模块配置工具模型 |
| `f6b7569` | docs(spec): 工具模型与会话标题状态机约定（019/020 迁移 + 设置页「模型」模块） |
| `d7176c4` | fix(backend): 首轮未完成时收敛 pending 标题；上报校验首轮；claim 读取失败降级 |
| `d2f6b72` | fix(daemon): 区分模型列表未探测与工具模型缺失，补 helper run 失败路径测试 |
| `a2950ee` | fix(desktop): 保存中禁用工具模型选择 |
| `0ce1af3` | docs(spec): 标题收敛、helper run 串行与设置表单例外约定 |
| `c916ab2` | chore(task): 12-11-conversation-title-tool-model 任务产物 |
| `db709d8` | chore(task): archive 12-11-conversation-title-tool-model |

### Testing

- [OK] go build ./... && go vet ./... && golangci-lint run ./...（新增文件 0 issue；全仓 13 条为既有基线）
- [OK] DATABASE_URL=…5433 go test -race -count=1 ./... 全绿（handler DB 用例真跑）
- [OK] 迁移 019/020 up→down→up 双向验证
- [OK] pnpm -C desktop exec tsc --noEmit 0 error
- [OK] pnpm -C desktop test：853 passed / 7 skipped，1 条既有 ConnectionPanel unhandled rejection（基线已复现）
- [OK] pnpm -C desktop build 产出 out/main/index.cjs + out/preload/index.cjs

### Status

[OK] **Completed**

### Next Steps

- 手工联调：真实 pi + 工具模型下观察首轮标题覆盖与侧栏刷新
- 后续可选：让工具模型接管 followup 建议（需另开任务）
- 仓库存在既有 lint 基线 13 issues（agent/daemon test 与 extension_assets），与本任务无关，未处理


## Session 4: 执行过程默认折叠为最新 5 条
<!-- nonllis:session 4 -->

**Date**: 2026-12-12
**Task**: 12-12-activity-window-5
**Branch**: `main`

### Summary

执行过程（ActivityRollup）默认折叠窗口由 15 条收到 5 条；折叠语义不变。顺带修正了一个夹具大小由常量推导、导致绝对期望随常量漂移的既有测试，并补上阈值边界用例。

### Decisions

- 保留折叠语义（默认最新 5 条 + 展开全部 / 收起），不做硬截断
- 测试夹具改为固定 26 行，不再由 ACTIVITY_WINDOW 推导大小——绝对行号期望不随常量漂移
- ACTIVITY_WINDOW 所在行之外不改任何折叠逻辑；round-layout.ts 仅同步头注释里的 15-row

### Git Commits

| Hash | Message |
|------|---------|
| `d610a1d` | feat(desktop): 执行过程默认折叠为最新 5 条 |
| `a5dff97` | chore(task): 12-12-activity-window-5 任务产物 |

### Testing

- [OK] pnpm -C desktop exec tsc --noEmit → 0 errors
- [OK] pnpm -C desktop test → 65 files passed / 1 skipped；855 passed / 7 skipped；1 个已登记的既有 unhandled rejection（ConnectionPanel.test.tsx）
- [OK] reviewer 子代理：真实 DOM 探针核对 AC1–AC6 + 10 组变异确认测试有效，未改动任何文件

### Status

[OK] **Completed**

### Next Steps

- 发版任务 12-12-12-11-release-auto-update 仍在 planning，prd 待用户拍板 Q-A~Q-F；其目录尚未提交
- .pi/settings.json 的删除是本任务开始前就存在的工作区改动，未处理，待用户决定
- 归档移动产生的 .nonllis/tasks 变更尚未提交


## Session 5: 对话列表选中态与按项目分组
<!-- nonllis:session 5 -->

**Date**: 2026-12-13
**Task**: 12-12-conversation-list-selected-group
**Branch**: `main`

### Summary

会话列表补上选中视觉（高亮跟随右侧真正渲染的那条）并按项目分组，组头可折叠、折叠偏好按 workspace 持久化；同套选中样式修到 issue 列表。

### Decisions

- 选中态用行 <button> 自己的 aria-current + kit NavItem 配色 + inset accent 竖条实现，不新增 index.css [data-*] 规则（data-task-selected 只当测试锚点）
- 高亮唯一来源是 ConversationsPage 的 effective?.id（既修好了自动打开第一行/归档 fallback 时左侧零高亮的既有 bug，也保证「高亮 == 右侧渲染」不可漂移）
- 分组/折叠拆成纯函数 conversation-groups.ts + useCollapsedGroups hook，沿用 sidebar-prefs 的 parse/serialize 范式
- 组头不用 @non/ui Disclosure：关闭的 <details> 内容仍在 DOM 里，做不到「折叠后不渲染」，改用自写 <button aria-expanded> + 条件渲染
- 折叠偏好按 workspace 作用域存（工作区/未知项目这两个组 key 不带 workspace 维度，共用会跨空间泄漏）；活跃与已归档共用一份
- 选中变化自动展开其所在组（effect 只依赖 selection），之后用户仍可手动折叠
- 全选/BulkActionBar.total/批量归档收窄为「展开可见的行」：批量归档不可撤销，不动用户看不见的行；折叠不改勾选集合
- 用户拍板：折叠 + issue 列表一起修；全选按「只见所得」

### Git Commits

| Hash | Message |
|------|---------|
| `915f788` | feat(desktop): 对话列表选中态与按项目分组 |

### Testing

- [OK] pnpm -C desktop exec tsc --noEmit → 0 error
- [OK] pnpm -C desktop test → 67 files passed / 1 skipped，882 passed / 7 skipped（唯一 Errors 1 是既有 ConnectionPanel unhandled rejection）
- [OK] pnpm -C desktop build → out/main/index.cjs + out/preload/index.cjs
- [OK] 新增 conversation-groups.test.ts（组序/未知项目/工作区殿后/空组/不重排 + 偏好非法值兜底）、useCollapsedGroups.test.tsx（每次 toggle 落盘、重挂载回读、storage 抛异常、key 切换重读）、ConversationList 分组/折叠/高亮/全选 8 例、ConversationsPage 传参 1 例、IssuesPage 选中行 1 例
- [OK] reviewer 子代理评审：5 条应修全部处理（折叠组吞高亮、竖条缺失、aria-expanded/计数无断言、selectedId 传递无测试、全选含折叠行），结论由「需修后再提交」转为全绿

### Status

[OK] **Completed**

### Next Steps

- 12-12-12-11-release-auto-update 仍在 planning，prd 待用户拍板 Q-A~Q-F
- .pi/settings.json 的删除是历史遗留工作区改动，待用户决定


## Session 6: 对话/issue 输入框上下文使用率圆环
<!-- nonllis:session 6 -->

**Date**: 2026-12-13
**Task**: 12-13-context-usage-ring
**Branch**: `main`

### Summary

对话页与 issue 详情输入框右下角新增 pi 上下文使用率圆环：daemon 采样 get_session_stats、best-effort 上报、server 落库并广播 ui:context_usage，渲染层经 @non/ui 0.9.0 的 ChatComposer accessory 插槽展示。

### Decisions

- 分子/分母都取 pi 的 get_session_stats.contextUsage，不用 task.result.usage 的整轮累加值（语义不同）
- 落点走 @non-ui 加 ChatComposer accessory 插槽（kit 0.9.0 已 push 到 origin/master 8b2ad04），不在 nontica 侧覆盖内距
- 采样点＝首个 agent_start + 每次 turn_end；agent_settled 只 flush 在飞写入（pi 收到 settled 后 stdin 立刻关，另写会竞争）
- 首屏走落库 + REST（Conversation 列表 DTO / IssueDetail.context_usage），不做易失的服务端内存缓存
- issue 侧按 (issue, agent) 分开存：一个 issue 的 pi 会话是 per agent 的，切换 Agent chip 圆环跟着切
- 上报是 best-effort：失败丢弃 + debug 日志，不进 outbox、不重试、不影响任务终态

### Git Commits

| Hash | Message |
|------|---------|
| `7dc7325` | feat: 对话/issue 输入框上下文使用率圆环（12-13-context-usage-ring） |

### Testing

- [OK] go build ./... && go vet ./...（vet 0 finding）
- [OK] DATABASE_URL=… go test -count=1 ./...（全绿；5 条新 handler 用例真实跑在 Postgres 上）
- [OK] golangci-lint run ./...（13 issues，与 HEAD 基线逐条相同，均在未触碰文件）
- [OK] pnpm -C desktop exec tsc --noEmit（0 error）
- [OK] pnpm -C desktop test（914 passed / 7 skipped；Errors 1 为 ConnectionPanel 既有 unhandled rejection）
- [OK] pnpm -C desktop build（main/preload 产出 .cjs）
- [OK] non-ui-kit-react: pnpm test 380 passed / pnpm typecheck 通过 / commit 8b2ad04 已 push

### Status

[OK] **Completed**

### Next Steps

- 手工验收：真实 pi 跑一轮对话，比对圆环百分比与 pi TUI 同会话的上下文占用（±1%，需要显示环境）
- 可选后续：社交/多副本下如需更强一致，可把采样上报按 task 串行化，避免 HTTP 乱序回写旧值
- 可选后续：@non/ui 的 accessory 目前上限 32px，若要带百分比文字需再放宽插槽（kit 侧 pr 查表 + CHANGELOG）


## Session 7: 轮次结束后整轮折叠执行过程
<!-- nonllis:session 7 -->

**Date**: 2026-12-13
**Task**: 12-13-activity-auto-collapse
**Branch**: `main`

### Summary

已完成轮的过程整体折进一行「执行过程 · 共 N 条」，默认只留 user 气泡 + 最终 result + 错误行，展开按时间顺序一次列出全部过程行；进行中的最后一轮保留逐块 5 行窗口并在结束时自动收起。

### Decisions

- 方案 B（用户拍板）：轮级折叠，中间叙述与过程块一起收进一个折叠区，而不是只折叠 ActivityRollup 块
- 展开后不做二次 5 行窗口，轮级展开即全部过程行
- 折叠态不渲染过程 DOM（省历史轮渲染），代价是过程行内部 Disclosure 状态在收起后丢失
- result 之后的块（final 只保证是最后一个 text 块）单独按时间顺序渲染，不静默丢弃；折叠标题只数折叠区内的行
- 无 user 前导轮的 React key 改用首块身份，避免加载更早轮次时 remount 重置折叠状态

### Git Commits

| Hash | Message |
|------|---------|
| `199cfce` | feat(desktop): 轮次结束后整轮折叠执行过程 |

### Testing

- [OK] pnpm -C desktop exec tsc --noEmit
- [OK] pnpm -C desktop test --run MessageStream ConversationView（59 例）
- [OK] pnpm -C desktop test（925 passed / 7 skipped；唯一 error 是 ConnectionPanel 既有 unhandled rejection，基线已确认）

### Status

[OK] **Completed**

### Next Steps

- GUI 手动验证：对话页/issue RunBlock 的自动折叠与展开动画缺失是否可接受
- 可选：折叠/展开加过渡动画；轮结束时外层滚动器是否需要 re-stick（ConversationView 的 nodeKey 未含 live 位）


## Session 8: 输入框斜杠命令：识别 / 列出 / 补全 pi command（内置 + daemon 采集）
<!-- nonllis:session 8 -->

**Date**: 2026-12-13
**Task**: 输入框斜杠命令：识别 / 列出 / 补全 pi command（内置 + daemon 采集）
**Branch**: `main`

### Summary

对话页与 issue 页输入框行首 `/` 弹出命令菜单（↑↓ / Tab / Enter 补全、Esc 关闭），目录 = 内置 `/note` ∪ daemon 用与真跑任务相同 argv 起短命 pi 探测 `get_commands` 得到的 templates / skills / 扩展命令；server 落 `runtime_commands` 表缓存并广播 `ui:commands`，desktop REST 首屏 + 帧合并。pi 的 RPC `prompt` 本身会展开 `/template`，执行侧零改动。

### Decisions

- D1 完整版（desktop 补全 + daemon 采集 + server 缓存/广播）；仅行首 `/` 触发，行中 `/` 是普通文本
- 目录必须由 daemon 探测：prompt 模板 / skills / 扩展命令只存在于 runtime 机器，`agent.skills` 存的是 runtime 绝对路径，desktop 推不出名字。否决「desktop 读本地文件」（远程模式失效）与「任务跑过一轮才上报」（新对话首条消息就用不了）
- 探测 argv 走 `buildPiArgs`（非 `pi_models.go` 的硬编码），否则列表会少 skills / 扩展命令；只去掉不影响目录的 session / prompt 文件 / model / thinking
- `refresh` 返回 202 不等结果，目录只经 `ui:commands` 回来；daemon 侧串行探测 + 同键合并，不并发起 pi
- Enter 截获用 `textareaProps.onKeyDownCapture` 的 `preventDefault + stopPropagation`（capture 先于 kit 的 bubble `onKeyDown`，`@non/ui` 不改）；Esc 两个 prevent 都不做（Radix DismissableLayer 规则）。mutation 验证：只 `preventDefault` 不够，kit 照样 submit
- 扩展命令列出但 busy 时置灰（pi 的 steer 不接受扩展命令）；`/note` 内置优先于同名 pi 模板
- runtime 无 workspace 归属（W3），所以未绑定 / 离线 agent 的刷新只能广播全部在线 daemon——design 原文「本 workspace」是错误前提，已修正；代价是每台在线机器一个 1–3s 探测，5 分钟节流
- `internal/agent` 返回自有 `CommandInfo`、daemon 适配成 `protocol.CommandInfo`：规范「agent 零 repo import」包括 protocol，worker 按我给的违反禁令的签名实现，review 前已修正
- 不抬 `NONTICA_MIN_DAEMON_VERSION`：渐进增强，旧 daemon 表现为 15s 后回落缓存 / 内置命令

### Git Commits

| Hash | Message |
|------|---------|
| `2ec976a` | feat(server): 缓存并广播 pi 命令目录（输入框斜杠命令，后端） |
| `ccfcb54` | feat(daemon): 用与真跑任务相同的 argv 探测 pi 命令目录 |
| `3105e13` | feat(desktop): 输入框行首 `/` 列出并补全 pi 命令 |
| `b21a87e` | docs(spec): 沉淀斜杠命令任务学到的四条契约 |
| `1656272` | chore(nonllis): 12-13-composer-slash-commands 任务产物（prd / design） |

### Testing

- [OK] go build ./... && go vet ./...（通过）
- [OK] golangci-lint run ./...：13 issues，与基线逐文件一致，新增 0
- [OK] DATABASE_URL=… go test -race -count=1 -p 1 ./...：全包 ok，`--- FAIL/SKIP` 0 行（DB 用例真跑）
- [OK] handler 6 个新 DB 用例 --- PASS：RoundTrip（含 NULL project 去重 count 断言）/ RejectsForeignRuntime / Validation / ListCommandsValidation / RefreshCommandsDispatches / NotifyCommandsFrameShape（真实 hub 解 wire 字节）
- [OK] 迁移 022 down → up 往返验证；make sqlc 无 diff
- [OK] pnpm -C desktop exec tsc --noEmit：0 error
- [OK] pnpm -C desktop test：72 files / 973 passed / 7 skipped；Errors 1 为 ConnectionPanel 既有 unhandled rejection
- [OK] pnpm -C desktop build：main/preload 产出 .cjs
- [OK] wiring：对话页「Enter 只补全不发送 → 再 Enter 才发送」、对话页无 /note、行中 / 不弹、Esc 焦点留在 textarea；issue 页「第一项 /note → Enter 不 createComment、value 变 `/note `、hint 出现 → 再 Enter 才发」
- [OK] reviewer 修复的 wiring：切 workspace 清模块级状态（注掉 clearCommandRequests 即红）

### Status

[OK] **Completed**

### Next Steps

- GUI 手工验收（无显示环境，未做）：真实 pi 跑一轮，`~/.pi/agent/prompts/review.md` 出现在菜单且来源标「用户」；仓库 `.pi/prompts` 标「项目」；agent skills 以 `/skill:<name>` 出现；补全后发送，daemon 日志可见模板展开
- 停掉 daemon 后菜单显示上次缓存 +「上次读取 n 分钟前」；点「刷新命令」daemon 恢复后 15s 内刷新
- 旧 daemon + 新 server：选中对话 15s 内 loading 回落，无 error 日志
- 可选后续：参数补全（pi `getArgumentCompletions`）、模板 `argument-hint` 展示、更多内置命令（/new、/archive）
- 可选后续：@non/ui 的 `ChatComposer.onKeyDown` 在 spread 之后赋值，消费方无法经 `textareaProps.onKeyDown` 扩展，只有 capture 可用——可考虑在 kit 侧开放


## Session 9: 对话页输入支持附件（图片多模态 + 文件）
<!-- nonllis:session 9 -->

**Date**: 2026-12-13
**Task**: 12-13-conversation-attachments
**Branch**: `main`

### Summary

对话页输入框可附带图片（经 pi RPC prompt 帧的 images 走 vision）与文件（落盘 <cwd>/.nontica/context/<task-id>/ 给 agent 读）；唯一契约改动 TaskContextFile.Kind，零迁移；两级落盘修复了连续两条带附件消息互相清除的问题；@non/ui 升 0.10.0 提供附件插槽与粘贴/拖放回调。

### Decisions

- D1 真多模态而非 context_files 降级：pi RPC prompt 帧原生支持 images
- D7 图片落盘不存库：与文件共用一套存储/校验/回显，零迁移
- D8 显式 kind 字段分类图片，魔数只做校验不做分类
- D12 任务级 context_files 落到 <cwd>/.nontica/context/<task-id>/ 且不删其他任务子目录——此前 RemoveAll 整个目录，第二条带附件的消息会清掉第一条的图片
- D9/D10 附件元数据挂 task、历史缩略图经 desktop IPC 读；实现时发现对话 turn 不在 WS 快照里，历史气泡改从 replay DTO 取
- D3 改 @non/ui 上游（0.10.0：attachments/onPaste/onDrop/accessoryWidth）而非 nontica 侧 wrap
- writePromptFiles 挪到 StartTask 之后以拿到 dropped；stale-claim 不碰目录的保证不变
- piUserMessageText 只在内容为空时兜底 [图片]——落库用户行必须与 task.prompt 一致，否则合成轮与转录轮渲染不一致

### Git Commits

| Hash | Message |
|------|---------|
| `809e937f8acb74fa7962773fc39d5c7043ce9ebd` | feat(conversations): 输入框支持附件——图片走 pi vision、文件落盘给 agent（12-13-conversation-attachments） |

### Testing

- [OK] Go：handler N/N+1 边界（5 MiB、8 张、32 MiB 两侧）、魔数不匹配、图片不占文件预算、replay 不含 content_base64；daemon 两级落盘真断言（兄弟子目录存活）、签名+垃圾 PNG 经 DecodeConfig 降级、尺寸上限；pi 帧按字符串断言无 images 键（逐字节）
- [OK] TS：4 轮 mutation 验证（supportsImage 硬编码 true / catch 里 clear / 去掉 isAbsolute(cwd) / 去掉 .catch(()=>null)）全红；ConversationView 真入口 wiring 8 条（粘贴/拖放/📎/失败保留/模型不支持降级/运行中轮从 store 取附件）
- [OK] 闸门：go build/vet/golangci-lint --new-from-rev 0 issue；DB 测试 11 包 ok、handler SKIP=0；tsc 0；vitest 1019 通过；build 产出 .cjs

### Status

[OK] **Completed**

### Next Steps

- AC12 手动验收：pnpm -C desktop dev 走一遍 AC1–AC7（粘贴截图/拖图/📎菜单/历史缩略图/放大），本机无显示环境未做
- golangci-lint 13 个既有 issue（shadow 等，本机 v2.15.0 比上次绿灯版本更严）作为独立技术债
- issue 评论 / steer 帧发图另开任务；IssueDetail 与 RunBlock 的 MessageStream 无附件通道
- kit FloatingMenu 是 menuitemradio 风格被用作动作菜单，语义不精确；WorkspaceSwitcher 也在用，改公共契约需评估


## Session 10: 回到底部一次点击即到底（去掉平滑滚动）
<!-- nonllis:session 10 -->

**Date**: 2026-12-15
**Task**: 12-15-fix-jump-to-bottom
**Branch**: `main`

### Summary

对话页 / issue 时间线「回到底部」要点两三次的根因是 kit useStickToBottom 的 smooth stick()：动画帧的 scroll 事件把 stuck 翻回 false、目标高度在流式中过期。改为先瞬时写 scrollTop = scrollHeight 再调 stick() 置 ref；两页四处调用统一走新 helper jumpScrollToBottom；不动 kit。

### Decisions

- 方案 A（用户拍板）：消费侧改瞬时到底，不保留平滑动画，不动 kit / @non/ui pin
- jumpScrollToBottom 必须同时写 scrollTop 和调 stick()：前者保证一次到底且无动画帧，后者置私有 stuckRef（容器已在底时 scroll 事件不派发，ref 会留在 false）
- helper 放 features/tasks/scroll-to-bottom.ts：该目录已是 issues / conversations 共享的 run 展示层，两页已从此 import relative-time / task-status
- start 时 commits 填了 2 是填错（commit_plan 不含收尾提交），archive 用 confirmCommits 接受实际 1 笔

### Git Commits

| Hash | Message |
|------|---------|
| `f4446a4` | feat(desktop): 回到底部一次点击即到底——瞬时写 scrollTop 并恢复跟随（12-15-fix-jump-to-bottom） |

### Testing

- [OK] tsc --noEmit：0 错误
- [OK] vitest 全量：77 文件 1019 通过 / 7 skipped（gated）；1 unhandled 为 spec 登记的既有 ConnectionPanel 问题
- [OK] ConversationView.test / IssueDetail.test 回到底部用例：scrollTop 桩改可写，断言 scrollTop === scrollHeight + 点击后结构变化再贴底（按 scrollTo 调用数对比）
- [OK] 变异验证：撤回 scrollTop 写入 → 2 用例红；去掉 stick() → 2 用例红
- [OK] 未派 reviewer：五条阈值均不命中（单层、无不变量、无新接口、diff 85 行、有新测试），主模型逐行复核 diff

### Status

[OK] **Completed**

### Next Steps

- 真实浏览器（Electron dev）里手动验一次：流式输出中从滚远状态点回到底部，按钮一次消失不回闪——jsdom 无真实滚动，单测只能验 scrollTop 写入与 ref 恢复
- spec 已列的后续项：抽取共用「回到底部」按钮组件（两页重复）


## Session 11: 切换会话首屏自动瞬时滚动到底部
<!-- nonllis:session 11 -->

**Date**: 2026-12-16
**Task**: 12-16-switch-conversation-scroll-bottom
**Branch**: `main`

### Summary

切换会话（ConversationView keyed remount）首屏 replay 落地时，在 layout effect 里复用 jumpScrollToBottom 瞬时写 scrollTop 并 setStuck(true) 恢复跟随，避免 hook 自动 re-stick 的 smooth 滚动在长对话中被中途 scroll 事件把 stuck 判回 false / 目标高度过期；补回归用例（先模拟中途帧，再断言瞬时贴底、按钮收回、后续结构变化继续跟随）并更新 spec。

### Decisions

- 不改 @non/ui 的 useStickToBottom（跨仓、也不改 issue 页）：在 ConversationView 首屏 replay 落地处调用现有 jumpScrollToBottom 补瞬时贴底并恢复 stuck
- 只在 replay 首次落地贴底一次（ref 守卫，后续 refetch 不重复）；live 更新仍沿用 hook 的结构性 re-stick
- 逐行复核 diff：仅 useLayoutEffect 首次贴底 + setStuck(true)，无多余改动；回归用例先注入 stuckRef=false 的中间帧，删掉贴底或删掉 stick() 均会变红

### Git Commits

| Hash | Message |
|------|---------|
| `ffef86a` | fix(conversations): 切换会话首屏瞬时贴底——replay 落地即滚动到底部（12-16-switch-conversation-scroll-bottom） |

### Testing

- [OK] pnpm -C desktop exec vitest run src/renderer/src/features/conversations/ConversationView.test.tsx → 36 passed；变异验证（禁用首屏贴底）→ 新用例失败
- [OK] pnpm -C desktop exec tsc --noEmit → 0 errors
- [OK] pnpm -C desktop test → 1020 passed / 7 skipped，仅既有 ConnectionPanel 未处理 rejection（非回归）
- [OK] pnpm -C desktop build → out/main/index.cjs + out/preload/index.cjs 生成

### Status

[OK] **Completed**

### Next Steps

- 如需真机确认，可在 Electron dev 中长对话间切换观察首屏瞬时到底且无「回到底部」闪出


## Session 12: 移除 Agent 独立 MCP 配置并固定继承 Pi MCP 和扩展
<!-- nonllis:session 12 -->

**Date**: 2026-12-17
**Task**: 12-17-agent-inheritance
**Branch**: `main`

### Summary

桌面和 CLI 移除四项配置，服务端统一对所有 Agent 开启 Pi MCP 与扩展继承，保留旧服务器列表但停止下发。

### Decisions

- HTTP、WS、任务领取和斜杠命令刷新共用有效配置，忽略旧请求字段。新 Agent 和 Nino 写入固定值，不回填或执行历史命令。保留低层对旧服务端的兼容。
- 独立评审通过，未发现新增缺陷。规范与 README 随工作提交更新。
- dispatch: worker=3(CLI ~1.5m, desktop ~4m, server ~6.5m) reviewer=1(~2m)
- 线程分工：调研 01a28400-c77d-7de1-9273-6797319da78d，CLI 01a28403-15d1-7301-a10a-a8cd73253e7d，桌面 01a28403-1627-7500-9747-3ba735152e49，服务端 01a28403-15ff-7053-b809-a55f043343f5，评审 01a28409-62a5-7282-b974-04f81729668b。

### Git Commits

| Hash | Message |
|------|---------|
| `81e516e` | feat(agents): 移除独立 MCP 配置并统一继承 Pi MCP 和扩展 |

### Testing

- [OK] go build ./...、go vet ./...、CLI Darwin/Windows vet 通过。golangci-lint 增量 0，全量 13 项与 9150b67 的输出完全相同。
- [OK] 隔离 PG17 下 go test -race -count=1 -p 1 -v ./... 354 项顶层通过，真实 Pi 集成跳过。旧数据与新建/Nino DB 断言通过。
- [OK] 临时 server、daemon 和模拟 Pi 验证任务与命令刷新无禁用参数及旧列表注入。真实 WS 快照与 ui:agent 推送符合固定策略。
- [OK] 桌面 tsc 与 build 通过，定向 117 项通过。全量 1008 通过、7 跳过，退出 1，ConnectionPanel.test.tsx:283 的未处理拒绝在 9150b67 复现。未做人工 GUI 操作。

### Status

[OK] **Completed**


## Session 13: Codex 1/7 · 多运行时注册、模型隔离与任务调度
<!-- nonllis:session 13 -->

**Date**: 2026-12-17
**Task**: 12-17-codex-01-routing
**Branch**: `main`

### Summary

完成 P1 多引擎路由，以模拟 Codex 后端验证注册、目录确认、共享槽位和混合版本兼容性。

### Decisions

- 旧配置和缺省协议沿用 Pi。Codex 注册与领取均需 codex-app-server-v1，自动任务在 P7 之前跳过，生产适配器留给 P2。
- 迁移 023 固定任务引擎和 Codex 有效模型，重试继承。模型目录未确认时暂停 Codex 领取，启动前再次校验，失配沿用 runtime_recovery 重试预算。
- dispatch: worker=4(~2–9m/人，另有原线程修复) reviewer=2(~2m/人，含复审)。Gibbs 负责数据库，Noether 负责 Agent 与自动调度，Nietzsche 负责配置与命令，Anscombe 负责模型探测。Hypatia 和 Harvey 独立只读复审均 PASS。

### Git Commits

| Hash | Message |
|------|---------|
| `fa58ccf25fe76bcad40a8609f6c976cc3dcbed6e` | feat(runtime): 按引擎隔离注册、模型上报与任务调度 |

### Testing

- [OK] 1.1–1.3 独立 PostgreSQL 17 实测 022 存量行回填 Pi、纯 Pi 回滚、Codex 历史任务/Agent/runtime 分别拒绝降级。make sqlc 重跑校验生成文件无漂移。handler、service 竞态测试均实际执行。
- [OK] 1.4–1.5 模拟单引擎及共存、503 与目录失效、重注册、轮转、旧端拒领。WS 动态重订阅复测 20 轮。基线 3d5590b 与新 server/daemon 二进制双向混跑，模拟 Pi 任务均完成，旧端未领高优先级 Codex。
- [OK] go build ./...、go vet ./...、git diff --check 通过。go test -race -count=1 -v ./... 共 399 个顶层 PASS，仅可选 TestPiExecuteIntegration 跳过。golangci-lint 增量 0，全仓 13 条与基线逐字一致。
- [OK] 归档后已核对父子关系和 58 处本地文档链接。

### Status

[OK] **Completed**

### Next Steps

- P2 计划接入真实 Codex App Server，验证单次执行、权限与进程清理。尚未启动。


## Session 14: Codex 2/7 · App Server 单次执行与权限控制
<!-- nonllis:session 14 -->

**Date**: 2026-12-17
**Task**: 12-17-codex-02-app-server
**Branch**: `main`

### Summary

Codex daemon 通过独立 stdio App Server 运行人工独立任务，按来源设置权限，按轮次确认插话、取消与终态，并保留 Pi 的执行和调度兼容性。

### Decisions

- 每个 Run 独立进程组，按账号和模型目录心跳确认可用性。人工 api/cli 用 never 与 danger-full-access，auto 仅验证 workspace-write 且网络关闭，调度继续禁用。
- 独立任务使用临时线程。Codex 插话领取后保持 pending，匹配目标轮次和已消费事件才确认，ACK 有界重试，终态拒绝余下未确认记录。追加式转录保留历史增量，修订内容以完整项作为最终结果。
- dispatch: worker=5(~23m) reviewer=2(~7m)
- Hilbert 负责 RPC，Archimedes 负责账号与模型，Singer 负责输入权限，Cicero 负责事件，Peirce 负责调度与插话持久化。主会话接管两个仍在修订的 RPC 与事件分片，完成整合与复验。
- 两组独立只读初审均要求修复。Herschel 对错误长度与分类、文本补偿、超时、用量和工具映射复审 PASS。Popper 对慢速上报终态、ACK 重试与探针清理复审 PASS。

### Git Commits

| Hash | Message |
|------|---------|
| `b4326bd7d15493acbc9139b3a374d6e9dfc976c1` | feat(runtime): 接入 Codex App Server 独立任务与权限控制 |

### Testing

- [OK] make sqlc 生成无漂移，go build ./...、go vet ./...、git diff --check 通过。golangci-lint run --new-from-rev=HEAD ./... 为零，全仓 13 项既有告警与 P2 前基线逐字一致。
- [OK] 早期混用测试数据时 AgentCap 测试多领取一条任务。在全新 PostgreSQL 17 隔离库迁移至 023，NONTICA_CODEX_INTEGRATION=1 go test -race -count=1 -v ./... 共 465 项 PASS，所有 DB 用例实际执行，仅 TestPiExecuteIntegration 跳过。已清理本次两套临时库。
- [OK] Codex CLI 0.178.0 + 独立 HOME + 本地模拟 Responses，真实 daemon、server 和 PostgreSQL 验证双任务并发，一条取消，另一条插话 delivered 并完成。未使用真实凭据和付费模型。Unix 进程组与阻塞写清理实测，Windows 未实测。
- [OK] 归档后验证父子关系与 58 处本地链接。

### Status

[OK] **Completed**

### Next Steps

- P3 会话恢复、Nino 切换与历史兼容，保持规划状态。


## Session 15: Codex 3/7 · 会话恢复、Nino 切换与历史兼容
<!-- nonllis:session 15 -->

**Date**: 2026-12-17
**Task**: 12-17-codex-03-sessions
**Branch**: `main`

### Summary

完成迁移 024、Nino 分引擎设置、会话和任务快照、原机恢复、丢失诊断与保留历史的手动重开。父任务已完成 P1–P3。

### Decisions

- dispatch: worker=4(~30m) reviewer=2(~14m)
- Ptolemy 负责 App Server 持久线程，Feynman 负责 daemon 路由与检查点重放，Dalton 负责 Nino 切换，Kierkegaard 负责原机调度回归。主会话负责存储、协议、服务端、集成与验收。Halley 和 Darwin 分别独立复审服务端与执行端，均 PASS。
- 按 conversation 或 Issue × Agent 固定引擎、兼容配置和代际。首次领取绑定原机。无历史执行证据的旧记录不推断原机。原机离线排队，丢失须显式重开。
- 提交意图必须先获当前有效 claim 的确认，已提交不自动重发。最终确认或丢失报告失败时由终态 outbox 补报。终态入队前崩溃仍依赖下一轮核对历史。
- 评审修复了失效许可、反向锁顺序、丢失后评论合并、排队模型覆盖、异常历史误判、图片校验顺序和取消清理时限。领取遇忙 Issue 时回滚尚未提交的批次，等待下次轮询。

### Git Commits

| Hash | Message |
|------|---------|
| `0e00893` | feat(runtime): 支持 Codex 持久会话恢复与 Nino 引擎切换 |

### Testing

- [OK] 全新隔离 PostgreSQL 17 库迁移到 024，旧数据升级、回退、重放和无原机证据测试通过。服务端组 184 PASS 无跳过。跨包共享库会互抢未绑定任务，串行运行。并发领取、终态和取消交错单独重复 10 轮，首次上下文与评论锁顺序重复 5 轮通过。
- [OK] make sqlc 生成结果一致，go build ./...、go vet ./...、git diff --check 通过。增量 lint 0，全量 lint 与初始基线完全一致，仍有 13 项。
- [OK] NONTICA_CODEX_INTEGRATION=1 go test -race -p 1 -count=1 -v ./... 526 个顶层 PASS，仅未启用的 TestPiExecuteIntegration 跳过。测试 outbox 隔离调整后复跑 daemon 全包和空 HOME 下两项重放测试，均通过。
- [OK] 真实 Codex CLI 0.178.0、双 daemon 独立 HOME 和本机模拟 Responses 验证 Nino Pi → Codex → 运行中切回 Pi、原机离线和重启、取消后续接、历史移除、连续三次 503 后终态补报及手动新开。未使用真实凭据和付费模型。
- [OK] 检查八个任务的 58 处本地链接通过。

### Status

[OK] **Completed**

### Next Steps

- P4 规划已批准，等待用户推进 Pi 与 Codex 共用的 nontica MCP Server。客户端入口与闲时 Codex 调度分别留在 P5、P7。


## Session 16: Codex P4 · Pi 与 Codex 共用按 Run 授权的 MCP 服务
<!-- nonllis:session 16 -->

**Date**: 2026-12-17
**Task**: 12-17-codex-04-mcp
**Branch**: `main`

### Summary

两端通过 nontica mcp 共用 3 个工具和 11 个管理操作。服务端核验领取记录、会话和工作区，工具写入提交前复核授权，自动运行仅可查询。

### Decisions

- dispatch: worker=5(~32m) reviewer=3(~16m)，并行计时。Gauss 负责管理操作，Bohr 负责 Issue 和授权集成，Confucius 负责发现契约，Mill 负责 stdio 与 CLI，Jason 的 Codex 接入由主会话接手完成。Laplace、Nash、Sartre 分别复核服务端、Pi 和传输、Codex，补修后均 PASS。
- 使用本次任务专属服务名、回环监听与短期密钥，继承用户原生配置。Codex 在 thread/start 和 thread/resume 中要求服务成功启动并在提交输入前验证工具发现。保留旧 JS 作为测试样本。桌面与开发脚本停止向 daemon 配置写入人工凭据。
- 仅在人工与 daemon 凭据不同且非空时启用内置工具及 Codex 执行。升级前停旧工具、轮换人工令牌、核对历史队列。自动 Pi 只开放四个查询。删除须人工来源及 confirm=true。
- 提交时对源任务、运行时、会话加锁再核验，在相互委派时按 UUID 排序锁两个 Issue。处理跨消息密钥脱敏和真实阻塞 stdout 的 SIGTERM 退出。规范随工作提交。

### Git Commits

| Hash | Message |
|------|---------|
| `73820e87b5b91e38a6c81eccf266ad03318d252a` | feat(mcp): 让 Pi 和 Codex 共用按 Run 授权的 nontica 工具 |

### Testing

- [OK] 三个隔离 PostgreSQL 17 数据库迁移至 024 后验证并清理。NONTICA_CODEX_INTEGRATION=1 go test -race -p 1 -count=1 -v ./... 通过 594 个顶层用例，仅需真实模型的 TestPiExecuteIntegration 未启用。四组鉴权和并发用例重复 5 次共 20 次通过。
- [OK] 真实 Pi 1.10.0、Codex 0.178.0、server 与 daemon 配合独立 HOME 和回环模拟 Responses，两端都覆盖三个工具及全部操作、删除确认、来源与评论合并、项目外两工具、续聊、启用及禁用的原生同名服务。检查任务、消息、模型请求及日志无测试令牌。未调用付费模型。真实管道写满后 SIGTERM 测试三轮通过。
- [OK] make sqlc 幂等，go build ./...、go vet ./...、Darwin 和 Windows 的 CLI vet、bash -n scripts/dev.sh、git diff --check 通过。增量 lint 0，全量 13 项均为旧基线，已核对行号漂移。
- [OK] 桌面 typecheck、build 和 supervisor-logic 35 例通过。pnpm -C desktop test 1008 通过、7 跳过，已知 ConnectionPanel.test.tsx:283 未处理 rejection 导致退出 1，详见 frontend/index.md。
- [OK] 8 个任务的关联和 58 处本地链接已验证。

### Status

[OK] **Completed**

### Next Steps

- P5 规划已批准，等待推进桌面端、CLI 与 API 的运行时体验。辅助调用和 Codex 自动调度留给 P6 与 P7。


## Session 17: Codex 5/7 · 桌面端、CLI 与 API 的运行时体验
<!-- nonllis:session 17 -->

**Date**: 2026-12-18
**Task**: 12-17-codex-05-clients
**Branch**: `main`

### Summary

桌面、CLI 和 API 支持 Pi 与 Codex 配置、历史会话诊断、手动重开及断线回放。

### Decisions

- dispatch: worker=6(~54m) reviewer=11(~38m) 分片并行，复验复用原线程，时间按各组并行跨度估算。
- 实现分工为 Boyle（CLI）、Galileo（托管配置和 Issue）、Hegel（Agent）、Meitner（运行时能力）、Helmholtz（WS）、Dewey（共享会话和对话）。主线程负责服务端、SQL、桌面集成和验收。
- 独立复审覆盖 CLI 与配置（Carson）、后端与重开（Lorentz、Aristotle）、模型能力（Planck）、WS 与业务页面（Goodall）。
- 旧配置缺省 Pi，Nino 恢复目标引擎的配置，历史会话保留原引擎。人工 Codex 启用 YOLO，闲时自动调度保持关闭。
- 按同一执行机校验模型和推理档位。重开先锁定父实体再锁会话，以微秒时间戳清理上下文。轻量活跃轮快照结合 REST 历史和连续序号回放。

### Git Commits

| Hash | Message |
|------|---------|
| `1ba569c` | feat(runtime): 支持桌面和 CLI 配置与恢复 Codex 会话 |

### Testing

- [OK] 隔离 PostgreSQL 迁移至 024，NONTICA_CODEX_INTEGRATION=1 go test -race -count=1 -p 1 -v ./... 顶层 634 PASS，全量中跳过的 TestPiExecuteIntegration 通过 go test -race -c + 独立 Pi 进程和本地模拟模型单独跑通。评论与重开并发等 4 项各 10 轮通过。
- [OK] sqlc 重生成一致，go build、go vet、macOS / Windows CLI vet、增量 lint 及 diff 检查通过。全量 lint 的 13 条告警已和 HEAD 0ccda00 在相同配置下逐条比对，均为既有问题。
- [OK] 桌面 tsc、构建、1146 项 Vitest 和单独启用的 9 项 supervisor 集成测试通过。覆盖引擎筛选、切换工作区、归档与断线、图片、插话、取消及丢失会话复查。
- [OK] 真实 CLI、服务端、daemon、Codex App Server 与本地模拟 Responses 联调通过，含附件、插话请求、取消、断线回放及两类重开。未手动操作 Electron，未使用真实付费模型验证插话采纳。

### Status

[OK] **Completed**

### Next Steps

- P6 待继续推进 Codex 技能目录、会话标题和后续建议。


## Session 18: Codex 6/7 · Codex 技能目录、会话标题与后续建议
<!-- nonllis:session 18 -->

**Date**: 2026-12-18
**Task**: 12-17-codex-06-assist
**Branch**: `main`

### Summary

接通 Codex 原生技能选择、按引擎保存的标题模型与按实际轮次生成的无工具建议，保留 Pi 兼容性和失败兜底。

### Decisions

- dispatch: worker=5(~35m) reviewer=4(~32m) oracle=1，按并行首发到最终复验估算，复用原线程。实施分工按线程尾号为 6530025ab429 模型设置、4931e33aca4c 技能、82c8703437ef 隔离、b87ac7bb285f 辅助路由、1b4cac3baea9 桌面目录。48d6e6828a92 核查原生隔离可行性。
- 主线程负责存储、协议、调度、生命周期与跨层验证。辅助路由线程恢复后只回报计划，主线程接管实际模型和取消分支。桌面端收窄原线程到 WS 和 pending，主线程接管会话与 Issue 归属修复。
- 独立复核均 PASS。4c117b0a1de1 复核来源机锁定、异构覆盖、孤儿重试、历史目录和 025 降级保护，5d6b027eef5d 复核技能映射和超时进程回收，4fb5de2f7137 复核建议截止轮次、实际模型与迟到响应丢弃，8439e9855471 复核未绑定目录、手动刷新、跨代重开、忙态和延迟归属。修复前反例均经复验，未遗留未完成评审。
- App Server 只读线程仍有工具，已有线程采样会借用历史。辅助生成仅用短命 config/read 与显式无认证自定义 Responses 服务。个人登录或需密钥时跳过生成。标题走独立工具模型，建议走本轮实际模型。未开启闲时调度。

### Git Commits

| Hash | Message |
|------|---------|
| `4edbe15` | feat(codex): 支持原生技能、会话标题与后续建议 |

### Testing

- [OK] 独立 PostgreSQL 执行 025 升降级与有值拒绝降级。make sqlc 幂等，go build ./...、go vet ./... 与 darwin/windows CLI vet 通过。增量 golangci-lint 为 0，全量与 50f735a 原始目录逐条一致，12 govet、1 staticcheck。
- [OK] NONTICA_CODEX_INTEGRATION=1 go test -race -count=1 -p 1 -v ./... 669 顶层通过，唯一跳过的 TestPiExecuteIntegration 在临时 HOME 配合真实 Pi 和本地 Responses 服务单独通过。探测超时和进程组清理用例连续 3 次通过。
- [OK] 临时 HOME 和 CODEX_HOME 下真实 Codex 0.178.0、server、daemon、WebSocket 和本地模拟服务验证项目与无项目首次探测、原生技能正文、主请求 10 工具及辅助 0 工具无认证、改名与关闭建议、延迟标题不越轮、无指定模型继承实际模型、模拟密钥只发主请求。
- [OK] pnpm -C desktop exec tsc --noEmit、test 1192 PASS，门控 supervisor.integration 9 项另跑全部通过，build 生成 main/preload .cjs。未手动操作 Electron，未使用个人登录、真实付费模型或生产库。真实 reroute 以事件和 daemon 测试覆盖。
- [OK] git diff --cached --check 通过，父子 8 个任务 58 个本地链接已核验。

### Status

[OK] **Completed**

### Next Steps

- P7 闲时自动推进、混合运行回归与发布验收待启动。


## Session 19: Codex 7/7 · 闲时自动推进、混合运行回归与发布验收
<!-- nonllis:session 19 -->

**Date**: 2026-12-18
**Task**: 12-17-codex-07-autorun
**Branch**: `main`

### Summary

开放受工作区预算和沙箱约束的 Codex 闲时推进与同策略委派，完成混合运行、原机恢复和 Pi 回退验收。

### Decisions

- dispatch: worker=5(~62m) reviewer=5(~34m)，按并行线程累计估算，含同线程复验。d53f7c6af959 客户端约 2m，69b53932ec64 执行器约 24m，484aff28f18c 恢复约 13m，7a0b2ff9ef2c 上下文约 10m，a7460c97b143 冒烟探索约 13m。
- 主线程负责跨层实现、集成和验收。执行器初版未通过全部负例，主线程收敛配置校验并补真实 CLI 三轮恢复。早期探索未能确认回环隔离，不能排除个人网关请求，已停止且未计入验收。最终仅采信隔离回环记录。
- 761b58add133 复核预算、自动停止、混合能力首次归属和技能重试互阻，91cbee79f29a 复核委派作者、拒绝写入与时间线。15ee075b9533 复核权限缺失时在提交前拒绝，f12c7aecae53 复核落盘链接、原子替换与附件读回，efbcc27bf933 复核验收说明、构建与全量 lint。各项修复和复验后均 PASS。
- 同项目同默认 Agent 的已授权目标才可接收受限委派。失败或取消且无重试子任务时撤销该 Issue 的自动推进，需人工重新启用。

### Git Commits

| Hash | Message |
|------|---------|
| `63f4187` | feat(codex): 开放受限闲时推进与同策略委派 |

### Testing

- [OK] 独立 PostgreSQL 升级至 026，验证活动时拒绝降级及排空后降级再升级。sqlc 生成一致，go build、go vet、darwin 和 windows CLI vet 通过。清理既有变量遮蔽和等价断言后全量 golangci-lint 0。
- [OK] NONTICA_CODEX_INTEGRATION=1 go test -race -p 1 -count=1 -v ./... 通过 13 包 692 个顶层用例，数据库用例零跳过。另在隔离回环服务上通过唯一跳过的 TestPiExecuteIntegration。
- [OK] Codex CLI 0.178.0、Pi 1.10.0，纯 Codex、双引擎、原机离线与重启、人工→自动→人工同线程、受限工具、Pi 回退通过。使用同机临时身份和本地模拟模型，未测试跨物理机或生产模型。
- [OK] 桌面 tsc、1193 项常规测试、9 项 supervisor 集成、build-desktop 和 pnpm build 通过。未人工操作 Electron。

### Status

[OK] **Completed**

### Next Steps

- 汇总七阶段交付和父任务归档。


## Session 20: Codex 运行时与 Pi 共存 · 七阶段验收
<!-- nonllis:session 20 -->

**Date**: 2026-12-18
**Task**: 12-17-codex-runtime
**Branch**: `main`

### Summary

核对七个子任务共 41 个实施分片，汇总交付证据、执行权限与发布边界。

### Decisions

- dispatch: worker=0 reviewer=1(~1m)，父任务仅汇总。c4f624e7539f 独立只读核验分片、提交、归档链接与权限边界 PASS。
- 各子任务实现、校验和规范已在 Session 13–19 记录。工作提交依次为 fa58ccf、b4326bd、0e00893、73820e8、1ba569c、4edbe15、63f4187。
- 人工 Codex 采用 YOLO，自动轮次以工作区可写沙箱执行。同策略委派保留自动来源及预算。发布前需迁移至 026，按 README 升级并显式启用。

### Git Commits

| Hash | Message |
|------|---------|
| `5d0e47b` | docs(codex): 汇总七阶段运行时验收与归档索引 |

### Testing

- [OK] 检查七个归档子任务状态、父子关系、计划、git 历史、会话记录和 59 条本地文档链接，git diff --check 通过。
- [OK] 沿用 P7 发布验收结果。Go 全量 lint 0、竞态 13 包 692 项及独立 Pi 实机通过。桌面 1193 + 9 项及构建通过。模型采用本地模拟服务，未操作生产环境。

### Status

[OK] **Completed**

### Next Steps

- 如需上线按 README 的迁移、凭据、闲时推进与回退手册执行。
