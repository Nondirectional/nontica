# nontica 生产部署运行手册

一键部署：本地交叉编译 → rsync 服务器 → compose up → Caddy 同步 → 健康验证。全程幂等，可放心反复重跑。

## 前提条件

- 一台装好 Docker + Compose 的服务器（本方案按 Debian 12 / amd64 验证），root 免密 SSH 可达。
- 一个解析到该服务器公网 IP 的子域名（DNS 服务商加一条 A 记录即可）。
- 部署目标写入 `deploy/.deploy.local`（已被 gitignore；格式见 `deploy/.deploy.local.example`）：
  `DEPLOY_HOST=root@<你的服务器IP>`
- 本地具备 `go`、`rsync`、`ssh`、`curl`（`go` 不在 PATH 时 make 目标会自动补齐 `/usr/local/go/bin` 与 `~/go/bin`）。

反代复用既有 ERP Caddy：nontica 站点块由脚本注入共享 Caddyfile 的 `# BEGIN nontica` / `# END nontica` 标记段，**只会**动标记段，ERP 自身站点互不干扰；`caddy reload` 先校验后生效，校验失败则旧配置继续服务，不产生半生效状态。

## 首次部署流程

```bash
# 1. 服务器上生成 /opt/nontica/.env（幂等；密钥用 openssl rand -hex 32 生成，
#    只回显这一次，请立刻存入密码管理器）
make deploy-setup

# 2. 存好三个 token，给子域名加 A 记录 → 服务器 IP，等 DNS 生效

# 3. 一键部署（编译 → rsync → compose up → Caddy 同步 → 健康验证）
make deploy

# 4. 验收
curl -fsS https://<你的域名>/api/health
```

## 服务器布局与网络形态

- `/opt/nontica/`：`Dockerfile`、`docker-compose.prod.yml`、`.env.example`、`Caddyfile.nontica`、`bin/nontica-server`、`bin/nontica-migrate`、`bin/backup-<时间戳>/`（每次覆盖前的二进制备份），以及服务器生成的 `.env`（密钥与域名；**永不 rsync、永不入库**）。
- compose 三件套（compose 项目名 `nontica`）：
  - `postgres`：postgres:17-alpine + `nontica_pg` 数据卷；**不发布任何端口**（只有同网络的 compose 服务可达，杜绝 0.0.0.0:5432 暴露）。
  - `migrate`：一次性任务，启动时按序应用全部迁移（已应用的自动跳过），`exit 0` 后 server 才会被拉起 —— **迁移失败会按设计阻塞 server 启动**，这是有意的：杜绝旧 schema 对新代码静默运行。
  - `server`：容器内 `0.0.0.0:8080`；同时加入两个网络 —— compose 自带 `default`（连 postgres）与 **external** 网络 `non-erp-prod_default`（ERP 的 caddy 容器所在网络，按名字引用、由 ERP compose 拥有，这里只加入），Caddy 按容器名 `nontica-server-1:8080` 直连。另发布 `127.0.0.1:8080` 仅供宿主本地排查（`curl 127.0.0.1:8080/api/health`），不进公网。
- 流量路径：公网 443 → ERP caddy 容器（`non-erp-prod_default` 网络）→ 共享 Caddyfile 的 nontica 站点块 → 同网络按名直连 **`nontica-server-1:8080`**。
- 为什么不是宿主回环 / `172.17.0.1`：Docker 28+ 对 `127.0.0.1` 的端口发布有 per-network hairpin 隔离，只有发布方自己网络的流量能命中，兄弟 compose 的网桥打不进来；`172.17.0.1` 是 docker0 网关，本机无人用默认 bridge 所以路由 `linkdown`（ERP caddy 在自己的网桥上）。
- postgres 与 server 用 `restart: unless-stopped` —— 服务器重启或进程崩溃自动拉起；migrate 是一次性任务（oneshot，`restart: "no"`），由 compose 按依赖序重新执行，不在自动拉起之列。三个服务日志均 `json-file` 上限 10m×3，长跑不撑爆磁盘。
- Caddyfile 协议：`deploy/prod/Caddyfile.nontica` 是模板，部署时按远端 `.env` 的 `NONTICA_HOST` 渲染 `__NONTICA_HOST__` 占位，脚本同步进共享 Caddyfile（首次追加带时间戳备份；已有标记则只替换标记段；无变化则不动）。

