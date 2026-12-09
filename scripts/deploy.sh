#!/usr/bin/env bash
# scripts/deploy.sh — nontica 一键部署（本地交叉编译 → rsync → 远端 compose up → Caddy 同步 → 健康验证）。
#
# 用法：./scripts/deploy.sh [命令]（无命令 = deploy）
#
#   deploy（默认）  幂等全流程：交叉编译 → 备份并 rsync 远端二进制 →
#                   docker compose up -d --build → Caddyfile 站点块同步 + reload
#                   → https://<域名>/api/health 验收
#   setup-remote    首次初始化：在服务器上生成 /opt/nontica/.env
#                   （POSTGRES_PASSWORD / DAEMON_TOKEN / HUMAN_TOKEN 用 openssl rand -hex 32，
#                    NONTICA_HOST 为你的域名；chmod 600；只回显一次，请立刻保存）
#   deploy-daemon   交叉编译 runtime daemon（cmd/nontica，linux/amd64）并滚动升级到 DAEMON_HOST：
#                   上传为 nontica.new → sha256 校验 → 备份旧二进制（保留 5 份）→ mv 换入
#                   → systemctl --user reset-failed + restart → 等待 journal 出现 daemon registered。
#                   回滚：ROLLBACK=previous ./scripts/deploy.sh deploy-daemon
#
# 环境变量：
#   ROLLBACK        =previous 时走回滚：跳过编译与 rsync，把远端最新的
#                   bin/backup-*/ 二进制拷回 bin/ 再 up（迁移只前滚，不自动 down）
#                   （deploy-daemon 同理：跳过编译与上传，恢复最新的 nontica.bak-*）
#   NONTICA_HOST    setup-remote 的对外域名；未设置则交互式询问
#   NONTICA_WORKSPACES_ROOT  setup-remote 写进 .env 的 workspaces 根（runtime daemon 机器上的
#                    ~/.nontica/workspaces 绝对路径）；未设置则交互式询问
#   DEPLOY_HOST     从 deploy/.deploy.local 读取（gitignored；样例
#                   deploy/.deploy.local.example）
#   DAEMON_HOST     同上，deploy-daemon 的目标机（runtime daemon，如 non@10.100.1.32）
#
# 远端布局：/opt/nontica/{Dockerfile,docker-compose.prod.yml,.env.example,
#           Caddyfile.nontica,bin/{nontica-server,nontica-migrate,backup-*/},
#           .env（服务器生成，永不 rsync）}
# 共享反代：/opt/non-erp/deploy/prod/Caddyfile 的 # BEGIN/END nontica 标记段由
#           本脚本幂等维护；caddy reload 先校验再生效，失败时旧配置继续运行，
#           ERP 站点不受影响。

# REMOTE_DIR 等常量在客户端展开后传给 ssh —— 本地/远端路径一致，属有意为之
# shellcheck disable=SC2029

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

DEPLOY_LOCAL="$ROOT/deploy/.deploy.local"
REMOTE_DIR=/opt/nontica
DIST="$ROOT/dist/linux-amd64"

color() { printf '\033[%sm%s\033[0m' "$1" "$2"; }
info()  { echo "$(color '1;34' '▶') $*"; }
ok()    { echo "$(color '1;32' '✔') $*"; }
warn()  { echo "$(color '1;33' '⚠') $*" >&2; }
die()   { echo "$(color '1;31' '✘') $*" >&2; exit 1; }
need()  { command -v "$1" >/dev/null 2>&1 || die "缺少命令 $1（检查 PATH）"; }

# 头注释块（第 2 行起、到首个非注释行之前）就是 --help 文本，按前缀计算范围，
# 加行不用手调 sed 区间。空行写成单独一个 `#`。
usage() {
  awk 'NR == 1 { next } !/^#/ { exit } { sub(/^# ?/, ""); print }' "${BASH_SOURCE[0]}"
}

# ---- 公共 ----------------------------------------------------------

