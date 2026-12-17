import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { ExecutionSession } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import { realtimeStore, conversationUsageKey, issueUsageKey } from '../../store/realtime'
import { useExecutionSession } from './useExecutionSession'
import { ExecutionSessionStatus } from './ExecutionSessionStatus'

const session: ExecutionSession = { agent_id: 'a', generation: 3, provider: 'codex', state: 'lost' }

afterEach(() => {
  cleanup()
  realtimeStore.reset()
  vi.restoreAllMocks()
})

it('drops older reads, handles absent Issue sessions and reloads on reconnect', async () => {
  realtimeStore.setCurrentWorkspace('w')
  let finish!: (value: ExecutionSession) => void
  const read = vi.spyOn(getApi(), 'getIssueSession')
    .mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    .mockRejectedValueOnce(new ApiError('no session', 404))
    .mockResolvedValue({ ...session, agent_id: 'next' })
  const { result, rerender } = renderHook(
    (agentId: string) => useExecutionSession({ kind: 'issue', issueId: 'i', agentId }),
    { initialProps: 'a' },
  )
  rerender('next')
  await waitFor(() => expect(result.current.loading).toBe(false))
  await act(async () => finish(session))
  expect(result.current.session).toBeNull()
  expect(result.current.error).toBeNull()
  act(() => realtimeStore.applySnapshot({ workspace_id: 'w', tasks: [], agents: [], runtimes: [] }))
  await waitFor(() => expect(result.current.session?.agent_id).toBe('next'))
  expect(read).toHaveBeenCalledTimes(3)
})

it('refreshes unbound availability on a catalog clear and rechecks the generation after a conflict', async () => {
  const read = vi.spyOn(getApi(), 'getConversationSession').mockResolvedValue(session)
  const conflict = new ApiError('stale session', 409)
  const restart = vi.spyOn(getApi(), 'restartConversationSession').mockRejectedValue(conflict)
  const { result } = renderHook(() => useExecutionSession({ kind: 'conversation', conversationId: 'c' }))
  await waitFor(() => expect(result.current.session).toEqual(session))
  const rt = { id: 'cx', daemon_id: 'd', provider: 'codex', status: 'online', max_concurrent_tasks: 1, created_at: '' }
  act(() => realtimeStore.upsertRuntime(rt))
  await waitFor(() => expect(read).toHaveBeenCalledTimes(2))
  act(() => realtimeStore.upsertRuntime({ ...rt, last_seen_at: '2026-12-17' }))
  expect(read).toHaveBeenCalledTimes(2)
  act(() => realtimeStore.upsertRuntime({ ...rt, models: [], blocked_reason: 'models_unavailable' }))
  await waitFor(() => expect(read).toHaveBeenCalledTimes(3))
  read.mockResolvedValue({ ...session, generation: 4, state: 'fresh' })
  await act(async () => { await expect(result.current.restart()).rejects.toBe(conflict) })
  expect(restart).toHaveBeenCalledWith('c', 3)
  await waitFor(() => expect(result.current.session?.generation).toBe(4))
})

it('requires a fresh confirmation if another client restarts, and blocks confirmation while busy', () => {
  const onRestart = vi.fn()
  const props = { session, runtimes: [], onRestart }
  const { rerender } = render(<ExecutionSessionStatus {...props} />)
  fireEvent.click(screen.getByText('重新开始会话'))
  rerender(<ExecutionSessionStatus {...props} busy />)
  fireEvent.click(screen.getByText('确认重开'))
  expect(onRestart).not.toHaveBeenCalled()
  rerender(<ExecutionSessionStatus {...props} session={{ ...session, generation: 4 }} />)
  expect(screen.queryByText('确认重开')).toBeNull()
  fireEvent.click(screen.getByText('重新开始会话'))
  fireEvent.click(screen.getByText('确认重开'))
  expect(onRestart).toHaveBeenCalledTimes(1)
})

it('orders local and remote context resets against stale REST samples and new frames', async () => {
  realtimeStore.setCurrentWorkspace('w')
  const before = { tokens: 7200, context_window: 8000, sampled_at: '2026-01-01T00:00:00.123100Z' }
  const reset = { tokens: null, context_window: null, sampled_at: '2026-01-01T00:00:00.123400Z' }
  const current = { ...before, tokens: 50, sampled_at: '2026-01-01T00:00:00.123900Z' }
  const key = conversationUsageKey('c')
  realtimeStore.upsertContextUsage(key, before)
  realtimeStore.setIssueContextUsage('i', [{ agent_id: 'a', ...before }, { agent_id: 'b', ...before }])
  vi.spyOn(getApi(), 'getConversationSession').mockResolvedValue(session)
  vi.spyOn(getApi(), 'restartConversationSession').mockResolvedValue({
    ...session, generation: 4, state: 'fresh', context_reset_at: reset.sampled_at,
  })
  const { result } = renderHook(() => useExecutionSession({ kind: 'conversation', conversationId: 'c' }))
  await waitFor(() => expect(result.current.session).toEqual(session))
  await act(async () => { await result.current.restart() })
  expect(realtimeStore.getContextUsage(key)).toEqual(reset)
  realtimeStore.upsertContextUsageFrame({ ...reset, issue_id: 'i', agent_id: 'a', task_id: '', workspace_id: 'w' })
  realtimeStore.setIssueContextUsage('i', [{ agent_id: 'a', ...before }])
  expect(realtimeStore.getContextUsage(issueUsageKey('i', 'a'))).toEqual(reset)
  expect(realtimeStore.getContextUsage(issueUsageKey('i', 'b'))).toEqual(before)
  realtimeStore.upsertContextUsage(key, current)
  realtimeStore.upsertContextUsage(key, reset)
  expect(realtimeStore.getContextUsage(key)).toEqual(current)
})
