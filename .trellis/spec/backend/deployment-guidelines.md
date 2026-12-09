# Deployment Guidelines (prod stack)

> How nontica ships to the cloud server. The runbook for humans is `deploy/prod/README.md`; this page is the **contract** future code changes must keep. Learned the hard way in `12-01-server-deploy`.

## Shape

```
dev machine                              server (Debian 12, 2C / 1.6G, Docker 29)
─────────────                            ──────────────────────────────────────
make deploy                              /opt/nontica/  (compose project "nontica")
  scripts/deploy.sh                        postgres:17-alpine  (no host port, volume nontica_pg)
    1 cross-compile CGO_ENABLED=0          nontica-migrate    (oneshot → exit 0 gates server)
      GOOS=linux GOARCH=amd64              nontica-server     (0.0.0.0:8080 in-net)
    2 rsync dist/ + deploy/prod/* →          ├ networks: nontica_default + external non-erp-prod_default
      /opt/nontica/                         └ ports: 127.0.0.1:8080 (host-local debug only)
    3 ssh: docker compose up -d --build
    4 ssh: render Caddy site block →       ERP caddy (non-erp-prod-caddy-1, owns :80/:443)
       shared Caddyfile + caddy reload        site nontica.<domain> → reverse_proxy nontica-server-1:8080
    5 ssh: curl https://<host>/api/health
```

