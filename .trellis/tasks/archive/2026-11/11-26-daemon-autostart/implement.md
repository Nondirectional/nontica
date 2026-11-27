# Implement — daemon 后台常驻

## 前置

- `make build` 通过；本机是 Linux + systemd user（`systemctl --user` 可用）。
- 有可用的 server（`make run-server` 或 desktop 托管）用于 AC2 的端到端。

## M1 命令骨架 + spec（`daemon_autostart.go`）

- [x] 定义 `autostartSpec` / `autostartState` / 平台 seam var / `autostartMarker` / `errAutostartUnmanaged` / `errAutostartUnsupported`。
- [x] `newDaemonAutostartCmd()` 注册 enable / disable / status / start；`--config` / `--json` flag。
- [x] `buildAutostartSpec(configPath string) (autostartSpec, error)`：`os.Executable` + `filepath.Abs` + PATH。
- [x] `daemon start` 非 foreground 提示改为「后台常驻请用 nontica daemon autostart enable」。
- [x] 单测：`buildAutostartSpec` 带/不带 `--config`（相对路径 → 绝对路径）。
- 验证：`go build ./... && go vet ./...`；`go test ./cmd/nontica/`。
- 回滚点：单独提交。

## M2 Linux systemd / XDG（`daemon_autostart_linux.go`）

- [x] `systemdUnitPath()` / `systemdUnitContent(spec)` / `xdgAutostartPath()` / `xdgContent(spec)`。
- [x] `writeSystemdAutostart` / `writeXdgAutostart` / `platformRemoveAutostart` / `platformReadAutostart` / `lingerNote` / `platformStart`。
- [x] `commandRunner` 接口 + 默认实现；seam 全部可注入。
- [x] 单测（用 `t.Setenv("HOME", tmp)` + 假 runner）：
  - enable 写入内容含标记 / 绝对路径 ExecStart / `Restart=on-failure` / `WantedBy=default.target`；
  - 重复 enable 幂等（内容不变 → 不重写、runner 不被再次调用？——enable 命令仍应幂等调用，断言退出 0）；
  - 无标记同名文件 → `errAutostartUnmanaged` 且文件内容不变；
  - disable 删文件 + 调 `systemctl --user disable`；未注册 → no-op；
  - status 三态。
- [x] 真机验证 AC1/AC2/AC3/AC4/AC5/AC6（见 prd）。
- 回滚点：单独提交。

## M3 macOS（`daemon_autostart_darwin.go`）

- [x] plist 模板 + 标记 + enable/disable/read；`GOOS=darwin go vet ./cmd/nontica/` 必须通过。
- [x] 单测（`GOOS=darwin` 下跑）：plist 含 Label / ProgramArguments / KeepAlive / RunAtLoad / 标记。
- 回滚点：单独提交。

## M4 other + README

- [x] `daemon_autostart_other.go`：`platformAutostartSupported=false` + 错误。
- [x] README：「快速开始」补 `daemon autostart enable/status/start/disable` 与 linger 说明；「已知限制」补「daemon.log 无轮转」。
- [x] 全量质量门：`go build ./... && go vet ./... && golangci-lint run ./...`；`DATABASE_URL=… go test -race -count=1 ./...`。

## 风险文件 / 重点审查

- `cmd/nontica/daemon_autostart_linux.go` — 标记检查必须在写之前；`systemctl --user enable` 的错误要带 CombinedOutput。
- `cmd/nontica/daemon_autostart.go` — seam var 只在测试里替换，生产路径不可为 nil。
- 与 `cmd/nontica/daemon.go` 的 `newDaemonCmd()` 注册顺序：autostart 挂在 daemon 下。

## 提交策略

M1 → M2 → M3 → M4 各一个提交；M3 可与 M2 并行开发（不同文件）。

## 验收记录（2026-11-27，本机 Linux + systemd user，Linger=yes）

| AC | 结果 | 证据 |
|---|---|---|
| AC1 enable 写 unit + wants 链接，不启动 | ✅ | `已写入 …/nontica-daemon.service（systemd）`；`systemctl --user is-enabled` = enabled；`default.target.wants/nontica-daemon.service -> unit`；`systemd-analyze --user verify` exit 0；`is-active` = inactive。**重启未执行**（用户决定是否重启开发机）：unit 文件 + wants 链接是持久化文件，`daemon-reload` + `restart` 从冷状态成功等价于登录时被拉起。 |
| AC2 start → daemon 注册 | ✅ | `autostart start` → active，MainPID 379612；`daemon.log` 出现 `daemon registered … runtimes=1`；`/api/runtimes`（18097）显示 `status: online`。 |
| AC3 server 晚起不触发限流 | ✅ 代码核对 | `registerWithRetry` 无限重试（`internal/daemon/daemon.go:242-258`），进程不退出即不消耗 `StartLimitBurst`。 |
| AC4 kill -9 自动重启 | ✅ | `kill -9 379612` → 7s 内 `is-active`=active、MainPID 变 379667、`NRestarts=1`。 |
| AC5 重复 enable 幂等 | ✅ | 同一 shell 环境下第二次 `enable` 输出「已是最新，未改动」，`systemctl --user enable` 仍被调用（幂等）。**PATH 快照不同时 unit 会重写**（`Environment="PATH=…"` 来自注册时的 shell），这是设计行为。 |
| AC6 disable 清理 + 外来文件保护 | ✅ | `已移除 …`；`is-enabled`=not-found；wants 链接消失；unit 文件消失。预置无标记 `nontica-daemon.service` 后 `enable`/`disable` 均报 `existing file is not managed by nontica; refusing to overwrite or remove it` 退出 1，文件内容原样保留。 |
| AC7 status --json | ✅ | 未注册：`{"enabled":false,"mechanism":"systemd","location":"…"}`（`present`/`managed`/`command` omitted）；已注册含 `present/managed/command`。 |
| AC8 质量门 | ✅ | `go build/vet` OK；`golangci-lint run ./...` 0 issues；`go test -race ./cmd/nontica/` 20 passed（审查修复后）；`CGO_ENABLED=0 GOOS=darwin go test -c` 编译通过；`GOOS=windows go vet` 通过。 |
| AC9 `daemon start` 提示 | ✅ | `提示：daemon 只能前台运行 (press Ctrl-C to stop)；要后台常驻请执行 nontica daemon autostart enable`。 |
| macOS（M3） | ⚠️ 未真机 | plist 内容 / 标记 / 命令解析有单测（Linux 可跑）；`launchctl kickstart -k` 路径只经 vet，未在 mac 上验证。 |

