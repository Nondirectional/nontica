// Tests for the pure supervisor logic: health probe classification, state
// transitions, status messages, URL building, line buffering, ring log,
// config clamps and ws backoff.

import { describe, expect, it } from 'vitest'
import {
  classifyHealthProbe,
  isNonticaHealth,
  parseRemoteHealth,
  canTransition,
  STATE_TRANSITIONS,
  STATE_LABELS,
  REASON_MESSAGES,
  statusMessage,
  buildWsUrl,
  buildHttpUrl,
  connectableHost,
  LineBuffer,
  RingLog,
  clampPort,
  clampMaxConcurrent,
  backoffDelayMs,
  resolveBinDir,
  resolveBin,
  REQUIRED_BINARIES,
} from './supervisor-logic'

describe('classifyHealthProbe', () => {
  it('detects a nontica server only by the exact M1 health shape (200 {"status":"ok"})', () => {
    expect(classifyHealthProbe(200, { status: 'ok' })).toBe('nontica')
  })

  it('rejects a foreign service that mimics the shape with extra fields', () => {
    // Real case on this dev machine: a non-nontica service on :8080 answers
    // {"status":"ok","version":"0.1.0","db":{"connected":true,"user_version":6}}.
    // Treating it as nontica would "reuse" it and break daemon auth.
    expect(classifyHealthProbe(200, { status: 'ok', version: '0.1.0', db: { connected: true, user_version: 6 } })).toBe('foreign')
    expect(classifyHealthProbe(200, { status: 'ok', db: { user_version: 1 } })).toBe('foreign')
    expect(classifyHealthProbe(200, { status: 'ok', version: '0.1.0' })).toBe('foreign')
  })

  it('rejects an error shape with a non-200 status', () => {
    expect(classifyHealthProbe(503, { error: 'database unavailable' })).toBe('foreign')
  })

  it('marks foreign servers as foreign', () => {
    expect(classifyHealthProbe(200, { app: 'other' })).toBe('foreign')
    expect(classifyHealthProbe(200, { db: { version: '15' } })).toBe('foreign')
    expect(classifyHealthProbe(200, 'hello')).toBe('foreign')
    expect(classifyHealthProbe(404, null)).toBe('foreign')
  })

  it('marks network refusal as refused regardless of body', () => {
    expect(classifyHealthProbe(null, null)).toBe('refused')
  })

  it('isNonticaHealth accepts only the bare ok body', () => {
    expect(isNonticaHealth({ status: 'ok' })).toBe(true)
    expect(isNonticaHealth({ status: 'ok', db: { user_version: 0 } })).toBe(false)
    expect(isNonticaHealth({})).toBe(false)
    expect(isNonticaHealth(null)).toBe(false)
    expect(isNonticaHealth('x')).toBe(false)
  })

  // --- 身份法新增断言（12-09-release-version-foundation，design §7.2）-----

  it('isNonticaHealth trusts the service identity key of new servers (AC13)', () => {
    // 新 server 的 health 带 service 键：身份说了算，version/min 字段不再触发排除法。
    expect(isNonticaHealth({ status: 'ok', service: 'nontica', version: '0.2.0', min_client_version: '0.1.0' })).toBe(true)
  })

  it('isNonticaHealth rejects a foreign service identity', () => {
    // 伪造身份：service 不是 nontica → foreign（即使 status 是 ok）。
    expect(isNonticaHealth({ status: 'ok', service: 'other' })).toBe(false)
  })
})

