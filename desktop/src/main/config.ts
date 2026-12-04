// Config file management: ~/.nontica/desktop.json (0600).
//
// Merge/serialization logic lives in config-merge.ts (pure); this file does
// the electron-side file IO and secret generation.

import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { homedir } from 'node:os'
import { randomBytes } from 'node:crypto'

import {
  applyConfigDefaults,
  sanitizeConfig,
  parseConfigPatch,
  type DesktopConfig,
  type PublicDesktopConfig,
} from './config-merge'

/** Absolute path of the desktop config file. */
export function desktopConfigPath(): string {
  return join(homedir(), '.nontica', 'desktop.json')
}

/** Absolute path of the app log file. */
export function desktopLogPath(): string {
  return join(homedir(), '.nontica', 'desktop.log')
}

/** Absolute path of the daemon YAML the app generates for `--config`. */
export function desktopDaemonConfigPath(): string {
  return join(homedir(), '.nontica', 'desktop-daemon.yaml')
}

/**
 * Load the desktop config, creating it with defaults on first run. A missing
 * daemon_token is generated once (32 random bytes, hex) and persisted.
 */
export async function loadDesktopConfig(): Promise<DesktopConfig> {
  const path = desktopConfigPath()
  let raw: unknown = {}
  try {
    const data = await readFile(path, 'utf8')
    raw = JSON.parse(data) as unknown
  } catch {
    raw = {}
  }
  const cfg = applyConfigDefaults(raw)
  if (cfg.daemon_token === '') {
    cfg.daemon_token = randomBytes(32).toString('hex')
  }
  await saveDesktopConfig(cfg)
  return cfg
}

/** Persist the config atomically enough for our purpose (write + chmod). */
export async function saveDesktopConfig(cfg: DesktopConfig): Promise<void> {
  const path = desktopConfigPath()
  await mkdir(dirname(path), { recursive: true })
  const data = JSON.stringify(cfg, null, 2) + '\n'
  await writeFile(path, data, { encoding: 'utf8', mode: 0o600 })
  // writeFile mode is a creation hint only; enforce on existing files too.
  try {
    const { chmod } = await import('node:fs/promises')
    await chmod(path, 0o600)
  } catch {
    // best effort
  }
}

/** Renderer-facing sanitized view (no token plaintext). */
export function publicConfig(cfg: DesktopConfig): PublicDesktopConfig {
  return sanitizeConfig(cfg)
}

/**
 * Merge a renderer patch into the config. Returns null when the patch is
 * invalid (bad types) — the IPC layer turns that into an error reply.
 */
export function patchDesktopConfig(cfg: DesktopConfig, patch: unknown): DesktopConfig | null {
  return parseConfigPatch(cfg, patch)
}

/**
 * Serialize the daemon YAML consumed by `nontica daemon start --config`.
 * Field names follow internal/daemon/config.go (fileConfig).
 */
export function renderDaemonYaml(cfg: DesktopConfig, serverUrl: string): string {
  return [
    `server_url: ${serverUrl}`,
    `daemon_token: ${cfg.daemon_token}`,
    `max_concurrent: ${cfg.max_concurrent}`,
    `pi_executable: ${cfg.pi_executable}`,
    // The daemon needs the human token for the conversation issue tools
    // (nontica_create_issue / nontica_run_issue call the human API). Empty
    // keeps the key absent so the daemon treats the tools as unavailable.
    ...(cfg.human_token ? [`human_token: ${cfg.human_token}`] : []),
    '',
  ].join('\n')
}
