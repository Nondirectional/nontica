# Issue 输入区：发送按钮嵌入输入框，初始 2 行、最高 5 行

## Goal

issue 详情页（以及共用同一组件的对话页）的发言输入区改为「按钮在框内、输入框够高」的形态：
发送/停止按钮嵌在输入框内部右下角，输入框初始 2 行高、随内容自适应增高到 5 行后内部滚动。
用户价值：多行输入时不必在一行高的小框里滚动，发送按钮不再像现在这样是一个与输入框争抢横向
空间的独立大按钮。

## Background（已确认事实）

- 现状截图：输入框一行高、发送按钮在框外右侧（`@non/ui` v0.7.1 `ChatComposer`）。
- 发送按钮在框外是 kit 层写死的布局，不是 nontica 的样式问题：
  `@non/ui/src/components/ui/ChatComposer.tsx:77-99` 用 `flex items-start gap-2` 把
  `Textarea` 与 `Button` 并排；`Textarea` 为 `resize-none`、`rows={1}`，没有任何自动增高逻辑
  （llms.txt 明确写「不做自动增高」）。
- nontica 的 `ChatComposer` 消费方共两处：`desktop/src/renderer/src/features/issues/IssueDetail.tsx:396`
  （带自己的工具条 `issue-composer-toolbar`）、`desktop/src/renderer/src/features/conversations/ConversationView.tsx:376`。
- 另一个消费方 zhiyu（`/Users/non/Projects/zhiyu`，`file:../non-ui-kit` 直连本地 kit）在
  `src/renderer/src/pages/chat/MessageInput.tsx:83` 使用 `ChatComposer`，带 `hint` 行与 `textareaProps`。
- kit 源码在本机 `/Users/non/Projects/non-ui-kit`（master 干净，v0.7.1 = `d062ea9`，已推远端）。
  发版流程（kit README「升级」节）：改包 → 更新 CHANGELOG → 打 tag → 消费方改 pin。
  nontica 以 commit pin 消费：`desktop/package.json:19`
  `"@non/ui": "github:Nondirectional/non-ui-kit#d062ea9f3903b382cde7e01ce65de355925c031c"`。
- Electron 45（Chromium ≈ 142），支持 `field-sizing: content`（Chrome 123+）。jsdom 不实现布局，
  自动增高无法在单测里量高度，只能断言结构 / 类名 / props 透传。

## Requirements

- R1 按钮嵌入框内：发送 / 停止按钮渲染在输入框容器内部右下角，输入框占满整行宽度；
  输入文字不与按钮重叠（textarea 预留右 / 下内边距）。
- R1a 按钮形态为图标按钮（用户拍板 Q1 = A）：圆形 accent 底、↑ 箭头 = 发送、■ = 停止，无可见文字；
  无障碍名称仍为 `labels.send` / `labels.stop`（默认「发送」/「停止」），读屏与
  `getByRole('button', { name })` 查询不受影响。
- R2 行数：初始 2 行高；内容超过 2 行时自动增高，最高 5 行；超过 5 行后内部滚动。
  通过新增 `minRows` / `maxRows` props 配置，默认 2 / 5。
- R3 行为不变：Enter 提交 trim 后文本、Shift+Enter 换行、IME 合成中不提交、空白串不触发、
  busy 时「停止」替代「发送」且不拦截 Enter、disabled 时 Enter 不触发——全部保持 v0.7.1 语义。
- R4 两个消费页面同步生效：issue 详情页与对话页都用新形态（kit 默认值即新形态）。
- R5 kit 发版：non-ui-kit 升 minor（布局变化 + 新 props），更新 CHANGELOG / README / llms.txt，
  打 tag；nontica 升级 pin 到新 commit。
- R6 其他消费方兼容：zhiyu 现有调用（无新 props）在新版 kit 下不报类型错误、不丢功能。

## Acceptance Criteria

- [x] AC1（R1）kit：`ChatComposer` 渲染后，发送按钮与 textarea 是同一个 `relative` 容器的
      子节点，按钮带绝对定位类（`absolute bottom-* right-*`）；textarea 不再带 `flex-1`。
- [x] AC1a（R1a）kit：发送按钮是 icon-only（内部 svg `aria-hidden`，无文字节点），可见文案
      不再出现，但 `getByRole('button', { name: '发送' })` / `'停止'` 仍能查到（aria-label）。
- [x] AC2（R1/R2）kit：textarea 带自适应高度所需的类（`field-sizing-content` 或等价实现），
      并带 2 行 / 5 行对应的 min / max 高度类；`rows` 属性为 2。
- [x] AC3（R2）kit：新增 `minRows` / `maxRows` props，默认 2 / 5，透传正确（类名随 props 变化）。
- [x] AC4（R3）kit：现有 `ChatComposer.test.tsx` 中关于 Enter / Shift+Enter / IME / 空白 /
      busy / disabled / labels / textareaProps 的用例全部通过（只调整布局类断言）。
- [x] AC5（R4）nontica：`IssueDetail.test.tsx` 与 `ConversationView.test.tsx` 中通过
      `getByRole('button', { name: '发送' })` / `'停止'` 的用例全部通过，无需改查询方式。
- [x] AC6（R5）nontica：`desktop/package.json` 的 `@non/ui` pin 指向新 commit，`pnpm install`
      后 `node_modules/@non/ui/package.json` version 为新版本号。
- [x] AC7（R5）nontica：`pnpm typecheck` 与 `pnpm test` 通过。
- [x] AC8 视觉：Electron 里打开 issue 详情页，输入框初始约 2 行高，发送按钮在框内右下角，
      连续输入到第 6 行时框不再长高、内部滚动。

## Out of Scope

- 工具条（Agent 选择 / 仅记录 / 提示文案）本身的位置与内容——保持 `IssueDetail.tsx:405-441` 现状。
- 消息流 / 时间线布局。
- zhiyu 的 UI 调整（只保证兼容，不改它的调用）。

