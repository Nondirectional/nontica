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
- **Secrets live only in `/opt/nontica/.env`** (`POSTGRES_PASSWORD`, `DAEMON_TOKEN`, `HUMAN_TOKEN` = `openssl rand -hex 32`, `NONTICA_HOST`), mode 600, generated once by `make deploy-setup`, never rsynced, never in git. `DATABASE_URL` is assembled inside compose. `.env.example` carries placeholders only.
- **`NONTICA_WORKSPACES_ROOT` is mandatory when the runtime daemon is not on the server host** (`internal/handler/paths.go` `workspacesRoot()`): a projectless conversation turn's `cwd = <root>/<workspace_id>` is derived by the **server** — the daemon only `MkdirAll`s the path it is handed. The container has `HOME=/root`, so without the override every projectless turn fails on a remote daemon with `create workspace dir: mkdir /root/.nontica: permission denied`. Point it at the runtime daemon's own `workspaces_root` (default `~/.nontica/workspaces` on that machine, e.g. `/home/non/.nontica/workspaces`); `setup-remote` asks for it and `docker-compose.prod.yml` passes it through. It is a **single-runtime** setting — with several runtimes only one can be right; the proper fix is daemon-side derivation of the projectless cwd (follow-up task).
- **Env contract is `internal/config/config.go`, unchanged**: `DATABASE_URL` required, `BIND_ADDR=0.0.0.0` without `HUMAN_TOKEN` must fail in `Load()`, empty `DAEMON_TOKEN` rejects every daemon request. Do not "helpfully" default a token in compose.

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
- **Health verification runs on the server** (`ssh host "curl https://<NONTICA_HOST>/api/health"`, 90 s window), not on the dev machine: a transparent proxy with fake-ip DNS (dev `dig` → `198.18.x.x`, `SSL_ERROR_SYSCALL`, http → 403) makes every local check lie. Same rule for DNS: `getent hosts <domain>` / `dig` **on the server**. The first deploy races ACME issuance + the server's `start_period`, hence 90 s; later deploys verify in <1 s.
- Idempotency is observable: `nontica 段无变化，跳过 reload`, migrate exits 0 in ~0.2 s with no new `applied` lines, server image unchanged → not recreated. A redeploy is ~5 s.

## Operating facts (host-specific, keep current)

- Registry mirrors on CN hosts may not carry `postgres:17-alpine` and docker.io is unreachable: `docker pull` on the dev machine, `docker save | gzip | ssh 'gunzip | docker load'`. On Apple Silicon pull the **multi-arch manifest list** (no `--platform`, no `--platform linux/amd64` single-arch save) or the amd64 host rejects it with `content digest … not found` / `platform does not match`.
- Minimal Debian images ship without `rsync`; `apt-get install rsync` once (ssh + apt is the bootstrap, deliberately not scripted).
- Memory: server ≈ 5 MB, postgres-alpine ≈ 37 MB. No tuning needed at this size.
- Log caps `json-file` `max-size=10m` `max-file=3` on all three services (AC6); postgres and server `restart: unless-stopped` (AC7).

## Client hookup

- daemon: `~/.nontica/config.yaml` → `server_url: https://<host>`, `daemon_token: <DAEMON_TOKEN>`; `daemon autostart enable` unchanged.
- desktop: remote mode (`desktop.json` `mode: "remote"`, `remote_url`, `human_token`) — shipped in 11-26-desktop-remote-client.
- A real pi under an **isolated HOME** (e2e tests) has no `~/.pi/agent/settings.json`, hence no `defaultProvider`; it needs `PI_CODING_AGENT_DIR=<real ~/.pi/agent>` as an **absolute** path (`HOME=/tmp/x PI_CODING_AGENT_DIR=$HOME/.pi/agent` on one line expands to the scratch dir) or `--model <provider>/<model>` fails with `Model … not found` / falls back to a provider the dev proxy cannot reach.

## Change checklist

- Project `root_path` must be a directory on the **runtime daemon's** machine, never on the desktop's — the daemon `os.Stat`s it before starting pi and fails the task with `agent_error` / `project root_path does not exist on this runtime: <path>` (0 transcript rows; the replay keeps such turns visible since 12-01).
- New env var for the server? → `internal/config/config.go` + `docker-compose.prod.yml` `environment:` + `.env.example` + README; the deploy is the only place prod env is declared.
- New compose service? → add the `json-file` log block and an explicit `restart:`; only `server` joins the ERP network.
- Renamed the ERP compose project? → `networks.erp.name` in `docker-compose.prod.yml`; `compose up` fails loudly when the external network is missing, which is the intended signal.
- Touching `scripts/deploy.sh`? → `bash -n` + `shellcheck` + the UTF-8 `$var` scan + `docker compose … config` with a throwaway `.env` before any `make deploy`.
