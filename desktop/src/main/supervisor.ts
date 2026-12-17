// Process supervisor: owns the nontica server and daemon child processes.
//
// State machine (design §4.3):
//   unavailable → stopped → migrating → starting-server → waiting-health
//   → starting-daemon → running; failure branches degraded / db-unreachable.
// stop() walks backwards; restart() = stop + start (daemon only when the
// server is borrowed).
//
// Hard rules:
// - Every child is killed on stop, on error paths, and on app quit. No leaks.
// - migrate timeout kills the child before db-unreachable is declared.
// - A child 'exit' while running → degraded with exit code/signal logged.

import { spawn, type ChildProcess } from 'node:child_process'
import { access, constants, writeFile, mkdir } from 'node:fs/promises'
import { dirname } from 'node:path'
import net from 'node:net'

import type {
  SupervisorState,
  SupervisorReason,
  SupervisorStatus,
  DesktopMode,
  RemoteHealth,
} from '../shared/types'
import {
  buildWsUrl,
  buildHttpUrl,
  connectableHost,
  classifyHealthProbe,
  parseRemoteHealth,
  resolveBinDir,
  resolveBin,
  REQUIRED_BINARIES,
  canTransition,
  statusMessage,
  HEALTH_WAIT_BUDGET_MS,
  HEALTH_POLL_INTERVAL_MS,
  REMOTE_HEALTH_TIMEOUT_MS,
  DAEMON_KILL_GRACE_MS,
  SERVER_KILL_GRACE_MS,
  MIGRATE_TIMEOUT_MS,
  clampPort,
} from './supervisor-logic'
import { buildRemoteUrls, hostLabel } from './remote'
import { loadDesktopConfig, saveDesktopConfig, patchDesktopConfig, publicConfig, renderDaemonYaml, desktopDaemonConfigPath } from './config'
import type { PublicDesktopConfig, DesktopConfigPatch } from '../shared/types'
import type { AppLog } from './log'
import type { DesktopConfig } from './config-merge'

/** Callbacks the supervisor uses to reach the app (window, tray, ipc). */
export interface SupervisorHooks {
  onStatus(status: SupervisorStatus): void
  log: AppLog
}

interface RunningProcs {
  server: ChildProcess | null
  daemon: ChildProcess | null
}

export class Supervisor {
  private state: SupervisorState = 'stopped'
  private reason: SupervisorReason = null
  private cfg: DesktopConfig = {
    database_url: '',
    bind_addr: '127.0.0.1',
    port: 8080,
    mode: 'local',
    remote_url: '',
    daemon_token: '',
    human_token: '',
    max_concurrent: 4,
    pi_executable: 'pi',
    codex_executable: 'codex',
    providers: ['pi'],
  }
  private binDir = ''
  private serverOwned = false
  /** Remote 模式拉到的 /api/health 摘要（design §7.3）；仅 remote 态可能有值。 */
  private remoteHealth: RemoteHealth | null = null
  private procs: RunningProcs = { server: null, daemon: null }
  private starting = false
  private stopping = false
  /** How start() was last invoked, so saveConfig() can re-run the full cycle. */
  private startArgs: { packaged: boolean; resourcesPath: string; appPath: string } = {
    packaged: false,
    resourcesPath: '',
    appPath: '',
  }
  private seq = 0

  constructor(private readonly hooks: SupervisorHooks) {}

  // --- status plumbing ---------------------------------------------------------

  /** True while this instance runs in remote-client mode (no children). */
  get isRemote(): boolean {
    return this.cfg.mode === 'remote'
  }

  /** Remote-client URLs from the configured target; null in local mode. */
  private remoteUrls(): { httpUrl: string; wsUrl: string } | null {
    if (this.cfg.mode !== 'remote' || this.cfg.remote_url === '') return null
    return buildRemoteUrls(this.cfg.remote_url, this.cfg.human_token)
  }

