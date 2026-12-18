// Pure presentation rules for runtime readiness, execution-engine permission
// copy and blocked reasons. Both the agent list and form read the same wire
// values so an offline runtime or a selected engine never gets two meanings.

import type { Runtime } from '../../../../shared/protocol'
import { normalizeProvider, providerLabel, runtimeLabel } from './model-options'

export const CODEX_PERMISSION_NOTICE =
  '人工发起的 Codex 任务使用 YOLO：关闭 Codex 沙箱与审批，命令拥有执行机当前系统用户可访问的文件和网络权限。Codex 闲时自动任务使用工作区可写沙箱，无额外网络，不等待人工。来源不明的任务不会按 YOLO 执行。'

const BLOCKED_REASON_SHORT: Readonly<Record<string, string>> = {
  credentials_required: '服务端令牌未分离',
  runtime_offline: '离线',
  bound_runtime_offline: '绑定执行机离线',
  original_runtime_offline: '原执行机离线',
  models_unavailable: '未上报模型列表',
  thinking_level_unavailable: '推理强度不可用',
  model_unavailable: '模型不可用',
  runtime_provider_mismatch: '引擎不匹配',
  session_unrecoverable: '历史不可恢复',
}

const BLOCKED_REASON_HINT: Readonly<Record<string, string>> = {
  credentials_required: '服务端需要相互独立且非空的 HUMAN_TOKEN 与 DAEMON_TOKEN',
  runtime_offline: '执行机离线，新任务会排队等待上线',
  bound_runtime_offline: '绑定的执行机离线，新任务会排队等待它上线',
  original_runtime_offline: '原执行机离线，排队任务会等待它上线',
  models_unavailable: '执行机尚未上报模型列表，模型可先留空',
  thinking_level_unavailable: '当前模型不支持所选推理强度，请改选支持档位或留空',
  model_unavailable: '所选模型在执行机上不可用，请重新选择或留空',
  runtime_provider_mismatch: '绑定的执行机与当前引擎不匹配，请改选执行机',
  session_unrecoverable: '会话历史无法恢复，需要在对话中手动重开',
}

export function blockedReasonShort(reason?: string | null): string | null {
  if (reason === undefined || reason === null || reason === '') return null
  return BLOCKED_REASON_SHORT[reason] ?? reason
}

export function blockedReasonHint(reason?: string | null): string | null {
  if (reason === undefined || reason === null || reason === '') return null
  return BLOCKED_REASON_HINT[reason] ?? reason
}

/** An online runtime still is not ready while the server reports a blocker. */
export function runtimeReady(runtime: Runtime): boolean {
  return runtime.status === 'online' && (runtime.blocked_reason ?? '') === ''
}

/** Compact status used for list-row StatusDot labels and title lines. */
export function runtimeStatusLabel(runtime: Runtime): string {
  const parts: string[] = []
  if (runtime.status !== 'online') parts.push('离线')
  const blocked = blockedReasonShort(runtime.blocked_reason)
  if (blocked !== null && !parts.includes(blocked)) parts.push(blocked)
  return parts.length === 0 ? runtimeLabel(runtime) : `${runtimeLabel(runtime)}（${parts.join('，')}）`
}

/** Actionable warning shown in the agent form for a selected runtime. */
export function runtimeHint(runtime?: Runtime | null): string | null {
  if (runtime === undefined || runtime === null) return null
  const parts: string[] = []
  if (runtime.status !== 'online') parts.push('执行机离线，新任务会排队等待上线')
  const blocked = blockedReasonHint(runtime.blocked_reason)
  if (blocked !== null && !parts.includes(blocked)) parts.push(blocked)
  return parts.length === 0 ? null : `${parts.join('；')}。`
}

export function providerAvailabilityHint(provider: string, runtimes: Runtime[]): string | null {
  const engine = normalizeProvider(provider)
  const matches = runtimes.filter((rt) => normalizeProvider(rt.provider) === engine)
  if (matches.some(runtimeReady)) return null
  const name = providerLabel(engine)
  if (matches.length === 0) {
    return `当前没有在线的 ${name} 执行机；留空保存后，新任务会排队等待执行机上线。`
  }
  const reasons: string[] = []
  for (const runtime of matches) {
    const reason = blockedReasonHint(runtime.blocked_reason)
    if (reason !== null && !reasons.includes(reason)) reasons.push(reason)
  }
  const lead = matches.some((rt) => rt.status === 'online')
    ? `当前没有可用的 ${name} 执行机`
    : `当前没有在线的 ${name} 执行机`
  if (reasons.length > 0) {
    return `${lead}：${reasons.join('；')}。留空保存后，新任务会排队等待执行机可用。`
  }
  return `${lead}；留空保存后，新任务会排队等待执行机上线。`
}

/** Permission line for list-row title; Pi has no YOLO mode. */
export function providerPermissionLabel(provider?: string | null): string | null {
  return normalizeProvider(provider) === 'codex'
    ? '人工 YOLO；闲时自动任务工作区可写、无额外网络'
    : null
}
