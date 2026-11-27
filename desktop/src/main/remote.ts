// Pure helpers for remote-client mode: URL building from a remote server
// base URL + human token. No electron / node APIs, fully unit testable.
//
// The WS keeps ?token= (browser WebSocket cannot send headers); HTTP calls
// carry `Authorization: Bearer <token>` derived from that same wsUrl via
// tokenFromWsUrl — no second plaintext token channel is introduced.
//
// tokenFromWsUrl / hostLabel live in src/shared/urls.ts (the renderer needs
// them too and must not import from src/main); they are re-exported here so
// main-side callers keep one import.

export { tokenFromWsUrl, hostLabel } from '../shared/urls'

export interface RemoteUrls {
  httpUrl: string
  wsUrl: string
}

/**
 * Derive the human-API base and the ws push URL from a remote base URL
 * (http://host[:port], validated by isRemoteUrl). http→ws, https→wss.
 * The token is percent-encoded into the query string; absent token → bare URL.
 */
export function buildRemoteUrls(remoteUrl: string, humanToken: string): RemoteUrls {
  const u = new URL(remoteUrl)
  const wsProtocol = u.protocol === 'https:' ? 'wss:' : 'ws:'
  const httpUrl = u.origin // no trailing slash
  const base = `${wsProtocol}//${u.host}/api/ws`
  if (!humanToken) return { httpUrl, wsUrl: base }
  return { httpUrl, wsUrl: `${base}?token=${encodeURIComponent(humanToken)}` }
}

/**
 * CSP connect-src origins for the remote target: the http(s) origin of the
 * human API plus the ws(s) origin of the push channel, deduped. M5 (runtime
 * CSP injection) consumes this.
 */
export function remoteCspOrigins(httpUrl: string, wsUrl: string): string[] {
  const origins: string[] = []
  try {
    const http = new URL(httpUrl).origin
    if (!origins.includes(http)) origins.push(http)
  } catch {
    /* malformed httpUrl: skip */
  }
  try {
    const ws = new URL(wsUrl).origin
    if (!origins.includes(ws)) origins.push(ws)
  } catch {
    /* malformed wsUrl: skip */
  }
  return origins
}
