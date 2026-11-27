# daemon 后台常驻：nontica daemon autostart（systemd user unit / launchd）

父任务：`.trellis/tasks/11-26-remote-control/`（D1–D5 见其 prd）。

## Goal

目标机上的 nontica daemon 不再依赖 desktop 一直开着：一条 `nontica daemon autostart enable` 把它注册为后台服务（Linux systemd user unit，macOS LaunchAgent），登录/开机自启、崩溃自动重启，控制端随时能找到在线的 runtime。

## Background

- `cmd/nontica/daemon.go:26-49`：`daemon start` 只有 `--foreground`，非 foreground 时打印「后台模式暂未实现，正在前台运行」后仍前台跑。
- daemon 运行时状态全部在 `~/.nontica/`：`daemon.id`（`internal/daemon/identity.go`）、`daemon.log`（`cmd/nontica/daemon.go:60-72`，slog text，MultiWriter stderr+file，无轮转）、`config.yaml`（`internal/daemon/config.go:85` `Load`，env `NONTICA_SERVER_URL` / `NONTICA_DAEMON_TOKEN` 覆盖）、`workspaces/`（含终态 outbox）。
- desktop 托管时传 `--config ~/.nontica/desktop-daemon.yaml`（`desktop/src/main/supervisor.ts:359-369`）。
- multica 参照（`/home/non/Projects/multica/server/cmd/multica/cmd_daemon_autostart*.go`）：按平台分文件（`_linux` / `_darwin` / `_windows` / `_other`）；Linux 优先 systemd user unit，无 systemd 退回 XDG autostart；unit 文件带所有权注释标记，**拒绝覆盖/删除没有标记的同名文件**（`errAutostartUnmanaged`）；`enable` 只建 `default.target.wants` 链接不 start（由 `daemon start` 负责）；`daemon-reload` best-effort；读 `loginctl show-user -p Linger` 给出 linger 提示而不替用户执行；平台函数是 var 以便测试替换。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | 只做 **Linux（systemd user unit）** 与 **macOS（LaunchAgent）**；其他平台 `platformAutostartSupported() = false`，命令报「不支持」 | 父任务 D2（控制端/目标机都是个人电脑）|
| D2 | 注册命令 = `<绝对路径 nontica> daemon start --foreground [--config <path>]`；`--config` 用 `os.Executable` + `filepath.Abs` 解析成绝对路径 | 对齐 multica，systemd 的工作目录不可靠 |
| D3 | unit 文件带标记行 `# managed by nontica daemon autostart`；无标记同名文件 → 报错不动 | multica 同款，防止删掉用户手写 unit |
| D4 | Linux 无 systemd（如容器/最小系统）退回 XDG autostart `~/.config/autostart/nontica-daemon.desktop` | multica 同款 |
| D5 | `enable` 不负责 start；另给 `nontica daemon autostart start`（仅 systemd）用于「注册并立即拉起」，避免用户还得手敲 systemctl | 设计选择 |
| D6 | 不做 linger 自动开启；只像 multica 那样读状态并在输出里给出 `loginctl enable-linger` 提示 | 系统级变更留给用户 |
| D7 | daemon 日志轮转不在本任务内（现状 `daemon.log` 无限追加）；在 prd 里记为已知问题 | 控制范围 |

## Requirements

### R1 CLI（`cmd/nontica/daemon.go` + 新文件 `cmd/nontica/daemon_autostart*.go`）

- `nontica daemon autostart enable [--config <path>]`：写 unit/LaunchAgent/桌面项并 enable；输出 `mechanism / location / note`。
- `nontica daemon autostart disable`：移除注册（带所有权标记检查）；对未注册的返回 0 并提示「未注册」。
- `nontica daemon autostart status [--json]`：输出 `{present, enabled, managed, mechanism, location, command, note}`；未注册时 enabled=false。
- `nontica daemon autostart start`（可选子命令，仅 systemd）：`systemctl --user restart nontica-daemon`；供父任务 AC1 验证用。
- `daemon start` 非 foreground 时的「后台模式暂未实现」提示改为指向 `daemon autostart enable`。