# 部署目标：deploy/.deploy.local 里的一行 DEPLOY_HOST=root@<server>
deploy_host() {
  [ -f "$DEPLOY_LOCAL" ] || die "缺少 $DEPLOY_LOCAL —— cp deploy/.deploy.local.example deploy/.deploy.local 并填入 DEPLOY_HOST=root@<服务器>"
  local h
  h="$(grep -E '^DEPLOY_HOST=' "$DEPLOY_LOCAL" | head -1 | cut -d= -f2- | tr -d '[:space:]')"
  [ -n "$h" ] || die "$DEPLOY_LOCAL 中没有 DEPLOY_HOST=root@<server>"
  printf '%s' "$h"
}

# deploy-daemon 的目标机：deploy/.deploy.local 里的一行 DAEMON_HOST=<user>@<host>（runtime
# daemon 机器，systemd user unit nontica-daemon.service）。缺值在编译前就失败（同 .env 门禁）。
daemon_host() {
  [ -f "$DEPLOY_LOCAL" ] || die "DAEMON_HOST 未设置：请在 deploy/.deploy.local 中添加 DAEMON_HOST=<user>@<host>（runtime daemon 机器，例如 non@10.100.1.32）"
  local h
  h="$(grep -E '^DAEMON_HOST=' "$DEPLOY_LOCAL" | head -1 | cut -d= -f2- | tr -d '[:space:]')"
  [ -n "$h" ] || die "DAEMON_HOST 未设置：请在 deploy/.deploy.local 中添加 DAEMON_HOST=<user>@<host>（runtime daemon 机器，例如 non@10.100.1.32）"
  printf '%s' "$h"
}

# go 不一定在 PATH（直接调用本脚本时）；make 目标已导出 PATH，这里再自愈补齐
heal_go_path() {
  command -v go >/dev/null 2>&1 || export PATH="$PATH:/usr/local/go/bin:$HOME/go/bin"
  need go
}

# 版本注入（12-09-release-version-foundation）：与 Makefile 同规则 —— 只有 HEAD
# 恰好在 git tag（x.y.z，无 v 前缀）上且工作区干净才产出 tag 名；无 tag、距 tag
# 有 commit、工作区 dirty 三种情形统一为 dev。--dirty 命中时 git describe 退出码
# 仍为 0（输出带 -dirty 后缀），所以必须用 case 过滤而不是靠退出码。
compute_version() {
  local v
  v="$(git describe --tags --exact-match --dirty 2>/dev/null)" || v=""
  case "$v" in ''|*-dirty) echo dev;; *) echo "$v";; esac
}

# 三处交叉编译（server / migrate / daemon）共用的 ldflags：tag 写入
# nontica/internal/version.Version，短 commit 独立写入 .Commit（取不到时 unknown）。
compute_ldflags() {
  printf -- '-X nontica/internal/version.Version=%s -X nontica/internal/version.Commit=%s' \
    "$(compute_version)" "$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
}

valid_host() { [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]] || die "域名格式异常：$1"; }

# 从远端 .env 读 NONTICA_HOST（读不到就死给你看）
remote_nontica_host() {
  local host="$1" h
  h="$(ssh "$host" "grep '^NONTICA_HOST=' $REMOTE_DIR/.env | head -1 | cut -d= -f2-")"
  [ -n "$h" ] || die "远端 .env 缺少 NONTICA_HOST（服务器上 cat $REMOTE_DIR/.env 检查）"
  # 防御手改的 .env：该值要进 Caddy 的 sed 渲染，先过同一套域名格式校验
  # （挡住 /、&、反斜杠等会破坏 sed 表达式的字符）
  valid_host "$h"
  printf '%s' "$h"
}

