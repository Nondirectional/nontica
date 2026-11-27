# Design — daemon 后台常驻

## 1. 边界

新增 `cmd/nontica/daemon_autostart.go`（命令骨架 + 平台 seam）+ `cmd/nontica/daemon_autostart_{linux,darwin,other}.go`（按 GOOS 的 build tag 分文件）。不碰 `internal/daemon`（daemon 运行时无需知道自己是被谁拉起的）。参照 multica `server/cmd/multica/cmd_daemon_autostart*.go` 的结构，但去掉 profile / Windows / 自更新 / 健康端口。

## 2. 数据结构（`daemon_autostart.go`）

```go
// autostartSpec is what gets registered: the absolute executable plus the
// arguments that reproduce "daemon start --foreground" outside a terminal.
type autostartSpec struct {
	Exe     string   // absolute path to the nontica binary
	Args    []string // {"daemon","start","--foreground"[,"--config",abs]}
	PathEnv string   // current PATH, frozen into the unit so pi is findable
}

type autostartState struct {
	Present   bool   `json:"present,omitempty"` // a file exists at our path
	Enabled   bool   `json:"enabled"`           // linked/loaded
	Managed   bool   `json:"managed,omitempty"` // carries our marker
	Mechanism string `json:"mechanism"`         // systemd | xdg | launchd | ""
	Location  string `json:"location,omitempty"`
	Command   string `json:"command,omitempty"`
	Note      string `json:"note,omitempty"`   // linger hint etc.
}

// Platform seams, variables so tests can replace them (multica pattern).
var (
	autostartSupported = platformAutostartSupported
	writeAutostart      = platformWriteAutostart
	removeAutostart     = platformRemoveAutostart
	readAutostart       = platformReadAutostart
)

const autostartMarker = "# managed by nontica daemon autostart"

var errAutostartUnmanaged = errors.New("existing file is not managed by nontica; refusing to overwrite or remove it")
```

命令：`enable [--config path]`、`disable`、`status [--json]`、`start`（仅 systemd，其余平台报不支持）。

## 3. spec 构造

```go
exe, err := os.Executable()            // systemd 的工作目录不可靠
exe, err = filepath.Abs(exe)           // 解析符号链接不强制（保留 /usr/bin/nontica → 不 resolved）
args := []string{"daemon", "start", "--foreground"}
if configPath != "" { abs, _ := filepath.Abs(expandHome(configPath)); args = append(args, "--config", abs) }
```

`PathEnv` = `os.Getenv("PATH")`（`supervisor.ts` 的 `baseEnv()` 同样透传整个 `process.env`，口径一致）。

## 4. Linux（`_linux.go`）

- unit 路径：`$XDG_CONFIG_HOME/systemd/user/nontica-daemon.service`（默认 `~/.config/systemd/user/`）。
- 内容：

```ini
# managed by nontica daemon autostart
[Unit]
Description=nontica daemon
StartLimitIntervalSec=120
StartLimitBurst=5

[Service]
Type=simple
ExecStart=<exe> daemon start --foreground [--config <abs>]
Environment="PATH=<escaped PATH>"
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
```

