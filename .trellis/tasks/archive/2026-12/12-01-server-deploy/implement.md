# Implementation Plan: Server cloud deployment

Owner workflow note: implementation dispatches via `acp_delegate` (worker), review via
reviewer — per repo convention (not trellis_* agents). The main session stays the sole
writer of planning artifacts; step products land in-repo.

## Preconditions

- P1 Server SSH `root@47.113.180.54` passwordless (verified 2026-12-01).
- P2 Operator DNS action (user, once): A record `nontica.nondirectional.bond → 47.113.180.54`.
- P3 `desktop/electron.vite.config.ts` uncommitted diff is unrelated — do not touch it.

## Step 1 — Repo deployment artifacts (worker via acp_delegate)

Files to create (exact contract in design.md §2):

- [x] 1.1 `deploy/prod/Dockerfile` (alpine:3.22, COPY two static binaries)
- [x] 1.2 `deploy/prod/docker-compose.prod.yml` (name: nontica; postgres/migrate/server; loopback publish + external ERP network; json-file log caps; restart: unless-stopped)
- [x] 1.3 `deploy/prod/.env.example` (4 placeholders, no real values)
- [x] 1.4 `deploy/prod/Caddyfile.nontica` (`__NONTICA_HOST__` site block → `nontica-server-1:8080`, comment explains why)
- [x] 1.5 `scripts/deploy.sh` (subcommands: `setup-remote`, default=deploy; set -euo pipefail; preflight, cross-compile, rsync, compose up, caddy sync+reload, server-side health retry, timestamped bin backups keep-5, ROLLBACK=previous)
- [x] 1.6 `Makefile` targets: `deploy` (→ script), `deploy-setup`; `dist/` artifacts under `dist/linux-amd64/`
- [x] 1.7 `deploy/prod/README.md` runbook (setup, DNS, tokens, redeploy, rollback, logs, client hookup, troubleshooting incl. caddy/ERP interactions, image transfer, external network)
- [x] 1.8 `.gitignore`: `dist/`, `deploy/prod/.env`, `deploy/.deploy.local`; `deploy/.deploy.local.example` (`DEPLOY_HOST=root@<your-server>`)
- [x] 1.9 local `deploy/.deploy.local` with the real host (NOT committed)

Validation (gate G1, run locally, no server changes):
- [x] V1 `docker compose … config` parses; postgres service has no `ports:`
- [x] V2 `bash -n scripts/deploy.sh`; shellcheck 0 findings
- [x] V3 cross-build OK; `file dist/linux-amd64/*` shows ELF x86-64 statically linked
- [x] V4 repo scan: no real tokens/IP/domain in tracked files (AC8; task docs exempted by user, see prd.md Notes)
- [x] Reviewer pass on all files (acp_delegate reviewer) + 9 minor fixes applied

## Step 2 — First remote setup + deploy (main session drives, interactive) — ✅ DONE 2026-12-01

- [x] 2.1 `make deploy-setup`: server generates `.env` (3 × `openssl rand -hex 32`), mode 600; tokens echoed ONCE for the operator to store
- [x] 2.2 Operator: store tokens; confirm DNS A record live — verified server-side via `getent hosts` (dev-machine `dig` is unreliable: transparent proxy fake-ip 198.18.x.x)
- [x] 2.3 `make deploy` → compose build seconds, migrate exits 0 (12 migrations applied), server healthy
- [x] 2.4 Verify: `curl https://nontica.nondirectional.bond/api/health` = 200 **from the server** (AC1); `docker ps` shows postgres `5432/tcp` only + server `127.0.0.1:8080->8080/tcp` (AC6); `wash.nondirectional.bond` still 200 (ERP non-regression); migrate re-run 0.2s exit 0 with no new `applied` rows, `schema_migrations` = 12 (AC2 idempotency); log caps `{max-size:10m,max-file:3}` on all three; restart=unless-stopped on postgres/server; mem server 5MB + postgres 37MB.

**Issues hit and fixed during Step 2 (all folded back into repo artifacts):**

