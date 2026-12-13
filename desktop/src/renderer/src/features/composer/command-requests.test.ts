// 命令目录请求侧的测试（12-13-composer-slash-commands）：5 分钟节流、force
// 绕过、15s 回落、失败只 debug 不 toast、帧到达清定时器。
//
// 这里断言的是**不属于服务端数据**的那部分状态（节流表 / 定时器 / 待用目录），
// 它们住在模块级而不是 store 里；写入 store 的那一半由 store / ws 的测试覆盖。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  COMMAND_LOADING_FALLBACK_MS,
  COMMAND_REQUEST_THROTTLE_MS,
  _resetCommandRequestsForTests,
  loadCommandCatalog,
  markCommandArrived,
  rememberPendingCatalog,
  requestCommands,
} from './command-requests'
import { conversationUsageKey, realtimeStore } from '../../store/realtime'
import type { CommandInfo } from '../../../../shared/protocol'

const { api } = vi.hoisted(() => ({
  api: {
    refreshCommands: vi.fn(),
    listCommands: vi.fn(),
  },
}))

vi.mock('../../api/client', () => ({
  ApiError: class ApiError extends Error {
    constructor(
      message: string,
      readonly status: number,
    ) {
      super(message)
      this.name = 'ApiError'
    }
  },
  getApi: () => api,
}))

const WID = '11111111-1111-4111-8111-111111111111'
const KEY = conversationUsageKey('c1')

const review: CommandInfo = {
  name: 'review',
  description: '审查',
  source: 'prompt',
  path: '/p/review.md',
  scope: 'user',
  origin: 'top-level',
}

beforeEach(() => {
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  _resetCommandRequestsForTests()
  api.refreshCommands.mockReset()
  api.refreshCommands.mockResolvedValue({ request_id: 'r1', dispatched: 1 })
  api.listCommands.mockReset()
  api.listCommands.mockResolvedValue(null)
  vi.spyOn(console, 'debug').mockImplementation(() => {})
})

afterEach(() => {
  _resetCommandRequestsForTests()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('requestCommands', () => {
  it('throttles the same key for 5 minutes and lets force bypass it', () => {
    vi.useFakeTimers()
    requestCommands(KEY, 'a1', 'p1')
    requestCommands(KEY, 'a1', 'p1')
    expect(api.refreshCommands).toHaveBeenCalledTimes(1)

    // 过了 5 分钟节流窗口才允许再发一次。
    vi.advanceTimersByTime(COMMAND_REQUEST_THROTTLE_MS)
    requestCommands(KEY, 'a1', 'p1')
    expect(api.refreshCommands).toHaveBeenCalledTimes(2)

    // 「刷新命令」按钮绕过节流。
    requestCommands(KEY, 'a1', 'p1', { force: true })
    expect(api.refreshCommands).toHaveBeenCalledTimes(3)
    expect(api.refreshCommands).toHaveBeenLastCalledWith('a1', 'p1')
  })

  it('flips loading on immediately and drops it after the 15s fallback', () => {
    vi.useFakeTimers()
    requestCommands(KEY, 'a1', 'p1')
    expect(realtimeStore.getCommandCatalog(KEY)?.loading).toBe(true)
    vi.advanceTimersByTime(COMMAND_LOADING_FALLBACK_MS - 1)
    expect(realtimeStore.getCommandCatalog(KEY)?.loading).toBe(true)
    vi.advanceTimersByTime(1)
    // 旧 daemon / runtime 离线：没有帧，15s 后放弃等待（AC7）。缓存被保留。
    expect(realtimeStore.getCommandCatalog(KEY)?.loading).toBe(false)
  })

  it('clears loading without a toast when the route is missing (old server)', async () => {
    vi.useFakeTimers()
    api.refreshCommands.mockRejectedValue(Object.assign(new Error('HTTP 404'), { status: 404 }))
    requestCommands(KEY, 'a1', 'p1')
    await vi.waitFor(() => {
      expect(realtimeStore.getCommandCatalog(KEY)?.loading).toBe(false)
    })
    // 只 console.debug，且整场只打一次（同一进程里刷屏没有意义）。
    requestCommands(conversationUsageKey('c2'), 'a1', 'p1')
    await vi.waitFor(() => {
      expect(realtimeStore.getCommandCatalog(conversationUsageKey('c2'))?.loading).toBe(false)
    })
    expect(console.debug).toHaveBeenCalledTimes(1)
  })

  it('markCommandArrived clears the fallback so it never fires', () => {
    vi.useFakeTimers()
    requestCommands(KEY, 'a1', 'p1')
    const spy = vi.spyOn(realtimeStore, 'setCommandLoading')
    markCommandArrived(KEY)
    vi.advanceTimersByTime(COMMAND_LOADING_FALLBACK_MS * 2)
    expect(spy).not.toHaveBeenCalled()
  })
})

describe('loadCommandCatalog', () => {
  it('seeds the store from the cached REST snapshot', async () => {
    api.listCommands.mockResolvedValue({
      commands: [review],
      fetched_at: '2026-12-13T10:00:00Z',
      runtime_id: 'rt1',
      pi_version: 'pi 1.2.3',
      cwd: '/repo',
    })
    await loadCommandCatalog(KEY, 'a1', 'p1')
    expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1')
    expect(realtimeStore.getCommandCatalog(KEY)).toMatchObject({
      fetchedAt: '2026-12-13T10:00:00Z',
      runtimeId: 'rt1',
      piVersion: 'pi 1.2.3',
    })
  })

  it('writes nothing when the server answers null (never probed) and does not toast', async () => {
    await loadCommandCatalog(KEY, 'a1', 'p1')
    expect(realtimeStore.getCommandCatalog(KEY)).toBeNull()
    expect(console.debug).not.toHaveBeenCalled()
  })

  it('writes nothing on a 404 (old server) but logs one debug line', async () => {
    api.listCommands.mockRejectedValue(Object.assign(new Error('HTTP 404'), { status: 404 }))
    await loadCommandCatalog(KEY, 'a1', 'p1')
    expect(realtimeStore.getCommandCatalog(KEY)).toBeNull()
    expect(console.debug).toHaveBeenCalledTimes(1)
  })

  it('uses the pending catalog when the frame beat the row list', async () => {
    // 帧先到（store 里还没有这个键），ws 侧把它记进待用表。
    rememberPendingCatalog('a1', 'p1', {
      commands: [review],
      fetchedAt: '2026-12-13T10:00:00Z',
      runtimeId: 'rt1',
      piVersion: '',
    })
    await loadCommandCatalog(KEY, 'a1', 'p1')
    expect(realtimeStore.getCommandCatalog(KEY)?.commands.map((c) => c.name)).toEqual(['review'])
    // 已经有目录了：不再多问一次 REST。
    expect(api.listCommands).not.toHaveBeenCalled()
  })
})
