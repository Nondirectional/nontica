// 命令目录的请求侧（12-13-composer-slash-commands）。
//
// 这里放的三样东西都**不是服务端数据**，所以故意不进 RealtimeStore：
// 1. 5 分钟节流表（上一次发起探测的时间），
// 2. 15s 回落定时器（探测没有下文时把 loading 放掉），
// 3. 「帧先于列表到达」的待用目录（pending）。
//
// 服务端数据的唯一去处仍是 store（`setCommandCatalog` / `setCommandLoading`），
// 组件通过 `useCommandCatalog` 读——数据流与 context usage 完全一致
// （REST 首屏 + 帧刷新，见 spec/frontend/state-management.md）。

import type { CommandInfo, CommandTarget } from '../../../../shared/protocol'
import { getApi } from '../../api/client'
import { realtimeStore, stampMicros } from '../../store/realtime'

/** 同一个键 5 分钟内不重复探测（prd D6）；「刷新命令」按钮用 force 绕过。 */
export const COMMAND_REQUEST_THROTTLE_MS = 5 * 60_000

/** 探测在下发后 15s 内没有帧回来就放弃等待（旧 daemon / runtime 离线，prd AC7）。
 *  store 里保留旧目录，菜单回到「上次读取 n 分钟前」。 */
export const COMMAND_LOADING_FALLBACK_MS = 15_000

export type CommandProvider = 'pi' | 'codex'

type CatalogPayload = {
  commands: CommandInfo[]
  fetchedAt: string
  runtimeId: string
  piVersion: string
  provider?: CommandProvider
  cwd?: string
}

export interface CommandRequestOptions {
  force?: boolean
  /** Provider/runtime/history target. Omitted only by older call sites and tests. */
  target?: CommandTarget
  /** Effective cwd used to keep same-project directories apart. */
  cwd?: string
}

export interface CommandCatalogLoadOptions {
  /** Re-read the persisted catalog even when the store already has a matching
   *  entry. Used after reconnect, when a ui:commands frame may have been lost. */
  revalidate?: boolean
}

/** key → 上次发起探测的时间（epoch ms）。 */
const lastRequestedAt = new Map<string, number>()
/** key → 回落定时器。帧到达时清掉（`markCommandArrived`）。 */
const fallbackTimers = new Map<string, ReturnType<typeof setTimeout>>()
/**
 * `ui:commands` 帧到达时可能还没有对话 / issue 行可用（列表是 REST 拉的，
 * 帧可能先到），此时反推不出 store 键。于是按 `agent_id + project_id` 先把目录
 * 记在这里，`loadCommandCatalog` 在 store 没命中时再取用——用户正停在某个
 * issue / 对话上、列表稍后才载入，也能立刻拿到目录。
 */
const pendingCatalog = new Map<string, CatalogPayload>()
/** key → last ui:snapshot revision already reconciled for that catalog.
 *  Module-level so a view mounted after reconnect still revalidates a cached
 *  catalog whose ui:commands frame was lost while no composer was mounted. */
const reconciledSnapshotByKey = new Map<string, number>()
/** 旧 server（无 /commands 路由）只提示一次，免得每次挂载都刷屏。 */
let loggedMissingRoute = false
/** Workspace switches invalidate in-flight HTTP/refresh continuations. */
let requestEpoch = 0

function agentProjectKey(agentId: string, projectId: string | null): string {
  return `${agentId}:${projectId ?? ''}`
}

function providerOf(catalog: { provider?: CommandProvider }): CommandProvider {
  return catalog.provider === 'codex' ? 'codex' : 'pi'
}

function pendingKey(
  agentId: string,
  projectId: string | null,
  target?: CommandTarget,
  cwd = '',
): string {
  const provider: CommandProvider = target?.provider === 'codex' ? 'codex' : 'pi'
  const runtime = (target?.runtime_id ?? '').trim()
  const directory = cwd.trim()
  const base = agentProjectKey(agentId, projectId)
  if (provider === 'pi' && runtime === '' && directory === '') return base
  return `${base}|${provider}|${runtime}|${encodeURIComponent(directory)}`
}

