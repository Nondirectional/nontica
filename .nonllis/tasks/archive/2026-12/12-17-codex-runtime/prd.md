# Codex 运行时与 Pi 共存 · 父任务

[整体设计](design.md) · 规划已批准 · 7 个子任务 · 共 41 个实施分片

## Goal

让 nontica 通过 daemon 托管的 Codex App Server 执行任务，在同一工作区与 Pi 共存，并让两者共用 nontica MCP Server。

## Requirements

- R1 执行机显式开启 Pi、Codex 或两者。旧配置只启用 Pi。使用执行机已有的登录与原生配置，无需为使用 Codex 安装 Pi。每个 Codex Run 独立启动 App Server，经 stdio 通信。
- R2 Server 依据任务有效引擎、会话归属和可用能力调度。不同引擎的模型、推理强度、心跳和就绪状态独立，daemon 总并发上限共享。旧 Pi 数据和协议保持可用。
- R3 支持独立任务、工作区或项目对话、Issue 手动运行及闲时自动推进。支持指令、项目上下文、任务简报、普通文件和模型支持的图片、流式文本、工具记录、用量、插话、取消与终态重放。
- R4 普通 Agent 创建时选定引擎。新旧工作区都允许切换 Nino，历史对话、已有 Issue 会话、在途任务和重试保留原引擎。持久化的 Codex 会话只在原执行机续接，离线排队，历史丢失时提示手动重开并保留旧记录。
- R5 人工 Codex 运行使用 YOLO，关闭 Codex 沙箱与审批，命令拥有执行机当前系统用户可用的权限。闲时自动运行采用工作区可写沙箱，不等人工，遇到无法满足的权限请求返回明确结果。禁止通过派生任务、插话、合并或重试提升权限。
- R6 两个引擎共用完整的 nontica MCP 工具实现，包含创建和运行 Issue、项目与 Agent 管理、Issue 操作及任务查询。保留既有作用域、工具可见性和删除确认语义。原生 MCP 配置与 Pi 扩展继承继续工作。
- R7 Desktop、CLI 与 API 均提供运行时支持。桌面可选择 Codex Skills，配置对应工具模型，生成会话标题与后续建议。辅助调用无业务凭据，不污染主线程或改变其终态。
- R8 范围外包括常驻或外接 App Server、自动启用新引擎、跨引擎转换历史、静默换机、集中托管 Codex 登录及交互式审批中心。

### 规划时的现状（P1 实施前）

