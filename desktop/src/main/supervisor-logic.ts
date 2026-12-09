// Pure helpers for the process supervisor — no electron imports, fully unit
// testable. The electron-coupled spawn logic lives in supervisor.ts.

import type { SupervisorReason, SupervisorState } from '../shared/types'
import type { RemoteHealth } from '../shared/types'

/** Binary names the desktop app needs, all built by `make build-desktop`. */
export const REQUIRED_BINARIES = ['nontica-server', 'nontica', 'nontica-migrate'] as const

/**
 * Resolve the directory holding the Go binaries.
 *
 * - packaged: electron-builder copies desktop/bin → process.resourcesPath/bin
 * - dev:      <repo>/desktop/bin, found by walking up from appRoot until a
 *             go.mod is found (NONTICA_REPO env overrides for exotic layouts)
 */
export function resolveBinDir(opts: {
  packaged: boolean
  resourcesPath?: string
  appPath?: string
  envRepo?: string
}): string {
  if (opts.packaged) {
    return joinPath(opts.resourcesPath ?? '', 'bin')
  }
  // Dev: locate <repo>/desktop relative to the app path. electron-vite runs
  // the main process from <repo>/desktop/out/<scope>; NONTICA_REPO overrides.
  if (opts.envRepo) {
    return joinPath(opts.envRepo, 'desktop', 'bin')
  }
  const appDir = normalizePath(opts.appPath ?? '')
  // .../desktop/out/main → .../desktop/out/main → replace out/<scope> with bin
  const outMatch = /(^|\/)desktop\/out\/(main|preload|renderer)$/.exec(appDir)
  if (outMatch) return joinPath(appDir.slice(0, appDir.length - outMatch[0].length), 'desktop', 'bin')
  if (/(^|\/)desktop$/.test(appDir)) return joinPath(appDir, 'bin')
  // Walk up a few levels as a last resort (repo root directly).
  let dir = appDir
  for (let i = 0; i < 6 && dir !== '' && dir !== '/'; i++) {
    if (/(^|\/)desktop$/.test(dir)) return joinPath(dir, 'bin')
    const idx = dir.lastIndexOf('/')
    if (idx <= 0) break
    dir = dir.slice(0, idx)
  }
  // Fallback: sibling bin/ next to the app dir.
  return joinPath(opts.appPath ?? '', '..', 'bin')
}


function normalizePath(p: string): string {
  return p.split('\\\\').join('/')
}

function joinPath(...parts: string[]): string {
  const joined = parts
    .filter((p) => p !== '' && p !== undefined)
    .join('/')
    .replace(/\/+/g, '/')
  return joined
}

/** Full path of one binary, or null when the name is not one of ours. */
export function resolveBin(binDir: string, name: string): string {
  return joinPath(binDir, name)
}

/**
 * Classify the health probe result so the supervisor can decide between
 * reusing an existing nontica server, failing on a foreign port squatter, or
 * starting its own server.
 */
export type HealthProbeVerdict = 'nontica' | 'foreign' | 'refused'

export function classifyHealthProbe(status: number | null, body: unknown): HealthProbeVerdict {
  if (status === null) return 'refused'
  if (status !== 200) return 'foreign'
  if (isNonticaHealth(body)) return 'nontica'
  return 'foreign'
}

/**
 * A health body is "shaped like nontica". Two-tier rule (design §7.2):
 *
 * - New servers (12-09-release-version-foundation) answer with an identity
 *   key: `{status:'ok', service:'nontica', version:…}` — trust `service`.
 * - Anything without a `service` key is judged by the old M1 contract
 *   (`{"status":"ok"}` and nothing else): nontica never emitted `version`
 *   or `db` before the identity key existed.
 *
 * The fallback matters: this machine had a non-nontica service on :8080
 * answering 200 `{"status":"ok","version":"0.1.0","db":{"connected":true,
 * "user_version":6}}`. It has no `service` key → old rule → `version` set →
 * foreign. (Historically design §4.3 keyed on `db.user_version` because that
 * response was mistaken for nontica's; keying on it would make the app
 * "reuse" a foreign server and its daemon token never matches.)
 */
export function isNonticaHealth(body: unknown): boolean {
  if (typeof body !== 'object' || body === null) return false
  const rec = body as { status?: unknown; service?: unknown; db?: unknown; version?: unknown }
  if (rec.status !== 'ok') return false
  if ('service' in rec) return rec.service === 'nontica' // 新 server：身份键说了算
  return rec.db === undefined && rec.version === undefined // 旧 server：M1 排除法，原样保留
}