  private statusObject(): SupervisorStatus {
    const remote = this.remoteUrls()
    const base = {
      state: this.state,
      reason: this.reason,
      port: clampPort(this.cfg.port),
      mode: this.cfg.mode satisfies DesktopMode,
      serverOwned: this.serverOwned,
      message: statusMessage(this.state, this.reason),
    }
    if (remote) {
      // Remote client: URLs point at the configured target; bindAddr carries
      // the display host so the header can show 远程：<host>。remoteHealth 为
      // null / undefined（未拉到）时渲染进程不显示升级横幅。
      return {
        ...base,
        bindAddr: hostLabel(remote.httpUrl),
        wsUrl: remote.wsUrl,
        httpUrl: remote.httpUrl,
        remoteHealth: this.remoteHealth,
      }
    }
    return {
      ...base,
      bindAddr: this.cfg.bind_addr,
      wsUrl: buildWsUrl(this.cfg.bind_addr, clampPort(this.cfg.port), this.cfg.human_token),
      httpUrl: buildHttpUrl(this.cfg.bind_addr, clampPort(this.cfg.port)),
    }
  }

  private emit(): void {
    this.seq += 1
    this.hooks.onStatus(this.statusObject())
  }

  private setState(next: SupervisorState, reason: SupervisorReason = null): void {
    if (this.state === next && this.reason === reason) return
    if (!canTransition(this.state, next)) {
      // Force-stop transitions are always legal; everything else follows the
      // table. Log instead of throwing so a missed branch cannot take the app
      // down.
      if (next !== 'stopping') {
        this.hooks.log.app(`非法状态转移 ${this.state} → ${next}（已忽略）`)
        return
      }
    }
    this.state = next
    this.reason = reason
    this.hooks.log.app(`状态: ${next}${reason ? ` (${reason})` : ''}`)
    this.emit()
  }

  getStatus(): SupervisorStatus {
    return this.statusObject()
  }

  // --- binaries ----------------------------------------------------------------

  /** Resolve the binary dir; sets state=unavailable when files are missing. */
  private async resolveBinaries(packaged: boolean, resourcesPath: string, appPath: string): Promise<boolean> {
    this.binDir = resolveBinDir({
      packaged,
      resourcesPath,
      appPath,
      envRepo: process.env.NONTICA_REPO,
    })
    for (const name of REQUIRED_BINARIES) {
      const p = resolveBin(this.binDir, name)
      try {
        await access(p, constants.X_OK)
      } catch {
        this.reason = 'binaries-missing'
        this.setState('unavailable')
        this.hooks.log.app(`缺少二进制: ${p}`)
        return false
      }
    }
    return true
  }

  // --- lifecycle ---------------------------------------------------------------

  async start(packaged: boolean, resourcesPath: string, appPath: string): Promise<void> {
    this.startArgs = { packaged, resourcesPath, appPath }
    if (this.starting) return
    this.starting = true
    try {
      await this.startInner(packaged, resourcesPath, appPath)
    } finally {
      this.starting = false
    }
  }

