// Tests for desktop.json merge, sanitization and patch rules.

import { describe, expect, it } from 'vitest'
import { applyConfigDefaults, sanitizeConfig, parseConfigPatch, type DesktopConfig } from './config-merge'

const base: DesktopConfig = {
  database_url: '',
  bind_addr: '127.0.0.1',
  port: 8080,
  daemon_token: 'tok',
  human_token: '',
  max_concurrent: 4,
  pi_executable: 'pi',
}

describe('applyConfigDefaults', () => {
  it('fills missing fields with defaults', () => {
    expect(applyConfigDefaults({})).toEqual({
      database_url: '',
      bind_addr: '127.0.0.1',
      port: 8080,
      daemon_token: '',
      human_token: '',
      max_concurrent: 4,
      pi_executable: 'pi',
    })
  })

  it('keeps valid provided values and repairs wrong-typed ones', () => {
    const cfg = applyConfigDefaults({
      database_url: 'postgres://x',
      bind_addr: '10.147.17.10',
      port: 9100,
      max_concurrent: 8,
      pi_executable: '/usr/local/bin/pi',
      daemon_token: 'abc',
      human_token: 'h',
      port_bad: 'ignored',
    })
    expect(cfg.database_url).toBe('postgres://x')
    expect(cfg.bind_addr).toBe('10.147.17.10')
    expect(cfg.port).toBe(9100)
    expect(cfg.max_concurrent).toBe(8)
    expect(cfg.pi_executable).toBe('/usr/local/bin/pi')
    expect(cfg.daemon_token).toBe('abc')
    expect(cfg.human_token).toBe('h')
  })

  it('falls back per-field on corrupt values', () => {
    const cfg = applyConfigDefaults({
      port: 'not-a-number',
      bind_addr: '',
      max_concurrent: -3,
      pi_executable: 42,
    })
    expect(cfg.port).toBe(8080)
    expect(cfg.bind_addr).toBe('127.0.0.1')
    expect(cfg.max_concurrent).toBe(4)
    expect(cfg.pi_executable).toBe('pi')
  })

  it('tolerates non-object input', () => {
    expect(applyConfigDefaults(null).port).toBe(8080)
    expect(applyConfigDefaults('x').port).toBe(8080)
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

  it('empty human_token clears auth; daemon_token cannot be patched', () => {
    const withHuman: DesktopConfig = { ...base, human_token: 'h' }
    expect(parseConfigPatch(withHuman, { human_token: '' })?.human_token).toBe('')
    const next = parseConfigPatch(base, { daemon_token: 'evil' })
    expect(next?.daemon_token).toBe('tok')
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
    const next = parseConfigPatch(base, { database_url: '  postgres://z  ', pi_executable: ' pi ', bind_addr: ' 10.147.17.10 ' })
    expect(next?.database_url).toBe('postgres://z')
    expect(next?.bind_addr).toBe('10.147.17.10')
    expect(next?.pi_executable).toBe('pi')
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
