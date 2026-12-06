// Shared types between the Electron main process and the renderer.
//
// The renderer has no Node access (sandbox: true, contextIsolation: true):
// everything it learns about process management comes through the
// window.nontica bridge, so these shapes are the IPC contract. Keep them in
// sync with src/main/* — both sides import this file.

/** Theme resolved by the renderer (@non/ui `useTheme().resolvedTheme`):
 *  the user setting may be 'system', but the overlay only cares about the
 *  two outcomes. Reported to main via `nontica:setTheme` (12-05). */
export type ResolvedTheme = 'light' | 'dark'

/** Connection mode of the desktop app (desktop.json "mode"). */
export type DesktopMode = 'local' | 'remote'

/** Supervisor process states, mirroring src/main/supervisor-logic.ts. */
export type SupervisorState =
  | 'unavailable'
  | 'stopped'
  | 'migrating'
  | 'starting-server'
  | 'waiting-health'
  | 'starting-daemon'
  | 'running'
  | 'degraded'
  | 'db-unreachable'
  | 'stopping'
  | 'remote'

/** Reason attached to a degraded/db-unreachable/unavailable status. */
export type SupervisorReason =
  | 'no-dsn'
  | 'migrate-failed'
  | 'port-in-use'
  | 'binaries-missing'
  | 'server-exited'
  | 'daemon-exited'
  | 'health-timeout'
  | null

/** Everything the renderer needs to know about process hosting. */
export interface SupervisorStatus {
  state: SupervisorState
  reason: SupervisorReason
  /** Connection mode: local hosting vs remote client. */
  mode: DesktopMode
  /** Server port (config value), present once config has loaded. */
  port: number
  /** Fully qualified ws:// URL for GET /api/ws (token already appended). */
  wsUrl: string
  /** HTTP base for the human API, e.g. http://127.0.0.1:8080. */
  httpUrl: string
  /** Address the hosted server listens on (config value), e.g. 127.0.0.1 or a ZeroTier IP. */
  bindAddr: string
  /** True when the supervisor spawned the server itself (vs. reusing one). */
  serverOwned: boolean
  /** Human-readable Chinese message for the current state, may be ''. */
  message: string
}

/** Sanitized desktop config: tokens are never sent in the clear. */
export interface PublicDesktopConfig {
  database_url: string
  bind_addr: string
  port: number
  mode: DesktopMode
  remote_url: string
  has_daemon_token: boolean
  has_human_token: boolean
  max_concurrent: number
  pi_executable: string
}

/** Fields the renderer may change through saveConfig(). daemon_token is fixed. */
export interface DesktopConfigPatch {
  database_url?: string
  bind_addr?: string
  port?: number
  mode?: DesktopMode
  remote_url?: string
  human_token?: string
  max_concurrent?: number
  pi_executable?: string
}

/** Upper bound on one task context file, decoded. Mirrors the server's
 * maxContextFileBytes (internal/handler/task_context_files.go); main checks
 * it before reading so an oversized file never enters renderer memory. */
export const MAX_CONTEXT_FILE_BYTES = 1 << 20

/** Result of readFileBase64: the absolute path read, its size in bytes and
 * the whole content as base64 (what POST /api/tasks context_files takes). */
export interface ReadFileResult {
  path: string
  size: number
  contentBase64: string
}

/** One tail line of ~/.nontica/desktop.log. */
export interface LogLine {
  /** Line prefix, one of [app] / [server] / [daemon] / [migrate]. */
  prefix: string
  text: string
}