function matchesTarget(catalog: CatalogPayload, target?: CommandTarget, cwd = ''): boolean {
  if (target?.provider !== undefined && providerOf(catalog) !== target.provider) return false
  const requestedRuntime = (target?.runtime_id ?? '').trim()
  if (requestedRuntime !== '' && catalog.runtimeId !== requestedRuntime) return false
  const requestedCwd = cwd.trim()
  if (requestedCwd !== '') {
    if (target?.provider === 'codex') {
      if (catalog.cwd !== requestedCwd) return false
    } else if (catalog.cwd !== undefined && catalog.cwd !== requestedCwd) {
      return false
    }
  }
  return true
}

function isCurrentRequest(epoch: number, workspaceId: string | null): boolean {
  return epoch === requestEpoch && realtimeStore.getCurrentWorkspaceId() === workspaceId
}

function clearFallback(key: string): void {
  const timer = fallbackTimers.get(key)
  if (timer === undefined) return
  clearTimeout(timer)
  fallbackTimers.delete(key)
}

function armFallback(key: string): void {
  clearFallback(key)
  const epoch = requestEpoch
  const workspaceId = realtimeStore.getCurrentWorkspaceId()
  fallbackTimers.set(
    key,
    setTimeout(() => {
      fallbackTimers.delete(key)
      if (!isCurrentRequest(epoch, workspaceId)) return
      realtimeStore.setCommandLoading(key, false)
    }, COMMAND_LOADING_FALLBACK_MS),
  )
}

/** 记录一次「探测结果到达」（帧或 REST）。清掉回落定时器——`setCommandCatalog`
 *  已经写入了 `loading: false`，这里只负责别再被 15s 超时覆盖成一次多余的通知。 */
export function markCommandArrived(key: string): void {
  clearFallback(key)
}

/** Consume one snapshot revision for a catalog key. The first mount and every
 *  subsequent snapshot (reconnect) require one REST revalidation and force
 *  refresh; ordinary target changes between snapshots keep normal throttling. */
export function needsCatalogSnapshotRefresh(key: string, snapshotRevision: number): boolean {
  if (reconciledSnapshotByKey.get(key) === snapshotRevision) return false
  reconciledSnapshotByKey.set(key, snapshotRevision)
  return true
}

/** 把一份目录记进「帧先于列表」的待用表（由 realtime/ws.ts 的 `ui:commands`
 *  分支调用）。收到真正的帧就说明探测完成，同键的回落定时器一并清掉。 */
export function rememberPendingCatalog(
  agentId: string,
  projectId: string | null,
  catalog: CatalogPayload,
  target?: CommandTarget,
  cwd?: string,
): void {
  const provider: CommandProvider = target?.provider ?? catalog.provider ?? 'pi'
  const payload: CatalogPayload = {
    ...catalog,
    provider,
    ...(catalog.cwd !== undefined ? {} : cwd !== undefined ? { cwd } : {}),
  }
  const concreteCwd = (catalog.cwd ?? cwd ?? '').trim()
  const runtimeTarget: CommandTarget = { ...(target ?? {}), provider }
  const unboundTarget: CommandTarget = { provider }
  // A conversation without a project has a server-owned workspace cwd that
  // the desktop cannot derive. Its hook therefore asks with cwd=''. Write
  // both the frame's concrete cwd and that unscoped view; the catalog keeps
  // the frame's real runtime_id/cwd metadata, so selection validation remains
  // pinned to the source machine.
  const directories = new Set(
    projectId === null ? [concreteCwd, ''] : [concreteCwd],
  )
  for (const directory of directories) {
    for (const keyTarget of [runtimeTarget, unboundTarget]) {
      const key = pendingKey(agentId, projectId, keyTarget, directory)
      const previous = pendingCatalog.get(key)
      // A slower machine may deliver an older probe after a newer one while
      // no composer is mounted. Keep the same last-write-wins-by-timestamp
      // rule as the store, so the runtime-less view cannot regress to it.
      if (previous !== undefined && stampMicros(previous.fetchedAt) > stampMicros(payload.fetchedAt)) {
        continue
      }
      pendingCatalog.set(key, payload)
    }
  }
}

/**
 * 触发一次 daemon 侧探测。同一键 5 分钟内不重复（除非 `force`）。
 *
 * 失败语义（含旧 server 的 404）：只 `console.debug` 一次，不 toast——
 * 命令目录是渐进增强，缺了它系统照常可用（prd R4.5 / design §8）。
 */