- 注册体已支持多个 runtime，机器和 provider 组成唯一键。仅 agent 表有只允许 pi 的 CHECK，注册 handler 另有白名单。领取 SQL 当前没比较两者 provider（pkg/db/migrations/001_init.up.sql:16、28、35，internal/handler/daemon.go:39-48，pkg/db/queries/task.sql:82-99）。
- 普通 Agent 和兜底 Nino 创建时分别写死 pi（internal/handler/agent.go:72，internal/handler/nino.go:48，internal/handler/task.go:166）。daemon 启动等待 Pi，模型待上报状态和 Backend 仍共用（internal/daemon/daemon.go:204、245、287、486、1308）。现有 Session 接口可承载事件、插话和单次结果（internal/agent/agent.go:170-202）。
- 现有模型编码沿用 Pi 的 provider/id，未绑定机器时桌面合并在线模型（internal/protocol/messages.go:167-181，desktop/src/renderer/src/features/agents/model-options.ts:58）。不能据模型名判断执行引擎。
- 对话靠本机文件名续接，Issue 按 Agent 保存 Pi 文件名（internal/daemon/daemon.go:1664，internal/handler/comment.go:481）。Codex 的 threadId 需要单独处理，保留既有 Pi 文件校验。
- Pi 扩展提供工作区操作，其中包含删除操作（internal/daemon/assets/nontica-issue-tools.js:611-614）。命令、标题与建议各自直接调用 Pi（internal/daemon/commands.go:164，internal/daemon/title.go:96，internal/daemon/followup.go:122）。既有 Pi 继承约定见 .nonllis/tasks/archive/2026-12/12-17-agent-inheritance/prd.md:9-12。
- [App Server 协议](https://developers.openai.com/codex/app-server/)及本机 codex-cli 0.178.0 隔离探测支持 stdio 初始化、model/list。模拟模型验证了流式完成、steer 请求获接受、中断及重启后恢复完成或中断的轮次。仅创建空线程后重启，恢复返回 no rollout found。未验证真实模型、插话实际消费、交互审批和项目集成。

## Acceptance Criteria

- [x] P1 旧 Pi、模拟纯 Codex、同机双引擎均通过注册、心跳与领取测试。错引擎、错误绑定、不可用模型均不误派，同机总槽位不超限。
- [x] P2 在指定 cwd 执行 Codex 任务，模拟及隔离实机证据覆盖输入、消息、工具、插话、取消、清理和断线。并发运行取消互不影响，终态上报可重放且只生效一次。
- [x] P3 Nino 切换后新旧对话分别执行，已排队任务及重试保留原引擎。两机验证原机离线等待、原机重启续接、历史丢失显式重开和旧报告不能覆盖新引用。
- [x] P4 两端使用同一 MCP 服务，通过全部旧工具操作的契约测试。越权、过期、伪造来源被拒绝，无长期令牌注入或重复工具。
- [x] P5 Desktop、CLI、API 可创建 Agent、查看运行时、切换 Nino、识别历史会话实际引擎和阻塞原因。三端输入相同的无效选择得到一致的错误，桌面重连回放不重不漏。
- [x] P6 纯 Codex 环境能发现和使用技能、生成首轮标题与后续建议。不可用时保留已有标题和主任务结果。
- [x] P7 人工与自动轮次在同一 Issue 交替运行也按本轮策略执行。自动任务不能通过委派进入 YOLO，预算和时区规则有效。混合版本、回退演练、项目检查与独立评审有可追溯结果。

## Plan

每个子任务都通过 nonllis 的 parent 字段关联本任务。下表按交付顺序汇总，具体分片及各自命令以链接内的 Plan 为准。每片上限 45 分钟。每个阶段的集成验收也按 45 分钟以内单独安排。

| 阶段 | 交付物 | 前置 | 分片 | 阶段验收命令 |
|---|---|---|---:|---|
| P1 | [多运行时注册、模型隔离与任务调度](../12-17-codex-01-routing/prd.md) · [设计](../12-17-codex-01-routing/design.md) | 无 | 5 | `go test -race -count=1 ./internal/service ./internal/handler ./internal/daemon` |
| P2 | [Codex App Server 单次执行与权限控制](../12-17-codex-02-app-server/prd.md) · [设计](../12-17-codex-02-app-server/design.md) | P1 | 6 | `go test -race ./internal/agent ./internal/daemon` |
| P3 | [会话恢复、Nino 切换与历史兼容](../12-17-codex-03-sessions/prd.md) · [设计](../12-17-codex-03-sessions/design.md) | P2 | 5 | `go test -race -count=1 ./internal/handler ./internal/daemon` |
| P4 | [Pi 与 Codex 共用 nontica MCP Server](../12-17-codex-04-mcp/prd.md) · [设计](../12-17-codex-04-mcp/design.md) | P3 | 7 | `go test -race -count=1 ./cmd/nontica/... ./internal/...` |
| P5 | [桌面端、CLI 与 API 的运行时体验](../12-17-codex-05-clients/prd.md) · [设计](../12-17-codex-05-clients/design.md) | P3 | 6 | `go test ./cmd/nontica && pnpm -C desktop exec tsc --noEmit` |
| P6 | [Codex 技能目录、会话标题与后续建议](../12-17-codex-06-assist/prd.md) · [设计](../12-17-codex-06-assist/design.md) | P4、P5 | 6 | `go test ./internal/daemon && pnpm -C desktop test` |
| P7 | [闲时自动推进、混合运行回归与发布验收](../12-17-codex-07-autorun/prd.md) · [设计](../12-17-codex-07-autorun/design.md) | P1–P6 | 6 | `go test -race -count=1 -v ./... && pnpm -C desktop build` |

先上线服务端路由保护，再开放 Codex 领取。P4 与 P5 可在接口稳定后并行，服务端共用文件串行合并。自动调度开放前必须先验收 P2 权限映射和 P4 工具授权。每阶段执行对应规范和独立评审。DB 测试设置已迁移的独立测试库并确认有实际 PASS。父任务汇总各阶段验收，不重复实现子任务。

## Decisions

2026-12-17 用户已批准七阶段规划，先实施 P1。

- Q1A 每个 Run 由 daemon 独立启动 Codex App Server，通过 stdio 通信。
- Q2A 显式启用运行时，支持 Pi、Codex 单独启用或共存。
- Q3A 普通 Agent 创建时固定引擎。
- Q4C 新旧工作区 Nino 都可切换引擎，历史对话保留原引擎。
- Q5A Desktop、CLI、API 全部交付。
- Q6A 离线等原机，历史不可恢复时提示并允许手动重开。
- Q7 用户自定义 YOLO，人工 Codex 任务按关闭沙箱和审批规划，明确标注执行机权限边界。
- Q8B 允许闲时自动推进，受沙箱限制，不等待人工。
- Q9C 完整 nontica 管理工具由 Pi 与 Codex 共用的 MCP Server 提供。
- Q10C 原生能力、技能目录、自动标题与后续建议全部纳入。

## 最终验收 · 2026-12-18

7 个子任务共 41 个实施分片已交付。上表链接到各阶段需求与设计，具体评审及命令记录见 `.nonllis/workspace/non/journal-1.md` 的 Session 13–19。

| 阶段 | 工作提交 | 交付与证据 |
|---|---|---|
| P1 | `fa58ccf` | 显式引擎选择、旧 Pi 注册、独立目录、按能力领取和整机槽位上限 |
| P2 | `b4326bd` | 每轮独立 App Server、流式输入输出、取消与进程清理 |
| P3 | `0e00893` | 固化会话引擎与原机，验证 Nino 切换、线程恢复与历史丢失重开 |
| P4 | `73820e8` | 两端共用按本轮身份授权的 MCP，验证撤权、作用域和删除确认 |
| P5 | `1ba569c` | Desktop、CLI、API 配置与运行时展示，验证重连、取消和会话重开 |
| P6 | `4edbe15` | Codex 原生技能、按引擎配置的标题模型与隔离建议 |
| P7 | `63f4187` | [自动推进、恢复与回退记录](../12-17-codex-07-autorun/prd.md) 包含三轮策略切换、双 daemon 同机演练及全量检查 |

人工 Codex 轮次按已批准的 YOLO 运行。闲时任务需工作区和 Issue 选择加入、独立凭据及声明自动能力的执行机。委派保留自动来源和沙箱。若自动任务失败或取消且没有重试子任务，需人工检查后重新开启对应 Issue 的自动推进。上线和回退按仓库 README 执行，先迁移至 026 再升级服务端与客户端。

实机证据来自真实 CLI、回环模拟模型和同机隔离身份。没有验证远程模型对插话的实际采纳、跨物理机网络或 Electron 人工操作。常规 Codex 登录可用于主任务。辅助标题与建议仅支持可安全隔离的显式无认证 Responses 提供方，其他配置保留原有标题和主任务结果。未发布到生产环境。