# 健康验证：从服务器侧发起（ssh 远端 curl 公网域名）—— 走的是真实公网链路
# （DNS → 证书 → TLS → 反代 → server），且不受开发机本地代理 / fake-ip DNS 干扰
# （2026-12-01 实测：开发机透明代理把域名劫持到 198.18.x.x 导致本机 curl 必败，
# 而服务侧已 200）。~90s 重试；失败时给 DNS / 新域名 ACME 首签专属提示。
verify_health() {
  local host="$1" nontica_host="$2"
  info "健康验证 https://${nontica_host}/api/health（从服务器侧发起，最多 90s）"
  local deadline=$((SECONDS + 90))
  while ((SECONDS < deadline)); do
    ssh "$host" "curl -fsS --max-time 10 https://${nontica_host}/api/health" >/dev/null 2>&1 \
      && { ok "健康检查通过"; return 0; }
    sleep 3
  done
  cat >&2 <<HINT
✘ 健康验证失败（服务器侧 curl 公网域名），按顺序排查：
  1) DNS 是否生效：ssh $host "dig +short $nontica_host"   （应返回服务器公网 IP；新加的 A 记录可能未传播）
  2) 容器状态    ：ssh $host 'docker compose -f /opt/nontica/docker-compose.prod.yml ps'
                   （server 应 healthy；migrate 应 exited(0)；postgres 应 healthy）
  3) 反代链路    ：ssh $host 'docker exec non-erp-prod-caddy-1 wget -qO- http://nontica-server-1:8080/api/health'
                   与共享 Caddyfile 的 nontica 段；首签证书看 docker logs non-erp-prod-caddy-1
  4) 新域名首签  ：刚接入域名的首次 ACME 证书签发可能超过最初的 30s 窗口，栈往往在
                   稍后自愈 —— 重试 make deploy，或在服务器上手动 curl https://${nontica_host}/api/health
  5) 开发机代理  ：本机 curl 该域名若报 SSL_ERROR_SYSCALL / 返回 403，多半是本地透明代理
                   （fake-ip DNS 把域名劫持到 198.18.x.x）—— 与服务无关，以服务器侧结果为准
HINT
  return 1
}

# ---- setup-remote（首次初始化，幂等）-------------------------------