describe('state machine', () => {
  it('every state has labels, transitions and reachable recovery', () => {
    for (const state of Object.keys(STATE_TRANSITIONS) as (keyof typeof STATE_TRANSITIONS)[]) {
      expect(STATE_LABELS[state], `label for ${state}`).toBeTruthy()
      expect(STATE_TRANSITIONS[state].length, `transitions for ${state}`).toBeGreaterThan(0)
    }
  })

  it('follows the happy path', () => {
    expect(canTransition('stopped', 'migrating')).toBe(true)
    expect(canTransition('migrating', 'starting-server')).toBe(true)
    expect(canTransition('starting-server', 'waiting-health')).toBe(true)
    expect(canTransition('waiting-health', 'starting-daemon')).toBe(true)
    expect(canTransition('starting-daemon', 'running')).toBe(true)
  })

  it('follows the reuse-existing-server path (AC3)', () => {
    // Health already answers with a nontica shape: no server is spawned, the
    // daemon starts right after the migration step. Found by the real-process
    // acceptance run: this edge was missing and left the supervisor stuck in
    // `migrating` forever ("非法状态转移 migrating → starting-daemon").
    expect(canTransition('migrating', 'starting-daemon')).toBe(true)
    expect(canTransition('migrating', 'running')).toBe(false)
    expect(canTransition('starting-server', 'starting-daemon')).toBe(true)
  })

  it('allows failure branches from starting states', () => {
    expect(canTransition('migrating', 'db-unreachable')).toBe(true)
    expect(canTransition('starting-server', 'degraded')).toBe(true)
    expect(canTransition('waiting-health', 'degraded')).toBe(true)
    expect(canTransition('starting-daemon', 'degraded')).toBe(true)
    expect(canTransition('running', 'degraded')).toBe(true)
  })

  it('allows recovery from degraded/db-unreachable and forbids nonsense jumps', () => {
    expect(canTransition('degraded', 'migrating')).toBe(true)
    expect(canTransition('db-unreachable', 'migrating')).toBe(true)
    expect(canTransition('stopped', 'running')).toBe(false)
    expect(canTransition('stopped', 'db-unreachable')).toBe(true) // no DSN: short-circuit before migrate
    expect(canTransition('running', 'stopped')).toBe(false) // must go through stopping
    expect(canTransition('unavailable', 'running')).toBe(false)
  })

  it('enters remote-client mode only from stopped and leaves it through stopping', () => {
    // local → remote: start() with mode=remote short-circuits to remote.
    expect(canTransition('stopped', 'remote')).toBe(true)
    // remote → local: stop() walks remote → stopping → stopped, then start().
    expect(canTransition('remote', 'stopping')).toBe(true)
    expect(canTransition('remote', 'stopped')).toBe(false)
    expect(canTransition('remote', 'migrating')).toBe(false)
    expect(canTransition('remote', 'running')).toBe(false)
    // No other state may jump straight into remote.
    for (const state of Object.keys(STATE_TRANSITIONS) as (keyof typeof STATE_TRANSITIONS)[]) {
      if (state === 'stopped') continue
      expect(
        STATE_TRANSITIONS[state].includes('remote'),
        `no ${state} → remote edge`,
      ).toBe(false)
    }
    // Round trip stopped → remote → stopping → stopped → migrating.
    expect(canTransition('stopping', 'stopped')).toBe(true)
  })

  it('labels the remote state and gives it an empty status message', () => {
    expect(STATE_LABELS.remote).toBe('远程连接')
    expect(statusMessage('remote', null)).toBe('')
    expect(STATE_TRANSITIONS.remote.length).toBeGreaterThan(0)
  })
})

describe('status messages', () => {
  it('explains every reason in Chinese', () => {
    for (const reason of Object.keys(REASON_MESSAGES)) {
      expect(REASON_MESSAGES[reason as keyof typeof REASON_MESSAGES]).toMatch(/[\u4e00-\u9fa5]/)
    }
  })

  it('composes state + reason', () => {
    expect(statusMessage('db-unreachable', 'no-dsn')).toContain('database_url')
    expect(statusMessage('degraded', 'port-in-use')).toContain('端口')
    expect(statusMessage('unavailable', 'binaries-missing')).toContain('make build-desktop')
    expect(statusMessage('running', null)).toBe('')
    expect(statusMessage('starting-server', null)).toBeTruthy()
  })
})

