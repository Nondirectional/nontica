// Tests for desktop.json merge, sanitization and patch rules.

import { describe, expect, it } from 'vitest'
import { applyConfigDefaults, sanitizeConfig, parseConfigPatch, isRemoteUrl, type DesktopConfig } from './config-merge'

const base: DesktopConfig = {
  database_url: '',
  bind_addr: '127.0.0.1',
  port: 8080,
  mode: 'local',
  remote_url: '',
  daemon_token: 'tok',
  human_token: '',
  max_concurrent: 4,
  pi_executable: 'pi',
  codex_executable: 'codex',
  providers: ['pi'],
}

describe('applyConfigDefaults', () => {
  it('fills missing fields with defaults', () => {
    expect(applyConfigDefaults({})).toEqual({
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
    })
  })

  it('keeps valid provided values and repairs wrong-typed ones', () => {
    const cfg = applyConfigDefaults({
      database_url: 'postgres://x',
      bind_addr: '10.147.17.10',
      port: 9100,
      max_concurrent: 8,
      pi_executable: '/usr/local/bin/pi',
      codex_executable: ' /opt/bin/codex ',
      providers: ['pi', 'codex'],
      daemon_token: 'abc',
      human_token: 'h',
      mode: 'remote',
      remote_url: 'http://10.147.17.1:8080',
      port_bad: 'ignored',
    })
    expect(cfg.database_url).toBe('postgres://x')
    expect(cfg.bind_addr).toBe('10.147.17.10')
    expect(cfg.port).toBe(9100)
    expect(cfg.max_concurrent).toBe(8)
    expect(cfg.pi_executable).toBe('/usr/local/bin/pi')
    expect(cfg.codex_executable).toBe('/opt/bin/codex')
    expect(cfg.providers).toEqual(['pi', 'codex'])
    expect(cfg.daemon_token).toBe('abc')
    expect(cfg.human_token).toBe('h')
    expect(cfg.mode).toBe('remote')
    expect(cfg.remote_url).toBe('http://10.147.17.1:8080')
  })

  it('falls back per-field on corrupt values', () => {
    const cfg = applyConfigDefaults({
      port: 'not-a-number',
      bind_addr: '',
      max_concurrent: -3,
      pi_executable: 42,
      codex_executable: 42,
      providers: ['claude'],
      mode: 'hardline',
      remote_url: 42,
    })
    expect(cfg.port).toBe(8080)
    expect(cfg.bind_addr).toBe('127.0.0.1')
    expect(cfg.max_concurrent).toBe(4)
    expect(cfg.pi_executable).toBe('pi')
    expect(cfg.codex_executable).toBe('codex')
    expect(cfg.providers).toEqual([])
    expect(cfg.mode).toBe('local')
    expect(cfg.remote_url).toBe('')
  })

  it('tolerates non-object input', () => {
    expect(applyConfigDefaults(null).port).toBe(8080)
    expect(applyConfigDefaults('x').port).toBe(8080)
  })

  it('preserves legacy Pi-only config while accepting explicit Codex modes', () => {
    const legacy = applyConfigDefaults({ pi_executable: '/custom/pi' })
    expect(legacy.pi_executable).toBe('/custom/pi')
    expect(legacy.providers).toEqual(['pi'])
    expect(legacy.codex_executable).toBe('codex')

    expect(applyConfigDefaults({ providers: ['codex'] }).providers).toEqual(['codex'])
    expect(applyConfigDefaults({ providers: ['pi', 'codex'] }).providers).toEqual(['pi', 'codex'])
  })

  it('keeps invalid explicit provider selections disabled until corrected', () => {
    expect(applyConfigDefaults({ providers: [] }).providers).toEqual([])
    expect(applyConfigDefaults({ providers: ['claude'] }).providers).toEqual([])
    expect(applyConfigDefaults({ providers: ['pi', 'pi'] }).providers).toEqual([])
    expect(applyConfigDefaults({ providers: 'codex' }).providers).toEqual([])
  })
})

describe('sanitizeConfig', () => {
  it('never leaks token plaintext', () => {
    const pub = sanitizeConfig({ ...base, daemon_token: 'SECRET-DAEMON', human_token: 'SECRET-HUMAN' })
    expect(JSON.stringify(pub)).not.toContain('SECRET-DAEMON')
    expect(JSON.stringify(pub)).not.toContain('SECRET-HUMAN')
    expect(pub.has_daemon_token).toBe(true)
    expect(pub.has_human_token).toBe(true)
  })

  it('passes mode / remote_url through', () => {
    const pub = sanitizeConfig({ ...base, mode: 'remote', remote_url: 'https://nontica.example.com' })
    expect(pub.mode).toBe('remote')
    expect(pub.remote_url).toBe('https://nontica.example.com')
  })

  it('passes runtime engine settings and copies the provider list', () => {
    const cfg: DesktopConfig = { ...base, providers: ['codex'], codex_executable: '/opt/codex' }
    const pub = sanitizeConfig(cfg)
    expect(pub.providers).toEqual(['codex'])
    expect(pub.codex_executable).toBe('/opt/codex')
    pub.providers.push('pi')
    expect(cfg.providers).toEqual(['codex'])
  })

  it('reports false for empty tokens', () => {
    const pub = sanitizeConfig(base)
    expect(pub.has_daemon_token).toBe(true)
    expect(pub.has_human_token).toBe(false)
  })
})

