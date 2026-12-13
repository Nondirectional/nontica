// IssuesPage tests: master-detail wiring — filter tabs, status badge, the
// latest-run status column, selection → detail, and the empty state.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider, TooltipProvider } from '@non/ui'
import { IssuesPage, latestRunOf } from './IssuesPage'
import { ApiError } from '../../api/client'
import { realtimeStore } from '../../store/realtime'
import type { Issue, Task } from '../../../../shared/protocol'

const { api, toast } = vi.hoisted(() => ({
  api: {
    getIssue: vi.fn(),
    createIssueRun: vi.fn(),
    updateIssue: vi.fn(),
    createIssue: vi.fn(),
    // 斜杠命令（12-13）：detail 内的 composer 会读缓存并发起探测。
    listCommands: vi.fn().mockResolvedValue(null),
    refreshCommands: vi.fn().mockResolvedValue({ request_id: 'r', dispatched: 0 }),
  },
  // Stable object: a fresh object per render would rebuild every useCallback
  // that depends on toast and loop the effects.
  toast: { error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() },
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

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => toast,
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

function issue(id: string, title: string, status: Issue['status'], updatedAt: string, autoRun = false): Issue {
  return {
    id,
    workspace_id: WID,
    project_id: 'p1',
    title,
    description: '',
    status,
    cwd: '/repo',
    auto_run: autoRun,
    created_at: updatedAt,
    updated_at: updatedAt,
  }
}

function run(id: string, issueId: string, status: Task['status'], createdAt: string): Task {
  return {
    id,
    issue_id: issueId,
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status,
    priority: 0,
    prompt: 'p',
    cwd: '/repo',
    attempt: 1,
    max_attempts: 3,
    created_at: createdAt,
  }
}

// Radix Tabs activate on mousedown (not click), so jsdom tests must press the
// trigger the way a real pointer would.
function selectTab(name: string): void {
  const tab = screen.getByRole('tab', { name })
  fireEvent.mouseDown(tab, { button: 0, ctrlKey: false })
  fireEvent.click(tab)
}

function renderPage(): void {
  render(
    <TooltipProvider>
      <ToastProvider>
        <ConfirmProvider>
          <IssuesPage />
        </ConfirmProvider>
      </ToastProvider>
    </TooltipProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  api.getIssue.mockReset()
  api.getIssue.mockResolvedValue({ runs: [] } as never)
  api.createIssue.mockReset()
  api.updateIssue.mockReset()
  api.updateIssue.mockImplementation((id: string, patch: { auto_run?: boolean }) =>
    Promise.resolve(issue(id, '任意', 'open', '2026-11-28T10:00:00Z', patch.auto_run ?? false)),
  )
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('latestRunOf', () => {
  it('picks the newest run carrying the issue_id and ignores other issues', () => {
    const tasks = [run('t1', 'i1', 'completed', '2026-11-28T10:00:00Z'), run('t2', 'i1', 'running', '2026-11-28T11:00:00Z'), run('t3', 'i2', 'failed', '2026-11-28T12:00:00Z')]
    expect(latestRunOf('i1', tasks)?.id).toBe('t2')
    expect(latestRunOf('i9', tasks)).toBeUndefined()
  })
})

describe('IssuesPage', () => {
  it('shows the empty state when there are no issues', () => {
    renderPage()
    expect(screen.getByText('没有符合条件的 issue')).toBeTruthy()
    expect(screen.getByRole('button', { name: /新建第一个 issue/ })).toBeTruthy()
  })

  it('defaults to the open tab: lists open + in_progress with status badge and latest-run status', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [run('t1', 'i1', 'running', '2026-11-28T10:00:00Z')],
      runtimes: [],
      agents: [],
      issues: [
        issue('i1', '修登录', 'in_progress', '2026-11-28T10:00:00Z'),
        issue('i2', '写文档', 'open', '2026-11-28T09:00:00Z'),
        issue('i3', '已完成的', 'done', '2026-11-28T08:00:00Z'),
      ],
    })
    renderPage()
    const list = screen.getByRole('list', { name: 'issue 列表' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining('修登录'),
      expect.stringContaining('写文档'),
    ])
    expect(within(rows[0]).getByText('进行中')).toBeTruthy()
    expect(rows[0].textContent).toContain('运行中')
    expect(within(rows[1]).getByText('尚无 run')).toBeTruthy()
    expect(within(list).queryByText('已完成的')).toBeNull()
  })

  it('switching to 全部 shows done issues too; 已完成 shows only done', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '修登录', 'in_progress', '2026-11-28T10:00:00Z'), issue('i3', '已完成的', 'done', '2026-11-28T08:00:00Z')],
    })
    renderPage()
    selectTab('全部')
    expect(within(screen.getByRole('list', { name: 'issue 列表' })).getByText('已完成的')).toBeTruthy()
    selectTab('已完成')
    const list = screen.getByRole('list', { name: 'issue 列表' })
    expect(within(list).getByText('已完成的')).toBeTruthy()
    expect(within(list).queryByText('修登录')).toBeNull()
  })

  it('selects the first issue by default so the detail pane has content, and follows a click', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '第一个', 'open', '2026-11-28T10:00:00Z'), issue('i2', '第二个', 'open', '2026-11-28T09:00:00Z')],
    })
    renderPage()
    await waitFor(() => {
      expect(screen.getByTestId('issue-detail')).toBeTruthy()
    })
    expect(within(screen.getByTestId('issue-detail')).getByText('第一个')).toBeTruthy()
    fireEvent.click(screen.getByText('第二个'))
    expect(realtimeStore.getSelectedIssueId()).toBe('i2')
    expect(within(screen.getByTestId('issue-detail')).getByText('第二个')).toBeTruthy()
  })

  // 12-12-conversation-list-selected-group: the issue row owns its highlight
  // (kit NavItem colours + aria-current) — before this the row only carried
  // `data-task-selected`, which no stylesheet matched, so the selected row was
  // indistinguishable from the others.
  it('highlights the selected row and only that row', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '第一个', 'open', '2026-11-28T10:00:00Z'), issue('i2', '第二个', 'open', '2026-11-28T09:00:00Z')],
    })
    renderPage()
    await screen.findByTestId('issue-detail')
    // Scope to the list: the detail pane repeats the same titles.
    const list = screen.getByRole('list', { name: 'issue 列表' })
    const rowOf = (title: string): HTMLElement => within(list).getByText(title).closest('button')!
    const selected = rowOf('第一个')
    const other = rowOf('第二个')
    expect(selected.getAttribute('aria-current')).toBe('true')
    expect(selected.className).toContain('bg-accent-soft')
    expect(other.getAttribute('aria-current')).toBeNull()
    expect(other.className).not.toContain('bg-accent-soft')
    expect(other.className).toContain('text-fg-muted')
    fireEvent.click(rowOf('第二个'))
    expect(rowOf('第二个').getAttribute('aria-current')).toBe('true')
    expect(rowOf('第一个').getAttribute('aria-current')).toBeNull()
  })

  it('the close button on the detail empties the right pane until a row is clicked', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '第一个', 'open', '2026-11-28T10:00:00Z'), issue('i2', '第二个', 'open', '2026-11-28T09:00:00Z')],
    })
    renderPage()
    await screen.findByTestId('issue-detail')
    fireEvent.click(screen.getByRole('button', { name: '关闭 issue 详情' }))
    expect(screen.queryByTestId('issue-detail')).toBeNull()
    expect(screen.getByText('选择一个 issue 查看详情')).toBeTruthy()
    // The list is still there; clicking a row brings the detail back.
    fireEvent.click(screen.getByText('第二个'))
    expect(await screen.findByTestId('issue-detail')).toBeTruthy()
    expect(realtimeStore.getSelectedIssueId()).toBe('i2')
  })

  it('opens the 新建 issue dialog from the header button', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [], issues: [] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: /新建 issue/ }))
    expect(screen.getByRole('dialog')).toBeTruthy()
    expect(screen.getByLabelText(/标题/)).toBeTruthy()
  })

  it('row auto_run=false: no spin icon; context menu opens 开启自动推进 and PATCHes', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '修登录', 'open', '2026-11-28T10:00:00Z', false)],
    })
    renderPage()

    // No spin icon when auto_run is false.
    expect(document.querySelector('.animate-nontica-spin-slow')).toBeNull()

    // Right-click the row trigger to open context menu. The ContextMenu.Trigger
    // renders the <div> inside the <li>, so target it directly.
    const list = screen.getByRole('list', { name: 'issue 列表' })
    const trigger = within(list).getByText('修登录').closest('[data-state]')!
    fireEvent.contextMenu(trigger)

    // Menu should appear with the toggle option.
    const menuItem = await screen.findByText('开启自动推进')
    expect(menuItem).toBeTruthy()

    // Click the menu item.
    fireEvent.click(menuItem)
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { auto_run: true })
    })
    expect(toast.success).toHaveBeenCalledWith('已开启自动推进')

    // No optimistic write: icon still absent until the frame lands.
    expect(document.querySelector('.animate-nontica-spin-slow')).toBeNull()

    // ui:issue frame arrives → store flips → icon appears.
    act(() => {
      realtimeStore.upsertIssue(issue('i1', '修登录', 'open', '2026-11-28T10:00:00Z', true))
    })
    expect(document.querySelector('.animate-nontica-spin-slow')).toBeTruthy()
  })

  it('row auto_run=true: spin icon visible; context menu 关闭自动推进 PATCHes; failure toasts error', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '修登录', 'in_progress', '2026-11-28T10:00:00Z', true)],
    })
    renderPage()

    // Spin icon is visible when auto_run is true.
    expect(document.querySelector('.animate-nontica-spin-slow')).toBeTruthy()

    // Right-click the row trigger → context menu.
    const list = screen.getByRole('list', { name: 'issue 列表' })
    const trigger = within(list).getByText('修登录').closest('[data-state]')!
    fireEvent.contextMenu(trigger)

    const menuItem = await screen.findByText('关闭自动推进')
    expect(menuItem).toBeTruthy()

    fireEvent.click(menuItem)
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { auto_run: false })
    })
    expect(toast.success).toHaveBeenCalledWith('已关闭自动推进')

    // Failure case: icon still there (no optimistic write), error toast fires.
    api.updateIssue.mockRejectedValue(new Error('server boom'))
    // Re-open context menu (previous one closed after select).
    const listAgain = screen.getByRole('list', { name: 'issue 列表' })
    const triggerAgain = within(listAgain).getByText('修登录').closest('[data-state]')!
    fireEvent.contextMenu(triggerAgain)
    const menuItemAgain = await screen.findByText('关闭自动推进')
    fireEvent.click(menuItemAgain)
    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('server boom')
    })
    // Store never changed → icon still visible.
    expect(document.querySelector('.animate-nontica-spin-slow')).toBeTruthy()
  })
})

