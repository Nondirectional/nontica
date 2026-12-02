// TaskList component tests (11-30-simplify-task-list-ui): single-column
// light list. Each row = StatusDot first, then the truncated prompt summary;
// the dropped columns (status text / agent / created time / #attempt) live
// only in the row title. Filter tabs still work, the selected row carries
// aria-current="true", and the empty state keeps 还没有任务 + 新建任务.
// The store is seeded through the real realtimeStore (applySnapshot), the
// kit components render for real.

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import type { ReactElement } from 'react'
import { TaskList } from './TaskList'
import { realtimeStore } from '../../store/realtime'
import { ApiError } from '../../api/client'
import type { Task } from '../../../../shared/protocol'

const { toastError, toastSuccess, toastWarning, archiveTask, restoreTask, listTasks } = vi.hoisted(() => ({
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
  toastWarning: vi.fn(),
  archiveTask: vi.fn(),
  restoreTask: vi.fn(),
  listTasks: vi.fn(),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({ error: toastError, success: toastSuccess, info: vi.fn(), warning: toastWarning }),
  }
})

vi.mock('../../api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return { ...actual, getApi: () => ({ ...actual.getApi(), listTasks, archiveTask, restoreTask }) }
})

const WID = '11111111-1111-4111-8111-111111111111'

