// Pure decision for the app-level connection banner (remote-client mode):
// which connection problem (if any) is worth a persistent banner right now.
//
// Inputs are exactly what the UI already has — WS state from the realtime
// store, the last HTTP error status from HumanApi callers, the supervisor
// status. No I/O, fully unit-tested.

export type ConnectionMode = 'local' | 'remote'

export interface ConnectionIssue {
  tone: 'warning' | 'danger'
  text: string
  /** Always true today; keeps the call site explicit about the affordance. */
  showSettings: true
}

/** Last HTTP status seen by an HumanApi call (null = none since mount). */
export type LastApiErrorStatus = number | null

/**
 * Decide the banner. Priority: a bad token (401) outranks "cannot reach",
 * because retrying cannot fix it — the user must open settings.
 * - remote + still reconnecting + socket never opened once → unreachable target
 * - a 401 while the socket is NOT open → invalid token. Once the WS is open
 *   the same token just authenticated, so a stray 401 is not a banner (it
 *   would otherwise stick next to a green "实时连接" and contradict it).
 * - anything else → null (no banner)
 */
export function connectionIssue(
  mode: ConnectionMode,
  wsState: 'connecting' | 'open' | 'reconnecting',
  wsEverOpened: boolean,
  httpUrl: string,
  lastApiErrorStatus: LastApiErrorStatus,
): ConnectionIssue | null {
  if (lastApiErrorStatus === 401 && wsState !== 'open') {
    return { tone: 'danger', text: 'token 无效（401），请在连接设置中更新 human token', showSettings: true }
  }
  if (mode === 'remote' && wsState === 'reconnecting' && !wsEverOpened) {
    return { tone: 'warning', text: `无法连接到 ${httpUrl}，正在重试…`, showSettings: true }
  }
  return null
}
