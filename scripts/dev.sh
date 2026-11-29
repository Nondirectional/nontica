#!/usr/bin/env bash
# scripts/dev.sh — nontica 本地开发一站式脚本（server / daemon / UI 的构建、重启、日志、测试）。
#
# 用法：./scripts/dev.sh <命令>
#
#   ui              重新构建二进制并重启桌面端（UI 自带托管 server + daemon）—— 最常用
#   restart         等同 ui
#   build           只构建 desktop/bin/{nontica-server,nontica,nontica-migrate}
#   stop            停掉桌面端及其托管的 server / daemon
#   status          看进程 / 端口 / 健康
#   log [server|daemon|ui|all]   跟踪日志（默认 all = ~/.nontica/desktop.log）
#   server          用 go run 单独起一个 server（:8080，不依赖 UI）
#   daemon          用 go run 单独起一个 daemon（需 ~/.nontica/dev-daemon.yaml，见下）
#   db-up / db-down 本地 Postgres（docker，:5433）
#   migrate / migrate-down
#   sqlc            改了 pkg/db/queries/*.sql 后重新生成
#   test [go|ui]    全量测试（默认两者都跑）
#   check           gofmt + vet + golangci-lint + tsc（提交前的最小门禁）
#   sh              进入已经导好环境变量的 shell
#
# 环境（脚本会自动补 PATH，也可提前 export 覆盖）：
#   PATH            += /usr/local/go/bin:$HOME/go/bin:$HOME/.nvm/versions/node/v24.11.1/bin
#   DATABASE_URL      默认 postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable
#   PORT              单独起 server 时的端口，默认 8080
#   DEV_PIDFILE       默认 /tmp/nontica-desktop/dev.pid
#
# 日志与进程：
#   UI (electron-vite dev) 的输出 → /tmp/nontica-desktop/dev.log；pid → $DEV_PIDFILE
#   server / daemon 的输出      → ~/.nontica/desktop.log（UI 右上「日志」看到的也是它）

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# ---------- 环境 ----------
export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin:$HOME/.nvm/versions/node/v24.11.1/bin"
export DATABASE_URL="${DATABASE_URL:-postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable}"
PORT="${PORT:-8080}"
DEV_PIDFILE="${DEV_PIDFILE:-/tmp/nontica-desktop/dev.pid}"
DEV_LOG="${DEV_PIDFILE%.pid}.log"
DESKTOP_LOG="$HOME/.nontica/desktop.log"
DEV_DAEMON_YML="$HOME/.nontica/dev-daemon.yaml"
DAEMON_TOKEN="${DAEMON_TOKEN:-dev-token}"
HUMAN_TOKEN="${HUMAN_TOKEN:-}"

color() { printf '\033[%sm%s\033[0m' "$1" "$2"; }
info()  { echo "$(color '1;34' '▶') $*"; }
ok()    { echo "$(color '1;32' '✔') $*"; }
warn()  { echo "$(color '1;33' '⚠') $*" >&2; }
die()   { echo "$(color '1;31' '✘') $*" >&2; exit 1; }

need() { command -v "$1" >/dev/null 2>&1 || die "缺少命令 $1（检查 PATH）"; }
go_bin()   { need go; }
pnpm_bin() { need pnpm; need node; }

# ---------- 进程 ----------
ui_pid()          { [ -f "$DEV_PIDFILE" ] && cat "$DEV_PIDFILE" 2>/dev/null || true; }
ui_alive()        { local p; p="$(ui_pid)"; [ -n "$p" ] && kill -0 "$p" 2>/dev/null; }
server_pids()     { pgrep -f 'nontica-server( |$)|/cmd/server' || true; }
daemon_pids()     { pgrep -f 'nontica daemon start|/cmd/nontica daemon' || true; }
electron_pids()   { pgrep -f 'Electron.app/Contents/MacOS/Electron|electron-vite.js dev' || true; }

wait_until() { # wait_until <seconds> <description> <cmd...>
  local deadline=$((SECONDS + $1)) desc=$2; shift 2
  while ((SECONDS < deadline)); do
    if "$@" >/dev/null 2>&1; then ok "$desc"; return 0; fi
    sleep 1
  done
  warn "超时：$desc"; return 1
}