1. **Server had no `rsync`** (Debian minimal) → `apt-get install rsync` on the host. Prerequisite, not scripted (ssh+apt is itself the bootstrap).
2. **`postgres:17-alpine` not found** — host's Aliyun registry mirror (`b6qzbvi5.mirror.aliyuncs.com`) doesn't carry it and docker.io is unreachable from CN. Fix: `docker pull` locally, `docker save | gzip | ssh 'gunzip | docker load'`. Gotcha: on Apple Silicon a plain `docker pull` yields an arm64-only image; the first `docker save` of that produced a manifest the amd64 host rejected (`content digest … not found`). Had to re-pull the multi-arch manifest list and re-save; the host then picked amd64. Documented in README 排障.
3. **D6 loopback reverse-proxy path did not work** → design revised (§1.a): ERP caddy is on `non-erp-prod_default` (172.19.0.x), `172.17.0.1` is the `docker0` gateway with a `linkdown` route (the earlier probe used a throwaway container on the default bridge, so it misleadingly succeeded), **and** Docker 28+ installs a per-network hairpin rule (`-d 127.0.0.1/32 ! -i br-<net> … DNAT`) so a `127.0.0.1` publish is only reachable from the publishing compose's own network. Fix: compose joins `non-erp-prod_default` as an **external** network (by name, never subnet), Caddy site block → `reverse_proxy nontica-server-1:8080`. ERP untouched. Loopback publish kept for host-local debug only.
4. **Local `curl https://<domain>` always fails on the dev machine** — transparent proxy (fake-ip DNS → 198.18.x.x, `SSL_ERROR_SYSCALL`, http → 403). Not a deploy problem (server-side curl = 200). Fix: `verify_health` now curls **from the server via ssh**, with a HINT line 5 explaining the dev-machine proxy symptom.
5. First health window raced ACME issuance + server `start_period` (caddy logged `dial … connection refused` for ~10s after cert issuance while server was still starting) — the 90s window (review fix #3) covers it; subsequent deploys verify in <1s.

Rollback point: any failure → `docker compose -p nontica down` (volume empty at this stage, safe to `-v`); restore Caddyfile from timestamped backup + `caddy reload`

## Step 3 — End-to-end acceptance — ✅ DONE 2026-12-01 (3.2 desktop UI and 3.5 host reboot handed to the operator)

- [x] 3.1 Work machine daemon → **AC3 ✅**. An isolated e2e daemon (`HOME=<scratch>` so `daemon.id`/log are separate from the desktop's; `daemon start --config <tmp>` with `server_url=https://nontica.nondirectional.bond` + the prod `DAEMON_TOKEN`) registered (`daemon registered … runtimes=1 pi_version=1.7.0`), received the task over the **wss** wakeup, started a real pi, and the task reached `completed` in ~10 s: `hello.txt` written in `project.root_path`, `result.output` = 「done…」, `task_message` rows thinking 163 / text 34 / tool_use 1 / tool_result 1 (streamed frames landed through the proxy). **AC7 partial ✅**: with the daemon running, `docker restart nontica-server-1` → daemon logged `websocket disconnected` → `websocket connected` within seconds, public health 200.
- [x] 3.3 Certificate → **AC5 ✅**: `openssl s_client` issuer Let's Encrypt CN=YE1, valid 2026-12-01 → 2027-03-01, SAN `DNS:nontica.nondirectional.bond`; `http://` → 308 → https.
- [x] 3.4 Redeploy → **AC2 ✅**: per-table counts identical before/after (`workspace 1 / agent 1 / project 1 / task 4 / task_message 211 / completed 1`), `make deploy` 5.65 s vs ~minutes for the first (image build + ACME).
- [x] 3.6 Log caps → **AC6 ✅**: `docker inspect` LogConfig `{"max-file":"3","max-size":"10m"}`; `docker ps` postgres `5432/tcp` (no host port), server `127.0.0.1:8080->8080/tcp` only.
- [x] 3.2 (server side) UI WS through the proxy: `GET /api/workspaces/{wid}/ws` with Bearer + `Connection: Upgrade` → **101** then frames (curl times out receiving them = upgrade succeeded). Browser-side login/stream/cancel in desktop remote mode is the operator's hands-on check (desktop remote mode already shipped in 11-26-desktop-remote-client; `remote_url=https://nontica.nondirectional.bond`, `human_token=<HUMAN_TOKEN>`).
- [ ] 3.5 Optional host reboot (ERP co-hosted) — not run; needs operator consent. `restart: unless-stopped` on postgres/server + docker's restart policy is in place; `docker restart nontica-server-1` already proved daemon auto-reconnect.

**e2e lessons (environment, not deployment defects):**

- A real pi under an isolated `HOME` has no `settings.json` → no `defaultProvider: magpie`; it falls back to the first provider in `models.json` (`openai`), whose TLS the dev-machine proxy kills → `failed(provider_network)` / `ECONNRESET`. With `--model magpie/…` set on the agent, pi needs `PI_CODING_AGENT_DIR=<REAL ~/.pi/agent>` to see the magpie provider — and that path must be **absolute**: `HOME=/tmp/x PI_CODING_AGENT_DIR=$HOME/.pi/agent` on one line expands `$HOME` to the scratch dir (empty agent dir → `Model "magpie/…" not found` → `agent_error: pi RPC exited before agent_settled`). The daemon passes its own `os.Environ()` to pi (`internal/agent/pi.go:276`), so the env must be right on the daemon's command line.
- `curl` must send `--http1.1 -H 'Connection: Upgrade'` alone; `Connection: keep-alive, Upgrade` gets rewritten by curl's own HTTP layer and gorilla answers 400 `'upgrade' token not found in 'Connection' header`.

## Step 4 — Wrap-up (Phase 3)

- [x] 4.1 Spec update: `.trellis/spec/backend/deployment-guidelines.md` (new) — deployment contract, external-network reverse proxy + rejected loopback paths, Caddy append protocol, `deploy.sh` rules (UTF-8 `$var（`, server-side health/DNS), host ops facts, client hookup, change checklist; `backend/index.md` (pre-dev checklist row + index row) and `database-guidelines.md` Stack row point at it.
- [ ] 4.2 Commit (message: `feat(deploy): docker compose prod stack + one-command deploy`), task archive via finish-work flow — **exclude** `desktop/electron.vite.config.ts` (unrelated diff, P3)
- [ ] 4.3 Journal entry: server facts (RAM 1.6G, ERP cohost), caddy append protocol, DNS record name

## Validation commands summary

```bash
docker compose -f deploy/prod/docker-compose.prod.yml --env-file /tmp/env config -q   # V1
bash -n scripts/deploy.sh && shellcheck scripts/deploy.sh                              # V2
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/server ./cmd/migrate             # V3 (via make)
grep -rn "nondirectional.bond\|47.113" --include="*" deploy/prod scripts Makefile     # V4 expect only docs/example-free hits
curl -fsS https://nontica.nondirectional.bond/api/health                              # AC1
```