## 重复部署

`make deploy` 幂等：二进制/配置有变化就更新（旧二进制先备份），无变化则远端不动；postgres 数据卷永久保留；migrate 对已应用的迁移自动 no-op；Caddyfile 无 diff 不 reload。日常发布 = 本地改完代码，跑一句 `make deploy`。

## 版本与兼容闸门

三个二进制的版本来自 **git tag**（`x.y.z`，不带 `v`），编译时注入：HEAD 恰好在 tag 上且工作区干净 → `0.2.0`；否则一律 `dev`。`make deploy` / `make deploy-daemon` 编译前会打印 `版本：<v>`，推的是 dev 还是发布版一眼可见；换入后用 `nontica-server --version`（容器内）/ `nontica --version`（runtime 上）核对，`make deploy-daemon` 的健康验证也会比对注册日志里的 `daemon_version=<v>`（不符只 warn，由人决定是否回滚）。

`.env` 里四个可选闸门（留空 = 关闭，填了必须是严格 `x.y.z`，否则 server 拒绝启动）：

| 变量 | 作用 |
|---|---|
| `NONTICA_MIN_DAEMON_VERSION` | 低于它的 daemon 调 `/api/daemon/*` 一律 **426**；`dev` 构建与不上报版本的旧 daemon 永远放行（只记 warn，每 60s 一条） |
| `NONTICA_LATEST_DAEMON_VERSION` | 随心跳 ack 下发，更旧的 daemon 打一条「有新版本」日志（自动升级是后续任务） |
| `NONTICA_MIN_CLIENT_VERSION` | 随 `GET /api/health` 下发，desktop 远程模式低于它时显示「桌面端过旧」横幅（只提示） |
| `NONTICA_LATEST_CLIENT_VERSION` | 同一通道，预留给桌面端自动更新 |

**拧紧顺序**：① 在发布 commit 上打 tag → ② 先 `make deploy-daemon` 升所有 runtime（新 daemon 发 `daemon_version`，旧 server 忽略该字段，无感） → ③ 再 `make deploy` 升 server（从这一刻起 runtime 列表有 `DAEMON` 列） → ④ 此时 min 仍为空，什么都不拦 → ⑤ 要弃用旧 daemon 时才在 `.env` 设 `NONTICA_MIN_DAEMON_VERSION` 并 `make deploy`。被 426 的新 daemon **不会退出**（systemd 会把它拉起来形成风暴），而是打一条 Error 后每 60s 重试注册，直到 server 放宽或自己被升级。

## 回滚（ROLLBACK=previous）

```bash
ROLLBACK=previous make deploy
```

跳过编译，把 `/opt/nontica/bin/backup-<时间戳>/` 里最新一份二进制拷回 `bin/`，重建容器。注意：数据结构**只前滚**——回滚的是程序版本，不是 schema；确需降迁移时先备份再操作，在服务器 `/opt/nontica` 下执行：

```bash
docker compose -f docker-compose.prod.yml --env-file .env run --rm migrate /nontica-migrate -down
```

（migrate 是跑完即退的 oneshot 容器，`docker exec` 无法在其中执行命令；`docker compose run --rm` 会另起一个一次性容器跑 `/nontica-migrate -down`，等 postgres healthy 后再连库。）

## 日志查看

```bash
ssh root@<服务器IP> 'docker logs nontica-server-1 --tail 200'
ssh root@<服务器IP> 'docker compose -f /opt/nontica/docker-compose.prod.yml ps'
```

日志由 docker json-file 限额（每容器 10MB × 3 个文件），无需 logrotate。

## 故障排查