export function requestCommands(
  key: string,
  agentId: string,
  projectId: string | null,
  opts: CommandRequestOptions = {},
): void {
  const now = Date.now()
  const last = lastRequestedAt.get(key)
  if (opts.force !== true && last !== undefined && now - last < COMMAND_REQUEST_THROTTLE_MS) return
  lastRequestedAt.set(key, now)
  realtimeStore.setCommandLoading(key, true, opts.target?.provider ?? 'pi', opts.cwd ?? '')
  armFallback(key)
  const epoch = requestEpoch
  const workspaceId = realtimeStore.getCurrentWorkspaceId()
  // 202 只代表「已经下发 / 广播」，结果仍然只经 ui:commands 回来：
  // loading 保持到帧到达或 15s 超时。
  const api = getApi()
  const pending =
    opts.target === undefined
      ? api.refreshCommands(agentId, projectId)
      : api.refreshCommands(agentId, projectId, opts.target)
  pending
    .catch((err: unknown) => {
      if (!isCurrentRequest(epoch, workspaceId)) return
      clearFallback(key)
      realtimeStore.setCommandLoading(key, false)
      logRefreshFailure(err)
    })
}

/**
 * 首屏读取缓存目录（`GET /commands`）。`null`（从未探测）或 404（旧 server）
 * 时什么都不写：菜单退化成「只有内置命令 + 未能读取」。
 *
 * 服务器把 `fetched_at` 交给 `setCommandCatalog` 去旧，所以这里不需要比较。
 */
export async function loadCommandCatalog(
  key: string,
  agentId: string,
  projectId: string | null,
  target?: CommandTarget,
  cwd?: string,
  opts: CommandCatalogLoadOptions = {},
): Promise<void> {
  const pending = pendingCatalog.get(pendingKey(agentId, projectId, target, cwd ?? ''))
  if (pending !== undefined && matchesTarget(pending, target, cwd)) {
    realtimeStore.setCommandCatalog(key, pending)
  }
  // 帧（或刚取用的待用目录）已经给了这个键一份数据：常态不必再问一次
  // REST；重连时必须重读，否则丢失的 ui:commands 帧永远不会补回来。
  const existing = realtimeStore.getCommandCatalog(key)
  if (
    opts.revalidate !== true &&
    existing !== null &&
    existing.fetchedAt !== '' &&
    matchesTarget(existing, target, cwd)
  ) {
    return
  }
  const epoch = requestEpoch
  const workspaceId = realtimeStore.getCurrentWorkspaceId()
  try {
    const api = getApi()
    const res =
      target === undefined
        ? await api.listCommands(agentId, projectId)
        : await api.listCommands(agentId, projectId, target)
    if (!isCurrentRequest(epoch, workspaceId) || res === null) return
    const catalog: CatalogPayload = {
      commands: res.commands,
      fetchedAt: res.fetched_at,
      runtimeId: res.runtime_id,
      piVersion: res.pi_version ?? '',
      provider: res.provider === 'codex' ? 'codex' : 'pi',
      ...(res.cwd !== undefined ? { cwd: res.cwd } : {}),
    }
    if (!matchesTarget(catalog, target, cwd)) return
    realtimeStore.setCommandCatalog(key, catalog)
  } catch (err: unknown) {
    if (!isCurrentRequest(epoch, workspaceId)) return
    logRefreshFailure(err)
  }
}

function logRefreshFailure(err: unknown): void {
  if (loggedMissingRoute) return
  loggedMissingRoute = true
  console.debug('[nontica] 命令目录不可用，只显示内置命令', err instanceof Error ? err.message : err)
}

/** 切换 workspace 时清掉模块级状态（design §6：节流表与待用目录都不该跨
 *  workspace 存活）。store 的 `commandsByKey` 由 `setCurrentWorkspace` 自己清；
 *  这里负责与它配对的另一半——否则切走再切回，5 分钟内的探测会被旧节流记录
 *  压掉，而且一个在途的 15s 回落定时器会在新 workspace 的 store 里凭空写一条
 *  loading 占位。由 `realtime/ws.ts` 的 `switchWorkspace`（唯一切换入口）调用。 */
export function clearCommandRequests(): void {
  requestEpoch += 1
  for (const timer of fallbackTimers.values()) clearTimeout(timer)
  fallbackTimers.clear()
  lastRequestedAt.clear()
  pendingCatalog.clear()
  reconciledSnapshotByKey.clear()
}

/** 测试专用：`clearCommandRequests` + 日志去重位（模块级、与 workspace 无关）。 */
export function _resetCommandRequestsForTests(): void {
  clearCommandRequests()
  loggedMissingRoute = false
}
