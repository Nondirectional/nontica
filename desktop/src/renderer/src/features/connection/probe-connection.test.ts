import { describe, expect, it, vi, afterEach } from 'vitest'
import { probeConnection, validateRemoteUrl } from './probe-connection'

afterEach(() => {
  vi.unstubAllGlobals()
})

function stubFetch(statuses: Array<number | 'error'>): ReturnType<typeof vi.fn> {
  let i = 0
  const fn = vi.fn().mockImplementation(() => {
    const s = statuses[Math.min(i, statuses.length - 1)]
    i += 1
    if (s === 'error') return Promise.reject(new Error('network down'))
    return Promise.resolve({ status: s, ok: s >= 200 && s < 400 })
  })
  vi.stubGlobal('fetch', fn)
  return fn
}

describe('probeConnection', () => {
  it('ok: health 200 + workspaces 200 with token', async () => {
    const fetchMock = stubFetch([200, 200])
    expect(await probeConnection('http://10.147.17.1:8080', 'tok')).toBe('ok')
    const [healthUrl, healthInit] = fetchMock.mock.calls[0] as [string, RequestInit]
    const [wsUrl, wsInit] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(healthUrl).toBe('http://10.147.17.1:8080/api/health')
    expect(healthInit.headers).toEqual({})
    // Not /api/runtimes: that path moved under /api/workspaces/{id} and the
    // bare one is a 404 tombstone — a good token must not read as 「无法连接」.
    expect(wsUrl).toBe('http://10.147.17.1:8080/api/workspaces')
    expect(wsInit.headers).toEqual({ Authorization: 'Bearer tok' })
  })

  it('unauthorized: health ok but workspaces rejects the token', async () => {
    stubFetch([200, 401])
    expect(await probeConnection('http://h:1', 'wrong')).toBe('unauthorized')
  })

  it('unreachable: nothing answers health', async () => {
    stubFetch(['error'])
    expect(await probeConnection('http://h:1', null)).toBe('unreachable')
  })

  it('unreachable: health answers but is not 2xx', async () => {
    stubFetch([502])
    expect(await probeConnection('http://h:1', null)).toBe('unreachable')
  })

  it('unreachable: workspaces errors out unexpectedly', async () => {
    stubFetch([200, 500])
    expect(await probeConnection('http://h:1', 't')).toBe('unreachable')
  })

  it('omits the Authorization header when no token is given', async () => {
    const fetchMock = stubFetch([200, 200])
    expect(await probeConnection('http://h:1', null)).toBe('ok')
    const [, rtInit] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(rtInit.headers).toEqual({})
  })
})

describe('validateRemoteUrl', () => {
  it('accepts an http origin', () => {
    expect(validateRemoteUrl('http://10.147.17.1:8080')).toBeNull()
  })

  it('accepts an https origin', () => {
    expect(validateRemoteUrl('https://nontica.example.com')).toBeNull()
  })

  it('rejects an empty address in remote mode, accepts it in local mode', () => {
    expect(validateRemoteUrl('', 'remote')).toBe('请填写 server 地址')
    expect(validateRemoteUrl('   ', 'remote')).toBe('请填写 server 地址')
    expect(validateRemoteUrl('', 'local')).toBeNull()
  })

  it('rejects an address without a host or with an out-of-range port', () => {
    expect(validateRemoteUrl('http://.', 'remote')).toBe('地址缺少主机名') // new URL() accepts it verbatim
    expect(validateRemoteUrl('http://h:0', 'remote')).toBe('端口必须在 1–65535 之间')
    expect(validateRemoteUrl('http://h:70000', 'remote')).toBe('地址格式不正确') // new URL() throws on >65535
    expect(validateRemoteUrl('http://h:65535', 'remote')).toBeNull()
  })

  it('accepts empty in local mode (no URL there)', () => {
    expect(validateRemoteUrl('', 'local')).toBeNull()
  })

  it('rejects a non-http scheme', () => {
    expect(validateRemoteUrl('ftp://h')).toBe('地址必须是 http:// 或 https://')
    expect(validateRemoteUrl('ws://h')).toBe('地址必须是 http:// 或 https://')
  })

  it('rejects paths / query / hash / userinfo', () => {
    expect(validateRemoteUrl('http://h/api')).toBe('地址不能包含路径')
    expect(validateRemoteUrl('http://h/?x=1')).toBe('地址不能包含 query 或 #fragment')
    expect(validateRemoteUrl('http://h/#frag')).toBe('地址不能包含 query 或 #fragment')
    expect(validateRemoteUrl('http://user:pass@h')).toBe('地址不能包含用户名/密码')
  })

  it('rejects garbage', () => {
    expect(validateRemoteUrl('not a url')).toBe('地址格式不正确')
  })
})
