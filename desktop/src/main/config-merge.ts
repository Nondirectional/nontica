// Pure desktop-config helpers: defaults merge, sanitization, patch parsing.
// No electron / node APIs so vitest can exercise every rule.

export interface DesktopConfig {
  database_url: string
  bind_addr: string
  port: number
  daemon_token: string
  human_token: string
  max_concurrent: number
  pi_executable: string
}

export interface PublicDesktopConfig {
  database_url: string
  bind_addr: string
  port: number
  has_daemon_token: boolean
  has_human_token: boolean
  max_concurrent: number
  pi_executable: string
}

const DEFAULTS: DesktopConfig = {
  database_url: '',
  bind_addr: '127.0.0.1',
  port: 8080,
  daemon_token: '',
  human_token: '',
  max_concurrent: 4,
  pi_executable: 'pi',
}

function asString(v: unknown): string | undefined {
  return typeof v === 'string' ? v : undefined
}

function asNumber(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined
}

const IPV4 = /^(?:\d{1,3}\.){3}\d{1,3}$/
const HOSTNAME = /^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$/

/**
 * A listen address and nothing else: IPv4, hostname, bare IPv6 (≥2 colons),
 * or bracketed IPv6. Rejects anything carrying a port / CIDR / path, which
 * would otherwise leak into the URLs the desktop builds.
 */
export function isListenAddress(v: string): boolean {
  if (v === '') return false
  if (v.includes('[') || v.includes(']')) {
    const m = /^\[([0-9A-Fa-f:.]+)\]$/.exec(v)
    return m !== null && m[1].includes(':')
  }
  if (v.includes(':')) return v.split(':').length >= 3 && /^[0-9A-Fa-f:.]+$/.test(v)
  return IPV4.test(v) || HOSTNAME.test(v)
}

/**
 * Merge a raw parsed JSON value over the defaults. Unknown fields are
 * ignored; wrong-typed fields fall back to defaults so a corrupt file cannot
 * wedge startup (design §6: read-time merge keeps upgrades painless).
 */
export function applyConfigDefaults(raw: unknown): DesktopConfig {
  const src = (typeof raw === 'object' && raw !== null ? raw : {}) as Record<string, unknown>
  const port = asNumber(src.port)
  const maxConcurrent = asNumber(src.max_concurrent)
  return {
    database_url: asString(src.database_url) ?? DEFAULTS.database_url,
    bind_addr: (asString(src.bind_addr) ?? '').trim() || DEFAULTS.bind_addr,
    port: port !== undefined && port >= 1 && port <= 65535 ? Math.trunc(port) : DEFAULTS.port,
    daemon_token: asString(src.daemon_token) ?? DEFAULTS.daemon_token,
    human_token: asString(src.human_token) ?? DEFAULTS.human_token,
    max_concurrent:
      maxConcurrent !== undefined && maxConcurrent >= 1 && maxConcurrent <= 64
        ? Math.trunc(maxConcurrent)
        : DEFAULTS.max_concurrent,
    pi_executable: asString(src.pi_executable) || DEFAULTS.pi_executable,
  }
}

/** Strip token plaintext: booleans only. */
export function sanitizeConfig(cfg: DesktopConfig): PublicDesktopConfig {
  return {
    database_url: cfg.database_url,
    bind_addr: cfg.bind_addr,
    port: cfg.port,
    has_daemon_token: cfg.daemon_token !== '',
    has_human_token: cfg.human_token !== '',
    max_concurrent: cfg.max_concurrent,
    pi_executable: cfg.pi_executable,
  }
}

/** Fields the renderer may set; everything else (daemon_token) is rejected. */
export interface ConfigPatchInput {
  database_url?: unknown
  bind_addr?: unknown
  port?: unknown
  human_token?: unknown
  max_concurrent?: unknown
  pi_executable?: unknown
}

/**
 * Apply a validated patch. An empty human_token string clears the token
 * (turns auth off); absent fields keep their value. Returns null when any
 * present field has a wrong type or out-of-range value.
 */
export function parseConfigPatch(cfg: DesktopConfig, patch: unknown): DesktopConfig | null {
  if (typeof patch !== 'object' || patch === null) return null
  const src = patch as ConfigPatchInput
  const next: DesktopConfig = { ...cfg }

  if (src.database_url !== undefined) {
    if (typeof src.database_url !== 'string') return null
    next.database_url = src.database_url.trim()
  }
  if (src.bind_addr !== undefined) {
    if (typeof src.bind_addr !== 'string') return null
    const bindAddr = src.bind_addr.trim()
    // A listen address, nothing more: hostname, IPv4, or IPv6 literal (bare
    // or bracketed). Rejects schemes, whitespace, port/path/query suffixes
    // ("host:80", "1.2.3.4/24", "example.com/path") — connectableHost would
    // otherwise build "http://host:80:8080" (review N2).
    if (bindAddr === '' || /\s/.test(bindAddr) || bindAddr.includes('://')) return null
    if (!isListenAddress(bindAddr)) return null
    next.bind_addr = bindAddr
  }
  if (src.port !== undefined) {
    const port = asNumber(src.port)
    if (port === undefined || port < 1 || port > 65535) return null
    next.port = Math.trunc(port)
  }
  if (src.human_token !== undefined) {
    if (typeof src.human_token !== 'string') return null
    next.human_token = src.human_token.trim()
  }
  if (src.max_concurrent !== undefined) {
    const n = asNumber(src.max_concurrent)
    if (n === undefined || n < 1 || n > 64) return null
    next.max_concurrent = Math.trunc(n)
  }
  if (src.pi_executable !== undefined) {
    if (typeof src.pi_executable !== 'string' || src.pi_executable.trim() === '') return null
    next.pi_executable = src.pi_executable.trim()
  }
  return next
}
