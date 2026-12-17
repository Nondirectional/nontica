import { useState } from 'react'
import { Badge, Button } from '@non/ui'
import type { ExecutionSession, Runtime, Task } from '../../../../shared/protocol'
import { normalizeProvider, providerLabel } from '../agents/model-options'
import {
  executionPermissionNotice,
  executionSessionBlockedViews,
  executionSessionMachineLabel,
  executionSessionStateLabel,
} from './ExecutionSession'

interface ExecutionSessionStatusProps {
  session: ExecutionSession | null
  /** Historical provider when the session endpoint has not answered (or is
   * unavailable on an older server). */
  provider?: string | null
  runtimes: readonly Runtime[]
  activeTask?: Task | null
  busy?: boolean
  loading?: boolean
  refreshing?: boolean
  error?: string | null
  restarting?: boolean
  onRestart?: () => void
  onRetry?: () => void
  className?: string
}

/**
 * Shared conversation / issue session strip: actual engine, Codex state,
 * original machine, actionable blockers, permission notice and explicit
 * manual restart. Pi has no YOLO notice because Pi keeps its own permission
 * configuration.
 */
export function ExecutionSessionStatus({
  session,
  provider,
  runtimes,
  activeTask = null,
  busy = false,
  loading = false,
  refreshing = false,
  error = null,
  restarting = false,
  onRestart,
  onRetry,
  className = '',
}: ExecutionSessionStatusProps) {
  const [confirmation, setConfirmation] = useState<string | null>(null)
  const sessionKey = session ? JSON.stringify([session.agent_id, session.generation]) : null
  const confirming = confirmation !== null && confirmation === sessionKey
  const engine = normalizeProvider(session?.provider ?? provider ?? activeTask?.provider)
  const stateLabel = executionSessionStateLabel(session)
  const machine = executionSessionMachineLabel(session, activeTask, runtimes)
  const runtimeIds = new Set(
    [
      session?.runtime_id,
      session?.bound_runtime_id,
      activeTask?.target_runtime_id,
      activeTask?.runtime_id,
    ].filter((id): id is string => typeof id === 'string' && id !== ''),
  )
  const relatedRuntimes = runtimes.filter((runtime) => runtimeIds.has(runtime.id))
  const blocked = executionSessionBlockedViews(session, relatedRuntimes)
  const permission = executionPermissionNotice(engine)
  const canRestart = session !== null && engine === 'codex' && onRestart !== undefined

  return (
    <div
      className={`flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-muted ${className}`}
      data-testid="execution-session-status"
      data-provider={engine}
      aria-live="polite"
    >
      <Badge variant={engine === 'codex' ? 'accent' : 'neutral'} data-testid="execution-session-provider">
        {providerLabel(engine)}
      </Badge>
      {loading && session === null ? (
        <span data-testid="execution-session-loading">读取会话状态…</span>
      ) : null}
      {refreshing ? <span className="sr-only">正在更新会话状态</span> : null}
      {stateLabel !== null ? (
        <span data-testid="execution-session-state">{stateLabel}</span>
      ) : null}
      {machine !== null ? (
        <span data-testid="execution-session-runtime">{machine}</span>
      ) : null}
      {blocked.map((reason) => (
        <span
          key={reason.code}
          className="inline-flex min-w-0 items-center gap-1"
          data-testid={`execution-session-blocked-${reason.code}`}
          role="status"
        >
          <Badge variant={reason.tone}>{reason.label}</Badge>
          <span className="min-w-0 break-words">{reason.hint}</span>
        </span>
      ))}
      {permission !== null ? (
        <span
          className="basis-full text-xs text-warning"
          data-testid="execution-session-permission"
        >
          {permission}
        </span>
      ) : null}
      {error !== null ? (
        <span className="inline-flex items-center gap-1 text-danger" role="alert" data-testid="execution-session-error">
          会话状态出错：{error}
          {onRetry !== undefined ? (
            <button
              type="button"
              className="underline decoration-dotted hover:text-fg"
              onClick={onRetry}
            >
              重试
            </button>
          ) : null}
        </span>
      ) : null}
      {canRestart ? (
        confirming ? (
          <span className="inline-flex flex-wrap items-center gap-1.5" data-testid="execution-session-restart-confirm">
            <span>新会话不会继承当前上下文，旧消息仍可查看。</span>
            <Button
              size="sm"
              variant="danger-text"
              disabled={busy || restarting || refreshing || !!error}
              loading={restarting}
              onClick={() => {
                setConfirmation(null)
                onRestart()
              }}
            >
              确认重开
            </Button>
            <Button size="sm" variant="ghost" disabled={restarting} onClick={() => setConfirmation(null)}>
              取消
            </Button>
          </span>
        ) : (
          <span className="inline-flex items-center gap-1.5">
            <Button
              size="sm"
              variant="secondary"
              disabled={busy || restarting || refreshing || !!error}
              loading={restarting}
              onClick={() => setConfirmation(sessionKey)}
            >
              重新开始会话
            </Button>
            {busy ? <span data-testid="execution-session-restart-busy">有活跃任务，结束后可重开</span> : null}
          </span>
        )
      ) : null}
    </div>
  )
}
