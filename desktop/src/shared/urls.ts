// URL helpers shared by the main process and the renderer (no Node / DOM APIs).
//
// The human token travels to the renderer inside SupervisorStatus.wsUrl as
// `?token=` (browser WebSocket cannot send headers). HTTP calls derive their
// `Authorization: Bearer` from that same URL — this is the only place that
// reads the token back out, and no second plaintext channel exists.

/** `?token=` of a ws URL, or null when absent / empty / malformed. */
export function tokenFromWsUrl(wsUrl: string): string | null {
  try {
    const token = new URL(wsUrl).searchParams.get('token')
    return token !== null && token !== '' ? token : null
  } catch {
    return null
  }
}

/** "host[:port]" for header display, e.g. "10.147.17.1:8080"; raw input when unparseable. */
export function hostLabel(httpUrl: string): string {
  try {
    return new URL(httpUrl).host
  } catch {
    return httpUrl
  }
}

/**
 * Workspace-scoped socket URL for a base wsUrl (…/api/ws[?params]): inserts
 * /api/workspaces/<wid> before /ws and keeps the query (the token lives
 * there). Returns the input unchanged when it cannot be parsed.
 */
export function wsUrlFor(wsUrl: string, workspaceId: string): string {
  try {
    const url = new URL(wsUrl)
    url.pathname = `/api/workspaces/${workspaceId}/ws`
    return url.toString()
  } catch {
    return wsUrl
  }
}
