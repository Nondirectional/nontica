import { describe, expect, it } from 'vitest'
import { tokenFromWsUrl, hostLabel } from './urls'

describe('tokenFromWsUrl', () => {
  it('reads the token query parameter', () => {
    expect(tokenFromWsUrl('ws://10.147.17.1:8080/api/ws?token=abc123')).toBe('abc123')
  })

  it('decodes an encoded token', () => {
    expect(tokenFromWsUrl('ws://h/api/ws?token=a%2Bb%3Dc')).toBe('a+b=c')
  })

  it('returns null without a token (local unauthenticated mode)', () => {
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws')).toBeNull()
  })

  it('returns null for an empty token', () => {
    expect(tokenFromWsUrl('ws://h/api/ws?token=')).toBeNull()
  })

  it('returns null for a malformed URL', () => {
    expect(tokenFromWsUrl('not a url')).toBeNull()
  })

  it('ignores other query params', () => {
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws?foo=1')).toBeNull()
    expect(tokenFromWsUrl('ws://127.0.0.1:8080/api/ws?foo=1&token=t')).toBe('t')
  })
})

describe('hostLabel', () => {
  it('returns host:port from an http URL', () => {
    expect(hostLabel('http://10.147.17.1:8080')).toBe('10.147.17.1:8080')
    expect(hostLabel('http://[fd00::1]:9100')).toBe('[fd00::1]:9100')
  })

  it('keeps the default port out', () => {
    expect(hostLabel('http://example.com')).toBe('example.com')
  })

  it('falls back to the raw string when unparseable', () => {
    expect(hostLabel('garbage')).toBe('garbage')
  })
})