  private async startInner(packaged: boolean, resourcesPath: string, appPath: string): Promise<void> {
    // Remote-client mode: no local children at all. Load the config first so
    // the emitted status carries the remote URLs, and short-circuit before
    // resolveBinaries — a remote controller may not have the Go binaries.
    const cfg = await loadDesktopConfig()
    this.cfg = cfg
    this.emit()
    if (cfg.mode === 'remote') {
      if (cfg.remote_url === '') {
        // applyConfigDefaults already turns this shape into local mode; this
        // is a belt-and-braces guard for a config object built elsewhere.
        this.hooks.log.app('mode=remote 但 remote_url 为空，不启动任何进程')
        return
      }
      this.serverOwned = false
      this.hooks.log.app(`远程客户端模式：连接 ${cfg.remote_url}，不启动本地进程`)
      // 先清空上一次的结果再拉（重进 remote 不得展示旧目标的横幅）；拉完后
      // fetchRemoteHealth 会再 emit 一次把 remoteHealth 下发给渲染进程。
      this.remoteHealth = null
      this.setState('remote')
      void this.fetchRemoteHealth()
      return
    }
    if (!(await this.resolveBinaries(packaged, resourcesPath, appPath))) return

    const dsn = cfg.database_url || process.env.DATABASE_URL || ''
    if (!dsn) {
      this.setState('db-unreachable', 'no-dsn')
      return
    }

    this.setState('migrating')
    const migrated = await this.runMigrate(dsn)
    if (!migrated) {
      this.setState('db-unreachable', 'migrate-failed')
      return
    }

    const port = clampPort(cfg.port)
    // Everything on this machine talks to the server through the address a
    // client would use: a specific bind_addr (e.g. a ZeroTier IP) is dialed
    // directly, wildcards fall back to loopback. Probing 127.0.0.1 while the
    // server listens only on 10.x.y.z would never see it (review B1).
    const host = connectableHost(cfg.bind_addr)
    const probe = await probeHealth(port, host)
    const verdict = classifyHealthProbe(probe.status, probe.body)
    if (verdict === 'nontica') {
      this.serverOwned = false
      this.hooks.log.app(`复用 ${host}:${port} 上已有的 nontica server`)
    } else if (verdict === 'foreign') {
      this.serverOwned = false
      this.setState('degraded', 'port-in-use')
      this.hooks.log.app(`端口 ${port} 被非 nontica 程序占用`)
      return
    } else if (await portListening(port, host)) {
      // Health request failed but something holds the TCP port: treat as
      // occupied (design §4.3: non-ECONNREFUSED errors → port-in-use).
      this.serverOwned = false
      this.setState('degraded', 'port-in-use')
      this.hooks.log.app(`端口 ${port} 被占用且 /api/health 无响应`)
      return
    } else {
      this.serverOwned = true
      this.setState('starting-server')
      const ok = await this.spawnServer(dsn, port)
      if (!ok) return // spawnServer already moved the state machine
      this.setState('waiting-health')
      const healthy = await this.waitHealth(port, host)
      if (!healthy) {
        await this.killServer()
        this.setState('degraded', 'health-timeout')
        return
      }
    }

    this.setState('starting-daemon')
    if (cfg.providers.length === 0) {
      this.hooks.log.app('执行引擎配置无效，请在连接设置选择 Pi 或 Codex 后重新连接')
      this.setState('degraded', 'daemon-exited')
      return
    }
    const daemonOk = await this.spawnDaemon(port, host)
    if (!daemonOk) return
    this.setState('running')
  }

  /**
   * Stop children in reverse order; borrowed servers are left alone. Safe in
   * remote mode too: both kills are no-ops when procs are null, and the
   * remote→stopping edge exists so a mode switch back to local can re-enter
   * the normal start path from stopped.
   */
  async stop(): Promise<void> {
    if (this.stopping) return
    this.stopping = true
    try {
      this.setState('stopping')
      await this.killDaemon()
      if (this.serverOwned) await this.killServer()
      this.serverOwned = false
      this.setState('stopped')
    } finally {
      this.stopping = false
    }
  }

  /** Restart: full cycle when we own the server, daemon-only otherwise. */
  async restart(packaged: boolean, resourcesPath: string, appPath: string): Promise<void> {
    if (this.stopping) return
    if (this.cfg.mode === 'remote') {
      if (this.state !== 'remote') {
        // Just switched local → remote: children may still be alive. Stop
        // (kills them, running → stopping → stopped), then start() reloads
        // the config and short-circuits into the remote state.
        await this.stop()
        await this.start(packaged, resourcesPath, appPath)
        return
      }
      // Already remote: nothing to bounce; re-emit so the renderer picks up
      // the current remote URLs and reconnects. Only this.cfg counts — a
      // disk-side hand edit takes effect on the next app start. 重连同时重跑
      // health 探测（横幅刷新）：先清空再拉，拉完由 fetchRemoteHealth 补发。
      this.hooks.log.app('远程模式重新连接')
      this.remoteHealth = null
      this.emit()
      void this.fetchRemoteHealth()
      return
    }
    // mode !== 'remote' is guaranteed by the early return above, so the old
    // borrowed check (running + not owned) cannot fire in remote mode.
    const borrowed = !this.serverOwned && this.state === 'running'
    if (borrowed) {
      // Only bounce the daemon; the server is not ours.
      await this.killDaemon()
      this.setState('stopped')
      await this.start(packaged, resourcesPath, appPath)
      return
    }
    await this.stop()
    await this.start(packaged, resourcesPath, appPath)
  }

  /** Force-kill everything (app quit path). Null-safe no-ops in remote mode. */
  async killAll(): Promise<void> {
    await this.killDaemon()
    await this.killServer()
  }

  // --- config access for IPC -----------------------------------------------------