# 就绪判定只看本次启动之后追加到 desktop.log 的行（用起始行数做基线，避免被上一次的
# 「已启动」骗过），要求「nontica desktop 已启动」且其后出现「daemon registered」。
LOG_BASE_FILE="$HOME/.nontica/.dev-log-base"
desktop_ready() {
  [ -f "$DESKTOP_LOG" ] || return 1
  local base; base="$(cat "$LOG_BASE_FILE" 2>/dev/null || echo 0)"
  tail -n +"$((base + 1))" "$DESKTOP_LOG" | awk '/nontica desktop 已启动/{up=1} up && /daemon registered/{found=1} END{exit found?0:1}'
}
health_ok()     { curl -fsS "http://127.0.0.1:$PORT/api/health" 2>/dev/null | grep -q '"ok"'; }

cmd_stop() {
  info "停止桌面端及其托管的 server / daemon"
  local p; p="$(ui_pid)"
  if [ -n "$p" ]; then kill "$p" 2>/dev/null || true; fi
  pkill -f 'electron-vite.js dev' 2>/dev/null || true
  sleep 1
  pkill -f 'Electron.app/Contents/MacOS/Electron' 2>/dev/null || true
  sleep 1
  pkill -f 'nontica daemon start' 2>/dev/null || true
  pkill -f 'nontica-server' 2>/dev/null || true
  rm -f "$DEV_PIDFILE"
  ok "已停止"
}

cmd_build() {
  go_bin
  info "构建 desktop/bin/{nontica-server,nontica,nontica-migrate}"
  make build-desktop
  ok "构建完成：$(ls -la desktop/bin/ | awk '/nontica/{print $NF, $5}' | tr '\n' ' ')"
}

cmd_ui() {
  pnpm_bin; go_bin
  if ui_alive; then
    info "桌面端已在运行（pid $(ui_pid)），先重启"
  fi
  cmd_build
  cmd_stop
  mkdir -p "$(dirname "$DEV_PIDFILE")"
  : > "$DEV_LOG"
  mkdir -p "$HOME/.nontica"
  wc -l <"$DESKTOP_LOG" 2>/dev/null | tr -d ' ' >"$LOG_BASE_FILE" || echo 0 >"$LOG_BASE_FILE"
  info "启动桌面端（electron-vite dev）→ $DEV_LOG"
  # 用 setsid 风格的完全脱离：nohup + stdin 自 /dev/null + disown，避免本脚本退出时
  # 把 electron-vite 的进程树一起带走（bash 作业控制会向进程组发 SIGHUP）。
  nohup bash -c 'cd "$1" && exec pnpm dev' _ "$ROOT/desktop" </dev/null >"$DEV_LOG" 2>&1 &
  echo $! >"$DEV_PIDFILE"
  disown || true
  # electron-vite 需要先编译 main/preload/renderer，再由 supervisor 起 server 和 daemon
  wait_until 90 "桌面端就绪（server + daemon 已注册）" desktop_ready || {
    warn "最近日志："; tail -n 15 "$DESKTOP_LOG" 2>/dev/null || tail -n 15 "$DEV_LOG"; exit 1
  }
  cmd_status
}

cmd_status() {
  echo "桌面端 pid      : $(ui_pid || echo '-') $(ui_alive && echo '(运行中)' || echo '(未运行)')"
  echo "Electron/vite   : $(electron_pids | tr '\n' ' ')"
  echo "server pid      : $(server_pids | tr '\n' ' ')"
  echo "daemon pid      : $(daemon_pids | tr '\n' ' ')"
  if health_ok; then echo "健康检查        : http://127.0.0.1:$PORT/api/health ✔"; else echo "健康检查        : 未就绪（:$PORT 无响应）"; fi
  if command -v docker >/dev/null 2>&1 && docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^nontica-postgres$'; then
    echo "Postgres        : nontica-postgres 运行中 (:5433)"
  else
    echo "Postgres        : 未运行（./scripts/dev.sh db-up）"
  fi
  if [ -f "$DESKTOP_LOG" ]; then echo "桌面端日志      : $DESKTOP_LOG"; fi
  if [ -f "$DEV_LOG" ]; then echo "UI 控制台日志   : $DEV_LOG"; fi
}