function task(over: Partial<Task> = {}): Task {
  return {
    id: 'task-00000001',
    agent_id: 'a-1',
    workspace_id: WID,
    project_id: 'p-1',
    source: 'api',
    archived: false,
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

function renderList(
  props: Partial<{
    selectedTaskId: string | null
    onSelect: (id: string) => void
    onNewTask: () => void
    selecting: boolean
    onToggleSelecting: () => void
  }> = {},
): void {
  const {
    selectedTaskId = null,
    onSelect = vi.fn(),
    onNewTask = vi.fn(),
    selecting = false,
    onToggleSelecting = vi.fn(),
    ...rest
  } = props
  render(
    <TaskList
      selectedTaskId={selectedTaskId}
      onSelect={onSelect}
      onNewTask={onNewTask}
      selecting={selecting}
      onToggleSelecting={onToggleSelecting}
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

// ---------------------------------------------------------------------------
// Archive & bulk-archive (12-02-archive-bulk)

beforeEach(() => {
  archiveTask.mockReset()
  restoreTask.mockReset()
  listTasks.mockReset()
  toastError.mockReset()
  toastSuccess.mockReset()
  toastWarning.mockReset()
  // The archived tab's REST fetch runs on every mount; default to an empty list.
  listTasks.mockResolvedValue([])
})

function flushArchived(seed: Task[]): void {
  listTasks.mockResolvedValue(seed)
}

describe('TaskList archive tab (12-02-archive-bulk)', () => {
  it('renders REST archived rows after the fetch resolves, then the empty state when none', async () => {
    flushArchived([task({ id: 'task-arch-01', status: 'completed', prompt: '旧任务一' })])
    seedTasks([])
    renderList()
    selectTab('已归档')
    expect(await screen.findByRole('button', { name: /旧任务一/ })).toBeInTheDocument()
    cleanup()
    flushArchived([])
    seedTasks([])
    renderList()
    selectTab('已归档')
    expect(await screen.findByText('没有已归档的任务')).toBeInTheDocument()
  })

  it('shows 正在加载… while the archived fetch is in flight', () => {
    listTasks.mockImplementation(() => new Promise<Task[]>(() => {}))
    seedTasks([])
    renderList()
    selectTab('已归档')
    expect(screen.getByText('正在加载…')).toBeInTheDocument()
  })

  it('fetches with archived=1&limit=200 and toasts fetch errors', async () => {
    flushArchived([])
    seedTasks([])
    renderList()
    selectTab('已归档')
    await screen.findByText('没有已归档的任务')
    expect(listTasks).toHaveBeenCalledWith({ archived: true, limit: 200 })
    cleanup()
    listTasks.mockRejectedValue(new ApiError('boom', 500))
    seedTasks([])
    renderList()
    selectTab('已归档')
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledWith('boom'))
  })
})

describe('TaskList bulk selection (12-02-archive-bulk)', () => {
  it('checkbox is disabled for a non-terminal row on an active tab and enabled on 已归档', async () => {
    seedTasks([task({ id: 'task-run-0001', status: 'running', prompt: '运行中的任务' })])
    renderList({ selecting: true })
    const row = screen.getByRole('button', { name: /运行中的任务/ }).closest('li')!
    expect((within(row).getByRole('checkbox') as HTMLInputElement).disabled).toBe(true)
    cleanup()
    flushArchived([task({ id: 'task-arch-01', status: 'completed', prompt: '旧任务一' })])
    seedTasks([])
    renderList({ selecting: true })
    selectTab('已归档')
    const archivedRow = (await screen.findByRole('button', { name: /旧任务一/ })).closest('li')!
    expect((within(archivedRow).getByRole('checkbox') as HTMLInputElement).disabled).toBe(false)
  })

  it('bulk archive fires one DELETE per selected row and toasts the summary', async () => {
    archiveTask.mockResolvedValue(undefined)
    seedTasks([
      task({ id: 'task-done-01', status: 'completed', prompt: '任务甲' }),
      task({ id: 'task-done-02', status: 'completed', prompt: '任务乙' }),
    ])
    // Stateful harness: onToggleSelecting must actually flip the prop, the
    // way App does, so the bar disappears after a successful run.
    let selecting = true
    const view = render(
      <TaskList
        selectedTaskId={null}
        onSelect={vi.fn()}
        onNewTask={vi.fn()}
        selecting
        onToggleSelecting={() => {
          selecting = !selecting
          view.rerender(
            <TaskList
              selectedTaskId={null}
              onSelect={vi.fn()}
              onNewTask={vi.fn()}
              selecting={selecting}
              onToggleSelecting={() => {
                selecting = !selecting
                view.rerender(
                  <TaskList
                    selectedTaskId={null}
                    onSelect={vi.fn()}
                    onNewTask={vi.fn()}
                    selecting={selecting}
                    onToggleSelecting={() => {}}
                  />,
                )
              }}
            />,
          )
        }}
      />,
    )
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(archiveTask).toHaveBeenCalledTimes(2))
    expect(archiveTask).toHaveBeenCalledWith('task-done-01')
    expect(archiveTask).toHaveBeenCalledWith('task-done-02')
    await vi.waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('已归档 2 条'))
    // Selection mode exits after a successful run.
    await vi.waitFor(() => expect(screen.queryByTestId('bulk-action-bar')).toBeNull())
  })

  it('勾选 1/N 行后归档只请求被勾选的行', async () => {
    archiveTask.mockResolvedValue(undefined)
    seedTasks([
      task({ id: 'task-done-01', status: 'completed', prompt: '任务甲' }),
      task({ id: 'task-done-02', status: 'completed', prompt: '任务乙' }),
      task({ id: 'task-done-03', status: 'completed', prompt: '任务丙' }),
    ])
    renderList({ selecting: true })
    // Tick ONLY the first row's checkbox.
    const firstRow = screen.getByRole('button', { name: /任务甲/ }).closest('li')!
    fireEvent.click(within(firstRow).getByRole('checkbox'))
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(archiveTask).toHaveBeenCalledTimes(1))
    expect(archiveTask).toHaveBeenCalledWith('task-done-01')
    expect(archiveTask).not.toHaveBeenCalledWith('task-done-02')
    expect(archiveTask).not.toHaveBeenCalledWith('task-done-03')
  })

  it('switching tabs exits multi-select: checkboxes disappear and the count resets', async () => {
    seedTasks([
      task({ id: 'task-done-01', status: 'completed', prompt: '任务甲' }),
      task({ id: 'task-done-02', status: 'completed', prompt: '任务乙' }),
    ])
    // Stateful harness: onToggleSelecting must actually flip the prop, the
    // way App does, so exiting the mode really clears the checkboxes.
    let selecting = true
    const harness = (depth = 0): ReactElement => (
      <TaskList
        selectedTaskId={null}
        onSelect={vi.fn()}
        onNewTask={vi.fn()}
        selecting={selecting}
        onToggleSelecting={() => {
          selecting = !selecting
          if (depth < 4) view.rerender(harness(depth + 1))
        }}
      />
    )
    const view = render(harness())
    // Tick one row to enter the "some checked" state.
    const firstRow = screen.getByRole('button', { name: /任务甲/ }).closest('li')!
    fireEvent.click(within(firstRow).getByRole('checkbox'))
    expect(screen.getByTestId('bulk-action-bar')).toBeInTheDocument()
    expect(screen.getByTestId('bulk-action-bar')).toHaveTextContent('已选 1 项')
    // Switching tab leaves multi-select: the bar and checkboxes are gone.
    selectTab('已归档')
    await vi.waitFor(() => expect(screen.queryByTestId('bulk-action-bar')).toBeNull())
    expect(screen.queryAllByRole('checkbox')).toHaveLength(0)
    // Back to 全部: no checkboxes without re-entering select mode — the
    // mode flag was released, not just the selection cleared.
    selectTab('全部')
    expect(
      within(screen.getByRole('list', { name: '任务列表' })).queryAllByRole('checkbox'),
    ).toHaveLength(0)
    // Re-entering select mode starts from an empty selection set.
    selecting = false
    view.rerender(harness(0))
    selecting = true
    view.rerender(harness(0))
    expect(screen.getByTestId('bulk-action-bar')).toBeInTheDocument()
    expect(screen.getByTestId('bulk-action-bar')).toHaveTextContent('已选 0 项')
  })

  it('bulk restore on 已归档 calls restoreTask and reports skips', async () => {
    restoreTask.mockRejectedValueOnce(new ApiError('nope', 404))
    restoreTask.mockResolvedValueOnce({})
    flushArchived([
      task({ id: 'task-arch-01', status: 'completed', prompt: '旧任务一' }),
      task({ id: 'task-arch-02', status: 'failed', prompt: '旧任务二' }),
    ])
    seedTasks([])
    renderList({ selecting: true })
    selectTab('已归档')
    await screen.findByRole('button', { name: /旧任务一/ })
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(restoreTask).toHaveBeenCalledTimes(2))
    await vi.waitFor(() => expect(toastWarning).toHaveBeenCalledWith('恢复 1 条，跳过 1 条'))
  })
})