  getConfig(): PublicDesktopConfig {
    return publicConfig(this.cfg)
  }

  async saveConfig(patch: DesktopConfigPatch): Promise<PublicDesktopConfig | null> {
    const next = patchDesktopConfig(this.cfg, patch)
    if (!next) return null
    const modeChanged = next.mode !== this.cfg.mode
    this.cfg = next
    await saveDesktopConfig(this.cfg)
    // A mode flip (local ↔ remote) is a different topology, not a new URL:
    // in local mode the server + daemon children are ours and still alive, and
    // in remote mode the status is derived from the config. Leaving the
    // supervisor as it was produced a hybrid — remote URLs in the status, local
    // children running — and the renderer dialed the remote socket with the
    // local server's persisted workspace id (404 forever, 「无法连接」). Do the
    // full cycle here so the saved state is always coherent; the renderer does
    // not need a separate 「重新连接」 for it.
    if (modeChanged) {
      await this.restart(this.startArgs.packaged, this.startArgs.resourcesPath, this.startArgs.appPath)
      return publicConfig(this.cfg)
    }
    // Same mode, new URL/token: refresh the status (URLs may have changed);
    // the actual reconnect happens when the renderer calls restart().
    this.emit()
    return publicConfig(this.cfg)
  }

  // --- children ------------------------------------------------------------------

  private runMigrate(dsn: string): Promise<boolean> {
    const bin = resolveBin(this.binDir, 'nontica-migrate')
    this.hooks.log.app(`执行迁移: ${bin}`)
    return new Promise((resolve) => {
      let child: ChildProcess
      try {
        child = spawn(bin, ['-dsn', dsn], this.spawnEnv())
      } catch (err) {
        this.hooks.log.app(`迁移启动失败: ${String(err)}`)
        resolve(false)
        return
      }
      let done = false
      const timer = setTimeout(() => {
        if (done) return
        done = true
        this.hooks.log.app('迁移超时，强制结束进程')
        try {
          child.kill('SIGKILL')
        } catch {
          /* already gone */
        }
        resolve(false)
      }, MIGRATE_TIMEOUT_MS)

      const wire = (stream: NodeJS.ReadableStream | null, isErr: boolean) => {
        if (!stream) return
        stream.on('data', (chunk: Buffer) => {
          this.hooks.log.child('migrate', chunk.toString('utf8'))
          void isErr
        })
      }
      wire(child.stdout, false)
      wire(child.stderr, true)

      child.on('error', (err) => {
        if (done) return
        done = true
        clearTimeout(timer)
        this.hooks.log.app(`迁移进程错误: ${String(err)}`)
        resolve(false)
      })
      child.on('exit', (code, signal) => {
        this.hooks.log.endChild('migrate')
        if (done) return
        done = true
        clearTimeout(timer)
        if (code === 0) {
          resolve(true)
        } else {
          this.hooks.log.app(`迁移失败: code=${code} signal=${signal ?? '-'}`)
          resolve(false)
        }
      })
    })
  }

  private spawnServer(dsn: string, port: number): Promise<boolean> {
    const bin = resolveBin(this.binDir, 'nontica-server')
    const env: Record<string, string> = {
      ...baseEnv(),
      DATABASE_URL: dsn,
      PORT: String(port),
      BIND_ADDR: this.cfg.bind_addr,
    }
    if (this.cfg.daemon_token) env.DAEMON_TOKEN = this.cfg.daemon_token
    if (this.cfg.human_token) env.HUMAN_TOKEN = this.cfg.human_token

    return new Promise((resolve) => {
      let child: ChildProcess
      try {
        child = spawn(bin, [], { env, stdio: ['ignore', 'pipe', 'pipe'], detached: false })
      } catch (err) {
        this.hooks.log.app(`server 启动失败: ${String(err)}`)
        this.setState('degraded', 'server-exited')
        resolve(false)
        return
      }
      this.procs.server = child
      this.wireChild(child, 'server', () => {
        // Any exit of a server we own is a degraded state (unless we killed it
        // during stop — killServer clears the slot first).
        if (this.procs.server === child) {
          this.procs.server = null
          if (this.state === 'running' || this.state === 'waiting-health' || this.state === 'starting-server') {
            this.setState('degraded', 'server-exited')
          }
        }
      })
      resolve(true)
    })
  }