describe('IssuesPage row actions (12-04-row-hover-archive-cancel-button)', () => {
  it('non-terminal rows offer 取消 issue; clicking PATCHes status=cancelled with no optimistic write', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '修登录', 'in_progress', '2026-11-28T10:00:00Z')],
    })
    renderPage()
    const list = screen.getByRole('list', { name: 'issue 列表' })
    fireEvent.click(within(list).getByTitle('取消 issue'))
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { status: 'cancelled' })
    })
    expect(toast.success).toHaveBeenCalledWith('已取消 issue')
    // No optimistic write: the row keeps 进行中 until the ui:issue frame lands.
    expect(within(list).getByText('进行中')).toBeTruthy()
  })

  it('an ApiError (e.g. 409 active runs) toasts its message verbatim', async () => {
    api.updateIssue.mockRejectedValue(new ApiError('issue has active runs', 409))
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '修登录', 'open', '2026-11-28T10:00:00Z')],
    })
    renderPage()
    const list = screen.getByRole('list', { name: 'issue 列表' })
    fireEvent.click(within(list).getByTitle('取消 issue'))
    await waitFor(() => {
      expect(toast.error).toHaveBeenCalledWith('issue has active runs')
    })
  })

  it('the 已取消 tab lists cancelled issues with a 重新打开 action', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '废弃的', 'cancelled', '2026-11-28T10:00:00Z')],
    })
    renderPage()
    selectTab('已取消')
    const list = screen.getByRole('list', { name: 'issue 列表' })
    expect(within(list).getByText('已取消')).toBeTruthy()
    fireEvent.click(within(list).getByTitle('重新打开'))
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { status: 'open' })
    })
    expect(toast.success).toHaveBeenCalledWith('已重新打开')
  })

  it('done rows render no row-level action button', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '已完成的', 'done', '2026-11-28T08:00:00Z')],
    })
    renderPage()
    selectTab('已完成')
    const list = screen.getByRole('list', { name: 'issue 列表' })
    expect(within(list).queryByTitle('取消 issue')).toBeNull()
    expect(within(list).queryByTitle('重新打开')).toBeNull()
  })

  it('rows no longer render the relative-time stamp', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i1', '修登录', 'open', '2026-11-28T10:00:00Z')],
    })
    renderPage()
    const row = screen.getByRole('list', { name: 'issue 列表' })
      .querySelector('li')!
    // Covers every formatRelativeTime branch (刚刚 / N 分钟|小时|天前 / absolute date).
    expect(row.textContent).not.toMatch(/分钟前|小时前|天前|刚刚|2026-11-28/)
  })
})