- **`https://<域名>/api/health` 502 / 不通**：链路 = DNS → caddy 容器 → `non-erp-prod_default` 网络按名直连 `nontica-server-1:8080`。先 `dig +short <你的域名>` 确认解析到服务器 IP（DNS 不生效是头号常见因）；再 `docker compose ... ps` 看 server 是否 healthy；`docker exec non-erp-prod-caddy-1 wget -qO- http://nontica-server-1:8080/api/health` 验证 caddy→server 这一跳（不通 = server 没加入 external 网络，或 ERP compose 被改名导致网络名变了）；确认共享 Caddyfile 的 `# BEGIN nontica` 段域名是否渲染正确。
- **`compose up` 报 external network `non-erp-prod_default` not found**：ERP 栈尚未启动、或其 compose 项目被改名。nontica 只按名字引用该网络，不会自己创建；先 `docker network ls` 确认名字，必要时改 `docker-compose.prod.yml` 的 `networks.erp.name`。
- **镜像拉取 `not found` / 超时**：国内服务器常配了失效的 registry mirror。本机 `docker pull <image>` 后 `docker save <image> | gzip | ssh root@<服务器IP> 'gunzip | docker load'` 转存，compose 见镜像已在就不会再拉（本机是 Apple Silicon 时注意要转存多架构 manifest list，不要只存 arm64 层）。
- **DNS 专属提示**：刚加的 A 记录可能还没传播；`dig +short` 已返回正确 IP 却仍不通，才是服务侧问题。
- **对话轮次失败 `create workspace dir: mkdir /root/.nontica: permission denied`**：无 project 对话的 cwd 由 server 推导，容器里 HOME=/root。在服务器 `.env` 加 `NONTICA_WORKSPACES_ROOT=<runtime daemon 的 ~/.nontica/workspaces 绝对路径>`，重跑 `make deploy`。
- **对话轮次失败 `project root_path does not exist on this runtime: …`**：project 的 `root_path` 必须是 **runtime daemon 机器上**的真实目录（不是 desktop 所在机器的路径）。在 desktop 里改 project 的根目录，或新建一个指向 runtime 本地路径的 project。
- **migrate 失败阻塞 server 启动**：按设计如此。`docker logs nontica-migrate-1` 看迁移错误，修复后重跑 `make deploy`（迁移幂等，失败的那一步会重试）。
- **与 ERP 共存**：nontica 只在标记段内做文章；`caddy reload` 校验失败时旧配置继续服务、ERP 站点不受影响；确需人工介入时先备份共享 Caddyfile 再改标记段。

## 客户端接入

两个功能均已上线（本部署不涉及客户端代码改动），把服务器 `.env` 里生成的 token 配进去即可：

- **daemon**：`~/.nontica/config.yaml` 配 `server_url: https://<你的域名>` 与 `daemon_token: <.env 里的 DAEMON_TOKEN>`。token 不对时 server 拒绝一切 daemon 请求。
- **升级 runtime daemon**：daemon 侧改了代码后一句 `make deploy-daemon` 即可（目标机读 `deploy/.deploy.local` 的 `DAEMON_HOST=<user>@<host>`）：本地交叉编译 `cmd/nontica` → 上传为 `~/.local/bin/nontica.new` → 远端 sha256 校验 → 备份旧二进制为 `nontica.bak-<ts>`（保留 5 份）→ `mv` 换入 → `systemctl --user reset-failed + restart` → 等 journal 出现本次重启后的 `daemon registered` / `daemon re-registered`（最多 60s，超时打印最近 20 行日志）。回滚：`ROLLBACK=previous make deploy-daemon`（恢复最新的 `nontica.bak-*` 并做同样的健康检查）。**升级不要重跑 `daemon autostart enable`**——它会用 ssh 会话的 PATH 重写 unit 文件；`~/.nontica/config.yaml` 不受升级影响。
- **`NONTICA_WORKSPACES_ROOT`（单 runtime 必配）**：无 project 的对话，其工作目录 `<root>/<workspace_id>` 由 **server** 推导（`internal/handler/paths.go`），daemon 只是 `MkdirAll` 它拿到的路径。server 在容器里 HOME=/root，推导出 `/root/.nontica/workspaces/<id>` 后 runtime 上的 daemon 会报 `create workspace dir: mkdir /root/.nontica: permission denied`。把服务器 `.env` 里的 `NONTICA_WORKSPACES_ROOT` 填成 runtime daemon 机器上的 `~/.nontica/workspaces` 绝对路径（如 `/home/non/.nontica/workspaces`，与 daemon 自己的 `workspaces_root` 一致），`make deploy` 后生效。多 runtime 时这个值只能对一台机器成立——根治需要 daemon 侧推导（后续任务）。
- **desktop 远程模式**：连接设置里 `remote_url: https://<你的域名>` + `human_token: <.env 里的 HUMAN_TOKEN>`。server 非 loopback 绑定时 HUMAN_TOKEN 必填（生产即此形态），留空会拒绝启动。
