import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ExecutionSession } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import { useAlive } from './useAlive'
import { conversationUsageKey, issueUsageKey, realtimeStore } from '../../store/realtime'
import { useCurrentWorkspaceId, useRuntimes, useSnapshotRevision } from '../../store/hooks'

export type ExecutionSessionTarget =
  | { kind: 'conversation'; conversationId: string }
  | { kind: 'issue'; issueId: string; agentId: string }

export interface UseExecutionSessionOptions {
  /** Changes when a related task appears, advances, or finishes. */
  activityKey?: string
  /** Runtime named by the active task, used before the session binds one. */
  targetRuntimeId?: string | null
  /** Identity of the conversation / issue row; a ui:conversation / ui:issue
   * upsert replaces it and refreshes the session state. */
  related?: unknown
}

export interface ExecutionSessionController {
  session: ExecutionSession | null
  loading: boolean
  refreshing: boolean
  error: string | null
  restarting: boolean
  restart: () => Promise<ExecutionSession>
  retry: () => void
}

interface SessionState {
  key: string
  session: ExecutionSession | null
  pending: boolean
  error: string | null
}

/** Refresh on WS changes, including changes to an unbound session's eligible
 * machines. A heartbeat that only bumps last_seen_at does not trigger a GET. */
export function useExecutionSession(
  target: ExecutionSessionTarget | null,
  { activityKey, related, targetRuntimeId }: UseExecutionSessionOptions = {},
): ExecutionSessionController {
  const workspace = useCurrentWorkspaceId()
  const snapshot = useSnapshotRevision()
  const runtimes = useRuntimes()
  const alive = useAlive()
  const conversation = target?.kind === 'conversation' ? target.conversationId : ''
  const issue = target?.kind === 'issue' ? target.issueId : ''
  const agent = target?.kind === 'issue' ? target.agentId : ''
  const key = conversation || (issue && agent) ? JSON.stringify([workspace, conversation, issue, agent]) : ''
  const [state, setState] = useState<SessionState | null>(null)
  const [restartingKey, setRestartingKey] = useState('')
  const [revision, setRevision] = useState(0)
  const retry = useCallback(() => setRevision((n) => n + 1), [])
  const pendingRestart = useRef('')
  const visible = state?.key === key ? state : null
  const session = visible?.session ?? null
  const restarting = key !== '' && restartingKey === key
  const catalog = useMemo(() => JSON.stringify(runtimes.map((rt) =>
    [rt.id, rt.provider, rt.status, rt.blocked_reason, rt.models],
  )), [runtimes])

  useEffect(() => {
    if (!key || restarting) return
    let cancelled = false
    setState((prev) => ({
      key, session: prev?.key === key ? prev.session : null, pending: true, error: null,
    }))
    async function read() {
      try {
        const result = conversation
          ? await getApi().getConversationSession(conversation)
          : await getApi().getIssueSession(issue, agent)
        if (!cancelled) setState({ key, session: result, pending: false, error: null })
      } catch (error) {
        if (cancelled) return
        // An Issue × Agent pair gets its session on the first dispatched comment.
        const absent = error instanceof ApiError && error.status === 404
        setState((prev) => ({
          key,
          session: !absent && prev?.key === key ? prev.session : null,
          pending: false,
          error: absent ? null : error instanceof Error ? error.message : '读取会话状态失败',
        }))
      }
    }
    void read()
    return () => { cancelled = true }
  }, [key, conversation, issue, agent, restarting, revision, snapshot, related, activityKey, targetRuntimeId, catalog])

  async function restart(): Promise<ExecutionSession> {
    if (!key || !session) throw new Error('会话尚未就绪')
    if (pendingRestart.current) throw new Error('正在重新开始会话')
    pendingRestart.current = key
    setRestartingKey(key)
    try {
      // Use the generation the user actually saw. Clearing restartingKey
      // refetches even after a 409 or a concurrent WS update.
      const updated = conversation
        ? await getApi().restartConversationSession(conversation, session.generation)
        : await getApi().restartIssueSession(issue, agent, session.generation)
      if (updated.context_reset_at && workspace === realtimeStore.getCurrentWorkspaceId()) {
        realtimeStore.upsertContextUsage(conversation ? conversationUsageKey(conversation) : issueUsageKey(issue, agent), {
          tokens: null, context_window: null, sampled_at: updated.context_reset_at,
        })
      }
      return updated
    } finally {
      pendingRestart.current = ''
      if (alive.current) {
        setRestartingKey('')
        retry()
      }
    }
  }

  return {
    session, restarting, restart, retry,
    loading: !!key && (!visible || (visible.pending && !session)),
    refreshing: !!session && !!visible?.pending,
    error: visible?.error ?? null,
  }
}
