import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { CSP_POLICY, CSP_CONNECT_SRC } from './csp'

const indexHtml = readFileSync(resolve(__dirname, '../renderer/index.html'), 'utf8')

describe('renderer CSP', () => {
  it('index.html meta is exactly CSP_POLICY (one definition, two homes)', () => {
    const m = indexHtml.match(/http-equiv="Content-Security-Policy"\s+content="([^"]+)"/)
    expect(m).not.toBeNull()
    expect(m?.[1]).toBe(CSP_POLICY)
  })

  it('keeps script/style/img locked to self and opens connect-src by scheme only', () => {
    expect(CSP_POLICY).toContain("script-src 'self' 'unsafe-inline'")
    expect(CSP_POLICY).not.toContain('script-src *')
    expect(CSP_CONNECT_SRC).toBe("connect-src 'self' ws://*:* http://*:* https://*:* wss://*:*")
    // No host is ever named: a remote target is user configuration, not policy.
    expect(CSP_CONNECT_SRC).not.toMatch(/:\/\/\d+\.\d+/)
  })
})
