# Design: Server cloud deployment (Docker Compose prod stack)

Deploy target (probed 2026-12-01): Debian 12 bookworm, x86_64, 2C, RAM 1.6G total / ~1.0G
available, 40G disk (4.2G used). Docker 29.10.1 + Compose v5.8.1 installed. An existing
stack (`non-erp-prod-*`, at `/opt/non-erp/deploy/prod/`) owns 80/443 via a containerized
Caddy (`non-erp-prod-caddy-1`, Caddyfile bind-mounted read-only from
`/opt/non-erp/deploy/prod/Caddyfile`, admin API on 2019, HTTP/1.1-3). Existing site:
`wash.nondirectional.bond`. Verified: caddy container → host gateway `172.17.0.1`
connectivity works (D6).

## 1. Topology

```
                    Internet
                       │  A record: nontica.nondirectional.bond → 47.113.180.54
                       ▼
        ┌──────────────────────────────────────────────┐
        │ host (Debian 12, docker)                     │
        │                                              │
        │  existing ERP compose (untouched)            │
        │  ┌────────────────────────────────┐          │
        │  │ non-erp-prod-caddy-1 :80/:443   │          │
        │  │  Caddyfile (bind, ro) + 2019    │          │
        │  │  site wash.*  → web:80          │          │
        │  │  site nontica.* → 172.17.0.1:8080│ ◀─ appended site block + caddy reload
        │  └──────────────┬─────────────────┘          │
        │                 │ host-gateway → 127.0.0.1:8080 (loopback publish)
        │  new nontica compose  (-p nontica, /opt/nontica)   │
        │  ┌────────────────────────────────────────┐ │
        │  │ nontica-postgres  (no host port, vol)   │ │
        │  │ nontica-migrate   (oneshot, exits 0)    │ │
        │  │ nontica-server    (0.0.0.0:8080 in-net) │ │
        │  └────────────────────────────────────────┘ │
        └──────────────────────────────────────────────┘
             ▲ wss/https              ▲ wss/https + Bearer
        work machine daemon      desktop app (remote mode)
```

Why host-loopback instead of `docker network connect` (rejected): the caddy container is
owned by the ERP compose; a `network connect` is lost every time ERP re-creates it, and
declaring an external network in the ERP compose couples two projects. Loopback publish
(`127.0.0.1:8080:8080`) keeps every nontica-side change inside `/opt/nontica` plus one
append to the shared Caddyfile — the single file both stacks already treat as the routing
source of truth.

### 1.a Revision after first deploy (2026-12-01, supersedes the loopback path)

The loopback path **did not work on this host**: the ERP caddy container lives on
`non-erp-prod_default` (172.19.0.x) and `172.17.0.1` is the `docker0` gateway, whose route
is `linkdown` because nothing uses the default bridge — the earlier probe only succeeded
because it ran a throwaway `docker run` container on that default bridge. Worse, Docker
28+ installs a per-network hairpin rule (`-d 127.0.0.1/32 ! -i br-<net> … DNAT`) so a
`127.0.0.1` publish is only reachable from the publishing compose's **own** network, never
from a sibling compose's bridge. Reaching the published port from another bridge would
have required publishing on `172.19.0.1` (the ERP bridge gateway), which hard-codes a
subnet the ERP compose may re-number on rebuild.

Chosen instead: nontica's compose joins the ERP network as an **external** network
(`non-erp-prod_default`), and the Caddy site block proxies to `nontica-server-1:8080` by
container name. The ERP side is untouched (it owns the network, not the membership), nontica
owns the membership on its own side, and ERP re-creating caddy does not drop anything —
caddy stays on its own network. Loopback publish stays as the secondary path for
host-local debugging (`curl 127.0.0.1:8080`).

## 2. Deliverables (repo)

