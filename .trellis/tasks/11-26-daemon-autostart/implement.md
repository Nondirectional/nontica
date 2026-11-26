# Implement — daemon 后台常驻

## 前置

- `make build` 通过；本机是 Linux + systemd user（`systemctl --user` 可用）。
- 有可用的 server（`make run-server` 或 desktop 托管）用于 AC2 的端到端。

## M1 命令骨架 + spec（`daemon_autostart.go`）

- [ ] 定义 `autostartSpec` / `autostartState` / 平台 seam var / `autostartMarker` / `errAutostartUnmanaged` / `errAutostartUnsupported`。
- [ ] `newDaemonAutostartCmd()` 注册 enable / disable / status / start；`--config` / `--json` flag。
- [ ] `buildAutostartSpec(configPath string) (autostartSpec, error)`：`os.Executable` + `filepath.Abs` + PATH。
- [ ] `daemon start` 非 foreground 提示改为「后台常驻请用 nontica daemon autostart enable」。
- [ ] 单测：`buildAutostartSpec` 带/不带 `--config`（相对路径 → 绝对路径）。
- 验证：`go build ./... && go vet ./...`；`go test ./cmd/nontica/`。
- 回滚点：单独提交。

## M2 Linux systemd / XDG（`daemon_autostart_linux.go`）

- [ ] `systemdUnitPath()` / `systemdUnitContent(spec)` / `xdgAutostartPath()` / `xdgContent(spec)`。
- [ ] `writeSystemdAutostart` / `writeXdgAutostart` / `platformRemoveAutostart` / `platformReadAutostart` / `lingerNote` / `platformStart`。
- [ ] `commandRunner` 接口 + 默认实现；seam 全部可注入。
- [ ] 单测（用 `t.Setenv("HOME", tmp)` + 假 runner）：
  - enable 写入内容含标记 / 绝对路径 ExecStart / `Restart=always` / `WantedBy=default.target`；
  - 重复 enable 幂等（内容不变 → 不重写、runner 不被再次调用？——enable 命令仍应幂等调用，断言退出 0）；
  - 无标记同名文件 → `errAutostartUnmanaged` 且文件内容不变；
  - disable 删文件 + 调 `systemctl --user disable`；未注册 → no-op；
  - status 三态。
- [ ] 真机验证 AC1/AC2/AC3/AC4/AC5/AC6（见 prd）。
- 回滚点：单独提交。

## M3 macOS（`daemon_autostart_darwin.go`）

- [ ] plist 模板 + 标记 + enable/disable/read；`GOOS=darwin go vet ./cmd/nontica/` 必须通过。
- [ ] 单测（`GOOS=darwin` 下跑）：plist 含 Label / ProgramArguments / KeepAlive / RunAtLoad / 标记。
- 回滚点：单独提交。

## M4 other + README

- [ ] `daemon_autostart_other.go`：`platformAutostartSupported=false` + 错误。
- [ ] README：「快速开始」补 `daemon autostart enable/status/start/disable` 与 linger 说明；「已知限制」补「daemon.log 无轮转」。
- [ ] 全量质量门：`go build ./... && go vet ./... && golangci-lint run ./...`；`DATABASE_URL=… go test -race -count=1 ./...`。

## 风险文件 / 重点审查

- `cmd/nontica/daemon_autostart_linux.go` — 标记检查必须在写之前；`systemctl --user enable` 的错误要带 CombinedOutput。
- `cmd/nontica/daemon_autostart.go` — seam var 只在测试里替换，生产路径不可为 nil。
- 与 `cmd/nontica/daemon.go` 的 `newDaemonCmd()` 注册顺序：autostart 挂在 daemon 下。

## 提交策略

M1 → M2 → M3 → M4 各一个提交；M3 可与 M2 并行开发（不同文件）。
