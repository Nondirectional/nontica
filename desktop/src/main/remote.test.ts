// Tests for remote-client URL helpers: ws/http derivation from a remote
// base URL, token round-trip, host label, CSP origin list.

import { describe, expect, it } from 'vitest'
import { buildRemoteUrls, tokenFromWsUrl, hostLabel, remoteCspOrigins } from './remote'

describe('buildRemoteUrls', () => {
  it('derives ws + http urls from an http base', () => {
    const urls = buildRemoteUrls('http://10.147.17.1:8080', 'sekrit')
    expect(urls.httpUrl).toBe('http://10.147.17.1:8080')
    expect(urls.wsUrl).toBe('ws://10.147.17.1:8080/api/ws?token=sekrit')
  })

  it('derives wss + https urls from an https base', () => {
    const urls = buildRemoteUrls('https://nontica.example.com', 't')
    expect(urls.httpUrl).toBe('https://nontica.example.com')
    expect(urls.wsUrl).toBe('wss://nontica.example.com/api/ws?token=t')
  })

  it('strips a trailing slash from the base', () => {
    const urls = buildRemoteUrls('http://10.147.17.1:8080/', '')
    expect(urls.httpUrl).toBe('http://10.147.17.1:8080')
    expect(urls.wsUrl).toBe('ws://10.147.17.1:8080/api/ws')
  })

  it('omits ?token= when the token is empty', () => {
    expect(buildRemoteUrls('http://10.0.0.1:8080', '').wsUrl).toBe('ws://10.0.0.1:8080/api/ws')
  })

  it('percent-encodes the token', () => {
    const urls = buildRemoteUrls('http://10.0.0.1:8080', 'a b&c=d')
    expect(urls.wsUrl).toBe(`ws://10.0.0.1:8080/api/ws?token=${encodeURIComponent('a b&c=d')}`)
    expect(urls.wsUrl).not.toContain(' ')
    expect(urls.wsUrl).not.toContain('&c')
  })

  it('keeps a non-default port in both urls', () => {
    const urls = buildRemoteUrls('http://[fd00::1]:9100', '')
    expect(urls.httpUrl).toBe('http://[fd00::1]:9100')
    expect(urls.wsUrl).toBe('ws://[fd00::1]:9100/api/ws')
  })
})

describe('tokenFromWsUrl', () => {
  it('round-trips with buildRemoteUrls', () => {
    for (const token of ['sekrit', 'a b&c=d/e', '中文token', 'x'.repeat(64)]) {
      const { wsUrl } = buildRemoteUrls('http://10.147.17.1:8080', token)
      expect(tokenFromWsUrl(wsUrl)).toBe(token)
    }
  })

  it('returns null when the token is absent or empty', () => {
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws')).toBeNull()
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws?token=')).toBeNull()
  })

  it('returns null for malformed urls', () => {
    expect(tokenFromWsUrl('not a url')).toBeNull()
    expect(tokenFromWsUrl('')).toBeNull()
  })

  it('ignores other query params', () => {
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws?foo=1')).toBeNull()
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws?foo=1&token=t')).toBe('t')
  })
})

describe('hostLabel', () => {
  it('returns host with port', () => {
    expect(hostLabel('http://10.147.17.1:8080')).toBe('10.147.17.1:8080')
    expect(hostLabel('https://nontica.example.com')).toBe('nontica.example.com')
    expect(hostLabel('http://[fd00::1]:9100')).toBe('[fd00::1]:9100')
  })

  it('falls back to the raw input on malformed urls', () => {
    expect(hostLabel('garbage')).toBe('garbage')
  })
})

describe('remoteCspOrigins', () => {
  it('lists the http origin and the ws origin', () => {
    const { httpUrl, wsUrl } = buildRemoteUrls('http://10.147.17.1:8080', 't')
    expect(remoteCspOrigins(httpUrl, wsUrl)).toEqual([
      'http://10.147.17.1:8080',
      'ws://10.147.17.1:8080',
    ])
  })

  it('keeps https/wss pairs and dedupes', () => {
    const { httpUrl, wsUrl } = buildRemoteUrls('https://nontica.example.com', '')
    expect(remoteCspOrigins(httpUrl, wsUrl)).toEqual([
      'https://nontica.example.com',
      'wss://nontica.example.com',
    ])
    expect(remoteCspOrigins(httpUrl, httpUrl)).toEqual(['https://nontica.example.com'])
  })

  it('skips malformed inputs instead of throwing', () => {
    expect(remoteCspOrigins('garbage', 'ws://10.0.0.1:8080')).toEqual(['ws://10.0.0.1:8080'])
    expect(remoteCspOrigins('garbage', 'also bad')).toEqual([])
  })
})