| File | Purpose |
|---|---|
| `deploy/prod/Dockerfile` | `FROM alpine:3.21`, COPY pre-built static linux/amd64 binaries `nontica-server` + `nontica-migrate` (CGO_ENABLED=0). Alpine keeps busybox `wget` for the compose healthcheck; image ≈ 15 MB. |
| `deploy/prod/docker-compose.prod.yml` | prod stack below; project name pinned `nontica` via top-level `name:`. |
| `deploy/prod/.env.example` | `POSTGRES_PASSWORD`, `DAEMON_TOKEN`, `HUMAN_TOKEN`, `NONTICA_HOST` placeholders (AC8: no real values in git). |
| `deploy/prod/Caddyfile.nontica` | the site block to append to `/opt/non-erp/deploy/prod/Caddyfile`; deploy script ensures idempotently. |
| `scripts/deploy.sh` | one-command deploy (§4). Bash + `set -euo pipefail`; deps: go, rsync, ssh, curl. |
| `Makefile` | `deploy` target → cross-build + `scripts/deploy.sh`; `dist` artifacts under `dist/linux-amd64/`. |
| `deploy/prod/README.md` | ops runbook: first-time setup (env gen, DNS), redeploy, logs, rollback, client hookup. |
| `.gitignore` | add `dist/`, `deploy/prod/.env`, `deploy/.deploy.local` (host/IP lives here, not in git). |

Compose stack (`docker-compose.prod.yml`):

```yaml
name: nontica
services:
  postgres:
    image: postgres:17-alpine
    env: POSTGRES_DB/USER/PASSWORD from .env
    volumes: [nontica_pg:/var/lib/postgresql/data]
    healthcheck: pg_isready
    restart: unless-stopped          # AC7
    logging: {driver: json-file, options: {max-size: 10m, max-file: 3}}
    # NO ports: section  (AC6, R8)
  migrate:
    build: {context: .}              # same Dockerfile as server
    command: ["/nontica-migrate"]    # reads DATABASE_URL env
    depends_on: {postgres: {condition: service_healthy}}
    restart: "no"                    # oneshot; idempotent via schema_migrations
    logging: same caps
  server:
    build: {context: .}
    ports: ["127.0.0.1:8080:8080"]   # loopback publish (host-local debug only; see §1.a)
    networks: [default, erp]          # erp = external non-erp-prod_default (caddy lives there)
    environment: DATABASE_URL, BIND_ADDR=0.0.0.0, PORT=8080, DAEMON_TOKEN, HUMAN_TOKEN
    depends_on:
      postgres: {condition: service_healthy}
      migrate: {condition: service_completed_successfully}
    healthcheck: ["CMD", "wget", "-qO-", "http://127.0.0.1:8080/api/health"]
    restart: unless-stopped
    logging: same caps
volumes: {nontica_pg: {external: false}}
networks:
  erp:
    name: non-erp-prod_default
    external: true
```

Caddy site block (`Caddyfile.nontica`) — a **template**, NOT a Caddy `{$VAR}` reference:

the shared Caddyfile is read by the ERP-owned caddy container, whose environment has no
`NONTICA_HOST` — an undefined `{$VAR}` renders the site address empty and fails the whole
config at reload. `scripts/deploy.sh` therefore renders `__NONTICA_HOST__` with the real
host from the remote `.env` and syncs the result into the shared Caddyfile between
`# BEGIN nontica` / `# END nontica` markers (section replaced on change, appended if
absent — idempotent and rename-safe):

```
# nontica 生产入口（由 scripts/deploy.sh 幂等维护，勿手改本段）。
# 宿主回环转发：server compose 只发布 127.0.0.1:8080，caddy 容器经
# host-gateway 172.17.0.1 访问（2026-12-01 实测连通）。
# BEGIN nontica
__NONTICA_HOST__ {
	encode gzip
	reverse_proxy nontica-server-1:8080
}
# END nontica
```

- Caddy handles WS upgrade transparently; daemon WS heartbeats keep the link alive
  (Caddy has no default idle read timeout).
- gzip is safe: JSON API responses + SSE/WS payloads; streamed frames are flushed by
  Caddy's automatic flush for streaming responses… note: the UI WS is hijacked after
  upgrade, gzip applies to the HTTP upgrade response only, which is fine.

## 3. Secrets & first-time setup

Server-side `/opt/nontica/.env` (never in git):

```
POSTGRES_PASSWORD=<openssl rand -hex 32>
DAEMON_TOKEN=<openssl rand -hex 32>
HUMAN_TOKEN=<openssl rand -hex 32>
NONTICA_HOST=nontica.nondirectional.bond
```