/**
 * Narrow an /api/health response body into the fields the remote-mode
 * upgrade banner needs (design §7.3). Legal iff: an object whose `service`
 * is exactly 'nontica' (identity, same rule as isNonticaHealth) with a
 * non-empty string `version`. The optional min/latest fields are carried
 * only when they are non-empty strings — everything else (foreign service,
 * missing version, non-object, wrong types) returns null and the supervisor
 * silently drops the banner instead of showing garbage.
 */
export function parseRemoteHealth(body: unknown): RemoteHealth | null {
  if (typeof body !== 'object' || body === null) return null
  const rec = body as { service?: unknown; version?: unknown; min_client_version?: unknown; latest_client_version?: unknown }
  if (rec.service !== 'nontica') return null
  if (typeof rec.version !== 'string' || rec.version === '') return null
  const health: RemoteHealth = { version: rec.version }
  if (typeof rec.min_client_version === 'string' && rec.min_client_version !== '') {
    health.min_client_version = rec.min_client_version
  }
  if (typeof rec.latest_client_version === 'string' && rec.latest_client_version !== '') {
    health.latest_client_version = rec.latest_client_version
  }
  return health
}

export const HEALTH_WAIT_BUDGET_MS = 15_000
export const HEALTH_POLL_INTERVAL_MS = 250

/** Remote 模式 /api/health 探测超时（design §7.3）：5 秒拿不到就放弃横幅。 */
export const REMOTE_HEALTH_TIMEOUT_MS = 5_000

/** Kill grace periods (design §4.3): daemon 35s, server 10s, migrate 60s. */
export const DAEMON_KILL_GRACE_MS = 35_000
export const SERVER_KILL_GRACE_MS = 10_000
export const MIGRATE_TIMEOUT_MS = 60_000

// --- supervisor state machine -------------------------------------------------

const ACTIVE_STATES: readonly SupervisorState[] = [
  'migrating',
  'starting-server',
  'waiting-health',
  'starting-daemon',
  'running',
  'degraded',
  'db-unreachable',
  'unavailable',
]

/** True while the supervisor is bringing services up or serving them. */
export function isActiveState(state: SupervisorState): boolean {
  return ACTIVE_STATES.includes(state)
}

/** True while start() is between loadConfig and running. */
export function isStartingState(state: SupervisorState): boolean {
  return (
    state === 'migrating' || state === 'starting-server' || state === 'waiting-health' || state === 'starting-daemon'
  )
}

/**
 * Legal transitions. Kept declaratively so UI labels and tests agree with the
 * supervisor; start/stop drive the actual machine through these.
 */
export const STATE_TRANSITIONS: Readonly<Record<SupervisorState, readonly SupervisorState[]>> = {
  unavailable: ['stopped', 'stopping'],
  // → remote: remote-client mode skips hosting entirely (no children).
  stopped: ['migrating', 'db-unreachable', 'stopping', 'unavailable', 'remote'],
  // migrating → starting-daemon is the "reuse an existing server" path
  // (design §4.3: health already answers → skip spawning the server).
  migrating: ['starting-server', 'starting-daemon', 'db-unreachable', 'degraded', 'stopping'],
  'starting-server': ['waiting-health', 'starting-daemon', 'degraded', 'stopping'],
  'waiting-health': ['starting-daemon', 'degraded', 'stopping'],
  'starting-daemon': ['running', 'degraded', 'stopping'],
  running: ['degraded', 'stopping'],
  degraded: ['stopping', 'starting-server', 'migrating'],
  'db-unreachable': ['stopping', 'migrating', 'starting-server'],
  stopping: ['stopped', 'unavailable', 'stopping'],
  // Remote client mode: leaving it always walks through stopping (so a
  // switch back to local re-enters the normal start path from stopped).
  remote: ['stopping'],
}

export function canTransition(from: SupervisorState, to: SupervisorState): boolean {
  return STATE_TRANSITIONS[from].includes(to)
}

/** Chinese labels for the UI, one per supervisor state. */
export const STATE_LABELS: Readonly<Record<SupervisorState, string>> = {
  unavailable: '不可用',
  stopped: '已停止',
  migrating: '迁移数据库…',
  'starting-server': '启动服务…',
  'waiting-health': '等待服务就绪…',
  'starting-daemon': '启动守护进程…',
  running: '运行中',
  degraded: '异常',
  'db-unreachable': '数据库不可达',
  stopping: '正在停止…',
  remote: '远程连接',
}

