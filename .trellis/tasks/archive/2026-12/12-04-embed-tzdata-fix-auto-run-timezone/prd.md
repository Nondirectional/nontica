# 修复生产容器中闲时自动推进时区校验失败（嵌入 time/tzdata）

## Goal

让生产环境（alpine 容器里的静态 `nontica-server`）能够保存并执行 workspace 的闲时自动推进配置：任何 IANA 时区（如 `Asia/Shanghai`）都不再报 `auto_run_config: unknown timezone "Asia/Shanghai"`，调度器在容器里也能按配置时区判定闲时。

## Background

- 用户在桌面端「闲时推进设置」对话框保存时报错：`配置保存出错：auto_run_config: unknown timezone "Asia/Shanghai"`。
- 根因已复现（m00039）：生产镜像 `deploy/prod/Dockerfile` 是 `FROM alpine:3.22` 且**没有 `tzdata` 包**；二进制由 `scripts/deploy.sh` 以 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` 交叉编译，**也没有嵌入 `time/tzdata`**。Go 的 `time.LoadLocation` 在容器里找不到 `/usr/share/zoneinfo`，返回 `unknown time zone Asia/Shanghai`。
  - 复现结果：同一配方下，镜像不装 tzdata → `LoadLocation("Asia/Shanghai") err=unknown time zone Asia/Shanghai`；`apk add tzdata` 后 → `err=<nil>`。
  - 本地 macOS / dev 环境有系统 zoneinfo，所以 `go test` 全绿、只在生产容器里失败。
- 校验入口：`internal/handler/autorun.go:148-150` `validateAutoRunConfig` 调 `time.LoadLocation(tz)`。
- 调度判定：`internal/handler/autorun.go:59-63` `IsIdleAt` 在 `LoadLocation` 失败时**静默**返回 `false`（永不闲时），无任何日志；只有 `AutoRunTick`（`autorun.go:250-253`）先调 `validateAutoRunConfig` 才会把坏配置报出来。
- 二进制构建入口（三处，需全部覆盖）：
  - `cmd/server/main.go`（`deploy.sh:254`，生产 server）
  - `cmd/migrate/main.go`（`deploy.sh:255`，生产 migrate）
  - `cmd/nontica/main.go`（`deploy.sh:442` 交叉编译 runtime daemon；也是 `Makefile:37` / `scripts/dev.sh` 的 `desktop/bin/nontica`）
- 项目规范：`.trellis/spec/backend/deployment-guidelines.md:22` 明确生产镜像 = `alpine:3.22` + COPY 静态二进制；服务器上没有 Go 工具链；`deploy.sh` 自带交叉编译。

## Requirements

- **R1 嵌入 tzdata（推荐方案 A）**：在 `cmd/server`、`cmd/migrate`、`cmd/nontica` 三个 `package main` 入口各加 `import _ "time/tzdata"`（匿名导入，Go 1.15+），把 IANA 时区数据库嵌进每个二进制；不改 Dockerfile、不改 `deploy.sh`。
- **R2 修复 `IsIdleAt` 静默失败**：`LoadLocation` 失败时记录一条 `slog.Warn`（含 `timezone` 与 `error`），然后仍返回 `false`（保持「坏时区 = 永不闲时」的现有语义与测试）。
- **R3 回归测试**：在 `internal/handler` 新增一个测试，证明在「系统没有 zoneinfo」的条件下 `validateAutoRunConfig` 对 `Asia/Shanghai` 仍成功。测试通过 `t.Setenv("ZONEINFO", <不存在的目录>)` + 重新构建/调用方式让 Go 走嵌入数据库路径，不依赖 Docker。
- **R4 文档**：
  - `.trellis/spec/backend/deployment-guidelines.md` 在「`FROM alpine:3.22` + COPY 静态二进制」事实旁加一句：镜像不含 tzdata，所有 `package main` 必须匿名导入 `time/tzdata`，否则 `time.LoadLocation` 在容器里失败（本任务为 precedent）。
  - `README.md` 闲时自动推进段落（第 132 行）末尾加一句说明时区来源（IANA 名称嵌入二进制，与宿主/容器 tzdata 无关）。

## Acceptance Criteria

- [ ] **AC1** `rg -n '_ "time/tzdata"' cmd/server/main.go cmd/migrate/main.go cmd/nontica/main.go` 三处均命中。
- [ ] **AC2** `ZONEINFO=/nonexistent go test ./internal/handler/ -run 'AutoRun|IsIdleAt|TZ'` 通过，其中新增的回归测试在**未**加 tzdata 导入时会失败（红→绿可验证）。
- [ ] **AC3** 交叉编译产物验证：`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/x ./cmd/server && strings /tmp/x | grep -c 'Asia/Shanghai'` 输出 ≥ 1（嵌入成功）。
- [ ] **AC4** `go build ./... && go vet ./...` 通过；`go test ./internal/handler/ ./cmd/...` 通过。
- [ ] **AC5** 读者能从 deployment-guidelines.md 找到「镜像无 tzdata → 必须嵌 tzdata」的规则；README 闲时自动推进段落提到时区来源。
- [ ] **AC6** （部署后，可选）生产桌面端保存 `Asia/Shanghai` 时区配置成功，不再报 `unknown timezone`。

## Out of Scope

- 不改 Dockerfile 加 `apk add tzdata`（方案 B）——嵌入 tzdata 已足够，且 daemon 跑在宿主机上不受益。
- 不改桌面端 UI / `desktop/src/renderer/src/lib/autoRun.ts` 的判定逻辑（已有 Go 对等测试）。
- 不做用户时区选择之外的任何产品功能（原请求「自动推进的时间区间需要能在 UI 上配置」已由现有 `IdleAutoRunDialog` 满足，本任务只修保存失败）。

## Notes

- 决策记录：用户 (m00040) 同意「按推荐方案来」= 方案 A（嵌入 tzdata）+ 修 `IsIdleAt` 静默失败。
- 部署不在本任务自动化范围内：代码合入后由用户执行 `make deploy` / `make deploy-daemon`。
- 二进制体积：嵌入 tzdata 约 +450KB/二进制，可接受。
