// TaskList component tests (11-30-simplify-task-list-ui): single-column
// light list. Each row = StatusDot first, then the truncated prompt summary;
// the dropped columns (status text / agent / created time / #attempt) live
// only in the row title. Filter tabs still work, the selected row carries
// aria-current="true", and the empty state keeps 还没有任务 + 新建任务.
// The store is seeded through the real realtimeStore (applySnapshot), the
// kit components render for real.

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { TaskList } from './TaskList'
import { realtimeStore } from '../../store/realtime'
import type { Task } from '../../../../shared/protocol'

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return { ...actual, useToast: () => ({ error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() }) }
})

const WID = '11111111-1111-4111-8111-111111111111'

function task(over: Partial<Task> = {}): Task {
  return {
    id: 'task-00000001',
    agent_id: 'a-1',
    workspace_id: WID,
    project_id: 'p-1',
    source: 'api',
    status: 'running',
    priority: 0,
    prompt: '修复登录页的报错',
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-27T10:00:00Z',
    ...over,
  }
}

// Radix Tabs activate on mousedown (not click), so jsdom tests must press the
// trigger the way a real pointer would.
function selectTab(name: string): void {
  const tab = screen.getByRole('tab', { name })
  fireEvent.mouseDown(tab, { button: 0, ctrlKey: false })
  fireEvent.click(tab)
}

function renderList(props: Partial<{ selectedTaskId: string | null; onSelect: (id: string) => void; onNewTask: () => void }> = {}): void {
  const { selectedTaskId = null, onSelect = vi.fn(), onNewTask = vi.fn(), ...rest } = props
  render(
    <TaskList
      selectedTaskId={selectedTaskId}
      onSelect={onSelect}
      onNewTask={onNewTask}
      {...(rest as object)}
    />,
  )
}

function seedTasks(tasks: Task[]): void {
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  realtimeStore.applySnapshot({ workspace_id: WID, tasks, runtimes: [], agents: [] })
}

beforeEach(() => {
  cleanup()
})

describe('TaskList light rows (11-30-simplify-task-list-ui)', () => {
  it('renders one row per task: StatusDot before the prompt summary, no status text / agent / time in the row', () => {
    seedTasks([
      task({ id: 'task-running-1', prompt: '修复登录页的报错' }),
      task({ id: 'task-done-0002', status: 'completed', prompt: '补齐单元测试' }),
    ])
    renderList()
    const list = screen.getByRole('list', { name: '任务列表' })
    const rows = within(list).getAllByRole('button')
    expect(rows).toHaveLength(2)

    const first = rows[0]!
    // AC2: StatusDot before the summary (DOM order). The visible dot is the
    // aria-hidden span, the semantic label the sr-only one right after it.
    const dot = first.querySelector('span[aria-hidden="true"]')
    const srLabel = first.querySelector('span.sr-only')
    expect(dot).not.toBeNull()
    expect(srLabel!.textContent).toBe('运行中')
    expect(first.children[0]).toBe(dot)
    expect(first.children[1]).toBe(srLabel)
    expect(within(first).getByText('修复登录页的报错')).toBeInTheDocument()
    // AC3: no visible status text / agent name / relative time / #attempt badge.
    // 状态文案只允许出现在 StatusDot 的 sr-only 语义标签里（R7）。
    expect(within(first).queryByText('运行中')).toHaveClass('sr-only')
    expect(within(first).queryByText(/Nino/)).toBeNull()
    expect(within(first).queryByText(/分钟前|小时前|刚刚/)).toBeNull()
    expect(within(first).queryByText(/^#\d+$/)).toBeNull()
  })

  it('keeps the dropped info in the row title (status / agent / #attempt / absolute time)', () => {
    seedTasks([
      task({ id: 'task-retry-03', status: 'failed', agent_id: 'agent-x1', prompt: '重试任务', attempt: 3 }),
    ])
    renderList()
    const row = screen.getByRole('button', { name: /重试任务/ })
    expect(row).toHaveAttribute('title')
    const title = row.getAttribute('title')!
    expect(title).toContain('失败')
    expect(title).toContain('agent-x1')
    expect(title).toContain('#3')
    expect(title).toMatch(/2026-11-27/)
  })

  it('filters tasks when switching tabs (失败 shows only failed tasks)', () => {
    seedTasks([
      task({ id: 'task-run-0001', status: 'running', prompt: '运行中的任务' }),
      task({ id: 'task-fail-02', status: 'failed', prompt: '失败的任务' }),
      task({ id: 'task-done-03', status: 'completed', prompt: '完成的任务' }),
    ])
    renderList()
    expect(screen.getByRole('button', { name: /运行中的任务/ })).toBeInTheDocument()
    selectTab('失败')
    expect(screen.getByRole('button', { name: /失败的任务/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /运行中的任务/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /完成的任务/ })).toBeNull()
  })

  it('marks the selected row with aria-current and calls onSelect on click', () => {
    seedTasks([
      task({ id: 'task-run-0001', prompt: '任务甲' }),
      task({ id: 'task-done-02', status: 'completed', prompt: '任务乙' }),
    ])
    const onSelect = vi.fn()
    renderList({ selectedTaskId: 'task-done-02', onSelect })
    const selected = screen.getByRole('button', { name: /任务乙/ })
    expect(selected).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('button', { name: /任务甲/ })).not.toHaveAttribute('aria-current')

    fireEvent.click(screen.getByRole('button', { name: /任务甲/ }))
    expect(onSelect).toHaveBeenCalledWith('task-run-0001')
  })

  it('hides conversation turns from the list', () => {
    seedTasks([
      task({ id: 'task-plain-001', prompt: '普通任务' }),
      task({ id: 'task-turn-002', prompt: '对话轮次', conversation_id: 'conv-1' }),
    ])
    renderList()
    expect(screen.getByRole('button', { name: /普通任务/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /对话轮次/ })).toBeNull()
  })

  it('renders the empty state when no task matches the filter', () => {
    seedTasks([task({ id: 'task-run-0001', status: 'running', prompt: '运行中的任务' })])
    const onNewTask = vi.fn()
    renderList({ onNewTask })
    selectTab('已取消')
    expect(screen.getByText('还没有任务')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /新建任务/ }))
    expect(onNewTask).toHaveBeenCalledTimes(1)
  })

  it('renders the empty state when there are no tasks at all', () => {
    seedTasks([])
    const onNewTask = vi.fn()
    renderList({ onNewTask })
    expect(screen.getByText('还没有任务')).toBeInTheDocument()
    expect(screen.getByText('创建一个任务，交给 agent 执行')).toBeInTheDocument()
    expect(screen.queryByRole('list', { name: '任务列表' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /新建任务/ }))
    expect(onNewTask).toHaveBeenCalledTimes(1)
  })
})