cmd_setup_remote() {
  local host; host="$(deploy_host)"
  need ssh
  local nontica_host="${NONTICA_HOST:-}"
  if [ -z "$nontica_host" ]; then
    read -r -p "nontica 对外域名（如 nontica.example.com）: " nontica_host
  fi
  valid_host "$nontica_host"
  # 无 project 对话的 cwd 由 server 推导（<root>/<workspace_id>），容器里 HOME=/root
  # 不可用，必须指向 runtime daemon 机器上的 ~/.nontica/workspaces（见 README）。
  local workspaces_root="${NONTICA_WORKSPACES_ROOT:-}"
  if [ -z "$workspaces_root" ]; then
    read -r -p "runtime daemon 机器上的 workspaces 根（如 /home/non/.nontica/workspaces）: " workspaces_root
  fi
  case "$workspaces_root" in
    /*) ;;
    *) die "NONTICA_WORKSPACES_ROOT 必须是绝对路径：$workspaces_root" ;;
  esac
  info "连接 $host 初始化 ${REMOTE_DIR}（.env 已存在则跳过，幂等）"
  warn "下面生成的三个 token 只显示这一次，请边看边存。"
  ssh "$host" bash -s "$nontica_host" "$workspaces_root" <<'REMOTE_SETUP'
set -euo pipefail
host="$1"
workspaces_root="$2"
mkdir -p /opt/nontica
if [ -f /opt/nontica/.env ]; then
  echo "已存在 /opt/nontica/.env —— 跳过生成（幂等）。"
  exit 0
fi
umask 077
{
  echo "POSTGRES_PASSWORD=$(openssl rand -hex 32)"
  echo "DAEMON_TOKEN=$(openssl rand -hex 32)"
  echo "HUMAN_TOKEN=$(openssl rand -hex 32)"
  echo "NONTICA_HOST=$host"
  echo "NONTICA_WORKSPACES_ROOT=$workspaces_root"
} > /opt/nontica/.env
chmod 600 /opt/nontica/.env
echo "---- /opt/nontica/.env（只显示这一次）----"
cat /opt/nontica/.env
echo "-------------------------------------------"
REMOTE_SETUP
  ok "把上面三个值存进密码管理器；然后加 DNS A 记录：$nontica_host → 服务器 IP"
  ok "下一步：make deploy"
}

# ---- Caddy 站点块同步（幂等）---------------------------------------

# 渲染 Caddyfile.nontica（__NONTICA_HOST__ ← 域名）并同步进共享 Caddyfile：
# 无标记 → 时间戳备份后追加整段；有标记且内容有变化 → 备份后只替换标记段；
# 无变化 → 直接跳过（不备份、不 reload）。覆写必须原地写（cat >），因为共享
# Caddyfile 被 bind mount 进 caddy 容器 —— mv 换 inode 后容器内看不到新内容。
sync_caddy() {
  local host="$1" nontica_host="$2"
  info "同步 Caddy 站点块（${nontica_host} → nontica-server-1:8080）"
  ssh "$host" bash -s "$nontica_host" <<'REMOTE_CADDY' \
    || die "Caddy 同步/reload 失败（上方为远端输出；reload 校验失败时旧配置继续服务、ERP 不受影响，修复后重跑 make deploy）"
set -euo pipefail
host="$1"
tpl="/opt/nontica/Caddyfile.nontica"
caddyfile="/opt/non-erp/deploy/prod/Caddyfile"
container="non-erp-prod-caddy-1"
[ -f "$tpl" ] || { echo "缺少 ${tpl}（先完整跑一次 deploy）" >&2; exit 1; }
[ -f "$caddyfile" ] || { echo "缺少共享 Caddyfile：$caddyfile" >&2; exit 1; }

span() { awk '/^# BEGIN nontica$/{inp=1} inp{print} /^# END nontica$/{inp=0}' "$1"; }
rendered="$(mktemp /tmp/nontica-caddy.XXXXXX)"
merged="$(mktemp /tmp/nontica-caddy.XXXXXX)"
trap 'rm -f "$rendered" "$merged"' EXIT

sed "s/__NONTICA_HOST__/${host}/g" "$tpl" > "$rendered"

b="$(grep -c '^# BEGIN nontica$' "$caddyfile" || true)"
e="$(grep -c '^# END nontica$' "$caddyfile" || true)"
if [ "$b" -eq 0 ] && [ "$e" -eq 0 ]; then
  cp -a "$caddyfile" "${caddyfile}.bak-nontica-$(date +%Y%m%d-%H%M%S)"
  { cat "$caddyfile"; echo; cat "$rendered"; } > "$merged"
  echo "已追加 nontica 站点块（首次接入，已做时间戳备份）"
elif [ "$b" -eq 1 ] && [ "$e" -eq 1 ]; then
  bl="$(grep -n '^# BEGIN nontica$' "$caddyfile" | cut -d: -f1)"
  el="$(grep -n '^# END nontica$' "$caddyfile" | cut -d: -f1)"
  [ "$bl" -lt "$el" ] || { echo "nontica 标记顺序异常（END 在 BEGIN 前），请手工检查 $caddyfile" >&2; exit 1; }
  if [ "$(span "$caddyfile")" = "$(span "$rendered")" ]; then
    echo "nontica 段无变化，跳过 reload"
    exit 0
  fi
  cp -a "$caddyfile" "${caddyfile}.bak-nontica-$(date +%Y%m%d-%H%M%S)"
  awk -v spanf="$rendered" '
    /^# BEGIN nontica$/ { inp=1; while ((getline l < spanf) > 0) print l; next }
    /^# END nontica$/   { inp=0; next }
    !inp { print }
  ' "$caddyfile" > "$merged"
  echo "已更新 nontica 站点块"
else
  echo "Caddyfile 的 nontica 标记数量异常（BEGIN=${b} END=${e}），请手工检查 $caddyfile" >&2
  exit 1
fi
# 原地覆写（保 inode，bind mount 才能生效）
cat "$merged" > "$caddyfile"
docker exec "$container" caddy reload --config /etc/caddy/Caddyfile
echo "caddy reload 完成"
REMOTE_CADDY
  ok "Caddy 站点块同步完成（无变化时自动跳过 reload）"
}

# ---- deploy（默认）-------------------------------------------------

cmd_deploy() {
  local host; host="$(deploy_host)"
  need ssh; need rsync; need curl
  if [ "${ROLLBACK:-}" = "previous" ]; then
    cmd_rollback "$host"
    return
  fi
  heal_go_path

  # 1. .env 门禁（setup-remote 的产物；rsync 永不覆盖它）——先于编译检查，
  #    服务器缺 .env 时快速失败，不白编译、不白推 ~40MB 二进制
  ssh "$host" "test -f $REMOTE_DIR/.env" \
    || die "服务器上没有 $REMOTE_DIR/.env —— 先运行 make deploy-setup"

  # 2. 交叉编译：CGO_ENABLED=0 静态 linux/amd64，服务器上零编译负载；
  #    ldflags 把 tag / commit 注入 internal/version（与 Makefile 同规则）
  info "交叉编译 → $DIST/"
  mkdir -p "$DIST"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(compute_ldflags)" -o "$DIST/nontica-server" ./cmd/server
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(compute_ldflags)" -o "$DIST/nontica-migrate" ./cmd/migrate

  # 3. 覆盖前先备份远端旧二进制（ROLLBACK=previous 的回滚材料）
  info "备份远端旧二进制"
  ssh "$host" bash -s <<'REMOTE_BACKUP'
set -euo pipefail
mkdir -p /opt/nontica/bin
cd /opt/nontica
if compgen -G 'bin/nontica-*' >/dev/null; then
  b="bin/backup-$(date +%Y%m%d-%H%M%S)"
  mkdir -p "$b"
  cp -a bin/nontica-* "$b/"
  echo "已备份 → /opt/nontica/$b"
  # 备份轮转：目录名即时间戳，字典序=时间序；只保留最新 5 份（不足 5 份则不删）
  set -- bin/backup-*/
  while [ "$#" -gt 5 ]; do
    rm -rf "$1"
    echo "已清理旧备份 → /opt/nontica/${1%/}"
    shift
  done
else
  echo "远端没有旧二进制（首次部署），跳过备份"
fi
REMOTE_BACKUP
  info "rsync 二进制 + 部署文件 → $host:$REMOTE_DIR/"
  rsync -a "$DIST/" "$host:$REMOTE_DIR/bin/"
  rsync -a \
    deploy/prod/Dockerfile \
    deploy/prod/docker-compose.prod.yml \
    deploy/prod/.env.example \
    deploy/prod/Caddyfile.nontica \
    "$host:$REMOTE_DIR/"

  # 4. compose up（migrate 先跑完且 exit 0，server 才会被拉起）
  info "远端 docker compose up -d --build"
  ssh "$host" "docker compose -f $REMOTE_DIR/docker-compose.prod.yml --env-file $REMOTE_DIR/.env up -d --build" \
    || die "compose up 失败（上方为远端输出；postgres 数据卷不受影响，修复后重跑 make deploy）"

  # 5. Caddy 站点块同步 + reload（幂等）
  local nontica_host
  nontica_host="$(remote_nontica_host "$host")"
  sync_caddy "$host" "$nontica_host"

  # 6. 对外健康验证（DNS / 容器 / 反代任何一环断了都会在这里暴露）
  verify_health "$host" "$nontica_host" || exit 1

  ok "部署完成"
  echo
  echo "  服务状态 : ssh $host docker compose -f $REMOTE_DIR/docker-compose.prod.yml --env-file $REMOTE_DIR/.env ps"
  echo "  健康端点 : https://$nontica_host/api/health"
  echo "  跟日志   : ssh $host docker logs -f nontica-server-1"
  echo "  幂等提示 : make deploy 可随时重跑（数据卷保留 / 迁移幂等 / Caddy 无变化不 reload）"
}

