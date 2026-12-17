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
  clearCommandRequests,
  loadCommandCatalog,
  markCommandArrived,
  rememberPendingCatalog,
  requestCommands,
} from './command-requests'
import { commandCatalogKey, conversationUsageKey, realtimeStore } from '../../store/realtime'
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
const WID_B = '22222222-2222-4222-8222-222222222222'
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

describe('provider / runtime / cwd isolation', () => {
  const codexTarget = {
    provider: 'codex' as const,
    runtime_id: 'rt1',
    conversation_id: 'c1',
  }
  const codexCommand: CommandInfo = {
    name: 'review',
    description: '审查',
    source: 'skill',
    path: '/home/u/.codex/skills/review/SKILL.md',
    scope: 'user',
    origin: 'codex',
  }

  it('sends the provider/runtime/history target and throttles each cwd separately', () => {
    const repoKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    const otherKey = commandCatalogKey(KEY, 'codex', 'rt1', '/other')
    requestCommands(repoKey, 'a1', 'p1', { target: codexTarget, cwd: '/repo' })
    requestCommands(repoKey, 'a1', 'p1', { target: codexTarget, cwd: '/repo' })
    expect(api.refreshCommands).toHaveBeenCalledTimes(1)
    expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', codexTarget)
    expect(realtimeStore.getCommandCatalog(repoKey)).toMatchObject({
      loading: true,
      provider: 'codex',
      cwd: '/repo',
    })

    requestCommands(otherKey, 'a1', 'p1', { target: codexTarget, cwd: '/other' })
    expect(api.refreshCommands).toHaveBeenCalledTimes(2)
  })

  it('loads persisted Codex catalogs only for the matching provider/runtime/cwd', async () => {
    const repoKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    api.listCommands.mockResolvedValue({
      provider: 'codex',
      commands: [codexCommand],
      fetched_at: '2026-12-18T10:00:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd: '/repo',
    })
    await loadCommandCatalog(repoKey, 'a1', 'p1', codexTarget, '/repo')
    expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1', codexTarget)
    expect(realtimeStore.getCommandCatalog(repoKey)).toMatchObject({
      provider: 'codex',
      cwd: '/repo',
      runtimeId: 'rt1',
    })

    const otherKey = commandCatalogKey(KEY, 'codex', 'rt1', '/other')
    await loadCommandCatalog(otherKey, 'a1', 'p1', codexTarget, '/other')
    expect(realtimeStore.getCommandCatalog(otherKey)).toBeNull()
  })

  it('keeps pending catalogs scoped by cwd', async () => {
    const repoKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    const otherKey = commandCatalogKey(KEY, 'codex', 'rt1', '/other')
    rememberPendingCatalog(
      'a1',
      'p1',
      {
        commands: [codexCommand],
        fetchedAt: '2026-12-18T10:00:00Z',
        runtimeId: 'rt1',
        piVersion: '',
        provider: 'codex',
        cwd: '/repo',
      },
      { provider: 'codex', runtime_id: 'rt1' },
    )
    await loadCommandCatalog(repoKey, 'a1', 'p1', codexTarget, '/repo')
    expect(realtimeStore.getCommandCatalog(repoKey)?.commands).toHaveLength(1)
    expect(api.listCommands).not.toHaveBeenCalled()

    await loadCommandCatalog(otherKey, 'a1', 'p1', codexTarget, '/other')
    expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1', codexTarget)
    expect(realtimeStore.getCommandCatalog(otherKey)).toBeNull()
  })

  it('mirrors pending catalogs into the runtime-less view without relaxing provider or cwd', async () => {
    const unboundKey = commandCatalogKey(KEY, 'codex', '', '/repo')
    const otherKey = commandCatalogKey(KEY, 'codex', '', '/other')
    rememberPendingCatalog(
      'a1',
      'p1',
      {
        commands: [codexCommand],
        fetchedAt: '2026-12-18T10:00:00Z',
        runtimeId: 'rt1',
        piVersion: '',
        provider: 'codex',
        cwd: '/repo',
      },
      { provider: 'codex', runtime_id: 'rt1' },
      '/repo',
    )

    await loadCommandCatalog(unboundKey, 'a1', 'p1', { provider: 'codex' }, '/repo')
    expect(realtimeStore.getCommandCatalog(unboundKey)).toMatchObject({
      provider: 'codex',
      runtimeId: 'rt1',
      cwd: '/repo',
    })
    expect(api.listCommands).not.toHaveBeenCalled()

    await loadCommandCatalog(otherKey, 'a1', 'p1', { provider: 'codex' }, '/other')
    expect(realtimeStore.getCommandCatalog(otherKey)).toBeNull()
    expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1', { provider: 'codex' })
  })

  it('does not let a late older frame overwrite a newer pending runtime-less catalog', async () => {
    const unboundKey = commandCatalogKey(KEY, 'codex', '', '/repo')
    rememberPendingCatalog(
      'a1',
      'p1',
      {
        commands: [codexCommand],
        fetchedAt: '2026-12-18T10:05:00.000500Z',
        runtimeId: 'rt-new',
        piVersion: '',
        provider: 'codex',
        cwd: '/repo',
      },
      { provider: 'codex', runtime_id: 'rt-new' },
      '/repo',
    )
    rememberPendingCatalog(
      'a1',
      'p1',
      {
        commands: [],
        fetchedAt: '2026-12-18T10:04:59.999999Z',
        runtimeId: 'rt-old',
        piVersion: '',
        provider: 'codex',
        cwd: '/repo',
      },
      { provider: 'codex', runtime_id: 'rt-old' },
      '/repo',
    )

    await loadCommandCatalog(unboundKey, 'a1', 'p1', { provider: 'codex' }, '/repo')
    expect(realtimeStore.getCommandCatalog(unboundKey)).toMatchObject({
      runtimeId: 'rt-new',
      fetchedAt: '2026-12-18T10:05:00.000500Z',
    })
    expect(api.listCommands).not.toHaveBeenCalled()
  })

  it('lets an unbound Pi project hook consume a pending catalog', async () => {
    const unboundKey = commandCatalogKey(KEY, 'pi', '', '/repo')
    rememberPendingCatalog(
      'a1',
      'p1',
      {
        commands: [review],
        fetchedAt: '2026-12-18T10:00:00Z',
        runtimeId: 'rt-pi',
        piVersion: 'pi 1.2.3',
        provider: 'pi',
        cwd: '/repo',
      },
      { provider: 'pi', runtime_id: 'rt-pi' },
      '/repo',
    )

    await loadCommandCatalog(unboundKey, 'a1', 'p1', { provider: 'pi' }, '/repo')
    expect(realtimeStore.getCommandCatalog(unboundKey)).toMatchObject({
      provider: 'pi',
      runtimeId: 'rt-pi',
      cwd: '/repo',
    })
    expect(api.listCommands).not.toHaveBeenCalled()
  })

  it('lets a project-less unbound Codex hook consume a pending catalog via the empty-cwd view', async () => {
    const projectlessKey = commandCatalogKey(KEY, 'codex', '', '')
    rememberPendingCatalog(
      'a1',
      null,
      {
        commands: [codexCommand],
        fetchedAt: '2026-12-18T10:00:00Z',
        runtimeId: 'rt1',
        piVersion: '',
        provider: 'codex',
        cwd: '/workspace-root/c1',
      },
      { provider: 'codex', runtime_id: 'rt1' },
      '/workspace-root/c1',
    )

    await loadCommandCatalog(projectlessKey, 'a1', null, { provider: 'codex' }, '')
    expect(realtimeStore.getCommandCatalog(projectlessKey)).toMatchObject({
      provider: 'codex',
      runtimeId: 'rt1',
      cwd: '/workspace-root/c1',
    })
    expect(api.listCommands).not.toHaveBeenCalled()
  })

  it('lets a project-less hook consume a pending catalog without aliasing a project cwd', async () => {
    const projectlessKey = commandCatalogKey(KEY, 'codex', 'rt1', '')
    const projectKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    rememberPendingCatalog(
      'a1',
      null,
      {
        commands: [codexCommand],
        fetchedAt: '2026-12-18T10:00:00Z',
        runtimeId: 'rt1',
        piVersion: '',
        provider: 'codex',
        cwd: '/workspace-root/c1',
      },
      { provider: 'codex', runtime_id: 'rt1' },
      '/workspace-root/c1',
    )

    await loadCommandCatalog(projectlessKey, 'a1', null, codexTarget, '')
    expect(realtimeStore.getCommandCatalog(projectlessKey)?.cwd).toBe('/workspace-root/c1')
    expect(realtimeStore.getCommandCatalog(projectKey)).toBeNull()
  })

  it('revalidates a matching cached catalog only when reconnect asks for it', async () => {
    const repoKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    realtimeStore.setCommandCatalog(repoKey, {
      provider: 'codex',
      commands: [codexCommand],
      fetchedAt: '2026-12-18T10:00:00Z',
      runtimeId: 'rt1',
      piVersion: '',
      cwd: '/repo',
    })
    await loadCommandCatalog(repoKey, 'a1', 'p1', codexTarget, '/repo')
    expect(api.listCommands).not.toHaveBeenCalled()

    api.listCommands.mockResolvedValue({
      provider: 'codex',
      commands: [codexCommand],
      fetched_at: '2026-12-18T10:05:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd: '/repo',
    })
    await loadCommandCatalog(repoKey, 'a1', 'p1', codexTarget, '/repo', { revalidate: true })
    expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1', codexTarget)
    expect(realtimeStore.getCommandCatalog(repoKey)?.fetchedAt).toBe('2026-12-18T10:05:00Z')
  })

  it('drops a late response after a workspace switch', async () => {
    let resolveList!: (value: Awaited<ReturnType<typeof api.listCommands>>) => void
    api.listCommands.mockReturnValue(
      new Promise((resolve) => {
        resolveList = resolve
      }),
    )
    const repoKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    const loading = loadCommandCatalog(repoKey, 'a1', 'p1', codexTarget, '/repo')
    realtimeStore.setCurrentWorkspace(WID_B)
    resolveList({
      provider: 'codex',
      commands: [codexCommand],
      fetched_at: '2026-12-18T10:00:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd: '/repo',
    })
    await loading
    expect(realtimeStore.getCommandCatalog(repoKey)).toBeNull()
  })

  it('does not write stale loading state after requests are cleared', async () => {
    let rejectRefresh!: (reason?: unknown) => void
    api.refreshCommands.mockReturnValue(
      new Promise((_, reject) => {
        rejectRefresh = reject
      }),
    )
    const repoKey = commandCatalogKey(KEY, 'codex', 'rt1', '/repo')
    requestCommands(repoKey, 'a1', 'p1', { target: codexTarget, cwd: '/repo' })
    clearCommandRequests()
    const loadingSpy = vi.spyOn(realtimeStore, 'setCommandLoading')
    rejectRefresh(new Error('late failure'))
    await Promise.resolve()
    await Promise.resolve()
    expect(loadingSpy).not.toHaveBeenCalled()
  })
})
