# Implement：ChatComposer 按钮嵌入输入框 + 自适应 2–5 行

> 跨两个仓库。顺序固定：先 kit 发版，再 nontica 升级。每步末尾的命令是验证门，不过不进下一步。

## 阶段 A：non-ui-kit（`/Users/non/Projects/non-ui-kit`，master 应干净、HEAD = d062ea9）

- [x] A1 `src/icons.tsx` 新增 `IconArrowUp`、`IconStop`（design §2.2 的 path）。
- [x] A2 `src/components/ui/ChatComposer.tsx`：
  - 新增 `minRows?: number`（默认 2）/ `maxRows?: number`（默认 5）props 与 JSDoc；
  - 行数 → 高度：`ROW_PX = 20`、`CHROME_PX = 50`（pt 8 + pb 40 + border 2），内置 `MIN_H[1..12]` / `MAX_H[1..12]`
    类名查表（`min-h-[70px]`… `min-h-[290px]`，`max-h-[…]` 同式），越界走 `style={{ minHeight, maxHeight }}`；
  - 布局改为 `relative` 容器：`Textarea dense rows={minRows}` + `field-sizing-content w-full pb-10 pr-12` + 查表 min/max；
    去掉 `flex-1`、`min-h-11`、`max-h-48`；
  - 按钮改为内部 `ComposerActionButton`（`absolute bottom-2 right-2 size-8 rounded-full bg-accent text-accent-fg …`），
    `aria-label={busy ? l.stop : l.send}`，子元素 `IconStop` / `IconArrowUp`；
  - 保留 `hint` 行（`mt-2`）。
- [x] A3 `src/components/ui/ChatComposer.test.tsx`（design §3）：改 2 处布局类断言、`labels` 用例加「无文字节点」、
  新增 rows / minRows-maxRows / 越界 style / 结构（同父 + absolute + svg aria-hidden）用例。
- [x] A4 文档：`CHANGELOG.md` 新增 `## 0.8.0（2026-12-04）`（布局变化、新 props、labels 语义、
  「`textareaProps.className` 覆盖 min/max 不保证」、zhiyu 等消费方升级后视觉变化）；`README.md` 组件表
  `ChatComposer` 一行补「2–5 行自适应、框内图标按钮」；`llms.txt` 第 58 行去掉「不做自动增高」改为新描述；
  `package.json` version → `0.8.0`。
- [x] A5 验证：`pnpm test && pnpm typecheck`（kit 根目录）。
- [x] A6 提交 + 打 tag + 推远端：
  `git add -A && git commit -m "feat(ChatComposer): 发送按钮嵌入输入框，2–5 行自适应（0.8.0）" && git tag v0.8.0 && git push origin master --tags`
  记下新 commit sha（`git rev-parse HEAD`）。

**回滚点 R-A**：A6 之前 kit 可 `git checkout -- .` 全部丢弃；A6 之后若发现问题走 0.8.1，不改历史。

## 阶段 B：nontica（`/Users/non/Projects/nontica`）

- [x] B1 `desktop/` 下 `pnpm add @non/ui@github:Nondirectional/non-ui-kit#<A6 sha>`（与 0abfba5 同方式）。
- [x] B2 确认 `desktop/node_modules/@non/ui/package.json` version = 0.8.0，且
  `desktop/node_modules/@non/ui/src/components/ui/ChatComposer.tsx` 含 `field-sizing-content`。
- [x] B3 `IssueDetail.tsx` / `ConversationView.tsx` 不改。若测试暴露结构冲突再最小修。
- [x] B4 `pnpm typecheck && pnpm test`（`desktop/`）。重点看 `IssueDetail.test.tsx` 的
  `getByRole('button', { name: '发送' })` / `'停止'`、`composer toolbar … textarea outside (AC4)` 用例。
- [x] B5 视觉验证（AC8）：`pnpm dev`（`desktop/`），打开任一 issue：初始 2 行高、按钮框内右下、
  输入到第 6 行不再长高。对话页同看一眼。