> 对齐 multica `systemdUnitContent`（`/home/non/Projects/multica/server/cmd/multica/cmd_daemon_autostart.go:752`）：`Restart=on-failure` + `StartLimitIntervalSec/Burst` 限流——开机抢不过网络时给几次机会，持续失败（server 没起、token 错）不至于无限重启；`%` 在 systemd 里是指示符必须写成 `%%`，含空白/引号的参数走 C 风格引号（`systemdExecArg`），PATH 值同样转义 `%` 与 `\`（`systemdEscapeEnvValue`）。nontica 的 `daemon start` 正常退出码为 0（`Run` 在 ctx 取消时返回 nil），`on-failure` 不会撤销用户的主动停止。

- `writeSystemdAutostart`：MkdirAll 0755 → 读旧文件；有旧文件且无标记 → `errAutostartUnmanaged`；内容不同才写（0644）→ `systemctl --user enable nontica-daemon`（失败返回带输出的 error）→ `daemon-reload` best-effort → 清旧 XDG 项 → `Note = lingerNote()`。
- `Restart=on-failure` 下的 AC3（`kill -9`）：SIGKILL 的退出形态是「被信号杀死」，systemd 视为 failure → 会重启。已核实 `internal/daemon/daemon.go:242-258` `registerWithRetry` 是**无限重试**（失败只记日志、每 `PollInterval` 5s 再试，仅 ctx 取消才返回），`probeBackend` 也是 30s 无限重试——所以「开机时 server 晚于 daemon 启动」不会让进程退出，不会消耗 `StartLimitBurst`；daemon 会在 server 起来后自动注册成功。AC1 的开机顺序因此不是风险。真正会退出非 0 的只有：`~/.nontica/config.yaml` 缺 server_url/daemon_token（`Validate`）、`LoadOrCreateDaemonID` 失败、`pollLoop` 返回错误——这些在限流后停下是合理的。
- `lingerNote()`：`loginctl show-user --value -p Linger <user>`；非 yes → 「登录后才启动；若要开机即启动（无人登录），执行：loginctl enable-linger <user>」。
- 无 systemd（`systemctl` 不在 PATH 或 `XDG_RUNTIME_DIR`/bus 不可用）→ XDG：`~/.config/autostart/nontica-daemon.desktop`（`Type=Application` / `Exec=<exe> daemon start --foreground [...]` / `Terminal=false` / `X-GNOME-Autostart-enabled=true`，首行 `# managed by …`）。
- `remove`：对两个路径都做「有文件且无标记 → 拒绝；有标记 → `systemctl --user disable` + 删文件 + 删 wants 链接」；都没注册 → no-op 返回 `Present=false`。
- `read`：unit 文件存在 → `Present=true`；`systemctl --user is-enabled nontica-daemon` 退出 0 → `Enabled=true`；内容含标记 → `Managed`。
- `start`：`systemctl --user restart nontica-daemon`（已 enable 的前提下）。
- `systemdExecArg` / `systemdEscapeEnvValue` 按 multica 同名函数移植（含 attribution 头，见 `.trellis/spec/backend/quality-guidelines.md` §Attribution）。
- systemctl 调用走 `commandRunner` 接口（`func(name string, args ...string) (string, error)`），默认 `exec.Command`，测试注入。

## 5. macOS（`_darwin.go`）

- plist `~/Library/LaunchAgents/ai.nontica.daemon.plist`（首行后紧跟 XML 注释 `<!-- managed by nontica daemon autostart -->` 作标记，放在 DOCTYPE 之后、`<plist>` 之前）。
- 字段：`Label=ai.nontica.daemon` / `ProgramArguments=[exe, daemon, start, --foreground, …]` / `RunAtLoad=true` / `KeepAlive=true` / `WorkingDirectory=<home>` / `StandardOutPath=~/.nontica/daemon.out.log` / `StandardErrorPath=~/.nontica/daemon.err.log`。
- enable：写文件（同样做标记检查）→ `launchctl bootout gui/<uid>/<label>`（忽略错误）→ `launchctl bootstrap gui/<uid> <plist>`。disable：`bootout` + 删文件。status：文件存在 + `launchctl print gui/<uid>/<label>` 退出码判 Enabled。
- 首期只保证单测与生成内容正确；真机验收留空。

## 6. 其他平台（`_other.go`）

`platformAutostartSupported() = false`；其余函数返回 `errAutostartUnsupported`。命令层捕获后打印「当前平台不支持 daemon autostart」并退出 1。

## 7. 与 desktop 的关系

