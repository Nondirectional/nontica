# issue 行级自动推进改为右键菜单 + 条件 icon

## Goal

将 issue 列表行级 AutoRunToggle Switch 改为：1) 行尾条件 icon 指示 auto_run 状态；2) 右键 ContextMenu 提供开关操作入口。减少视觉噪音，保留状态可识别性。

## Requirements

### R1: 移除常驻 Switch

- 删除 `IssuesPage.tsx` 中 `<AutoRunToggle>` 组件的行尾渲染
- 行布局不再为 Switch 预留固定宽度

### R2: 条件 icon 状态指示

- `issue.auto_run === true` 时，在行尾（原 Switch 位置）显示一个循环箭头 icon
- icon 带慢速旋转动画（3-4s/圈匀速），传达"正在自动运转"语义
- 动画遵循 `motion-reduce:animate-none`（系统减弱动效偏好下静止不转）
- 动画 keyframes 在 `index.css` 的 `@theme` 中定义（`--animate-nontica-spin-slow`），与现有 `nontica-fade-up` 同模式
- SVG path 在组件内 inline 定义（参照 `@non/ui/src/icons.tsx` 的 icon 模式：stroke 1.4、currentColor、16x16 viewBox），尺寸 12-14px
- `auto_run === false` 时不渲染任何元素，行尾干净
- hover 该 icon 时 tooltip 显示 "自动推进已开启"（使用 `@non/ui` Tooltip 组件）
- icon 颜色用 `text-accent`（或 `text-fg-muted`），与同行 run status dot 视觉权重一致，不抢焦点

### R3: 右键 ContextMenu

- 右键 issue 行弹出 ContextMenu（使用 `@radix-ui/react-context-menu`）
- 菜单项："开启自动推进" / "关闭自动推进"（根据当前 `issue.auto_run` 切换文案）
- 点击后 PATCH `{ auto_run: true/false }`，成功后 toast，失败后 toast 错误
- 菜单可扩展：未来可追加其他行操作（不在本期）

### R4: 状态同步

- 开关操作依赖 `ui:issue` realtime frame 更新 store（与现有行为一致，无 optimistic write）
- icon 在 store 更新后自动响应

## Constraints

- 不改动后端 API，沿用现有 `PATCH /api/issues/:id { auto_run }`
- 需新增依赖 `@radix-ui/react-context-menu`（当前未安装；`@radix-ui/react-dropdown-menu` 已在 `@non/ui` 依赖中但 `@non/ui` 未导出 ContextMenu 组件）
- Tooltip 直接使用 `@non/ui` 导出的 `Tooltip` 组件（label + children 模式）
- 现有测试 `IssuesPage.test.tsx` 中 auto_run 相关用例需同步更新
- 样式遵循现有 design token（tailwind class），不引入新 CSS

## Acceptance Criteria

- [ ] issue 列表行尾不再有常驻 Switch 组件
- [ ] `auto_run=true` 的 issue 行尾显示状态 icon，hover 有 tooltip
- [ ] `auto_run=false` 的 issue 行尾无额外元素
- [ ] 右键 issue 行弹出菜单，包含开启/关闭自动推进选项
- [ ] 菜单操作成功后 toast 提示，状态 icon 随之更新
- [ ] 现有测试通过（更新后）
- [ ] 无 TypeScript 编译错误

## Out of Scope

- tab 栏旁 "自动" filter chip（可作为后续增强）
- ContextMenu 中其他操作项（复制、归档等）
- 批量切换自动推进