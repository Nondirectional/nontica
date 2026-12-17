// Failure presentation: turn the daemon's controlled failure_reason vocabulary
// into a tier the user can act on. Pure functions, unit-tested.
//
// Vocabulary (daemon classifyExecuteFailure + server sweeper):
//   timeout / provider_network / provider_auth / provider_quota / agent_error /
//   runtime_offline / runtime_recovery / cleanup_unconfirmed
//
// Retry whitelist lives on the server (service/task.go retryableFailureReasons):
//   runtime_offline / runtime_recovery / timeout / provider_network
// — everything else is a real failure of the work and is NOT retried.

import type { Task } from '../../../../shared/protocol'

export type FailureTier = 'retrying' | 'config' | 'quota' | 'infra' | 'agent'

export interface FailureReasonView {
  tier: FailureTier
  /** Chinese label, e.g. 自动重试中 / 配置错误 / 用量耗尽 / 环境故障 / agent 自身错误 */
  label: string
  /** Banner tone for the detail panel. */
  tone: 'info' | 'warning' | 'danger'
  /** One sentence: what happened + whether a retry is coming. */
  hint: string
  /** Whether the server will retry automatically (another attempt is queued). */
  retryAuto: boolean
  /** Whether an automatic retry is already pending for this task (parent of a child). */
  retried: boolean
}

const RETRYABLE: ReadonlySet<string> = new Set(['runtime_offline', 'runtime_recovery', 'timeout', 'provider_network'])

export function isRetryableReason(reason: string | null | undefined): boolean {
  return typeof reason === 'string' && RETRYABLE.has(reason)
}

const REASON_TEXT: Record<string, { label: string; what: string; action: string }> = {
  timeout: {
    label: '超时',
    what: 'agent 运行超过了超时阈值被终止',
    action: '若反复超时，缩小任务范围或调大超时配置',
  },
  provider_network: {
    label: '网络错误',
    what: '模型服务网络不可达或连接中断',
    action: '若持续出现，检查网络 / 代理设置',
  },
  runtime_offline: {
    label: 'runtime 离线',
    what: '执行任务的 daemon 失联超过重连宽限',
    action: '确认 daemon 仍在运行',
  },
  runtime_recovery: {
    label: 'daemon 重启',
    what: 'daemon 在任务执行中重启，任务被中断',
    action: '无需处理',
  },
  provider_auth: {
    label: '凭据无效',
    what: '模型服务拒绝了凭据（401 / 403）',
    action: '检查该模型 provider 的 API key 与账号权限',
  },
  provider_quota: {
    label: '用量耗尽',
    what: '模型服务返回 429 / 额度不足',
    action: '等待额度恢复或更换模型后重新创建任务',
  },
  session_unrecoverable: {
    label: '历史不可恢复',
    what: '原执行机上的 Codex 会话历史缺失或为空',
    action: '检查执行机账号和 CODEX_HOME，确认后可手动重开会话',
  },
  agent_error: {
    label: 'agent 自身错误',
    what: 'agent 进程异常退出或返回了无法解析的结果',
    action: '查看消息流与下方错误信息定位原因',
  },
  cleanup_unconfirmed: {
    label: '进程未确认退出',
    what: '任务进程组在宽限期内未退出，已强制清理',
    action: '检查执行目录是否残留子进程',
  },
}

/**
 * Derive the failure presentation for a failed (or retried-into-child) task.
 * Returns null when the task carries no failure_reason.
 *
 * Tier rules:
 *   - retryAuto && attempt < max_attempts       → retrying (a child is queued)
 *   - provider_auth                             → config
 *   - provider_quota                            → quota
 *   - retryable reason but attempts exhausted   → infra
 *   - runtime_recovery / runtime_offline / cleanup_unconfirmed → infra
 *   - agent_error / unknown                     → agent
 */
export function failureReasonView(
  task: Pick<Task, 'status' | 'failure_reason' | 'attempt' | 'max_attempts' | 'provider' | 'cancel_requested_at'>,
): FailureReasonView | null {
  const reason = task.failure_reason
  if (typeof reason !== 'string' || reason === '') return null
  const retryAuto = isRetryableReason(reason)
  const meta = REASON_TEXT[reason]
  const attemptsExhausted = task.attempt >= task.max_attempts

  // A retryable reason alone cannot prove a child exists. Codex refuses
  // replay after submission, and a pending cancel rules it out as well.
  if (retryAuto && !attemptsExhausted && (task.provider === 'codex' || task.cancel_requested_at)) {
    return {
      tier: 'infra',
      label: meta?.label ?? reason,
      tone: 'warning',
      hint: task.cancel_requested_at
        ? '已请求取消，不会自动重试。'
        : '请查看后续任务确认重试状态。已提交到 Codex 会话的输入不会自动重发。',
      retryAuto: false,
      retried: false,
    }
  }

  if (retryAuto && !attemptsExhausted) {
    return {
      tier: 'retrying',
      label: meta?.label ?? reason,
      tone: 'info',
      hint: `${meta?.what ?? '可重试的故障'}；第 ${task.attempt} / ${task.max_attempts} 次尝试失败，已自动排队重试。`,
      retryAuto: true,
      retried: true,
    }
  }

  switch (reason) {
    case 'session_unrecoverable':
    case 'provider_auth':
      return {
        tier: 'config',
        label: meta?.label ?? reason,
        tone: 'warning',
        hint: `${meta?.what ?? '凭据无效'}；不会自动重试。${meta?.action ?? ''}。`,
        retryAuto: false,
        retried: false,
      }
    case 'provider_quota':
      return {
        tier: 'quota',
        label: meta?.label ?? reason,
        tone: 'warning',
        hint: `${meta?.what ?? '用量耗尽'}；不会自动重试。${meta?.action ?? ''}。`,
        retryAuto: false,
        retried: false,
      }
    case 'timeout':
    case 'provider_network':
    case 'runtime_offline':
    case 'runtime_recovery':
    case 'cleanup_unconfirmed':
      return {
        tier: 'infra',
        label: meta?.label ?? reason,
        tone: 'info',
        hint: attemptsExhausted
          ? `${meta?.what ?? '环境故障'}；已达最大尝试次数（${task.max_attempts}），不再自动重试。${meta?.action ?? ''}。`
          : `${meta?.what ?? '环境故障'}。${meta?.action ?? ''}。`,
        retryAuto,
        retried: false,
      }
    default:
      return {
        tier: 'agent',
        label: meta?.label ?? reason,
        tone: 'danger',
        hint: `${meta?.what ?? 'agent 返回错误'}；不会自动重试。${meta?.action ?? ''}。`,
        retryAuto: false,
        retried: false,
      }
  }
}