describe('parseConfigPatch', () => {
  it('applies allowed fields and keeps the rest', () => {
    const next = parseConfigPatch(base, { port: 9200, database_url: 'postgres://y', human_token: '' })
    expect(next).not.toBeNull()
    expect(next?.port).toBe(9200)
    expect(next?.database_url).toBe('postgres://y')
    expect(next?.daemon_token).toBe('tok') // unchanged
    expect(next?.max_concurrent).toBe(4)
  })

  it('isolates the local token from remotes and forgets it in the public config', () => {
    const local = { ...base, human_token: 'local-only' }
    const remote = parseConfigPatch(local, { mode: 'remote', remote_url: 'https://first.test' })
    expect(remote?.human_token).toBe('')
    expect(sanitizeConfig(applyConfigDefaults(remote))).not.toHaveProperty('local_human_token')
    const authenticated = applyConfigDefaults(parseConfigPatch(applyConfigDefaults(remote), { human_token: 'remote-only' }))
    expect(parseConfigPatch(authenticated, { port: 9001 })?.human_token).toBe('remote-only')
    expect(parseConfigPatch(authenticated, { remote_url: 'https://second.test' })?.human_token).toBe('')
    expect(parseConfigPatch(authenticated, { mode: 'local', remote_url: '' })).toEqual(local)
  })

  it('empty human_token clears auth; daemon_token cannot be patched', () => {
    const withHuman: DesktopConfig = { ...base, human_token: 'h' }
    expect(parseConfigPatch(withHuman, { human_token: '' })?.human_token).toBe('')
    const next = parseConfigPatch(base, { daemon_token: 'evil' })
    expect(next?.daemon_token).toBe('tok')
  })

  it('old patches that omit engine fields keep the existing engine settings', () => {
    const codexOnly: DesktopConfig = {
      ...base,
      providers: ['codex'],
      codex_executable: '/opt/codex',
    }
    const next = parseConfigPatch(codexOnly, { port: 9200, max_concurrent: 2 })
    expect(next?.providers).toEqual(['codex'])
    expect(next?.codex_executable).toBe('/opt/codex')
  })

  it('rejects wrong types and out-of-range values', () => {
    expect(parseConfigPatch(base, { bind_addr: '' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: '  ' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: 'http://10.0.0.1' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: '10.0 .0.1' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: 42 })).toBeNull()
    // A listen address carries no port / CIDR / path (review N2).
    expect(parseConfigPatch(base, { bind_addr: '127.0.0.1:8080' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: 'example.com/path' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: '0.0.0.0/0' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: 'host:80' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: 'fd00::1/64' })).toBeNull()
    expect(parseConfigPatch(base, { bind_addr: '[::1]:8080' })).toBeNull()
    expect(parseConfigPatch(base, { port: 0 })).toBeNull()
    expect(parseConfigPatch(base, { port: 99999 })).toBeNull()
    expect(parseConfigPatch(base, { max_concurrent: 0 })).toBeNull()
    expect(parseConfigPatch(base, { pi_executable: '' })).toBeNull()
    expect(parseConfigPatch(base, { database_url: 5 })).toBeNull()
    expect(parseConfigPatch(base, null)).toBeNull()
    expect(parseConfigPatch(base, 'x')).toBeNull()
  })

  it('trims string values', () => {
    const next = parseConfigPatch(base, {
      database_url: '  postgres://z  ',
      pi_executable: ' pi ',
      codex_executable: ' /opt/codex ',
      bind_addr: ' 10.147.17.10 ',
    })
    expect(next?.database_url).toBe('postgres://z')
    expect(next?.bind_addr).toBe('10.147.17.10')
    expect(next?.pi_executable).toBe('pi')
    expect(next?.codex_executable).toBe('/opt/codex')
  })

  it('patches explicit providers and rejects invalid lists', () => {
    expect(parseConfigPatch(base, { providers: ['codex'] })?.providers).toEqual(['codex'])
    expect(parseConfigPatch(base, { providers: ['pi', 'codex'] })?.providers).toEqual(['pi', 'codex'])
    expect(parseConfigPatch(base, { providers: [] })).toBeNull()
    expect(parseConfigPatch(base, { providers: ['claude'] })).toBeNull()
    expect(parseConfigPatch(base, { providers: ['pi', 'pi'] })).toBeNull()
    expect(parseConfigPatch(base, { providers: 'codex' })).toBeNull()
  })

  it('validates codex_executable independently', () => {
    expect(parseConfigPatch(base, { codex_executable: '' })).toBeNull()
    expect(parseConfigPatch(base, { codex_executable: '   ' })).toBeNull()
    expect(parseConfigPatch(base, { codex_executable: 42 })).toBeNull()
  })

  it('applies mode patches', () => {
    expect(parseConfigPatch(base, { mode: 'remote', remote_url: 'http://10.147.17.1:8080' })?.mode).toBe('remote')
    expect(parseConfigPatch(base, { mode: 'local' })?.mode).toBe('local')
    expect(parseConfigPatch(base, { mode: 'hardline' })).toBeNull()
    expect(parseConfigPatch(base, { mode: 42 })).toBeNull()
    expect(parseConfigPatch(base, { mode: null })).toBeNull()
  })

  it('validates remote_url strictly', () => {
    // Accepts http/https bases, optional trailing slash, trimmed.
    expect(parseConfigPatch(base, { remote_url: 'http://10.147.17.1:8080' })?.remote_url).toBe('http://10.147.17.1:8080')
    expect(parseConfigPatch(base, { remote_url: '  https://nontica.example.com/  ' })?.remote_url).toBe('https://nontica.example.com')
    // Wrong scheme.
    expect(parseConfigPatch(base, { remote_url: 'ws://10.0.0.1:8080' })).toBeNull()
    expect(parseConfigPatch(base, { remote_url: 'ftp://10.0.0.1' })).toBeNull()
    // userinfo / path / query / hash would leak into the built URLs.
    expect(parseConfigPatch(base, { remote_url: 'http://user:pass@10.0.0.1:8080' })).toBeNull()
    expect(parseConfigPatch(base, { remote_url: 'http://10.0.0.1:8080/api' })).toBeNull()
    expect(parseConfigPatch(base, { remote_url: 'http://10.0.0.1:8080/?x=1' })).toBeNull()
    expect(parseConfigPatch(base, { remote_url: 'http://10.0.0.1:8080#frag' })).toBeNull()
    // Wrong types.
    expect(parseConfigPatch(base, { remote_url: 42 })).toBeNull()
    // Empty is allowed in local mode.
    expect(parseConfigPatch(base, { remote_url: '' })?.remote_url).toBe('')
  })

  it('a hand-edited remote mode without an address falls back to local', () => {
    const cfg = applyConfigDefaults({ mode: 'remote', remote_url: '' })
    expect(cfg.mode).toBe('local')
    expect(cfg.remote_url).toBe('')
    const trimmed = applyConfigDefaults({ mode: 'remote', remote_url: '  http://10.147.17.1:8080/  ' })
    expect(trimmed.mode).toBe('remote')
    expect(trimmed.remote_url).toBe('http://10.147.17.1:8080')
  })

  it('isRemoteUrl rejects a missing host and out-of-range ports', () => {
    expect(isRemoteUrl('http://10.147.17.1:8080')).toBe(true)
    expect(isRemoteUrl('http://h:65535')).toBe(true)
    expect(isRemoteUrl('http://.')).toBe(false) // hostname "." dials nothing
    expect(isRemoteUrl('http://h:0')).toBe(false)
    expect(isRemoteUrl('http://h:70000')).toBe(false) // new URL() throws on >65535
  })

  it('rejects mode=remote with an empty remote_url after merging', () => {
    // Direct patch.
    expect(parseConfigPatch(base, { mode: 'remote' })).toBeNull()
    // base already remote, patch only clears the url.
    const remote: DesktopConfig = { ...base, mode: 'remote', remote_url: 'http://10.147.17.1:8080' }
    expect(parseConfigPatch(remote, { remote_url: '' })).toBeNull()
    // Existing remote config stays valid when untouched.
    expect(parseConfigPatch(remote, { port: 9090 })?.remote_url).toBe('http://10.147.17.1:8080')
  })

  it('isRemoteUrl covers the same shapes the patch rule accepts', () => {
    expect(isRemoteUrl('http://10.147.17.1:8080')).toBe(true)
    expect(isRemoteUrl('https://nontica.example.com/')).toBe(true)
    expect(isRemoteUrl('')).toBe(false)
    expect(isRemoteUrl('http://u@h')).toBe(false)
    expect(isRemoteUrl('http://h/path')).toBe(false)
  })

  it('accepts IPv6 listen addresses, bare and bracketed', () => {
    expect(parseConfigPatch(base, { bind_addr: '::' })?.bind_addr).toBe('::')
    expect(parseConfigPatch(base, { bind_addr: '::1' })?.bind_addr).toBe('::1')
    expect(parseConfigPatch(base, { bind_addr: '[::]' })?.bind_addr).toBe('[::]')
    expect(parseConfigPatch(base, { bind_addr: '[fd00::1]' })?.bind_addr).toBe('[fd00::1]')
    expect(parseConfigPatch(base, { bind_addr: 'fd00::1' })?.bind_addr).toBe('fd00::1')
  })

  it('applyConfigDefaults trims bind_addr read from a hand-edited file', () => {
    expect(applyConfigDefaults({ bind_addr: ' 10.147.17.10 ' }).bind_addr).toBe('10.147.17.10')
    expect(applyConfigDefaults({ bind_addr: '   ' }).bind_addr).toBe('127.0.0.1')
  })
})