- **No Go toolchain / git on the server.** The rsync payload is the whole build context; the image is `FROM alpine:3.22` + `COPY` of two static binaries. Server-side build is seconds.
- **The image has no tzdata: every `package main` must blank-import `time/tzdata`.** The alpine base ships no `/usr/share/zoneinfo` and the binaries are static (`CGO_ENABLED=0`), so `time.LoadLocation` fails in the container (`unknown time zone Asia/Shanghai` → the desktop's 闲时推进设置 save failed with `auto_run_config: unknown timezone`). The embed adds ~450 KB and is the only fix — do not `apk add tzdata`; regression test `internal/handler/autorun_tzdata_test.go` (since 12-04-embed-tzdata-fix-auto-run-timezone).
- **Secrets live only in `/opt/nontica/.env`** (`POSTGRES_PASSWORD`, `DAEMON_TOKEN`, `HUMAN_TOKEN` = `openssl rand -hex 32`, `NONTICA_HOST`), mode 600, generated once by `make deploy-setup`, never rsynced, never in git. `DATABASE_URL` is assembled inside compose. `.env.example` carries placeholders only.
- **`NONTICA_WORKSPACES_ROOT` is mandatory when the runtime daemon is not on the server host** (`internal/handler/paths.go` `workspacesRoot()`): a projectless conversation turn's `cwd = <root>/<workspace_id>` is derived by the **server** — the daemon only `MkdirAll`s the path it is handed. The container has `HOME=/root`, so without the override every projectless turn fails on a remote daemon with `create workspace dir: mkdir /root/.nontica: permission denied`. Point it at the runtime daemon's own `workspaces_root` (default `~/.nontica/workspaces` on that machine, e.g. `/home/non/.nontica/workspaces`); `setup-remote` asks for it and `docker-compose.prod.yml` passes it through. It is a **single-runtime** setting — with several runtimes only one can be right; the proper fix is daemon-side derivation of the projectless cwd (follow-up task).
- **Env contract is `internal/config/config.go`**: `DATABASE_URL` required, `BIND_ADDR=0.0.0.0` without `HUMAN_TOKEN` must fail in `Load()`, empty `DAEMON_TOKEN` rejects every daemon request, and the four compatibility-gate vars (`NONTICA_MIN_DAEMON_VERSION` / `NONTICA_LATEST_DAEMON_VERSION` / `NONTICA_MIN_CLIENT_VERSION` / `NONTICA_LATEST_CLIENT_VERSION`, since 12-09-release-version-foundation) are optional-empty but must be strict `x.y.z` when set — a typo fails startup rather than silently disabling the gate. Do not "helpfully" default a token or a version floor in compose.

## Reverse proxy: join the ERP network, never the loopback

The shared Caddy is owned by another compose project, so nontica's server joins **that** network as `external` and Caddy proxies by **container name**:

```yaml
# deploy/prod/docker-compose.prod.yml
networks:
  erp: { name: non-erp-prod_default, external: true }   # by NAME — the ERP compose may re-number the subnet
services.server.networks: [default, erp]
```

Rejected and why (verified on the host, not theorized):

- **`reverse_proxy 172.17.0.1:8080` → host loopback publish.** `172.17.0.1` is the `docker0` gateway and its route is `linkdown` when nothing uses the default bridge — the ERP caddy sits on its own bridge (`non-erp-prod_default`, 172.19.x). A probe that `docker run`s a throwaway container on the default bridge "succeeds" and proves nothing about caddy's path.
- **Publishing on `127.0.0.1` and expecting a sibling compose to reach it.** Docker 28+ installs a per-network hairpin rule (`-A DOCKER -d 127.0.0.1/32 ! -i br-<net> … DNAT`): a loopback publish is only reachable from the publishing project's own network.
- **`docker network connect` into the ERP compose / declaring the network there.** Couples two projects; a re-created caddy container drops the manual connection.

The loopback publish stays for host-local debugging (`curl 127.0.0.1:8080/api/health`) and nothing else; no public interface listens.

## Caddy append protocol (`Caddyfile.nontica` + `sync_caddy`)

- The template is **not** a Caddy `{$VAR}` reference: the file is read by the ERP caddy container whose env has no `NONTICA_HOST`; an undefined `{$VAR}` renders an empty site address and **fails the whole shared config at reload** (ERP site included). `deploy.sh` renders `__NONTICA_HOST__` from the remote `.env` and syncs the result.
- The shared Caddyfile is bind-mounted read-only; edits happen on the host and must keep the **inode** (`cat "$merged" > "$caddyfile"`, never `mv`) so the mount keeps pointing at the file.
- Section lives between `# BEGIN nontica` / `# END nontica`: absent → timestamped backup of the Caddyfile + append; present → replace only the span, no diff → no reload; marker count ≠ 1 pair → abort. `caddy reload --config /etc/caddy/Caddyfile` validates first, so a bad block never takes ERP routing down.

## deploy.sh rules

- `set -euo pipefail`; every user-facing string goes through `info` / `ok` / `warn` / `die`.
- **`$var（中文）` is a bash bug under a UTF-8 locale**: the full-width parenthesis is accepted as an identifier character, so `$name（` parses as the variable `name（` and `set -u` aborts with `unbound variable`. Always `${name}（`. Gate: `rg '\$[A-Za-z_][A-zA-Z0-9_]*[^\x00-\x7F]' scripts/deploy.sh` must print nothing.
- The `.env` gate runs **before** the cross-compile; backups under `/opt/nontica/bin/backup-<ts>/` rotate keep-5; `ROLLBACK=previous` restores the newest.
- **Version injection**: every `go build` in `deploy.sh` (server, migrate, daemon) passes `-ldflags "$(compute_ldflags)"` (`-X nontica/internal/version.Version=<v> -X …Commit=<sha>`), computed by `compute_version` with the **same rule as the Makefile**: `git describe --tags --exact-match --dirty`, anything empty / `*-dirty` → `dev`. `deploy_daemon` prints `版本：<v>` before compiling so a `dev` push is visible before it happens. A new build target without the ldflags is a silent `dev` binary on the server — the gate is `rg -n 'ldflags' scripts/deploy.sh Makefile` showing every build line.
- **Health verification runs on the server** (`ssh host "curl https://<NONTICA_HOST>/api/health"`, 90 s window), not on the dev machine: a transparent proxy with fake-ip DNS (dev `dig` → `198.18.x.x`, `SSL_ERROR_SYSCALL`, http → 403) makes every local check lie. Same rule for DNS: `getent hosts <domain>` / `dig` **on the server**. The first deploy races ACME issuance + the server's `start_period`, hence 90 s; later deploys verify in <1 s.
- Idempotency is observable: `nontica 段无变化，跳过 reload`, migrate exits 0 in ~0.2 s with no new `applied` lines, server image unchanged → not recreated. A redeploy is ~5 s.

### deploy-daemon rules (`deploy-daemon` / `make deploy-daemon`)

- **Target comes from `DAEMON_HOST=<user>@<host>` in the same `deploy/.deploy.local`**, read by `daemon_host()` **before `go build`** (AC of the `.env` gate parity: a missing/empty key must fail without compiling). The example file documents the key.
- **Never call `nontica daemon autostart enable` for an upgrade.** It regenerates the unit from the *ssh session's* environment and rewrites the `Environment="PATH=…"` line (`cmd/nontica/daemon_autostart_linux.go` `systemdUnitContent` uses `os.Getenv("PATH")` at enable time) — on a non-interactive ssh session that PATH lacks pi's location. The upgrade is: upload to `~/.local/bin/nontica.new` → `sha256sum` against the local build → `cp -p nontica nontica.bak-<ts>` → `mv -f nontica.new nontica` + `chmod +x` → `systemctl --user reset-failed nontica-daemon.service` + `restart` (the same pair `autostart start` uses). The unit file must stay byte-identical across a deploy. `~/.nontica/config.yaml` is untouched.
- **Health = `daemon registered` / `daemon re-registered` in `journalctl --user -u nontica-daemon` with `--since @<restart_epoch>`**, not `is-active` alone (`restart_epoch` is taken *after* `systemctl restart` returns, so a `daemon re-registered` line from the old process's in-flight `reregister()` cannot fall inside the window): the daemon runs `probeBackend` (pi model probe) *before* registering, so the registration line lags process start by seconds and a unit that is `active` may still be a broken binary that cannot reach the server. Window: 60 s, one ssh per poll returning both `is-active` and the registration line; an ssh that fails outright (empty output) warns and gives up after 3 consecutive failures instead of waiting silently; on timeout print the last 20 journal lines and the rollback command. The unit has `Restart=on-failure` / `RestartSec=5`, so a non-`active` state inside the window is waited out, not treated as fatal.
- **Backups: `~/.local/bin/nontica.bak-<YYYYmmdd-HHMMSS>` keep-5**, rotated by **file name** (`set -- nontica.bak-*` + `while [ $# -gt 5 ]`): the `ts` is `%Y%m%d-%H%M%S`, so lexical order is chronological, whereas `ls -t` cannot tell backups made in the same second apart and would drop the one just created. `ROLLBACK=previous` restores the newest (`ls -1 | tail -n 1`) by **copy** — `cp -p` to `nontica.tmp` then `mv -f` into place, never `cp` over the running binary (ETXTBSY; the common rollback case is a new process that is alive but never registered) — so a second rollback to the same file still works; it skips build + upload and runs the same health check. A failed health check prints `ROLLBACK=previous ./scripts/deploy.sh deploy-daemon`. **Which binary is live is provable three ways (since 12-09-release-version-foundation)**: `nontica --version` on the host (`nontica <v> (commit <sha>)`), the `daemon_version=<v>` field on the `daemon registered` journal line, and sha256. `wait_daemon_registered` cross-checks the second against the local `VERSION` when it is not `dev` and **warns, never dies** — the daemon is up and usable, a mismatch means the wrong binary was pushed and the operator decides whether to roll back.
- **`systemctl --user` over ssh needs `XDG_RUNTIME_DIR` + linger.** Every remote script starts with `export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"`; the host (`non@10.100.1.32`) has linger enabled and sets `XDG_RUNTIME_DIR` in a plain ssh session (verified 12-02). Without linger the user manager dies with the session and the unit goes with it.
- **Remote side is POSIX/sh tools only** (`systemctl`, `journalctl`, `sha256sum`, `awk`, `cp`, `mv`, `chmod`, `rm`, `ls`, `tail`, `date`, `id`); `jq` happens to exist on the host but is not a dependency. Local side uses `shasum -a 256` (macOS ships it; `sha256sum` is not in base macOS). `ssh`/`scp` run with `-o BatchMode=yes -o ConnectTimeout=10` so a missing key fails fast instead of hanging on a password prompt.
- Same gates as the rest of the script: `bash -n` + `shellcheck` + the UTF-8 `$var` scan; remote scripts are quoted heredocs (`<<'REMOTE_SWAP'`), nothing expands locally.

## Operating facts (host-specific, keep current)

- Registry mirrors on CN hosts may not carry `postgres:17-alpine` and docker.io is unreachable: `docker pull` on the dev machine, `docker save | gzip | ssh 'gunzip | docker load'`. On Apple Silicon pull the **multi-arch manifest list** (no `--platform`, no `--platform linux/amd64` single-arch save) or the amd64 host rejects it with `content digest … not found` / `platform does not match`.
- Minimal Debian images ship without `rsync`; `apt-get install rsync` once (ssh + apt is the bootstrap, deliberately not scripted).
- Memory: server ≈ 5 MB, postgres-alpine ≈ 37 MB. No tuning needed at this size.
- Log caps `json-file` `max-size=10m` `max-file=3` on all three services (AC6); postgres and server `restart: unless-stopped` (AC7).

## Client hookup

- daemon: `~/.nontica/config.yaml` → `server_url: https://<host>`, `daemon_token: <DAEMON_TOKEN>`; `daemon autostart enable` once at install. **Upgrades go through `make deploy-daemon`** (target `DAEMON_HOST` in `deploy/.deploy.local`) — never `autostart enable` again, see §deploy-daemon rules.
- desktop: remote mode (`desktop.json` `mode: "remote"`, `remote_url`, `human_token`) — shipped in 11-26-desktop-remote-client. Since 12-09 the desktop also reads `min_client_version` from `GET /api/health` in remote mode and shows a non-blocking「桌面端过旧」banner when its build version is lower; the comparison uses the build-time `__VERSION__` define, never `app.getVersion()` (that is the `0.1.0` placeholder outside a packaged build).
- **Tightening the daemon floor is a three-step operation**: tag → `make deploy-daemon` on every runtime → `make deploy` → only then set `NONTICA_MIN_DAEMON_VERSION` in `.env` and deploy again. Old daemons retry a 426 forever (F4 in the task PRD); new ones wait `Retry-After` seconds and never exit. Reverse order does not break anything (`dev` passes) but leaves a window where the runtime list shows no `DAEMON` version.
- A real pi under an **isolated HOME** (e2e tests) has no `~/.pi/agent/settings.json`, hence no `defaultProvider`; it needs `PI_CODING_AGENT_DIR=<real ~/.pi/agent>` as an **absolute** path (`HOME=/tmp/x PI_CODING_AGENT_DIR=$HOME/.pi/agent` on one line expands to the scratch dir) or `--model <provider>/<model>` fails with `Model … not found` / falls back to a provider the dev proxy cannot reach.

## Change checklist

- Project `root_path` must be a directory on the **runtime daemon's** machine, never on the desktop's — the daemon `os.Stat`s it before starting pi and fails the task with `agent_error` / `project root_path does not exist on this runtime: <path>` (0 transcript rows; the replay keeps such turns visible since 12-01).
- New env var for the server? → `internal/config/config.go` + `docker-compose.prod.yml` `environment:` + `.env.example` + README; the deploy is the only place prod env is declared.
- New compose service? → add the `json-file` log block and an explicit `restart:`; only `server` joins the ERP network.
- Renamed the ERP compose project? → `networks.erp.name` in `docker-compose.prod.yml`; `compose up` fails loudly when the external network is missing, which is the intended signal.
- Touching `scripts/deploy.sh`? → `bash -n` + `shellcheck` + the UTF-8 `$var` scan + `docker compose … config` with a throwaway `.env` before any `make deploy`. Touching the `deploy-daemon` path specifically? → additionally dry-run the remote swap script (sha mismatch must `exit 3`; 6 backups → 5 remain; `nontica.new` gone) against a temp dir, and never `autostart enable` on the host.
