import type { ExecutionSession, Runtime, Task } from '../../../../shared/protocol'
import { normalizeProvider } from '../agents/model-options'
import {
  blockedReasonHint,
  blockedReasonShort,
  CODEX_PERMISSION_NOTICE,
} from '../agents/runtime-hints'

export interface ExecutionSessionBlockedView {
  code: string
  label: string
  hint: string
  tone: 'warning' | 'danger'
}

const DANGER_BLOCKERS: ReadonlySet<string> = new Set([
  'credentials_required',
  'runtime_provider_mismatch',
  'session_unrecoverable',
])

function machine(prefix: string, id: string, runtimes: readonly Runtime[]): string {
  const runtime = runtimes.find((item) => item.id === id)
  const device = runtime?.device_name?.trim() || id.slice(0, 8)
  return `${prefix}：${device}${runtime && runtime.status !== 'online' ? '（离线）' : ''}`
}

/** Human label for a Codex session state. Pi keeps its local file behaviour,
 * so its thread_state column is not a meaningful user-facing lifecycle. */
export function executionSessionStateLabel(session: ExecutionSession | null | undefined): string | null {
  if (session === null || session === undefined || normalizeProvider(session.provider) !== 'codex') {
    return null
  }
  switch (session.state) {
    case 'fresh':
      return '新会话'
    case 'candidate':
      return '准备恢复'
    case 'submitted':
      return '输入已提交'
    case 'confirmed':
      return '可恢复'
    case 'lost':
      return '历史不可恢复'
    default:
      return session.state === '' ? null : session.state
  }
}

/** Show the session's original/bound machine, or the original machine a
 * queued turn is waiting for. */
export function executionSessionMachineLabel(
  session: ExecutionSession | null | undefined,
  activeTask: Task | null | undefined,
  runtimes: readonly Runtime[],
): string | null {
  const original = session?.runtime_id
  const target = activeTask?.target_runtime_id
  if (activeTask?.status === 'queued') {
    if (original) return machine('等待原机', original, runtimes)
    if (target) return machine('等待指定执行机', target, runtimes)
  }
  if (original) return machine('原机', original, runtimes)
  if (activeTask?.runtime_id) return machine('执行机', activeTask.runtime_id, runtimes)
  if (session?.bound_runtime_id) return machine('绑定执行机', session.bound_runtime_id, runtimes)
  return target ? machine('目标执行机', target, runtimes) : null
}

/** A task's target alone cannot distinguish a new binding from a resumed session. */
export function executionTaskMachineLabel(task: Task, runtimes: readonly Runtime[]): string | null {
  if (task.runtime_id) return machine('执行机', task.runtime_id, runtimes)
  if (!task.target_runtime_id) return null
  return machine(task.status === 'queued' ? '等待指定执行机' : '目标执行机', task.target_runtime_id, runtimes)
}

export function executionSessionBlockedViews(
  session: ExecutionSession | null | undefined,
  relatedRuntimes: readonly Runtime[],
): ExecutionSessionBlockedView[] {
  const codes: string[] = []
  const add = (reason: string | null | undefined): void => {
    const code = reason?.trim()
    if (code && !codes.includes(code)) codes.push(code)
  }
  add(session?.blocked_reason)
  for (const runtime of relatedRuntimes) {
    if (runtime.blocked_reason === 'runtime_offline' && session?.blocked_reason?.endsWith('_offline')) continue
    add(runtime.blocked_reason)
  }
  return codes.map((code) => ({
    code,
    label: blockedReasonShort(code) ?? code,
    hint: blockedReasonHint(code) ?? code,
    tone: DANGER_BLOCKERS.has(code) ? 'danger' : 'warning',
  }))
}

export function executionPermissionNotice(provider: string | null | undefined): string | null {
  return normalizeProvider(provider) === 'codex' ? CODEX_PERMISSION_NOTICE : null
}
