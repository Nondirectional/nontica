/**
 * Real-binary acceptance for the process supervisor (PRD AC2 / AC3 / AC4 / AC12).
 *
 * Gated behind NONTICA_ACCEPT=1: it spawns the real nontica-server, nontica and
 * nontica-migrate from desktop/bin, needs Postgres, and takes ~1 minute. HOME is
 * redirected to a temp dir so ~/.nontica/desktop.json starts user-edited only
 * (daemon_token absent => generated on first load, AC2) and nothing touches the
 * developer's real config.
 *
 * Run: NONTICA_ACCEPT=1 pnpm -C desktop test supervisor.integration
 */
import { execFileSync, spawn } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
import type { SupervisorStatus } from '../shared/types'
import { desktopConfigPath, loadDesktopConfig, renderDaemonYaml } from './config'
import { AppLog } from './log'
import { Supervisor, portListening } from './supervisor'

const RUN = process.env.NONTICA_ACCEPT === '1'
const DSN = process.env.NONTICA_ACCEPT_DSN ?? 'postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable'
const REPO = process.env.NONTICA_REPO ?? join(__dirname, '..', '..', '..')
const PORT = Number(process.env.NONTICA_ACCEPT_PORT ?? 18090)
const BIN = join(REPO, 'desktop', 'bin')
/** electron-vite dev runs the main process from desktop/out/main; resolveBinDir keys on that shape. */
const APP_PATH = join(REPO, 'desktop', 'out', 'main')

const writeConfig = (cfg: Record<string, unknown>): void => {
  mkdirSync(dirname(desktopConfigPath()), { recursive: true })
  writeFileSync(desktopConfigPath(), JSON.stringify(cfg), { mode: 0o600 })
}

const psLines = (): string[] =>
  execFileSync('ps', ['-eo', 'pid,args'], { encoding: 'utf8' })
    .split('\n')
    // Only this fixture's actual executables. A parent shell's script can
    // itself contain the path, including when building and testing together.
    .filter((line) => line.replace(/^\s*\d+\s+/, '').startsWith(join(BIN, 'nontica')))

const descendants = (): number[] => {
  // Only count processes whose parent chain leads to this test process.
  const pidOf = (l: string) => Number(l.trim().split(/\s+/)[0])
  const parentOf = new Map<number, number>()
  for (const l of execFileSync('ps', ['-eo', 'pid,ppid'], { encoding: 'utf8' }).split('\n').slice(1)) {
    const [p, pp] = l.trim().split(/\s+/).map(Number)
    if (p) parentOf.set(p, pp)
  }
  const isDescendant = (pid: number): boolean => {
    for (let cur = pid, i = 0; i < 20 && cur > 1; i++) {
      if (cur === process.pid) return true
      cur = parentOf.get(cur) ?? 0
    }
    return false
  }
  return psLines().map(pidOf).filter(isDescendant)
}