- [x] B6 spec：`.trellis/spec/frontend/component-guidelines.md` 第 219 行附近（ChatComposer 那条）
  补「0.8.0 起按钮在框内、`minRows`/`maxRows` 默认 2/5」；第 317–323 行 issue composer 描述同步。
- [x] B7 提交（nontica）：`fix(desktop): @non/ui 升级至 v0.8.0，输入区按钮嵌入框内、2–5 行自适应`。

**回滚点 R-B**：B7 前 `git checkout -- desktop/package.json desktop/pnpm-lock.yaml && pnpm install` 即回到 0.7.1。

## 阶段 C：zhiyu 兼容验证（不改代码）

- [x] C1 `rm -rf node_modules && pnpm install && pnpm typecheck`（`/Users/non/Projects/zhiyu`）。
- [x] C2 结果记入本文件末尾「验证记录」。

## 验证命令汇总

```bash
# kit
cd /Users/non/Projects/non-ui-kit && pnpm test && pnpm typecheck
# nontica
cd /Users/non/Projects/nontica/desktop && pnpm typecheck && pnpm test
# zhiyu
cd /Users/non/Projects/zhiyu && rm -rf node_modules && pnpm install && pnpm typecheck
```

## 风险文件

- `non-ui-kit/src/components/ui/ChatComposer.tsx`：唯一源头；改错会影响三个消费方。
- `non-ui-kit/src/icons.tsx`：纯新增，低风险。
- `nontica/desktop/pnpm-lock.yaml`：`pnpm add` 自动生成，不要手改。

## 验证记录

（执行时填写）

### 阶段 A（2026-12-04）

- `pnpm test`：**47 个测试文件 / 377 个用例全部通过**（vitest run，5.8s；含 ChatComposer.test.tsx 新增的 rows / minRows-maxRows / 越界内联 style / 结构 / busy icon-only 用例）。
- `pnpm typecheck`：通过（tsc --noEmit 零错误）。
- 新 commit：`c0c6c130c6e9792457d889e9f55dc616d072f7b6`（feat(ChatComposer): 发送按钮嵌入输入框，2–5 行自适应（0.8.0））。
- tag：`v0.8.0`，已与 master 一起推远端（ls-remote 确认远端 master 与 tag 均指向同一 commit）。
- 改动文件：`src/icons.tsx`（新增 IconArrowUp / IconStop）、`src/components/ui/ChatComposer.tsx`、`src/components/ui/ChatComposer.test.tsx`、`CHANGELOG.md`、`README.md`、`llms.txt`、`package.json`（version 0.8.0）；无新依赖，未改 Button / IconButton / Textarea。

### 阶段 B（2026-12-04）

- pin 前后：`github:Nondirectional/non-ui-kit#d062ea9f3903b382cde7e01ce65de355925c031c`（0.7.1）→ `github:Nondirectional/non-ui-kit#c0c6c130c6e9792457d889e9f55dc616d072f7b6`（0.8.0），`desktop/` 下 `pnpm add` 成功（5.4s，无报错，与 0abfba5 同方式）。
- B2 确认：`desktop/node_modules/@non/ui/package.json` version = **0.8.0**；`node_modules/@non/ui/src/components/ui/ChatComposer.tsx` 含 `field-sizing-content`（grep 1 处命中）。
- B3：`IssueDetail.tsx` / `ConversationView.tsx` 未改（kit 默认值即新形态）。
- B4：`pnpm typecheck` 通过（tsc --noEmit 零错误）；`pnpm test` **48 个测试文件 / 645 个用例全部通过**（7 skipped、1 文件 skipped，vitest run 8.51s）。重点用例 `IssueDetail.test.tsx` 的 `getByRole('button', { name: '发送' })` / `'停止'`、`composer toolbar holds the Agent combobox … textarea outside (AC4)`、`ConversationView.test.tsx` 的 `name: '停止'` 均未改且继续通过（aria-label 语义保留）。
- 改动的测试文件：**无**；改动的业务代码文件：**无**。
- B5 视觉验证：用户在 Electron 中确认通过（2026-12-04，m00155「没问题」）；空内容 2 行高、按钮框内右下、6 行起内部滚动均符合预期。
- B6：`.trellis/spec/frontend/component-guidelines.md:219` ChatComposer 那条已补 kit 0.8.0 形态说明（icon-only 圆钮 `absolute bottom-2 right-2`、`field-sizing-content`、minRows 2 / maxRows 5、禁止经 `textareaProps.className` 覆盖 min/max-h）。
- B7 提交：`cd8cdd6`（fix(desktop): @non/ui 升级至 v0.8.0，输入区发送按钮嵌入框内、2–5 行自适应），仅含 `desktop/package.json` / `desktop/pnpm-lock.yaml` / `.trellis/spec/frontend/component-guidelines.md` 三个文件；未 push；`desktop/electron.vite.config.ts`（用户未提交改动）未触碰。