cmd_log() {
  local what="${1:-all}"
  case "$what" in
    all)    tail -n 40 -f "$DESKTOP_LOG" ;;
    ui)     tail -n 40 -f "$DEV_LOG" ;;
    server) tail -n 0 -f "$DESKTOP_LOG" | grep --line-buffered -E '\[server\]' ;;
    daemon) tail -n 0 -f "$DESKTOP_LOG" | grep --line-buffered -E '\[daemon\]' ;;
    *) die "log: 未知参数 $what（all|ui|server|daemon）" ;;
  esac
}

# ---------- 单独起 server / daemon（不依赖 UI，便于调试 Go 代码） ----------
cmd_server() {
  go_bin
  info "go run ./cmd/server → 127.0.0.1:$PORT（Ctrl+C 停止）"
  DAEMON_TOKEN="$DAEMON_TOKEN" HUMAN_TOKEN="$HUMAN_TOKEN" PORT="$PORT" go run ./cmd/server
}

cmd_daemon() {
  go_bin
  if [ ! -f "$DEV_DAEMON_YML" ]; then
    info "写入 $DEV_DAEMON_YML（server_url http://127.0.0.1:$PORT，daemon_token $DAEMON_TOKEN）"
    cat >"$DEV_DAEMON_YML" <<EOF
server_url: http://127.0.0.1:$PORT
daemon_token: $DAEMON_TOKEN
human_token: $HUMAN_TOKEN
max_concurrent: 4
EOF
    chmod 600 "$DEV_DAEMON_YML"
  fi
  info "go run ./cmd/nontica daemon start --foreground --config $DEV_DAEMON_YML（Ctrl+C 停止）"
  go run ./cmd/nontica daemon start --foreground --config "$DEV_DAEMON_YML"
}

# ---------- 测试 / 门禁 ----------
cmd_test() {
  local what="${1:-all}"; go_bin; pnpm_bin
  if [[ "$what" == all || "$what" == go ]]; then
    info "go test -race ./..."
    go test -race -count=1 ./...
  fi
  if [[ "$what" == all || "$what" == ui ]]; then
    info "vitest"
    (cd desktop && pnpm exec vitest run)
  fi
}

cmd_check() {
  go_bin; pnpm_bin
  info "gofmt"; local f; f="$(gofmt -l cmd internal pkg)"; [ -z "$f" ] || { echo "$f"; die "gofmt 有未格式化文件"; }
  info "go build + vet"; go build ./... && go vet ./...
  info "golangci-lint"; if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else warn "未安装 golangci-lint，跳过"; fi
  info "tsc --noEmit"; (cd desktop && pnpm exec tsc --noEmit)
  ok "检查通过"
}

cmd_shell() {
  info "进入开发 shell（已导出 PATH / DATABASE_URL / PORT）；exit 退出"
  exec "${SHELL:-/bin/bash}"
}

usage() { sed -n '2,30p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

main() {
  [ -d "$ROOT/desktop" ] && [ -f "$ROOT/Makefile" ] || die "请在 nontica 仓库根目录下运行（scripts/dev.sh 需在仓库内）"
  local cmd="${1:-}"; [ $# -gt 0 ] && shift
  case "$cmd" in
    ui|restart) cmd_ui "$@" ;;
    build)      cmd_build "$@" ;;
    stop)       cmd_stop "$@" ;;
    status|st)  cmd_status "$@" ;;
    log|logs)   cmd_log "$@" ;;
    server)     cmd_server "$@" ;;
    daemon)     cmd_daemon "$@" ;;
    db-up)      docker compose -f deploy/docker-compose.yml up -d ;;
    db-down)    docker compose -f deploy/docker-compose.yml down ;;
    migrate)    go_bin; make migrate ;;
    migrate-down) go_bin; make migrate-down ;;
    sqlc)       go_bin; make sqlc ;;
    test)       cmd_test "$@" ;;
    check)      cmd_check "$@" ;;
    sh|shell)   cmd_shell "$@" ;;
    -h|--help|help|"") usage ;;
    *) die "未知命令 $cmd（--help 查看全部）" ;;
  esac
}

main "$@"