describe('url builders', () => {
  it('builds ws/http urls and appends ?token= only when set', () => {
    expect(buildWsUrl('127.0.0.1', 8080, '')).toBe('ws://127.0.0.1:8080/api/ws')
    expect(buildWsUrl('127.0.0.1', 9100, 'sekrit')).toBe('ws://127.0.0.1:9100/api/ws?token=sekrit')
    expect(buildWsUrl('127.0.0.1', 8080, 'a b&c')).toBe('ws://127.0.0.1:8080/api/ws?token=a%20b%26c')
    expect(buildHttpUrl('127.0.0.1', 9100)).toBe('http://127.0.0.1:9100')
  })

  it('uses the configured bind address when it is connectable', () => {
    expect(buildHttpUrl('10.147.17.10', 8080)).toBe('http://10.147.17.10:8080')
    expect(buildWsUrl('10.147.17.10', 8080, 't')).toBe('ws://10.147.17.10:8080/api/ws?token=t')
    expect(buildHttpUrl('myhost', 8080)).toBe('http://myhost:8080')
  })

  it('falls back to loopback for wildcard binds and brackets bare IPv6', () => {
    for (const wildcard of ['', '0.0.0.0', '::', '[::]']) {
      expect(buildHttpUrl(wildcard, 8080)).toBe('http://127.0.0.1:8080')
      expect(buildWsUrl(wildcard, 8080, '')).toBe('ws://127.0.0.1:8080/api/ws')
    }
    expect(connectableHost('::1')).toBe('[::1]')
    expect(connectableHost('[::1]')).toBe('[::1]')
    expect(connectableHost('fd00::1')).toBe('[fd00::1]')
  })
})

describe('resolveBinDir / resolveBin', () => {
  it('uses resourcesPath/bin when packaged', () => {
    expect(resolveBinDir({ packaged: true, resourcesPath: '/opt/app/resources' })).toBe('/opt/app/resources/bin')
    expect(resolveBin('/opt/app/resources/bin', 'nontica-server')).toBe('/opt/app/resources/bin/nontica-server')
  })

  it('honours NONTICA_REPO in dev', () => {
    expect(resolveBinDir({ packaged: false, appPath: '/repo/desktop/out/main', envRepo: '/repo' })).toBe(
      '/repo/desktop/bin',
    )
  })

  it('walks up from the electron-vite out dir to the repo in dev', () => {
    expect(resolveBinDir({ packaged: false, appPath: '/repo/desktop/out/main' })).toBe('/repo/desktop/bin')
  })

  it('lists the three required binaries', () => {
    expect(REQUIRED_BINARIES).toEqual(['nontica-server', 'nontica', 'nontica-migrate'])
  })
})

describe('LineBuffer', () => {
  it('splits complete lines and carries partial tails across chunks', () => {
    const buf = new LineBuffer()
    expect(buf.push('hello ')).toEqual([])
    expect(buf.push('world\nnext\nhalf')).toEqual(['hello world', 'next'])
    expect(buf.push('-line\n')).toEqual(['half-line'])
    expect(buf.flush()).toBeNull()
  })

  it('flushes a trailing unterminated line', () => {
    const buf = new LineBuffer()
    buf.push('abc')
    expect(buf.flush()).toBe('abc')
    expect(buf.flush()).toBeNull()
  })
})

describe('RingLog', () => {
  it('keeps only the most recent capacity lines', () => {
    const ring = new RingLog(3)
    for (let i = 0; i < 5; i++) ring.append('[app]', `line-${i}`)
    expect(ring.size).toBe(3)
    expect(ring.tail(10).map((l) => l.text)).toEqual(['line-2', 'line-3', 'line-4'])
    expect(ring.tail(2).map((l) => l.prefix)).toEqual(['[app]', '[app]'])
    expect(ring.tail(0)).toEqual([])
  })
})

describe('config clamps', () => {
  it('clamps port and max_concurrent with sane fallbacks', () => {
    expect(clampPort(8080)).toBe(8080)
    expect(clampPort('9100')).toBe(9100)
    expect(clampPort(0)).toBe(8080)
    expect(clampPort(70000)).toBe(8080)
    expect(clampPort(undefined)).toBe(8080)
    expect(clampPort(Number.NaN)).toBe(8080)
    expect(clampMaxConcurrent(4)).toBe(4)
    expect(clampMaxConcurrent(1)).toBe(1)
    expect(clampMaxConcurrent(999)).toBe(4)
    expect(clampMaxConcurrent('eight')).toBe(4)
  })
})