- desktop 托管的 daemon 仍是子进程（`supervisor.ts spawnDaemon`）。两者同时存在会注册两个 daemon（不同 `daemon.id`？不——同一个 `~/.nontica/daemon.id`，同一 daemon_id 下两个进程会抢 claim）。**约束写进 README**：要用 autostart 就别在 desktop 里开「托管」——这在子任务 B 的「远程客户端模式」下天然成立（远程模式不拉本地 daemon）。本任务只写 README 提示，不做互斥。

## 8. 兼容与回滚

- 纯新增，无行为变化；`daemon start` 不带 `--foreground` 的提示文案变化是唯一可见改动。
- 回滚 = revert；已注册的 unit 文件可用 `nontica daemon autostart disable` 清理（或手删）。

## 9. 取舍

- 不做 Windows：父任务 D2 限定个人电脑 + 当前无 Windows 验收环境；seam 留着，后续加 `_windows.go` 即可。
- 不做 linger 自动开启：系统级变更（multica 同样只提示）。
- 不做日志轮转：控制范围；记入 README 已知限制。
- 标记检查用「首行注释」而非更复杂的解析：unit/desktop/plist 三种格式都能承载一行注释，且用户手写文件几乎不会碰巧含这行。

## 10. 实现后的修正（2026-11-27）

1. macOS 标记改为 plist 键 `ManagedBy = nontica-daemon-autostart`（§5 原写的 XML 注释方案弃用）：launchd 忽略未知键、`plutil` 重格式化不丢、`encoding/xml` 直读。plist 纯函数（内容 / 标记 / 命令解析）放在无 build tag 的 `daemon_autostart_plist.go`，单测可在 Linux 跑。
2. macOS `enable` 不 `launchctl bootstrap`（会立即启动，违反 D5）；只做 best-effort `launchctl enable gui/<uid>/<label>`。`autostart start` 在 macOS 用 `launchctl kickstart -k`（替代 §5 原文的「仅 systemd」——四个平台 seam 都实现 start，other 返回不支持）。
3. Linux：`systemdAvailable` 是 seam 变量（`exec.LookPath` 不经 `execCommand`）；**无 systemd 时完全不写 unit 文件**，只写 XDG；有 systemd 时清掉旧 XDG 项。`platformReadAutostart` 对无标记文件返回 `Managed=false` + `Note=errAutostartUnmanaged`。
4. `platformStartAutostart` 先 `systemctl --user reset-failed` 再 `restart`（start-limit 后 restart 会被拒）。
5. `enable` 输出「已写入」vs「已是最新，未改动」取决于 unit 内容是否变化；PATH 快照随注册 shell 变化时会被重写（设计行为，README 已说明 PATH 被冻结）。
6. `autostartState.Mechanism` 不再有空串：Linux 永远先报 `systemd`（即使最终写的是 XDG，只有无 systemd 时报 `xdg-autostart`）。
7. `disable` 在有 systemd 时无条件调 `systemctl --user disable`：只检查 `default.target.wants` 会漏掉链接在其它 target 下的情况（审查 S2）。systemd 主机上的 XDG 项一律视为 stale（`status` 不报 enabled，`enable` 删除）。
8. XDG `Exec=` 的 PATH 词改用 `xdgExecArg`（原来手写 Replacer 只转义 `\` 与 `"`，与其它词口径不一致）；`systemdEscapeEnvValue` 补 `"` 转义（审查 B1/S1）。
9. `PathEnv == ""` 时省略 `Environment=` 与 XDG 的 PATH 词，避免把 pi 藏起来（对齐 multica）。
10. `enable` 提示按 `Mechanism` 分支；所有平台写 / 删失败经 `autostartErrWithPath` 带上文件路径。
11. `disable` 是 all-or-nothing：预检 unit 与 XDG 两个文件都必须「缺失或带标记」，否则整体拒绝（真机复跑发现原来会先删 unit 再在 XDG 上报错，留下半完成状态）；执行顺序 `systemctl disable` → 删 unit → 删 XDG。