`scripts/deploy.sh setup-remote` (first run only): ssh to host, mkdir `/opt/nontica`,
generate the three tokens via `openssl rand -hex 32` on the server, write `.env` (mode
600), remind the operator to add the DNS A record. `DATABASE_URL` is assembled inside
compose as `postgres://nontica:${POSTGRES_PASSWORD}@postgres:5432/nontica` — one fewer
secret to desync.

Token distribution afterwards: `DAEMON_TOKEN` → work machine daemon
`~/.nontica/config.yaml`; `HUMAN_TOKEN` → desktop remote-mode settings. Both are printed
once at setup time and never again (operator stores them in a password manager).

## 4. One-command deploy flow (`make deploy`)

```
make deploy
 └─ scripts/deploy.sh
     1. preflight (local): go toolchain present; DEPLOY_HOST resolved
        from deploy/.deploy.local (gitignored) — no hard-coded IP in git (AC8)
     2. cross-compile: CGO_ENABLED=0 GOOS=linux GOARCH=amd64
        go build ./cmd/server ./cmd/migrate → dist/linux-amd64/
     3. rsync dist/ + deploy/prod/* → root@host:/opt/nontica/
        (server-side layout: /opt/nontica/{Dockerfile,docker-compose.prod.yml,
         .env.example,Caddyfile.nontica,bin/nontica-server,bin/nontica-migrate})
     4. ssh: ensure /opt/nontica/.env exists (else abort with setup instructions)
     5. ssh: docker compose up -d --build
        (migrate runs to completion first; server starts only after exit 0)
     6. ssh: render the site block (real host from remote .env) and sync into
        /opt/non-erp/deploy/prod/Caddyfile between # BEGIN/END nontica markers
        (idempotent; timestamped backup before first change, then docker exec
        non-erp-prod-caddy-1 caddy reload --config /etc/caddy/Caddyfile)
     7. verify: curl -fsS https://$NONTICA_HOST/api/health (retry ~30s);
        also assert postgres has no published port, migrate container exited 0
     8. report + non-zero exit on any failure
```

Redeploy (R5) is the same command: postgres volume untouched, migrate no-ops, server
container recreated in-place (compose rolling recreate, seconds of downtime).

Server rollback: previous binaries are kept timestamped under `/opt/nontica/bin/`;
`make deploy ROLLBACK=previous` rsyncs them back and re-ups compose. (Migrations roll
forward only unless `migrate -down` is run manually — documented, not automated.)

## 5. Risks & mitigations

| Risk | Mitigation |
|---|---|
| caddy reload breaks ERP routing | reload is atomic & validates first: on failure the old config keeps running; Caddyfile backed up before first append; site block is additive |
| ERP compose re-numbers its network | nontica references the network by **name** (`non-erp-prod_default`, external), never by subnet; a re-create keeps the name |
| ERP compose renamed / removed | `docker compose up` fails loudly at network resolution (external network missing) — visible, not silent |
| DNS not yet propagated at first deploy | health check retries 30s then fails with a DNS-specific hint; wash.* keeps working regardless |
| migrate fails mid-deploy | server never starts (compose gate `service_completed_successfully`); rerun is safe |
| RAM pressure (1.0G avail) | postgres-alpine ≈ 60M + go server ≈ 40M ≪ available; no shared_buffers tuning needed |
| disk fill from logs | json-file capped 10m × 3 per service (AC6) |
| secret leakage into git | .env + .deploy.local + dist/ gitignored; .env.example placeholders only (AC8) |

## 6. Client hookup (docs only, no code changes)

- daemon: `~/.nontica/config.yaml` → `server_url: https://nontica.nondirectional.bond`,
  `daemon_token: <DAEMON_TOKEN>`; existing autostart flow unchanged.
- desktop: settings → connection → remote mode, `remote_url: https://…`,
  `human_token: <HUMAN_TOKEN>` (feature shipped in 11-26-desktop-remote-client).

## 7. What this design does NOT change

- No Go/TS code changes (server env contract already fits containerization; desktop
  remote mode already shipped). Desktop `electron.vite.config.ts` uncommitted diff is
  unrelated to this task.
- No ERP compose/Caddy network changes beyond appending one site block to the shared
  Caddyfile.
- No backup automation (Out of scope; ERP has its own backup.sh pattern — future task
  can copy it).