  private spawnDaemon(port: number, host: string): Promise<boolean> {
    const bin = resolveBin(this.binDir, 'nontica')
    // Same host the desktop itself dials; with a specific bind_addr this is
    // still local kernel routing (never leaves the machine).
    const serverUrl = `http://${host}:${port}`
    const yamlPath = desktopDaemonConfigPath()
    const yaml = renderDaemonYaml(this.cfg, serverUrl)

    return new Promise((resolve) => {
      void mkdir(dirname(yamlPath), { recursive: true })
        .then(() => writeFile(yamlPath, yaml, { encoding: 'utf8', mode: 0o600 }))
        .then(() => {
          let child: ChildProcess
          try {
            const env = baseEnv()
            // Only the server and human client should receive human credentials.
            delete env.HUMAN_TOKEN
            delete env.NONTICA_HUMAN_TOKEN
            child = spawn(bin, ['daemon', 'start', '--foreground', '--config', yamlPath], {
              env,
              stdio: ['ignore', 'pipe', 'pipe'],
              detached: false,
            })
          } catch (err) {
            this.hooks.log.app(`daemon 启动失败: ${String(err)}`)
            this.setState('degraded', 'daemon-exited')
            resolve(false)
            return
          }
          this.procs.daemon = child
          this.wireChild(child, 'daemon', () => {
            if (this.procs.daemon === child) {
              this.procs.daemon = null
              if (this.state === 'running' || this.state === 'starting-daemon') {
                this.setState('degraded', 'daemon-exited')
              }
            }
          })
          resolve(true)
        })
        .catch((err: unknown) => {
          this.hooks.log.app(`daemon 配置写入失败: ${String(err)}`)
          this.setState('degraded', 'daemon-exited')
          resolve(false)
        })
    })
  }

  /** Pipe stdout/stderr through the log and install the exit handler. */
  private wireChild(child: ChildProcess, source: 'server' | 'daemon', onExit: () => void): void {
    const tag = source === 'server' ? 'server' : 'daemon'
    if (child.stdout) {
      child.stdout.on('data', (chunk: Buffer) => this.hooks.log.child(tag, chunk.toString('utf8')))
    }
    if (child.stderr) {
      child.stderr.on('data', (chunk: Buffer) => this.hooks.log.child(tag, chunk.toString('utf8')))
    }
    child.on('exit', (code, signal) => {
      this.hooks.log.endChild(tag)
      this.hooks.log.app(`${tag} 进程退出: code=${code ?? '-'} signal=${signal ?? '-'}`)
      onExit()
      this.emit()
    })
    child.on('error', (err) => {
      this.hooks.log.app(`${tag} 进程错误: ${String(err)}`)
    })
  }

  private spawnEnv(): { env: Record<string, string>; stdio: ('ignore' | 'pipe')[]; detached: boolean } {
    return { env: baseEnv(), stdio: ['ignore', 'pipe', 'pipe'], detached: false }
  }

  // --- health ----------------------------------------------------------------------