# ---- ROLLBACK=previous ----------------------------------------------

cmd_rollback() {
  local host="$1"
  info "ROLLBACK=previous：跳过编译与 rsync，恢复远端最新备份的二进制"
  ssh "$host" "test -f $REMOTE_DIR/.env" \
    || die "服务器上没有 $REMOTE_DIR/.env —— 无法回滚（先 make deploy-setup）"
  ssh "$host" bash -s <<'REMOTE_RB' || die "回滚失败（上方为远端输出）"
set -euo pipefail
cd /opt/nontica
latest=""
for d in bin/backup-*/; do
  [ -d "$d" ] && latest="$d"
done
[ -n "$latest" ] || { echo "没有 bin/backup-* 可回滚" >&2; exit 1; }
echo "回滚源：/opt/nontica/$latest"
cp -a "${latest}nontica-server" bin/ \
  || { echo "备份内容不完整：${latest} 缺 nontica-server" >&2; exit 1; }
cp -a "${latest}nontica-migrate" bin/ \
  || { echo "备份内容不完整：${latest} 缺 nontica-migrate" >&2; exit 1; }
docker compose -f docker-compose.prod.yml --env-file .env up -d --build
REMOTE_RB
  local nontica_host
  nontica_host="$(remote_nontica_host "$host")"
  verify_health "$host" "$nontica_host" || exit 1
  ok "回滚完成。注意：数据结构只前滚不回退（需要的话手动 migrate -down，见 deploy/prod/README.md）"
}