### 审查 / 实现期修正
- **design §5 的 XML 注释标记 → 改为 `ManagedBy=nontica-daemon-autostart` plist 键**（multica 同款）：launchd 忽略未知键，`plutil` 重格式化不会丢，`encoding/xml` 可直接读；XML 注释在 DOCTYPE 与 `<plist>` 之间的可移植性不确定。
- **macOS enable 不做 `launchctl bootstrap`**：bootstrap 会立即启动进程，与 D5「enable 不 start」冲突；改为 best-effort `launchctl enable`（清掉可能的 per-label disable）。`start` 子命令在 macOS 用 `launchctl kickstart -k`。
- **`systemdAvailable` 改为 seam 变量**：`exec.LookPath` 不经 `execCommand` seam，单测无法选择 systemd/XDG 路径。
- **无 systemd 时不再写 unit 文件**：`~/.config/systemd/user/` 下的 unit 没人加载，只写 XDG `.desktop`；有 systemd 时顺带删掉旧的 XDG 项。
- **`autostart start` 先 `reset-failed`**：撞到 start limit 的 unit 拒绝 `restart`。
- plist 加了 `KeepAlive=true`（design §5 原样）；注意这意味着 `nontica daemon` 退出 0 也会被拉起，mac 上「停止」只能 `launchctl bootout`。

### trellis-check 审查处置（2026-11-27 第二轮）
- **B1 已修**：`systemdEscapeEnvValue` 补 `"` → `\"`（原来 PATH 含 `"` 会让 `Environment=` 赋值提前结束、余下内容被当指令）；`TestSystemdUnitContent_EscapesAndEmptyPath` 钉死 `PATH=/a"b:\c` 的输出。
- **S1 已修**：XDG `Exec=` 的 PATH 词改走 `xdgExecArg`（与二进制 / 参数同一套转义）；输出形态变为 `Exec=env PATH=/usr/bin …`（无保留字符不加引号）或 `Exec=env "PATH=/a b" …`。
- **S2 已修**：`disable` 在有 systemd 时**无条件** `systemctl --user disable`（wants 链接可能在别的 target 下，`systemctl disable` 会清所有）；`TestLinuxDisable_WhenLinkedElsewhere` 把链接挪到 `graphical-session.target.wants` 验证。
- **S3 已修**：systemd 主机上的旧 XDG 项 `status` 报 `Enabled=false`（下次 enable 会删它）；`TestLinuxStaleXdgEntryOnSystemdHost`。
- **S4 已修**：`disable` 遇到无标记 XDG 文件同样返回 `errAutostartUnmanaged`（与 unit 路径对称），文件保留。
- **S5 已修**：`enable` 提示按机制分支——systemd 提示 `autostart start`，XDG 提示「下次登录桌面会话时自动启动 … 手动 `nontica daemon start --foreground`」。
- **N1 已修**：新增 `autostartErrWithPath`，enable / disable 失败时错误信息带被拒绝文件的绝对路径（保留 `errors.Is`）。
- **N2 已修**：只删 XDG 项时 `state.Location` 指向 XDG 文件。
- **N5 已修**：`PathEnv == ""` 时 unit 省略 `Environment=` 行（沿用 manager 默认 PATH），XDG 省略 PATH 词；测试覆盖。
- **N3/N4 记录不修**：macOS `Enabled` 仅凭 plist 存在（不查 `launchctl print-disabled`），写入 spec；darwin 不认 `XDG_CONFIG_HOME`（无影响）。
- **N6 已修**：README 已知限制的日志说明改准确。
- **真机复跑发现并修复**：`disable` 原来先删 unit 再清 XDG，遇到无标记 XDG 文件时报「拒绝」但 unit 已经没了（半完成）。改为 **all-or-nothing**：先用 `removeManagedFileChecked` 预检两个文件（缺失或有标记才通过），任一外来即整体拒绝、什么都不动；顺序固定为 `systemctl disable` → 删 unit → 删 XDG（先删文件会让 systemctl 报 `Unit file … does not exist`，第一版重构踩了这个坑）。`TestLinuxStaleXdgEntryOnSystemdHost` 断言拒绝后 unit 仍 enabled；真机复跑：外来 XDG 时 `exit=1` 且 `is-enabled` 仍 enabled，清掉后 `disable` 干净退出，再 `disable` 报「未注册，无需移除」。
- 测试从 14 个增至 20 个；`go test -race`、跨 GOOS vet / test -c 全过。

### 踩坑
- 用 `write` 工具一次性生成 ~270 行 Go 文件时模型输出崩坏成乱码（整文件作废）；改为 heredoc 分 3 段写入、每段后 `gofmt -l` + `go vet`。
- fake systemctl 的 `args[2]` 是 unit 名不是 action（`systemctl --user enable <unit>`），action 在 `args[1]`。
- `golangci-lint` 的 govet `shadow` 会抓 `if _, err := …` 内层声明，改用命名不同的变量。
