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

/** Engines a locally hosted daemon may enable. */
export const DESKTOP_PROVIDERS = ['pi', 'codex'] as const
export type DesktopProvider = (typeof DESKTOP_PROVIDERS)[number]

function isDesktopProvider(value: unknown): value is DesktopProvider {
  return typeof value === 'string' && (DESKTOP_PROVIDERS as readonly string[]).includes(value)
}

/** Parse an explicit engine list; null means absent or invalid. */
export function parseDesktopProviders(value: unknown): DesktopProvider[] | null {
  if (!Array.isArray(value) || value.length === 0) return null
  const providers: DesktopProvider[] = []
  for (const item of value) {
    if (!isDesktopProvider(item) || providers.includes(item)) return null
    providers.push(item)
  }
  return providers
}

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

/**
 * 远程 server 的 /api/health 摘要（12-09-release-version-foundation）：主进程
 * 在 remote 模式拉取后随 SupervisorStatus 下发，渲染进程据此判断是否显示
 * 「桌面端过旧」横幅。镜像 server 侧 healthResponse（design §5.3）；min/latest
 * 仅在非空时存在（Go omitempty）。拉取失败 / 非法体时 supervisor 持有 null。
 */
export interface RemoteHealth {
  version: string
  min_client_version?: string
  latest_client_version?: string
}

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
  /**
   * Remote-mode only (design §7.3): the fetched /api/health summary of the
   * configured target. null / undefined while the probe has not completed,
   * failed, timed out, or the body was not a nontica health — the renderer
   * treats all of those as "no banner". Always absent in local mode.
   */
  remoteHealth?: RemoteHealth | null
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
  codex_executable: string
  providers: DesktopProvider[]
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
  codex_executable?: string
  providers?: DesktopProvider[]
}

/** Upper bound on one task context file, decoded. Mirrors the server's
 * maxContextFileBytes (internal/handler/task_context_files.go); main checks
 * it before reading so an oversized file never enters renderer memory. */
export const MAX_CONTEXT_FILE_BYTES = 1 << 20

/** Upper bound on one multimodal image attachment, decoded. Mirrors the
 * server's maxContextImageBytes (internal/handler/task_context_files.go):
 * an image is both a context file and a pi vision part, so it gets its own,
 * bigger cap. Passed as `maxBytes` to readFileBase64 when the picked file is
 * an image (12-13-conversation-attachments). */
export const MAX_IMAGE_BYTES = 5 << 20

/** "1 MiB" / "5 MiB" / "512 KiB" … for the readFileBase64 size error. The
 * renderer only ever asks for the two caps above, but main clamps whatever
 * it is asked for, so the message names the cap actually enforced. */
export function humanByteCap(bytes: number): string {
  if (bytes >= 1 << 20 && bytes % (1 << 20) === 0) return `${bytes >> 20} MiB`
  if (bytes >= 1 << 10 && bytes % (1 << 10) === 0) return `${bytes >> 10} KiB`
  return `${bytes} B`
}

/** Result of readFileBase64: the absolute path read, its size in bytes and
 * the whole content as base64 (what POST /api/tasks context_files takes). */
export interface ReadFileResult {
  path: string
  size: number
  contentBase64: string
}

/** Result of readClipboardImage / readContextImage: image bytes as base64
 * plus their mime type. `mime` is `image/png` for clipboard bitmaps (the
 * conversion target) and `''` for readContextImage, where the renderer only
 * ever re-encodes the bytes through a canvas and never needs the type. */
export interface ImageContentResult {
  contentBase64: string
  mime: string
}

/** One tail line of ~/.nontica/desktop.log. */
export interface LogLine {
  /** Line prefix, one of [app] / [server] / [daemon] / [migrate]. */
  prefix: string
  text: string
}