# ---- deploy-daemon（runtime daemon 升级）----------------------------

DAEMON_UNIT=nontica-daemon.service
DAEMON_SSH_OPTS=(-o BatchMode=yes -o ConnectTimeout=10)

# 等待 daemon 重新注册：unit 先要 active，然后 60s 内 journalctl 里要出现本次重启之后的
# `daemon registered` / `daemon re-registered`（probeBackend 先跑，注册行晚于进程启动，
# 所以不能只看 active）。每次轮询一次 ssh 同时取回 active 状态与注册行。
wait_daemon_registered() {
  local host="$1" restart_epoch="$2" state line out deadline ssh_failures=0
  info "等待 ${DAEMON_UNIT} 重新注册（最多 60s）"
  deadline=$((SECONDS + 60))
  while ((SECONDS < deadline)); do
    out="$(ssh "${DAEMON_SSH_OPTS[@]}" "$host" bash -s -- "$restart_epoch" <<'REMOTE_POLL'
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
state="$(systemctl --user is-active nontica-daemon.service 2>/dev/null || true)"
line="$(journalctl --user -u nontica-daemon --since "@$1" --no-pager -o cat 2>/dev/null | grep -E 'msg="daemon (re-)?registered"' | tail -n 1)"
printf 'state=%s\n' "$state"
printf 'line=%s\n' "$line"
REMOTE_POLL
)" || true
    state="$(printf '%s\n' "$out" | sed -n 's/^state=//p')"
    line="$(printf '%s\n' "$out" | sed -n 's/^line=//p')"
    if [ -z "$out" ]; then
      # ssh 整体失败（网络/密钥）时 out 为空；不提示会静默等满 60s
      ssh_failures=$((ssh_failures + 1))
      warn "ssh $host 失败，重试中（${ssh_failures}/3）"
      if [ "$ssh_failures" -ge 3 ]; then
        die "连续 3 次无法连接 ${host}；daemon 状态未知。回滚：ROLLBACK=previous ./scripts/deploy.sh deploy-daemon"
      fi
    else
      ssh_failures=0
    fi
    if [ "$state" = active ] && [ -n "$line" ]; then
      ok "daemon 已注册：$line"
      # 版本核对（12-09-release-version-foundation R7.4）：仅 tag 构建（非 dev）
      # 核对注册日志里的 daemon_version= 字段（daemon 注册成功日志带出，P4）；
      # dev 构建无从核对，跳过。不匹配只 warn 不 die：daemon 已注册可用，版本
      # 不符属于推错二进制，由人决定是否 ROLLBACK=previous。
      local want_version
      want_version="$(compute_version)"
      if [ "$want_version" != "dev" ] \
        && ! printf '%s' "$line" | grep -q "daemon_version=${want_version}"; then
        warn "daemon 已注册但注册日志未见 daemon_version=${want_version} —— 可能推错了二进制；需要时用 ROLLBACK=previous ./scripts/deploy.sh deploy-daemon 回退"
      fi
      return 0
    fi
    sleep 2
  done
  warn "60s 内未等到 ${DAEMON_UNIT} 重新注册（state=${state:-unknown}）"
  info "最近 20 行 journal："
  ssh "${DAEMON_SSH_OPTS[@]}" "$host" 'export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; journalctl --user -u nontica-daemon -n 20 --no-pager -o cat' >&2 \
    || warn "无法拉取 $host 的 journal"
  die "daemon 升级后未注册。回滚：ROLLBACK=previous ./scripts/deploy.sh deploy-daemon"
}