### 阶段 C（2026-12-04，zhiyu 兼容验证，零代码改动）

- 工作区（前）：`git status --short` 共 61 条（53 条 staged `.zcode/` 删除 + 3 M（`.gitignore` / `.trellis/.template-hashes.json` / `TODO.md`）+ 5 未跟踪（`.agents/skills/` 三目录、`pnpm-lock.yaml`、`pnpm-workspace.yaml`）），均为既有改动，未触碰。
- install：`rm -rf node_modules && pnpm install` 依赖树安装完成，但以 exit 1 收尾——`ERR_PNPM_IGNORED_BUILDS`（pnpm 11.7.0 默认拦截 `better-sqlite3@13.2.0` / `electron-winstaller@5.4.0` 的构建脚本；未跟踪的 `pnpm-workspace.yaml` 中 `allowBuilds` 段仍是占位文本 `set this to true or false`，属既有待决配置，非本次升级引入）。@non/ui 0.8.0 本身已就位，typecheck/测试不受影响；native binding 未构建（`better-sqlite3/build/Release/` 只有 `obj.target/`）。
- @non/ui 版本：**0.8.0**（`node_modules/@non/ui/package.json`）；`ChatComposer.tsx` 含 `field-sizing-content`（grep 1 处命中）；`node_modules/@non/ui` 为 symlink → `node_modules/.pnpm/@non+ui@file+..+non-ui-kit_…/node_modules/@non/ui`（file: 快照已随重装更新到 0.8.0）。
- typecheck：`pnpm typecheck` script 被 pnpm run 前 deps 校验拦住（其自动重跑 `pnpm install` 同因 exit 1）；按降级路径 `pnpm exec tsc --noEmit` 分别跑 `tsconfig.node.json` 与 `tsconfig.web.json`（等价于 script 内容），**两 project 均零错误通过**。
- 相关测试：**无**——`rg -l "MessageInput|ChatComposer" src --glob '*.test.ts*'` 零命中，且 `src/` 下不存在任何 `*.test.ts*` 文件（find 确认），vitest 未配置，故未跑测试。
- 契约兼容确认：`src/renderer/src/pages/chat/MessageInput.tsx:83-99` 传的 props（value / onValueChange / onSubmit / busy / onStop / disabled / placeholder / textareaProps aria-label / hint）均在新契约内，未传已删除 prop；全 `src/renderer/` 无 `'发送'` / `'停止'` 可见文案依赖（新布局按钮为 icon-only，无 UI 文字副作用）。
- 工作区（后）：仍为 61 条、同一集合，未引入新改动；唯一内容级变化是未跟踪的 `pnpm-lock.yaml` 被 install 更新（shasum `7a7e6833…` → `df82a02e…`，仍为 untracked，非代码文件）。
- 视觉变化：zhiyu 聊天框将变为 2 行起、按钮框内，未人工验证。
