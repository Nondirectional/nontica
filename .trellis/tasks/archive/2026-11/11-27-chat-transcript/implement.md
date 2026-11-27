# 实施计划：任务详情消息流 → 按回合归并的 Agent 对话视图

对应 `prd.md`（R1–R5 / AC1–AC6）与 `design.md`（§3 Go、§4–5 归并与渲染、§6 升级、§7 ChatComposer）。

## 前置

- [x] `git status` 干净；`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿（基线 205 passed / 7 skipped）；`go test ./internal/agent/...` 绿。记录基线数字，后面对比。

## M1 升级 `@non/ui` 到 v0.6.0（R1）

- [x] 1.1 `desktop/package.json`：`@non/ui` 改为 `github:Nondirectional/non-ui-kit#29270c516c8504caa267f1dc22b792e482732395`（v0.6.0 的 **commit** hash；`git rev-parse v0.6.0` 给的是 tag 对象 `69fd6362…`，不要用）。
- [x] 1.2 `pnpm -C desktop install`，确认 `desktop/node_modules/@non/ui/package.json` 的 `version` 为 `0.6.0`，`src/chat/streamReducer.ts` 存在。
- [x] 1.3 `desktop/electron.vite.config.ts` renderer：`resolve.dedupe: ['react', 'react-dom']`；`optimizeDeps.include` 追加 `'react-markdown'`, `'remark-gfm'`, `'rehype-highlight'`。
- [x] 1.4 `desktop/src/renderer/src/index.css`：`@import '@non/ui/tokens.css';` 之后加 `@import '@non/ui/markdown.css';`。
- [x] 1.5 `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿（数量不变）。
- [x] 1.6 `pnpm -C desktop dev` 启动，DevTools Console 无 `React is not defined` / 双 React hook 报错；历史任务详情里的表格 / 引用样式正常；**浅色主题**下 shiki 代码块底色与升级前一致（不是 `#0d1117` 深色）。若 fallback `<pre>` 被覆盖，按 design §6.3 在 `index.css` 加作用域覆盖后复验。

验证：
```bash
pnpm -C desktop install
grep '"version"' desktop/node_modules/@non/ui/package.json
ls desktop/node_modules/@non/ui/src/chat/streamReducer.ts
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
```

回滚点：1.1–1.4 单独一个 commit `build(desktop): @non/ui 升级到 v0.6.0`，可独立 revert。

## M2 Go：user 消息上报（R5 / design §3）

- [x] 2.1 `internal/agent/agent.go`：consts 末尾加 `MessageUser MessageType = "user"`，同步注释。
- [x] 2.2 `internal/agent/pi.go`：`piMessage` 加 `Content json.RawMessage \`json:"content,omitempty"\``；stdout 循环 `switch evt.Type` 加 `case "message_start"`（design §3.2 代码）：`decodePiMessage(evt.Message)` 取 Role，`Role == "user"` 时 `trySend(msgCh, Message{Type: MessageUser, Content: piUserMessageText(msg.Content)})`。
- [x] 2.3 `internal/agent/pi_test.go` 新增 `TestPiUserMessageReported`：喂 `message_start role=user`（content 为 string 和 `[{type:text,text}]` 两种形态）→ `msgCh` 收到对应 `MessageUser`；喂 `message_start role=assistant` → 不产生 user 消息。复用 `TestPiSupplementObserve` 的 pipe 手法。
- [x] 2.4 `go test ./internal/agent/...` 全绿；`go vet ./internal/agent/...` 无告警。
- [x] 2.5 （真机，与 M3 合验）重启 `nontica-server` + daemon 后新建任务，`curl /api/tasks/<id>/messages` 里出现 `type: "user"` 行，且在首条 `text` 之前。

验证：
```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin
go test -count=1 ./internal/agent/... && go vet ./internal/agent/...
```

回滚点：2.1–2.3 单独 commit `feat(agent): 上报 pi user 消息`。

## M3 renderer：归并与渲染（R2 / R3 / design §4–5）

- [x] 3.1 `pair-tool-calls.ts`：`StreamItem` 联合加 `{ kind: 'user'; message: Message }`；`pairToolCalls` 在 unknown 兜底之前识别 `type === 'user'`。更新 `pair-tool-calls.test.ts`：新增「user 类型 → kind user，不落到 status 兜底」用例。
- [x] 3.2 新建 `features/tasks/transcript.ts`：`Range` / `Turn` 类型 + `groupTurns(messages)`（design §4.2 修正版骨架：先 `pairToolCalls` 全量，再按 `StreamItem` 归并）。
- [x] 3.3 新建 `transcript.test.ts`：覆盖 design §4.3 表格的 11 个用例。
- [x] 3.4 `Markdown.tsx`：props 加 `streaming?: boolean`，为 true 时末尾渲染 `<span className="streaming-cursor" aria-hidden="true" />`；memo 比较加 `streaming`。
- [x] 3.5 `MessageStream.tsx`：`pairToolCalls(visible)` → `groupTurns(visible)`；`TurnView` memo（user / assistant / tool / system 四分支，design §5.1）；props 加 `streaming?: boolean`，最后一个 assistant 段且 `streaming` 时传给 `Markdown`；hover 层显示 `seq first–last`；保留 500 窗口 / 自动滚动 / 回到底部 / `.message-item`。
- [x] 3.6 `TaskDetail.tsx`：`<MessageStream taskId streaming={task.status === 'running'} />`。
- [x] 3.7 更新 `MessageStream.test.tsx`：现有 8 个用例改为按 Turn 断言（连续 chunk 合并成一个段落、thinking 折叠仍在段顶、tool 行夹在两段之间、user 气泡、`streaming` 光标只在最后一段）；`App.test.tsx` 加一条「user 气泡 → assistant 段」路径。
- [x] 3.8 `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。
- [x] 3.9 真机：选一个**历史**任务（无 user 行）→ 连续 text 显示为一个段落、工具行在前后段之间、无气泡、不崩；选一个 **running** 任务 → 最后一段末尾有闪烁光标、上滚暂停跟随、回到底部可用。

验证：
```bash
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
```

回滚点：3.1–3.7 单独 commit `feat(desktop): 消息流按回合归并`。

## M4 `ChatComposer` 接入（R4 / design §7）

- [x] 4.1 `TaskDetail.tsx`：`Input + Button` 换 `ChatComposer`（design §7 的 props）；移除不再使用的 `Input` import。
- [x] 4.2 真机：running 任务底部为多行输入；Enter 发送 / Shift+Enter 换行；toast「已发送」、输入清空；发送中按钮 disabled 且文案「发送中」。
- [x] 4.3 `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。

回滚点：4.1 单独 commit `feat(desktop): steer 输入换用 ChatComposer`。

## 收尾

- [x] 5.1 全量门禁：`pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`、`go build ./... && go vet ./...`、`golangci-lint run ./...`（若本机有）。
- [x] 5.2 spec 更新：`.trellis/spec/frontend/component-guidelines.md` 的 Message stream 小节改为描述 `groupTurns` / `Turn` / streaming 光标；`@non/ui` 升级注意事项补 dedupe（react-markdown）。`.trellis/spec/backend/` 如有消息类型清单则补 `user`。
- [x] 5.3 journal 追加本次条目；prd 的 AC 勾选；`task.py archive`。