# 远端：校验 sha256 → 备份旧二进制（保留 5 份）→ mv 换入 → reset-failed + restart。
# stdout 最后一行是 restart_epoch=<epoch>，供本地解析。引号 heredoc，本地不展开任何东西。
# 返回非 0 时上游 die；远端 stderr 原样透传。
daemon_swap_remote() {
  local host="$1" sha="$2" ts="$3"
  ssh "${DAEMON_SSH_OPTS[@]}" "$host" bash -s -- "$sha" "$ts" <<'REMOTE_SWAP'
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
set -euo pipefail
sha_expected="$1"
ts="$2"
cd ~/.local/bin
actual="$(sha256sum nontica.new | awk '{print $1}')"
if [ "$actual" != "$sha_expected" ]; then
  echo "sha256 mismatch: expected $sha_expected got $actual" >&2
  exit 3
fi
if [ -f nontica ]; then
  cp -p nontica "nontica.bak-$ts"
  echo "已备份 → nontica.bak-$ts"
fi
mv -f nontica.new nontica
chmod +x nontica
# 备份轮转：按文件名升序（ts 是 %Y%m%d-%H%M%S，字典序=时间序；不用 ls -t，同一秒内
# 做的备份 mtime 不可区分）。保留最新 5 份 = 删掉升序列表里除最后 5 个以外的头部。
# 用 set -- 而不是 head -n -5（BSD head 不支持负数）；bash 3.2 / sh 均可。
set -- nontica.bak-*
[ -e "$1" ] || shift
while [ "$#" -gt 5 ]; do
  rm -f -- "$1"
  echo "已清理旧备份 → $1"
  shift
done
echo "swapped=1"
systemctl --user reset-failed nontica-daemon.service || true
systemctl --user restart nontica-daemon.service
# epoch 在 restart 返回之后取：旧进程若恰有 in-flight 的 reregister() 在被 SIGTERM 前打出
# `daemon re-registered`，不会落进 --since 窗口（journalctl --since 边界包含）
restart_epoch="$(date +%s)"
echo "restart_epoch=$restart_epoch"
REMOTE_SWAP
}

cmd_deploy_daemon() {
  local host; host="$(daemon_host)"
  need ssh; need scp; need shasum
  if [ "${ROLLBACK:-}" = "previous" ]; then
    rollback_daemon "$host"
    return
  fi
  heal_go_path

  local ts bin_dir bin sha out restart_epoch
  ts="$(date +%Y%m%d-%H%M%S)"
  bin_dir="$DIST"
  bin="$DIST/nontica"

  # 1. 交叉编译（与 server 二进制同一配方，另加 -s -w 裁剪符号表）。
  #    编译前先报版本：操作者一眼看到这次推的是 dev 还是 tag（R7.4）。
  info "交叉编译 runtime daemon → $bin_dir/"
  info "版本：$(compute_version)"
  mkdir -p "$bin_dir"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w $(compute_ldflags)" -o "$bin" ./cmd/nontica

  # 2. 本地 sha256（macOS 自带 shasum，不依赖 sha256sum）
  sha="$(shasum -a 256 "$bin" | awk '{print $1}')"
  info "本地 sha256：$sha"

  # 3. 上传为临时名 + 远端校验/备份/换入/重启（一次 ssh）
  info "上传 → $host:~/.local/bin/nontica.new"
  ssh "${DAEMON_SSH_OPTS[@]}" "$host" 'mkdir -p ~/.local/bin' \
    || die "无法连接 $host 或创建 ~/.local/bin（检查 DAEMON_HOST 与 ssh 密钥）"
  scp "${DAEMON_SSH_OPTS[@]}" "$bin" "$host:.local/bin/nontica.new" \
    || die "上传失败 → $host:.local/bin/nontica.new"
  info "远端校验 sha256 → 备份旧二进制 → 换入 → restart ${DAEMON_UNIT}"
  out="$(daemon_swap_remote "$host" "$sha" "$ts")" || true
  restart_epoch="$(printf '%s\n' "$out" | sed -n 's/^restart_epoch=//p')"
  if [ -z "$restart_epoch" ]; then
    printf '%s\n' "$out" >&2
    if printf '%s\n' "$out" | grep -q '^swapped=1$'; then
      # 二进制已换入、服务未重启（典型：unit 不存在，从未 autostart enable）。
      # shellcheck disable=SC2088  # 路径在远端主机上，~ 不应在此展开
      die "~/.local/bin/nontica 已替换但 ${DAEMON_UNIT} 未能重启（见上方 systemctl 报错）。回滚：ROLLBACK=previous ./scripts/deploy.sh deploy-daemon"
    fi
    die "远端换入失败（上方为远端输出；nontica.new 已留在远端，修复后重跑）"
  fi
  printf '%s\n' "$out" | grep -v -e '^restart_epoch=' -e '^swapped=1$' || true

  # 4. 健康验证：active + 本次重启后出现 daemon registered
  wait_daemon_registered "$host" "$restart_epoch"

  ok "runtime daemon 升级完成：$host ~/.local/bin/nontica（sha256 ${sha:0:12}…，备份 nontica.bak-${ts}）"
  echo
  echo "  看日志   : ssh $host journalctl --user -u nontica-daemon -n 50 --no-pager -o cat"
  echo "  回滚     : ROLLBACK=previous ./scripts/deploy.sh deploy-daemon"
}