### R2 Linux 实现

- unit 路径 `~/.config/systemd/user/nontica-daemon.service`，名称固定（无 profile 概念）。
- unit 内容（对齐 multica）：`[Unit] Description=nontica daemon / After=network-online.target / StartLimitIntervalSec=0`；`[Service] ExecStart=<abs exe> daemon start --foreground [--config <abs>] / Restart=on-failure / RestartSec=5 / Environment=PATH=<当前 PATH>`；`[Install] WantedBy=default.target`。
- enable：`systemctl --user enable nontica-daemon`；`daemon-reload` best-effort；若存在旧 XDG 项则清掉。
- 无 systemd：XDG autostart .desktop（`Type=Application`、`Exec=<abs exe> daemon start --foreground [...]`、`Terminal=false`、`X-GNOME-Autostart-enabled=true`）。

### R3 macOS 实现

- plist `~/Library/LaunchAgents/ai.nontica.daemon.plist`：`Label=ai.nontica.daemon`、`ProgramArguments`、`RunAtLoad=true`、`KeepAlive=true`、`WorkingDirectory=~`、`StandardOutPath/StandardErrorPath=~/.nontica/daemon.out.log`。
- enable：`launchctl bootstrap gui/<uid> <plist>`（已加载则 bootout 后再 bootstrap）；disable：`launchctl bootout gui/<uid>/<label>` + 删文件。
- 首期只保证编译通过与文件生成正确（无 macOS 机器验收），prd AC 标注「单测覆盖，未真机」。

### R4 测试

- 平台函数用 `var` 注入（multica 模式），单测覆盖：enable 写入内容与标记、重复 enable 幂等、无标记同名文件拒绝、disable 幂等、status 三态（未注册 / 已注册 enabled / 存在但未 enabled）。
- systemd 命令通过可替换的 runner 接口 mock，不在单测里真调 systemctl。

## Acceptance Criteria

- [ ] AC1 Linux：`nontica daemon autostart enable` 后 `systemctl --user status nontica-daemon` 显示 unit 文件存在且 enabled；`cat ~/.config/systemd/user/nontica-daemon.service` 含标记行、绝对路径 ExecStart、`Restart=on-failure`。
- [ ] AC2 Linux：`nontica daemon autostart start` → daemon 进程存在、`~/.nontica/daemon.log` 出现 `daemon registered`、server `GET /api/runtimes` 该 runtime `online`。
- [ ] AC3 `kill -9` daemon 进程 → ≤ 10s 内 systemd 重新拉起（`RestartSec=5`），runtime 在 stale 宽限内恢复 online。
- [ ] AC4 `nontica daemon autostart status --json` 在「未注册 / 已注册并 enable / 文件存在但未 enable」三态输出正确。
- [ ] AC5 手写一个无标记的 `nontica-daemon.service` → `enable` 报错「非 nontica 管理，拒绝覆盖」且文件内容不变；`disable` 同样拒绝。
- [ ] AC6 `disable` 后 unit 文件与 wants 链接消失；再次 `disable` 退出码 0。
- [ ] AC7 macOS：单测断言 plist 内容（Label / ProgramArguments / KeepAlive / RunAtLoad）；真机验收标注「未验」。
- [ ] AC8 不支持平台：`enable` 退出码非 0，文案「当前平台不支持 daemon autostart」。
- [ ] AC9 质量门：`go build ./... && go vet ./... && golangci-lint run ./...` 0 issues；`go test -race -count=1 ./...` 全绿。
- [ ] AC10 README：「快速开始」或「配置」章节补 `daemon autostart` 三条命令与 linger 说明；「已知限制（首期）」删除「后台模式暂未实现」相关表述（若有）。

## Out of Scope

- Windows 注册表 Run 项。
- daemon 自更新、日志轮转。
- 多 profile。
- desktop 内的「开机自启」开关（desktop 本身有托盘常驻，冲突；见父任务 Out of Scope）。

## Open Questions

- 无。
