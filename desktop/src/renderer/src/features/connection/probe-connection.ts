// Probe a candidate remote server before saving connection settings.
//
// Deliberately bypasses the HumanApi singleton: this talks to a URL the user
// just typed, not to the supervisor-configured target. Two requests:
// 1. GET /api/health — is anything nontica-ish listening? (unauthenticated)
// 2. GET /api/workspaces with Bearer — does the token authenticate?
//    The workspace list is the one protected route that needs no workspace id
//    (everything else lives under /api/workspaces/{id} since 11-29); the bare
//    /api/runtimes this probe used to call is a 404 tombstone now, which the
//    status mapping below would report as 「无法连接」for a perfectly good token.

export type ProbeResult = 'ok' | 'unauthorized' | 'unreachable'

async function fetchStatus(url: string, token: string | null): Promise<number | null> {
  try {
    const headers: Record<string, string> = {}
    if (token !== null) headers.Authorization = `Bearer ${token}`
    const res = await fetch(url, { headers })
    return res.status
  } catch {
    return null // network error / CORS / DNS — nothing answered
  }
}

/**
 * 'ok'           → health answers 2xx AND workspaces authenticates with the token
 * 'unauthorized' → health ok but workspaces says 401 (bad/missing token)
 * 'unreachable'  → nothing usable answered at that URL
 */
export async function probeConnection(httpUrl: string, token: string | null): Promise<ProbeResult> {
  const health = await fetchStatus(`${httpUrl}/api/health`, null)
  if (health === null || health < 200 || health >= 300) return 'unreachable'
  const runtimes = await fetchStatus(`${httpUrl}/api/workspaces`, token)
  if (runtimes === 401 || runtimes === 403) return 'unauthorized'
  if (runtimes === null || runtimes < 200 || runtimes >= 300) return 'unreachable'
  return 'ok'
}

/** Front-end validation mirroring main's remote_url rule: http(s) origin only. */
export function validateRemoteUrl(value: string, mode: 'local' | 'remote' = 'remote'): string | null {
  const trimmed = value.trim()
  if (trimmed === '') return mode === 'remote' ? '请填写 server 地址' : null
  try {
    const u = new URL(trimmed)
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return '地址必须是 http:// 或 https://'
    if (u.username !== '' || u.password !== '') return '地址不能包含用户名/密码'
    if (u.hostname === '' || !/[A-Za-z0-9]/.test(u.hostname)) return '地址缺少主机名' // new URL() accepts "http://." verbatim
    if (u.port !== '' && (Number(u.port) < 1 || Number(u.port) > 65535)) return '端口必须在 1–65535 之间'
    if (u.pathname !== '/' && u.pathname !== '') return '地址不能包含路径'
    if (u.search !== '' || u.hash !== '') return '地址不能包含 query 或 #fragment'
    return null
  } catch {
    return '地址格式不正确'
  }
}
