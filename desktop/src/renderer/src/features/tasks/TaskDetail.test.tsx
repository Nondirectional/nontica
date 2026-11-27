// TaskDetail component tests: the steer composer (M4). A running task renders
// the kit ChatComposer; Enter submits through getApi().steerTask, shows the
// 已发送 toast and clears the input; Shift+Enter inserts a newline instead;
// non-running tasks render no composer at all. useToast is mocked so the
// toast spies can be asserted; everything else from @non/ui stays real.

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { act, fireEvent, render, screen, cleanup } from '@testing-library/react'
import { ConfirmProvider, ToastProvider, TooltipProvider } from '@non/ui'
import { TaskDetail } from './TaskDetail'
import { realtimeStore } from '../../store/realtime'
import type { Task } from '../../../../shared/protocol'

// Hoisted mocks: vi.mock factories run before imports, so any referenced
// binding must come from vi.hoisted.
const { toastSpies, steerTask } = vi.hoisted(() => ({
  toastSpies: {
    error: vi.fn(),
    success: vi.fn(),
    info: vi.fn(),
    warning: vi.fn(),
  },
  steerTask: vi.fn(() => Promise.resolve()),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => toastSpies,
  }
})

vi.mock('../../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return {
    ...actual,
    getApi: () => ({ steerTask }),
  }
})

function runningTask(): Task {
  return {
    id: 'task-running-0001',
    agent_id: 'a1',
    source: 'api',
    status: 'running',
    priority: 0,
    prompt: '跑一个长任务',
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-27T10:00:00Z',
  }
}

function terminalTask(): Task {
  return { ...runningTask(), id: 'task-done-000002', status: 'completed', completed_at: '2026-11-27T10:05:00Z' }
}

function renderDetail(task: Task | null): void {
  render(
    <ConfirmProvider>
      <ToastProvider>
        <TooltipProvider>
          <TaskDetail task={task} />
        </TooltipProvider>
      </ToastProvider>
    </ConfirmProvider>,
  )
}

function typeIntoComposer(text: string): void {
  fireEvent.change(screen.getByPlaceholderText('补充指示，Enter 发送'), { target: { value: text } })
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  toastSpies.success.mockClear()
  toastSpies.error.mockClear()
  steerTask.mockClear()
})

describe('TaskDetail steer composer', () => {
  it('renders the ChatComposer for a running task', () => {
    renderDetail(runningTask())
    expect(screen.getByPlaceholderText('补充指示，Enter 发送')).toBeInTheDocument()
    expect(screen.getByText('Enter 发送 · Shift+Enter 换行')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '发送' })).toBeInTheDocument()
  })

  it('submits on Enter: calls steerTask, toasts 已发送, clears the input', async () => {
    renderDetail(runningTask())
    typeIntoComposer('继续，把测试跑完')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(steerTask).toHaveBeenCalledTimes(1)
    expect(steerTask).toHaveBeenCalledWith('task-running-0001', '继续，把测试跑完')
    expect(toastSpies.success).toHaveBeenCalledWith('已发送')
    expect(screen.getByPlaceholderText('补充指示，Enter 发送')).toHaveValue('')
  })

  it('trims whitespace before submitting', async () => {
    renderDetail(runningTask())
    typeIntoComposer('  再检查一遍  ')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(steerTask).toHaveBeenCalledWith('task-running-0001', '再检查一遍')
  })

  it('does not submit on Shift+Enter (newline stays in the input)', async () => {
    renderDetail(runningTask())
    typeIntoComposer('第一行')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter', shiftKey: true })
    })
    expect(steerTask).not.toHaveBeenCalled()
    expect(toastSpies.success).not.toHaveBeenCalled()
    expect(screen.getByPlaceholderText('补充指示，Enter 发送')).toHaveValue('第一行')
  })

  it('does not submit when the input is blank', async () => {
    renderDetail(runningTask())
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(steerTask).not.toHaveBeenCalled()
  })

  it('shows 发送中 as the button label while the request is in flight', async () => {
    let resolveSteer: (() => void) | undefined
    steerTask.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveSteer = resolve
        }),
    )
    renderDetail(runningTask())
    typeIntoComposer('慢请求')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(screen.getByRole('button', { name: '发送中' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '发送' })).toBeNull()
    await act(async () => {
      resolveSteer?.()
    })
    expect(screen.getByRole('button', { name: '发送' })).toBeInTheDocument()
  })

  it('does not resubmit while a steer is in flight (kit busy does not block Enter)', async () => {
    // The kit's ChatComposer only swaps the button label when busy; Enter still
    // fires onSubmit. handleSteer's own `sending` guard is what prevents a
    // double submit — lock it in.
    let resolveSteer: (() => void) | undefined
    steerTask.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveSteer = resolve
        }),
    )
    renderDetail(runningTask())
    typeIntoComposer('第一条')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(steerTask).toHaveBeenCalledTimes(1)

    typeIntoComposer('第二条')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(steerTask).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveSteer?.()
    })
    // In-flight request settled → the next Enter goes through again.
    typeIntoComposer('第三条')
    await act(async () => {
      fireEvent.keyDown(screen.getByPlaceholderText('补充指示，Enter 发送'), { key: 'Enter' })
    })
    expect(steerTask).toHaveBeenCalledTimes(2)
  })

  it('renders no composer for a terminal task', () => {
    renderDetail(terminalTask())
    expect(screen.queryByPlaceholderText('补充指示，Enter 发送')).toBeNull()
    expect(screen.queryByText('Enter 发送 · Shift+Enter 换行')).toBeNull()
  })

  it('renders the empty state for a null task', () => {
    renderDetail(null)
    expect(screen.getByText('选择一个任务查看详情')).toBeInTheDocument()
  })
})