/** Chinese explanation for failure reasons. */
export const REASON_MESSAGES: Readonly<Record<NonNullable<SupervisorReason>, string>> = {
  'no-dsn': '未配置数据库连接：请在设置中填写 database_url，或设置环境变量 DATABASE_URL。',
  'migrate-failed': '数据库迁移失败：请检查 database_url 是否正确、Postgres 是否可达。',
  'port-in-use': '端口已被其它程序占用：请在设置中更换端口，或停用占用该端口的进程。',
  'binaries-missing': '缺少 nontica 二进制文件：请在仓库根目录运行 make build-desktop。',
  'server-exited': 'server 进程异常退出。',
  'daemon-exited': 'daemon 进程异常退出。',
  'health-timeout': 'server 启动超时：15 秒内未通过健康检查。',
}

/** Compose a status message from state + reason. */
export function statusMessage(state: SupervisorState, reason: SupervisorReason): string {
  if (state === 'running' || state === 'remote') return ''
  if (reason) return REASON_MESSAGES[reason]
  return STATE_LABELS[state]
}

/**
 * Host a client on this machine can connect to for the given bind address.
 * Wildcards and the empty string are not connectable, so they fall back to
 * loopback; a bare IPv6 literal is bracketed so it can go into a URL.
 */
export function connectableHost(bindAddr: string): string {
  if (bindAddr === '' || bindAddr === '0.0.0.0' || bindAddr === '::' || bindAddr === '[::]') {
    return '127.0.0.1'
  }
  if (bindAddr.includes(':') && !bindAddr.startsWith('[')) {
    return `[${bindAddr}]`
  }
  return bindAddr
}

/**
 * Build the ws:// URL for the push channel. A non-empty human token is
 * appended as ?token= (browser WebSocket cannot send headers).
 */
export function buildWsUrl(bindAddr: string, port: number, humanToken: string): string {
  const base = `ws://${connectableHost(bindAddr)}:${port}/api/ws`
  if (!humanToken) return base
  return `${base}?token=${encodeURIComponent(humanToken)}`
}

/** Build the human API base URL. */
export function buildHttpUrl(bindAddr: string, port: number): string {
  return `http://${connectableHost(bindAddr)}:${port}`
}

// --- log line buffering ---------------------------------------------------------

/** Split a raw chunk into complete lines, carrying the trailing partial line. */
export class LineBuffer {
  private pending = ''

  push(chunk: string): string[] {
    this.pending += chunk
    const parts = this.pending.split('\n')
    this.pending = parts.pop() ?? ''
    return parts
  }

  /** Flush a final unterminated line (process exit). */
  flush(): string | null {
    if (this.pending === '') return null
    const line = this.pending
    this.pending = ''
    return line
  }
}

/**
 * Ring buffer of the most recent log lines, prefixed per source. Kept pure
 * (no fs) so tests cover trimming and the tail read.
 */
export class RingLog {
  private readonly lines: { prefix: string; text: string }[] = []

  constructor(private readonly capacity = 500) {}

  append(prefix: string, text: string): void {
    this.lines.push({ prefix, text })
    if (this.lines.length > this.capacity) {
      this.lines.splice(0, this.lines.length - this.capacity)
    }
  }

  /** Last `tail` lines, oldest first. */
  tail(tail: number): { prefix: string; text: string }[] {
    if (tail <= 0) return []
    return this.lines.slice(-tail)
  }

  get size(): number {
    return this.lines.length
  }
}

/**
 * Clamp a config port into the legal range; NaN / out-of-range falls back to
 * the default so a corrupt desktop.json cannot wedge startup.
 */
export function clampPort(raw: unknown, fallback = 8080): number {
  const n = typeof raw === 'number' ? raw : Number.parseInt(String(raw ?? ''), 10)
  if (!Number.isFinite(n) || n < 1 || n > 65535) return fallback
  return Math.trunc(n)
}

/** Clamp max_concurrent into 1..64. */
export function clampMaxConcurrent(raw: unknown, fallback = 4): number {
  const n = typeof raw === 'number' ? raw : Number.parseInt(String(raw ?? ''), 10)
  if (!Number.isFinite(n) || n < 1 || n > 64) return fallback
  return Math.trunc(n)
}

/**
 * Exponential backoff with jitter for the renderer ws client.
 * delay(n) = min(1000 * 2^n, 30000) * (0.8..1.2)
 */
export function backoffDelayMs(attempt: number, rand: () => number = Math.random): number {
  const base = Math.min(1000 * 2 ** Math.max(0, attempt), 30_000)
  const jitter = 0.8 + rand() * 0.4
  return Math.round(base * jitter)
}
