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

import type { CommandInfo } from '../../../../shared/protocol'
import { getApi } from '../../api/client'
import { realtimeStore } from '../../store/realtime'

/** 同一个键 5 分钟内不重复探测（prd D6）；「刷新命令」按钮用 force 绕过。 */
export const COMMAND_REQUEST_THROTTLE_MS = 5 * 60_000

/** 探测在下发后 15s 内没有帧回来就放弃等待（旧 daemon / runtime 离线，prd AC7）。
 *  store 里保留旧目录，菜单回到「上次读取 n 分钟前」。 */
export const COMMAND_LOADING_FALLBACK_MS = 15_000

type CatalogPayload = { commands: CommandInfo[]; fetchedAt: string; runtimeId: string; piVersion: string }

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
/** 旧 server（无 /commands 路由）只提示一次，免得每次挂载都刷屏。 */
let loggedMissingRoute = false

function agentProjectKey(agentId: string, projectId: string | null): string {
  return `${agentId}:${projectId ?? ''}`
}

function clearFallback(key: string): void {
  const timer = fallbackTimers.get(key)
  if (timer === undefined) return
  clearTimeout(timer)
  fallbackTimers.delete(key)
}

function armFallback(key: string): void {
  clearFallback(key)
  fallbackTimers.set(
    key,
    setTimeout(() => {
      fallbackTimers.delete(key)
      realtimeStore.setCommandLoading(key, false)
    }, COMMAND_LOADING_FALLBACK_MS),
  )
}

/** 记录一次「探测结果到达」（帧或 REST）。清掉回落定时器——`setCommandCatalog`
 *  已经写入了 `loading: false`，这里只负责别再被 15s 超时覆盖成一次多余的通知。 */
export function markCommandArrived(key: string): void {
  clearFallback(key)
}

/** 把一份目录记进「帧先于列表」的待用表（由 realtime/ws.ts 的 `ui:commands`
 *  分支调用）。收到真正的帧就说明探测完成，同键的回落定时器一并清掉。 */
export function rememberPendingCatalog(
  agentId: string,
  projectId: string | null,
  catalog: CatalogPayload,
): void {
  pendingCatalog.set(agentProjectKey(agentId, projectId), catalog)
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
  opts: { force?: boolean } = {},
): void {
  const now = Date.now()
  const last = lastRequestedAt.get(key)
  if (opts.force !== true && last !== undefined && now - last < COMMAND_REQUEST_THROTTLE_MS) return
  lastRequestedAt.set(key, now)
  realtimeStore.setCommandLoading(key, true)
  armFallback(key)
  // 202 只代表「已经下发 / 广播」，结果仍然只经 ui:commands 回来：
  // loading 保持到帧到达或 15s 超时。
  getApi()
    .refreshCommands(agentId, projectId)
    .catch((err: unknown) => {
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
export async function loadCommandCatalog(key: string, agentId: string, projectId: string | null): Promise<void> {
  const pending = pendingCatalog.get(agentProjectKey(agentId, projectId))
  if (pending !== undefined) realtimeStore.setCommandCatalog(key, pending)
  // 帧（或刚取用的待用目录）已经给了这个键一份数据：不必再问一次 REST。
  const existing = realtimeStore.getCommandCatalog(key)
  if (existing !== null && existing.fetchedAt !== '') return
  try {
    const res = await getApi().listCommands(agentId, projectId)
    if (res === null) return
    realtimeStore.setCommandCatalog(key, {
      commands: res.commands,
      fetchedAt: res.fetched_at,
      runtimeId: res.runtime_id,
      piVersion: res.pi_version ?? '',
    })
  } catch (err: unknown) {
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
  for (const timer of fallbackTimers.values()) clearTimeout(timer)
  fallbackTimers.clear()
  lastRequestedAt.clear()
  pendingCatalog.clear()
}

/** 测试专用：`clearCommandRequests` + 日志去重位（模块级、与 workspace 无关）。 */
export function _resetCommandRequestsForTests(): void {
  clearCommandRequests()
  loggedMissingRoute = false
}