describe('backoffDelayMs', () => {
  it('doubles from 1s and caps at 30s', () => {
    const deterministic = (): (() => number) => {
      let i = 0
      const seq = [0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5]
      return () => seq[i++ % seq.length]
    }
    const rand = deterministic()
    expect(backoffDelayMs(0, rand)).toBe(1000)
    expect(backoffDelayMs(1, rand)).toBe(2000)
    expect(backoffDelayMs(2, rand)).toBe(4000)
    expect(backoffDelayMs(5, rand)).toBe(32000 > 30000 ? 30000 : 30000)
    expect(backoffDelayMs(30, rand)).toBe(30000)
    expect(backoffDelayMs(100, rand)).toBe(30000)
  })

  it('applies ±20% jitter bounds', () => {
    for (const r of [0, 1]) {
      const d = backoffDelayMs(1, () => r)
      expect(d).toBeGreaterThanOrEqual(1600)
      expect(d).toBeLessThanOrEqual(2400)
    }
  })
})

describe('renderDaemonYaml', () => {
  it('never copies human credentials into daemon configuration', async () => {
    const { renderDaemonYaml } = await import('./config')
    const { applyConfigDefaults } = await import('./config-merge')
    const base = applyConfigDefaults({ daemon_token: 'dt', max_concurrent: 2, pi_executable: 'pi', human_token: '' })
    expect(renderDaemonYaml(base, 'http://127.0.0.1:1')).not.toContain('human_token')
    const yaml = renderDaemonYaml({ ...base, human_token: 'private-value' }, 'http://127.0.0.1:1')
    expect(yaml).not.toContain('human_token')
    expect(yaml).not.toContain('private-value')
    expect(yaml).toContain('daemon_token: dt')
    expect(yaml).toContain('providers: [pi]')
    expect(yaml).toContain('codex_executable: codex')
  })

  it('renders an explicit Codex-only provider list and executable', async () => {
    const { renderDaemonYaml } = await import('./config')
    const { applyConfigDefaults } = await import('./config-merge')
    const cfg = applyConfigDefaults({
      daemon_token: 'dt',
      max_concurrent: 2,
      providers: ['codex'],
      codex_executable: '/opt/Codex CLI/codex',
      human_token: 'human-secret',
    })
    const yaml = renderDaemonYaml(cfg, 'http://127.0.0.1:1')
    expect(yaml).toContain('providers: [codex]')
    expect(yaml).toContain('codex_executable: "/opt/Codex CLI/codex"')
    expect(yaml).not.toContain('[pi')
    expect(yaml).not.toContain('human_token')
    expect(yaml).not.toContain('human-secret')
  })
})

// --- parseRemoteHealth（12-09-release-version-foundation，design §7.3）----

describe('parseRemoteHealth', () => {
  it('keeps only the banner fields of a legal new-server health body', () => {
    expect(parseRemoteHealth({ status: 'ok', service: 'nontica', version: '0.2.0', min_client_version: '0.1.0', latest_client_version: '0.3.0' })).toEqual({
      version: '0.2.0',
      min_client_version: '0.1.0',
      latest_client_version: '0.3.0',
    })
    // min/latest 缺省时不得带键（omitempty 的 Go 侧发不出来）。
    expect(parseRemoteHealth({ status: 'ok', service: 'nontica', version: 'dev' })).toEqual({ version: 'dev' })
  })

  it('rejects a foreign service identity', () => {
    expect(parseRemoteHealth({ status: 'ok', service: 'other', version: '1.0.0' })).toBeNull()
  })

  it('rejects a missing or non-string version', () => {
    expect(parseRemoteHealth({ status: 'ok', service: 'nontica' })).toBeNull()
    expect(parseRemoteHealth({ status: 'ok', service: 'nontica', version: 5 })).toBeNull()
    expect(parseRemoteHealth({ status: 'ok', service: 'nontica', version: '' })).toBeNull()
  })

  it('rejects non-object bodies and wrong-typed optional fields', () => {
    expect(parseRemoteHealth(null)).toBeNull()
    expect(parseRemoteHealth('hello')).toBeNull()
    expect(parseRemoteHealth({ service: 'nontica', version: '0.2.0', min_client_version: 3 })).toEqual({ version: '0.2.0' })
  })
})