# ROLLBACK=previous：恢复远端最新的 nontica.bak-*（拷贝而非移走，可再次回滚）
rollback_daemon() {
  local host="$1" out restart_epoch restored_sha
  info "ROLLBACK=previous：跳过编译与上传，恢复远端最新的 nontica.bak-*"
  out="$(ssh "${DAEMON_SSH_OPTS[@]}" "$host" bash -s <<'REMOTE_ROLLBACK'
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
set -euo pipefail
cd ~/.local/bin
# 按文件名取最新（字典序=时间序；同秒内 mtime 不可区分，不用 ls -t）
latest="$(ls -1 nontica.bak-* 2>/dev/null | tail -n 1 || true)"
if [ -z "$latest" ]; then
  echo "没有可回滚的备份（~/.local/bin/nontica.bak-*）" >&2
  exit 3
fi
echo "回滚源：~/.local/bin/$latest"
# 与升级路径同一原子换入：直接 cp 覆盖正在运行的二进制会 ETXTBSY（Text file busy），
# 这正是回滚最常见的场景——新进程活着但没注册成功。
cp -p "$latest" nontica.tmp
chmod +x nontica.tmp
mv -f nontica.tmp nontica
echo "restored_sha=$(sha256sum nontica | awk '{print $1}')"
systemctl --user reset-failed nontica-daemon.service || true
systemctl --user restart nontica-daemon.service
restart_epoch="$(date +%s)"
echo "restart_epoch=$restart_epoch"
REMOTE_ROLLBACK
)" || { printf '%s\n' "$out" >&2; die "回滚失败（上方为远端输出）"; }
  restart_epoch="$(printf '%s\n' "$out" | sed -n 's/^restart_epoch=//p')"
  if [ -z "$restart_epoch" ]; then
    printf '%s\n' "$out" >&2
    die "回滚失败（远端没有返回 restart_epoch）"
  fi
  printf '%s\n' "$out" | grep -v -e '^restart_epoch=' || true
  restored_sha="$(printf '%s\n' "$out" | sed -n 's/^restored_sha=//p')"
  wait_daemon_registered "$host" "$restart_epoch"
  ok "回滚完成：$host ~/.local/bin/nontica（sha256 ${restored_sha:0:12}…，源 $(printf '%s\n' "$out" | sed -n 's/^回滚源：//p')）"
}

# ---- 入口 ----------------------------------------------------------

main() {
  local cmd="${1:-deploy}"
  [ $# -gt 0 ] && shift
  case "$cmd" in
    setup-remote)   cmd_setup_remote "$@" ;;
    deploy)         cmd_deploy "$@" ;;
    deploy-daemon)  cmd_deploy_daemon "$@" ;;
    -h|--help|help) usage ;;
    *)              die "未知命令：${cmd}（--help 查看用法）" ;;
  esac
}

main "$@"
