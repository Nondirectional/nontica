# 远程控制拓扑：服务端安全暴露 + daemon 常驻 + Desktop 远程客户端

## Goal

让另一台设备（已通过 ZeroTier 组网）上的 nontica Electron 控制端，安全地控制本机（server + daemon 同机）的 nontica：在控制端创建任务、看实时消息流、取消、插话。不引入中转服务器。

## Background

- 现状（commit b7e125f）：desktop 自托管 migrate/server/daemon，全部走 `127.0.0.1`；server 默认只听回环（`internal/config/config.go:27`）；`HUMAN_TOKEN` 为空时人类侧 API 与 WS 无鉴权（`internal/middleware/human_auth.go:13-31`），唯一防线是 WS 的回环 Origin 检查（`internal/uiws/hub.go:97-125`）；daemon 只能 `--foreground` 或由 desktop 托管（`cmd/nontica/daemon.go:26-49`）；`RUNTIME_RECONNECT_GRACE` 默认 150s 且与 stale 共用一个配置值（`cmd/server/runtime_sweeper.go:84,107`）。
- 对比 multica（`/home/non/Projects/multica`，调研见 `.trellis/workspace/non/research/multica/`）：multica 同样没有给 NAT 后机器的 relay，daemon 永远 outbound 连公网可达的 server；desktop 是「连远程 server + 本机 daemon」的客户端（`apps/desktop/src/shared/runtime-config.ts`）；重连宽限默认 3h（`server/cmd/server/runtime_sweeper.go:43`）；daemon 可注册为 systemd/launchd 自启（`daemon autostart enable`）。
- 结论：机制层（队列、claim、取消、outbox、WS 推送）零差距；差的是「安全地暴露 + 客户端知道连哪 + daemon 不依赖 desktop 常驻」。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | **不做 relay / 中转服务器**：没有云服务器，ZeroTier 已组网，控制端直连目标机的 ZeroTier 地址 | 用户 |
| D2 | **控制端只有 Electron**，不考虑 Web / Mobile / CLI 远程 | 用户 |
| D3 | **单人使用**：沿用静态 `HUMAN_TOKEN`，不做登录 / JWT / 多用户分区 | 用户 |
| D4 | **server + daemon 同机**是唯一部署形态；同机 daemon 继续走 `127.0.0.1`，不绕 ZeroTier | 用户 |
| D5 | 分三个子任务，A（服务端暴露）与 A'（daemon 常驻）为 B（desktop 远程客户端）的前置 | 本任务 |

## Requirements（跨子任务汇总，细节在各子任务 prd）

- R1 server 可监听非回环地址；监听非回环时 `HUMAN_TOKEN` 为空必须拒绝启动（A）。
- R2 断线宽限默认放宽（目标 30min 量级）并与 stale 阈值解耦为两个配置（A）。
- R3 daemon 可注册为后台服务，开机/登录自启，不依赖 desktop 开着（A'）。
- R4 desktop 支持「远程客户端模式」：填 server URL + human token，不托管任何本地进程；与本机托管模式可切换（B）。
- R5 修 README 已过时描述（runtime_gone 重注册、后台模式）（A、A'）。

## 验收记录（2026-11-27，归档时）

三个子任务全部交付并归档：A `11-26-server-expose`（5a5c212 / 1f14a1f / 05ba899）、A' `11-26-daemon-autostart`（2e4add3 / e5c0af4）、B `11-26-desktop-remote-client`（13f183b / dfcc3a1 / 3acab9c）。用户决定在真机端到端验收前归档（m00785）。

| AC | 结果 | 说明 |
|---|---|---|
| AC1 | ⚠️ 单机部分已验 | `autostart enable/start/status/disable` 在 systemd user 上真机通过（含 kill -9 重启）；**重启自启未执行**（不重启开发机）。控制端 desktop 远程模式连接 → runtime「在线」**未在真窗口点验**（dev 容器 Electron SUID sandbox 不可用）。 |
| AC2 | ⚠️ 代码 + 单测 | 远程模式建任务/取消/插话带 Bearer（单测）；真实 `Supervisor` 的 remote ↔ local 往返（含 runtime online）真机通过；renderer 界面手点未做。 |
| AC3 | ✅ | `BIND_ADDR=<ZT IP>` 无 token 拒启（真机）；错 token → HTTP 401 / WS 握手 401（真机，A 的 AC2）。 |
| AC4 | ⚠️ 代码 + SQL 核对 | `RUNTIME_RECONNECT_GRACE_SECONDS=900` 与 `RUNNING_STALE_SECONDS=150` 解耦；未做 5 分钟断线实机等待。 |
| AC5 | ✅ | README 架构 / 配置 / 桌面应用 / daemon autostart 章节反映新拓扑。 |

**真机验收步骤**（两台 ZeroTier 设备）：目标机 `nontica daemon autostart enable && nontica daemon autostart start`，server 以 `BIND_ADDR=<ZT IP> HUMAN_TOKEN=<token>` 启动（或 desktop.json 填 `bind_addr` + `human_token`）；控制端 desktop 头部齿轮 → 远程客户端 → 填 `http://<ZT IP>:8080` + token → 测试连接 → 保存。

## Acceptance Criteria（父任务级：端到端）

- [ ] AC1 两台 ZeroTier 设备：目标机 `nontica daemon autostart enable` 后重启，不打开 desktop，daemon 自动上线；控制端 desktop 以远程模式连接 → 头部 runtime「在线」。
- [ ] AC2 控制端远程模式下建任务 → 目标机 daemon 执行 → 控制端实时看到消息流 → 取消/插话生效。
- [ ] AC3 目标机 server 以 `BIND_ADDR=<zerotier-ip>` 启动且未设 `HUMAN_TOKEN` → 启动失败并给出明确错误；设置后控制端用错 token 连接 → 401 / WS 拒绝。
- [ ] AC4 目标机与控制端之间 ZeroTier 断开 5 分钟再恢复 → 在跑任务不被判失败；daemon 重连后继续。
- [ ] AC5 README「架构 / 配置 / 桌面应用」章节反映新拓扑与配置项。

## Task Map

| 子任务 | 交付物 | 独立验收 |
|---|---|---|
| `11-26-server-expose`（A） | `BIND_ADDR` 非回环 + 强制 token + grace/stale 解耦 + README | `BIND_ADDR=0.0.0.0 nontica-server` 无 token → 拒绝；有 token → 远程 WS 可连 |
| `11-26-daemon-autostart`（A'） | `nontica daemon autostart enable\|disable\|status` | enable 后 `systemctl --user status nontica-daemon` 为 active；重启后 daemon 在线 |
| `11-26-desktop-remote-client`（B） | 连接模式、连接设置页、CSP、状态提示 | 控制端 desktop 填 URL+token → 不启动本地进程 → 列表/详情/操作可用 |

顺序：A → A' → B（B 依赖 A 的 server 行为；A' 与 B 无代码依赖，但 AC1 需要 A'）。

## Out of Scope

- relay / 中转服务器（有云服务器后再评估，届时复用 B 的远程客户端模式）。
- 登录、JWT、多用户、按用户分区 WS 视野。
- Web / Mobile 控制端；CLI 的 `--server` 已支持远程，不改。
- TLS：ZeroTier 链路视为可信，`http://` + token 即可；如需 TLS 由前置反代承担。
- daemon 跨机（daemon 与 server 不在同机）——现有 `server_url` 已支持，不做专门 UI。

## Open Questions

- 无。