describe.runIf(RUN)('supervisor with real binaries', () => {
  let home: string
  let statuses: SupervisorStatus[]
  let sup: Supervisor | null = null

  beforeAll(() => {
    home = join(tmpdir(), `nontica-accept-${process.pid}`)
    rmSync(home, { recursive: true, force: true })
    mkdirSync(home, { recursive: true })
    process.env.HOME = home
    process.env.CODEX_HOME = join(home, '.codex')
    process.env.PI_CODING_AGENT_DIR = join(home, '.pi', 'agent')
    mkdirSync(process.env.CODEX_HOME, { recursive: true })
    writeFileSync(join(process.env.CODEX_HOME, 'config.toml'), [
      'model_provider = "localmock"',
      '[model_providers.localmock]',
      'name = "Local only"',
      'wire_api = "responses"',
      'base_url = "http://127.0.0.1:1/v1"',
      'requires_openai_auth = false',
    ].join('\n'))
    delete process.env.DATABASE_URL
    expect(existsSync(join(BIN, 'nontica-server'))).toBe(true)
  })

  afterEach(async () => { await sup?.stop() })

  afterAll(async () => {
    await sup?.stop()
    await sup?.killAll()
    // A test that timed out never reached its own stop(); sweep leftovers.
    for (const pid of descendants()) {
      try {
        process.kill(pid, 'SIGKILL')
      } catch {
        /* already gone */
      }
    }
    rmSync(home, { recursive: true, force: true })
  })

  function newSupervisor(): Supervisor {
    statuses = []
    sup = new Supervisor({ onStatus: (s) => statuses.push(s), log: new AppLog() })
    return sup
  }

  async function waitFor<T>(pred: () => T | undefined | false | Promise<T | undefined | false>, what: string, ms = 25_000): Promise<T> {
    const deadline = Date.now() + ms
    while (Date.now() < deadline) {
      const v = await pred()
      if (v) return v as T
      await sleep(100)
    }
    throw new Error(
      `timeout waiting for ${what}; statuses: ${statuses.map((s) => `${s.state}${s.reason ? `(${s.reason})` : ''}`).join(' → ')}`,
    )
  }

  const http = (path: string) => fetch(`http://127.0.0.1:${PORT}${path}`)

  /**
   * Runtimes are global but the list route is workspace-scoped since
   * 11-29-workspace-project (`GET /api/workspaces/{id}/runtimes`; the old
   * `/api/runtimes` is a 404 tombstone — this helper silently returned false
   * for weeks until 12-09-release-version-foundation). Resolve the first
   * workspace, creating one when the server is fresh.
   */
  async function runtimeListPath(): Promise<string | undefined> {
    try {
      const list = await http('/api/workspaces')
      if (!list.ok) return undefined
      let ws = ((await list.json()) as { workspaces: { id: string }[] }).workspaces[0]
      if (!ws) {
        const created = await fetch(`http://127.0.0.1:${PORT}/api/workspaces`, {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ name: 'accept' }),
        })
        if (!created.ok) return undefined
        ws = (await created.json()) as { id: string }
      }
      return `/api/workspaces/${ws.id}/runtimes`
    } catch {
      return undefined
    }
  }

  async function thisDaemonOnline(daemonId: string): Promise<boolean> {
    try {
      const path = await runtimeListPath()
      if (!path) return false
      const r = await http(path)
      if (!r.ok) return false
      const body = (await r.json()) as { runtimes: { status: string; daemon_id?: string }[] }
      return body.runtimes.some((rt) => rt.status === 'online' && rt.daemon_id === daemonId)
    } catch {
      return false
    }
  }

  /** Online runtimes belonging to daemons spawned by this test file (by daemon.id). */
  /** The previous case's server exits asynchronously; never start on a busy port. */
  async function waitPortFree(): Promise<void> {
    const deadline = Date.now() + 15_000
    while (Date.now() < deadline && (await portListening(PORT))) await sleep(100)
    expect(await portListening(PORT)).toBe(false)
  }

  it('AC2 cold start: generates daemon_token, migrates, starts server, daemon registers (<= 20s)', { timeout: 90_000 }, async () => {
    await waitPortFree()
    writeConfig({ database_url: DSN, port: PORT, human_token: '', max_concurrent: 2 }) // no daemon_token yet
    const s = newSupervisor()
    const t0 = Date.now()
    await s.start(false, '', APP_PATH)

    const running = await waitFor(() => statuses.find((x) => x.state === 'running'), 'running')
    expect(running.serverOwned).toBe(true)
    expect(running.port).toBe(PORT)

    const cfg = await loadDesktopConfig()
    expect(cfg.daemon_token).toMatch(/^[0-9a-f]{64}$/)
    expect(readFileSync(desktopConfigPath(), 'utf8')).toContain('"daemon_token"')
    expect(existsSync(join(home, '.nontica', 'desktop-daemon.yaml'))).toBe(true)

    const daemonId = (): string => {
      try {
        return readFileSync(join(home, '.nontica', 'daemon.id'), 'utf8').trim()
      } catch {
        return '' // not registered yet
      }
    }
    while (Date.now() - t0 < 20_000 && !(await thisDaemonOnline(daemonId()))) await sleep(250)
    const elapsed = Date.now() - t0
    expect(await thisDaemonOnline(daemonId())).toBe(true)
    expect(daemonId()).not.toBe('')
    expect(elapsed).toBeLessThanOrEqual(20_000)
    console.log(`[accept] AC2 running + runtime online in ${(elapsed / 1000).toFixed(1)}s`)
    await s.stop()
  })

  it('AC3 reuses an existing nontica server instead of spawning a second one', { timeout: 90_000 }, async () => {
    await waitPortFree()
    const external = spawn(join(BIN, 'nontica-server'), [], {
      env: { ...process.env, DATABASE_URL: DSN, PORT: String(PORT), BIND_ADDR: '127.0.0.1', DAEMON_TOKEN: 'external-token-not-ours' },
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    const externalErr: string[] = []
    external.stderr?.on('data', (d: Buffer) => externalErr.push(d.toString()))
    try {
      await waitFor(async () => external.exitCode === null && (await http('/api/health').catch(() => null))?.ok, 'external server', 10_000)
      expect(external.exitCode).toBeNull()

      const s = newSupervisor()
      await s.start(false, '', APP_PATH)
      const running = await waitFor(() => statuses.find((x) => x.state === 'running'), 'running')
      expect(running.serverOwned).toBe(false)
      console.log('[accept] AC3 reused external server; serverOwned=false')
      await s.stop()
      expect(external.exitCode).toBeNull() // stop() must not kill a server we do not own
      console.log('[accept] AC3 external server survived stop()')
    } finally {
      external.kill('SIGTERM')
      await sleep(300)
      external.kill('SIGKILL')
    }
  })

  it('AC3 negative: a foreign service shaped like quant-web yields degraded(port-in-use), never "reuse"', { timeout: 90_000 }, async () => {
    // 先等端口空闲，再起冒牌服务：顺序反了会和自己抢端口（waitPortFree 白等 15s 后失败）。
    await waitPortFree()
    const fake = spawn(
      process.execPath,
      [
        '-e',
        `require('http').createServer((_,res)=>{res.setHeader('content-type','application/json');res.end(JSON.stringify({status:'ok',version:'0.1.0',db:{connected:true,user_version:6}}))}).listen(${PORT},'127.0.0.1')`,
      ],
      { stdio: 'ignore' },
    )
    try {
      await waitFor(async () => fake.exitCode === null && (await http('/api/health').catch(() => null))?.ok, 'fake service', 10_000)
      expect(fake.exitCode).toBeNull()
      const s = newSupervisor()
      await s.start(false, '', APP_PATH)
      const degraded = await waitFor(() => statuses.find((x) => x.state === 'degraded'), 'degraded')
      expect(degraded.reason).toBe('port-in-use')
      expect(statuses.some((x) => x.state === 'starting-server')).toBe(false)
      console.log('[accept] AC3-negative quant-web shape -> degraded(port-in-use)')
      await s.stop()
    } finally {
      fake.kill('SIGKILL')
    }
  })

  it('AC4 wrong DSN: db-unreachable without crashing, then recovers after the fix', { timeout: 90_000 }, async () => {
    await waitPortFree()
    writeConfig({ database_url: 'postgres://nontica:nontica@127.0.0.1:5499/nope?sslmode=disable', port: PORT })
    const s = newSupervisor()
    await s.start(false, '', APP_PATH)
    const st = await waitFor(() => statuses.find((x) => x.state === 'db-unreachable'), 'db-unreachable', 30_000)
    expect(st.reason).toBe('migrate-failed')
    expect(st.message).toBeTruthy()
    console.log(`[accept] AC4 -> db-unreachable(${st.reason}): ${st.message}`)
    await s.stop()

    writeConfig({ database_url: DSN, port: PORT })
    const s2 = newSupervisor()
    await s2.restart(false, '', APP_PATH)
    await waitFor(() => statuses.find((x) => x.state === 'running'), 'running after fix')
    console.log('[accept] AC4 recovered after DSN fix')
    await s2.stop()
  })

  it('AC12 kill -9 the daemon: degraded, restart brings it back online', { timeout: 90_000 }, async () => {
    await waitPortFree()
    const s = newSupervisor()
    await s.start(false, '', APP_PATH)
    await waitFor(() => statuses.find((x) => x.state === 'running'), 'running')
    const daemonId = await waitFor(() => {
      try {
        return readFileSync(join(home, '.nontica', 'daemon.id'), 'utf8').trim()
      } catch {
        return undefined
      }
    }, 'daemon.id')
    await waitFor(() => thisDaemonOnline(daemonId), 'runtime online')

    const daemonPid = descendants().find((pid) => execFileSync('ps', ['-o', 'args=', '-p', String(pid)], { encoding: 'utf8' }).includes('daemon start'))
    expect(daemonPid).toBeGreaterThan(0)
    process.kill(daemonPid!, 'SIGKILL')
    const degraded = await waitFor(() => statuses.find((x) => x.state === 'degraded'), 'degraded after kill -9', 10_000)
    expect(degraded.reason).toBe('daemon-exited')
    console.log(`[accept] AC12 daemon killed -> degraded(${degraded.reason})`)

    await s.restart(false, '', APP_PATH)
    await waitFor(() => statuses.find((x) => x.state === 'running' && x !== degraded), 'running again')
    console.log('[accept] AC12 restarted')
    await s.stop()
  })

  for (const providers of [['codex'], ['pi', 'codex']]) {
    it.runIf(process.env.NONTICA_CODEX_INTEGRATION === '1')(
      `registers only the managed engines ${providers.join(' + ')}`,
      { timeout: 45_000 },
      async () => {
        await waitPortFree()
        const idPath = join(home, '.nontica', 'daemon.id')
        rmSync(idPath, { force: true })
        writeConfig({
          database_url: DSN, port: PORT, providers,
          pi_executable: providers.includes('pi') ? 'pi' : join(home, 'missing-pi'),
        })
        const s = newSupervisor()
        await s.start(false, '', APP_PATH)
        await waitFor(() => statuses.find((x) => x.state === 'running'), 'managed daemon')
        const path = await waitFor(runtimeListPath, 'workspace')
        const engines = await waitFor(async () => {
          if (!existsSync(idPath)) return false
          const id = readFileSync(idPath, 'utf8').trim()
          const { runtimes } = await (await http(path)).json() as {
            runtimes: { daemon_id: string; provider: string; status: string; models: unknown[] }[]
          }
          const own = runtimes.filter((rt) => rt.daemon_id === id && rt.status === 'online')
          if (own.length < providers.length || !own.some((rt) => rt.provider === 'codex' && rt.models.length)) return false
          return own.map((rt) => rt.provider).sort()
        }, 'registered engines and Codex models')
        expect(engines).toEqual([...providers].sort())
      },
    )
  }

  it('no child process leaks and the port is released after stop()', { timeout: 90_000 }, async () => {
    await sup?.stop()
    await sleep(500)
    // Orphans are reparented to init, so match by executable rather than parentage.
    expect(psLines()).toEqual([])
    expect(await portListening(PORT)).toBe(false)
  })

  it('daemon yaml carries daemon engines and executables from config', { timeout: 90_000 }, async () => {
    const cfg = await loadDesktopConfig()
    const yaml = renderDaemonYaml(cfg, `http://127.0.0.1:${PORT}`)
    expect(yaml).toContain(`max_concurrent: ${cfg.max_concurrent}`)
    expect(yaml).toContain('pi_executable: pi')
    expect(yaml).toContain(`providers: [${cfg.providers.join(', ')}]`)
    expect(yaml).toContain(`codex_executable: ${cfg.codex_executable}`)
  })
})