  /**
   * Remote mode: probe the target server's /api/health (design §7.3) and
   * store the narrowed summary for statusObject(). Best-effort enhancement:
   * every failure (network error, timeout, foreign / invalid body) ends with
   * remoteHealth = null and **silently** — the connection state itself is
   * already surfaced through the supervisor state + ws banner, and the
   * upgrade banner must not turn a transient probe into an error state.
   */
  private fetchRemoteHealth(): void {
    const remote = this.remoteUrls()
    if (!remote) return
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), REMOTE_HEALTH_TIMEOUT_MS)
    const headers: Record<string, string> = { accept: 'application/json' }
    // 鉴权头仅在配置了 human_token 时携带（未配置时 server 也会放行 /api/health）。
    if (this.cfg.human_token !== '') headers.Authorization = `Bearer ${this.cfg.human_token}`
    void fetch(`${remote.httpUrl}/api/health`, { signal: controller.signal, headers })
      .then(async (res) => {
        if (!res.ok) return null
        const body: unknown = await res.json().catch(() => null)
        return parseRemoteHealth(body)
      })
      .then((health) => {
        // 中途切回 local 的话丢弃结果：local 状态不带 remoteHealth，后续重进
        // remote 时也会先清空。仍在 remote 才补发一次——renderer 先收到的
        // remote 状态可能还没有 remoteHealth，这次让横幅按最终结果出现。
        if (this.state !== 'remote') return
        this.remoteHealth = health
        this.emit()
      })
      .catch(() => {
        // 静默：超时（AbortError）与网络失败都只是「拿不到提示信息」。
        if (this.state === 'remote') this.remoteHealth = null
      })
      .finally(() => clearTimeout(timer))
  }

  private waitHealth(port: number, host: string): Promise<boolean> {
    const deadline = Date.now() + HEALTH_WAIT_BUDGET_MS
    return new Promise((resolve) => {
      const tick = async (): Promise<void> => {
        const probe = await probeHealth(port, host)
        if (classifyHealthProbe(probe.status, probe.body) === 'nontica') {
          resolve(true)
          return
        }
        if (Date.now() >= deadline) {
          resolve(false)
          return
        }
        setTimeout(tick, HEALTH_POLL_INTERVAL_MS)
      }
      void tick()
    })
  }

  // --- kill helpers ------------------------------------------------------------------

  private async killDaemon(): Promise<void> {
    await terminate(this.procs.daemon, DAEMON_KILL_GRACE_MS)
    this.procs.daemon = null
  }

  private async killServer(): Promise<void> {
    // Clear the slot first so the exit handler does not flip us to degraded
    // for an intentional stop.
    const child = this.procs.server
    this.procs.server = null
    await terminate(child, SERVER_KILL_GRACE_MS)
  }
}

/** Env for every child: keep HOME etc., force pnpm-free PATH passthrough. */
function baseEnv(): Record<string, string> {
  const env: Record<string, string> = {}
  for (const [k, v] of Object.entries(process.env)) {
    if (typeof v === 'string') env[k] = v
  }
  return env
}

/** SIGTERM → wait → SIGKILL. Resolves when the process is (almost) gone. */
async function terminate(child: ChildProcess | null, graceMs: number): Promise<void> {
  if (!child || child.exitCode !== null || child.signalCode !== null) return
  await new Promise<void>((resolve) => {
    let done = false
    const finish = (): void => {
      if (done) return
      done = true
      clearTimeout(timer)
      resolve()
    }
    const timer = setTimeout(() => {
      try {
        child.kill('SIGKILL')
      } catch {
        /* already gone */
      }
      // Give SIGKILL a moment; do not wait indefinitely.
      setTimeout(finish, 1000)
    }, graceMs)
    child.once('exit', finish)
    try {
      child.kill('SIGTERM')
    } catch {
      finish()
    }
  })
}

export interface HealthProbeResult {
  status: number | null
  body: unknown
}

/**
 * TCP-level port check: distinguishes "nothing listening" (ECONNREFUSED)
 * from "something holds the port but /api/health fails" (design §4.3).
 */
export function portListening(port: number, host = '127.0.0.1', timeoutMs = 1000): Promise<boolean> {
  return new Promise((resolve) => {
    const socket = new net.Socket()
    let settled = false
    const done = (listening: boolean): void => {
      if (settled) return
      settled = true
      socket.destroy()
      resolve(listening)
    }
    socket.setTimeout(timeoutMs)
    socket.once('connect', () => done(true))
    socket.once('timeout', () => done(true))
    socket.once('error', () => done(false))
    socket.connect(port, host)
  })
}

/**
 * GET http://<host>:<port>/api/health with a 1s timeout (host defaults to
 * loopback). Network errors → status null (refused). Non-JSON bodies → body
 * null (foreign).
 */
export async function probeHealth(port: number, host = '127.0.0.1', timeoutMs = 1000): Promise<HealthProbeResult> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const res = await fetch(`http://${host}:${port}/api/health`, {
      signal: controller.signal,
      headers: { accept: 'application/json' },
    })
    let body: unknown = null
    try {
      body = (await res.json()) as unknown
    } catch {
      body = null
    }
    return { status: res.status, body }
  } catch {
    return { status: null, body: null }
  } finally {
    clearTimeout(timer)
  }
}

/** Re-export for ipc.ts without widening visibility. */
export type { DesktopConfigPatch, PublicDesktopConfig }
