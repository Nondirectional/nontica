// ConversationList component tests (12-02-archive-bulk): 活跃 / 已归档
// tabs, multi-select checkboxes and the bulk archive / restore loops. The
// active list is seeded through the real realtimeStore; the archived list
// comes from the mocked REST client. The kit renders for real, only
// useToast and getApi are mocked.

const { toastError, toastSuccess, toastWarning, listConversations, archiveConversation, restoreConversation } =
  vi.hoisted(() => ({
    toastError: vi.fn(),
    toastSuccess: vi.fn(),
    toastWarning: vi.fn(),
    listConversations: vi.fn(),
    archiveConversation: vi.fn(),
    restoreConversation: vi.fn(),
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
  return {
    ...actual,
    getApi: () => ({ ...actual.getApi(), listConversations, archiveConversation, restoreConversation }),
  }
})

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { ConversationList } from './ConversationList'
import { realtimeStore } from '../../store/realtime'
import { ApiError } from '../../api/client'
import type { Conversation, Project, Task } from '../../../../shared/protocol'
import { COLLAPSED_GROUPS_KEY, projectGroupKey } from './conversation-groups'

const WID = '11111111-1111-4111-8111-111111111111'

function conversation(id: string, over: Partial<Conversation> = {}): Conversation {
  return {
    id,
    workspace_id: WID,
    project_id: 'p-1',
    agent_id: 'a-1',
    title: `对话 ${id}`,
    archived: false,
    created_at: '2026-11-30T00:00:00Z',
    updated_at: '2026-11-30T00:00:00Z',
    ...over,
  }
}

function turn(id: string, conversationId: string, status: Task['status']): Task {
  return {
    id,
    conversation_id: conversationId,
    agent_id: 'a-1',
    workspace_id: WID,
    project_id: 'p-1',
    source: 'api',
    archived: false,
    status,
    priority: 0,
    prompt: 'turn',
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-30T00:00:00Z',
  }
}

function seedActive(rows: Conversation[]): void {
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  realtimeStore.setConversations(rows)
}

function project(id: string, name: string, createdAt: string): Project {
  return {
    id,
    workspace_id: WID,
    name,
    root_path: `/repo/${id}`,
    instruction: '',
    created_at: createdAt,
    updated_at: createdAt,
  }
}

function seedProjects(rows: Project[]): void {
  for (const row of rows) realtimeStore.upsertProject(row)
}

/** The fold preference is scoped per workspace (12-12): the 工作区 / 未知项目
 *  group keys carry no workspace id, so one shared key would leak A's folds
 *  into B. */
const PREF_KEY = `${COLLAPSED_GROUPS_KEY}.${WID}`

// Newest first — the order `useCurrentProjects()` yields (and thus the order
// the group headers must follow).
const PROJECTS = [project('p-1', '新项目', '2026-12-02T00:00:00Z'), project('p-2', '旧项目', '2026-11-01T00:00:00Z')]

// Radix Tabs activate on mousedown (not click), so jsdom tests must press the
// trigger the way a real pointer would.
function selectTab(name: string): void {
  const tab = screen.getByRole('tab', { name })
  fireEvent.mouseDown(tab, { button: 0, ctrlKey: false })
  fireEvent.click(tab)
}

function renderList(selecting = true, selectedId: string | null = null): void {
  render(
    <ConversationList
      onNewConversation={() => {}}
      selecting={selecting}
      onToggleSelecting={() => {}}
      selectedId={selectedId}
    />,
  )
}

beforeEach(() => {
  // The folded-group set is a real localStorage preference: leaking it between
  // tests would make「默认展开」unassertable.
  window.localStorage.clear()
  listConversations.mockReset()
  archiveConversation.mockReset()
  restoreConversation.mockReset()
  toastError.mockReset()
  toastSuccess.mockReset()
  toastWarning.mockReset()
  listConversations.mockResolvedValue([])
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('ConversationList tabs (12-02-archive-bulk)', () => {
  it('活跃 shows only unarchived rows; 已归档 renders the REST rows', async () => {
    seedActive([conversation('c1'), { ...conversation('c2'), archived: true }])
    listConversations.mockResolvedValue([conversation('c9', { archived: true, title: '归档对话' })])
    renderList(false)
    expect(screen.getByRole('button', { name: /对话 c1/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /对话 c2/ })).toBeNull()
    selectTab('已归档')
    expect(await screen.findByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    expect(listConversations).toHaveBeenCalledWith(undefined, { archived: true, limit: 200 })
    expect(screen.queryByRole('button', { name: /对话 c1/ })).toBeNull()
  })

  it('renders the archived empty state and the active empty state', async () => {
    seedActive([])
    renderList(false)
    expect(screen.getByText('还没有对话')).toBeInTheDocument()
    // 12-03-restore-new-conversation-entry: the empty copy points at the
    // project conversation → discuss → agent nontica_create_issue path.
    expect(
      screen.getByText(/聊清楚了可以直接让 Agent 建 issue、新建项目/),
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '新建第一个对话' })).toBeInTheDocument()
    selectTab('已归档')
    expect(await screen.findByText('没有已归档的对话')).toBeInTheDocument()
  })

  it('shows 正在加载… while the archived fetch is in flight and toasts errors', async () => {
    seedActive([])
    listConversations.mockImplementation(() => new Promise<Conversation[]>(() => {}))
    renderList(false)
    selectTab('已归档')
    expect(screen.getByText('正在加载…')).toBeInTheDocument()
    cleanup()
    listConversations.mockRejectedValue(new ApiError('boom', 500))
    renderList(false)
    selectTab('已归档')
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledWith('boom'))
  })

  // 12-06-archived-conversations-refresh: the archived tab is REST-backed and
  // ui:conversation frames never bump the snapshot revision, so the refetch
  // signal is the conversations revision (archive path).
  it('归档帧到达后已归档 Tab 重拉', async () => {
    seedActive([conversation('c1'), conversation('c9')])
    listConversations.mockResolvedValueOnce([]) // mount: nothing archived yet
    renderList(false)
    await vi.waitFor(() => expect(listConversations).toHaveBeenCalledTimes(1))
    listConversations.mockResolvedValueOnce([conversation('c9', { archived: true, title: '归档对话' })])
    // The server's archive frame: the row leaves the active list.
    realtimeStore.removeConversationFromList('c9')
    selectTab('已归档')
    expect(await screen.findByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    expect(listConversations).toHaveBeenCalledTimes(2)
  })

  // Same edge in reverse: restore upserts an unarchived row, the refetch comes
  // back empty and the row must disappear from 已归档.
  it('恢复帧到达后已归档 Tab 重拉', async () => {
    seedActive([])
    listConversations.mockResolvedValueOnce([conversation('c9', { archived: true, title: '归档对话' })])
    renderList(false)
    selectTab('已归档')
    expect(await screen.findByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    listConversations.mockResolvedValueOnce([])
    // The server's restore frame (archived:false).
    realtimeStore.upsertConversation(conversation('c9'))
    await vi.waitFor(() => expect(screen.queryByRole('button', { name: /归档对话/ })).toBeNull())
  })

  // R4: a refetch (here triggered by a frame) that is in flight or fails must
  // not clear the rows the user is looking at.
  it('重拉期间与重拉失败都保留旧行，失败只 toast', async () => {
    seedActive([conversation('c1')])
    listConversations.mockResolvedValueOnce([conversation('c9', { archived: true, title: '归档对话' })])
    renderList(false)
    selectTab('已归档')
    expect(await screen.findByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    // In-flight refetch: the row stays, no spinner.
    let resolveRefetch: (rows: Conversation[]) => void = () => {}
    listConversations.mockImplementationOnce(() => new Promise<Conversation[]>((resolve) => { resolveRefetch = resolve }))
    realtimeStore.removeConversationFromList('c1')
    await vi.waitFor(() => expect(listConversations).toHaveBeenCalledTimes(2))
    expect(screen.getByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    expect(screen.queryByText('正在加载…')).toBeNull()
    resolveRefetch([conversation('c9', { archived: true, title: '归档对话' })])
    // Failed refetch: still there, toast fired, no empty state.
    listConversations.mockRejectedValueOnce(new ApiError('boom', 500))
    realtimeStore.upsertConversation(conversation('c2'))
    await vi.waitFor(() => expect(toastError).toHaveBeenCalledWith('boom'))
    expect(screen.getByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    expect(screen.queryByText('没有已归档的对话')).toBeNull()
  })

  // Rows are keyed to the workspace: switching workspaces must not show the
  // previous workspace's archived rows while the new request is in flight.
  it('切换 workspace 后不残留上一个 workspace 的已归档行', async () => {
    const OTHER_WID = '22222222-2222-4222-8222-222222222222'
    seedActive([conversation('c1')])
    listConversations.mockResolvedValueOnce([conversation('c9', { archived: true, title: '归档对话' })])
    renderList(false)
    selectTab('已归档')
    expect(await screen.findByRole('button', { name: /归档对话/ })).toBeInTheDocument()
    listConversations.mockImplementationOnce(() => new Promise<Conversation[]>(() => {}))
    realtimeStore.setCurrentWorkspace(OTHER_WID)
    expect(await screen.findByText('正在加载…')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /归档对话/ })).toBeNull()
    expect(listConversations).toHaveBeenCalledTimes(2)
  })
})

describe('ConversationList bulk selection (12-02-archive-bulk)', () => {
  it('every active row has a checkbox (no status gate) and toggling feeds the count', () => {
    seedActive([conversation('c1'), conversation('c2')])
    realtimeStore.upsertTask(turn('t1', 'c1', 'running')) // busy conversation stays selectable
    renderList()
    const row1 = screen.getByRole('button', { name: /对话 c1/ }).closest('li')!
    const row2 = screen.getByRole('button', { name: /对话 c2/ }).closest('li')!
    const checkbox1 = within(row1).getByRole('checkbox') as HTMLInputElement
    expect(checkbox1.disabled).toBe(false)
    fireEvent.click(within(row2).getByRole('checkbox'))
    expect(checkbox1.disabled).toBe(false)
    expect(screen.getByText('已选 1 项')).toBeInTheDocument()
  })

  it('bulk archive fires one DELETE per row and toasts the summary', async () => {
    archiveConversation.mockResolvedValue(undefined)
    seedActive([conversation('c1'), conversation('c2')])
    renderList()
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(archiveConversation).toHaveBeenCalledTimes(2))
    expect(archiveConversation).toHaveBeenCalledWith('c1')
    expect(archiveConversation).toHaveBeenCalledWith('c2')
    await vi.waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('已归档 2 条'))
  })

  it('勾选 1/N 行后归档只请求被勾选的行', async () => {
    archiveConversation.mockResolvedValue(undefined)
    seedActive([conversation('c1'), conversation('c2'), conversation('c3')])
    renderList()
    // Tick ONLY the first row's checkbox.
    const firstRow = screen.getByRole('button', { name: /对话 c1/ }).closest('li')!
    fireEvent.click(within(firstRow).getByRole('checkbox'))
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(archiveConversation).toHaveBeenCalledTimes(1))
    expect(archiveConversation).toHaveBeenCalledWith('c1')
    expect(archiveConversation).not.toHaveBeenCalledWith('c2')
    expect(archiveConversation).not.toHaveBeenCalledWith('c3')
  })

  it('switching tabs exits multi-select: the selection drops and checkboxes disappear', async () => {
    seedActive([conversation('c1'), conversation('c2')])
    let selecting = true
    const view = render(
      <ConversationList
        onNewConversation={() => {}}
        selecting
        selectedId={null}
        onToggleSelecting={() => {
          selecting = !selecting
          view.rerender(
            <ConversationList
              onNewConversation={() => {}}
              selecting={selecting}
              selectedId={null}
              onToggleSelecting={() => {}}
            />,
          )
        }}
      />,
    )
    fireEvent.click(within(screen.getByRole('button', { name: /对话 c1/ }).closest('li')!).getByRole('checkbox'))
    expect(screen.getByTestId('bulk-action-bar')).toBeInTheDocument()
    // Switching tab leaves multi-select: the bar and checkboxes are gone.
    selectTab('已归档')
    await vi.waitFor(() => expect(screen.queryByTestId('bulk-action-bar')).toBeNull())
    // Back to 活跃: no checkboxes without re-entering select mode — the
    // mode flag was released, not just the selection cleared.
    selectTab('活跃')
    const activeList = screen.getByRole('button', { name: /对话 c1/ }).closest('li')!.parentElement!
    expect(within(activeList).queryAllByRole('checkbox')).toHaveLength(0)
    // Re-entering select mode starts from an empty selection set.
    selecting = false
    view.rerender(
      <ConversationList onNewConversation={() => {}} selecting={false} selectedId={null} onToggleSelecting={() => {}} />,
    )
    selecting = true
    view.rerender(
      <ConversationList onNewConversation={() => {}} selecting selectedId={null} onToggleSelecting={() => {}} />,
    )
    expect(screen.getByTestId('bulk-action-bar')).toBeInTheDocument()
    expect(screen.getByTestId('bulk-action-bar')).toHaveTextContent('已选 0 项')
  })

  it('bulk restore on 已归档 calls restoreConversation and reports skips', async () => {
    restoreConversation.mockRejectedValueOnce(new ApiError('gone', 404))
    restoreConversation.mockResolvedValueOnce({})
    seedActive([])
    listConversations.mockResolvedValue([
      conversation('c9', { archived: true, title: '归档对话甲' }),
      conversation('c8', { archived: true, title: '归档对话乙' }),
    ])
    renderList()
    selectTab('已归档')
    await screen.findByRole('button', { name: /归档对话甲/ })
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(restoreConversation).toHaveBeenCalledTimes(2))
    await vi.waitFor(() => expect(toastWarning).toHaveBeenCalledWith('恢复 1 条，跳过 1 条'))
  })
})

describe('ConversationList row actions (12-04-row-hover-archive-cancel-button)', () => {
  it('active rows offer 归档对话; clicking calls archiveConversation and toasts 已归档', async () => {
    archiveConversation.mockResolvedValue(undefined)
    seedActive([conversation('c1')])
    renderList(false)
    const row = screen.getByRole('button', { name: /对话 c1/ }).closest('li')!
    fireEvent.click(within(row).getByTitle('归档对话'))
    await vi.waitFor(() => expect(archiveConversation).toHaveBeenCalledWith('c1'))
    await vi.waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('已归档'))
  })

  it('已归档 rows offer 恢复对话; clicking calls restoreConversation and toasts 已恢复', async () => {
    restoreConversation.mockResolvedValue({})
    seedActive([])
    listConversations.mockResolvedValue([conversation('c9', { archived: true, title: '归档对话' })])
    renderList(false)
    selectTab('已归档')
    const row = (await screen.findByRole('button', { name: /归档对话/ })).closest('li')!
    fireEvent.click(within(row).getByTitle('恢复对话'))
    await vi.waitFor(() => expect(restoreConversation).toHaveBeenCalledWith('c9'))
    await vi.waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('已恢复'))
  })

  it('multi-select mode renders no row-level action buttons', () => {
    seedActive([conversation('c1')])
    renderList() // selecting = true
    expect(screen.queryByTitle('归档对话')).toBeNull()
  })

  it('rows no longer render the relative-time stamp', () => {
    seedActive([conversation('c1')])
    renderList(false)
    const row = screen.getByRole('button', { name: /对话 c1/ }).closest('li')!
    // Covers every formatRelativeTime branch (刚刚 / N 分钟|小时|天前 / absolute date).
    expect(row.textContent).not.toMatch(/分钟前|小时前|天前|刚刚|2026-11-30/)
  })
})

// 12-12-conversation-list-selected-group: grouping, folding and the selected
// row. The highlight is asserted on the row <button> itself (aria-current +
// the kit's NavItem selected colours) — the `<li>` only carries a data hook.
describe('ConversationList grouping (12-12)', () => {
  it('renders a header per project (name + count) and drops the old per-row badge', () => {
    seedActive([conversation('c1', { project_id: 'p-2' }), conversation('c2', { project_id: 'p-1' }), conversation('c3', { project_id: 'p-2' })])
    seedProjects(PROJECTS)
    renderList(false)
    const groups = screen.getAllByRole('list')
    expect(groups.map((g) => g.getAttribute('aria-label'))).toEqual(['新项目 的对话', '旧项目 的对话'])
    // Counts live in the header, rows are grouped by project.
    expect(within(groups[1]).getAllByRole('button', { name: /对话 c/ })).toHaveLength(2)
    expect(screen.queryByText('工作区')).toBeNull()
    // The project badge is gone: the group header carries the name now.
    expect(screen.queryByText('对话', { selector: 'span' })).toBeNull()
  })

  it('places 未知项目 after the projects and 工作区 last', () => {
    seedActive([
      conversation('c1', { project_id: null }),
      conversation('c2', { project_id: 'gone' }),
      conversation('c3', { project_id: 'p-1' }),
    ])
    seedProjects(PROJECTS)
    renderList(false)
    expect(screen.getAllByRole('list').map((g) => g.getAttribute('aria-label'))).toEqual([
      '新项目 的对话',
      '未知项目 的对话',
      '工作区 的对话',
    ])
  })

  it('puts workspace-level rows under 工作区 and orphans under 未知项目, with no row badge', () => {
    seedActive([conversation('c1', { project_id: null }), conversation('c2', { project_id: 'gone' })])
    seedProjects(PROJECTS)
    renderList(false)
    const headers = screen.getAllByRole('button', { name: /的对话|工作区|未知项目/ })
    expect(headers.map((h) => h.textContent)).toEqual(['未知项目1', '工作区1'])
    // 12-12: the project name lives in the group header only.
    const row = screen.getByRole('button', { name: /对话 c2/ }).closest('li')!
    expect(within(row).queryByText('工作区')).toBeNull()
    expect(within(row).queryByText('对话')).toBeNull()
  })

  it('folds a group from its header, persists the fold, and unfolds again', () => {
    seedActive([conversation('c1', { project_id: 'p-1' }), conversation('c2', { project_id: 'p-2' })])
    seedProjects(PROJECTS)
    renderList(false)
    const header = screen.getByRole('button', { name: /新项目/ })
    // The count is visible while unfolded (and must stay visible when folded).
    expect(header).toHaveAttribute('aria-expanded', 'true')
    expect(header).toHaveTextContent('1')
    expect(header).toHaveAttribute('aria-controls', 'conversation-group-project:p-1')
    expect(screen.getByRole('button', { name: /对话 c1/ })).toBeInTheDocument()
    fireEvent.click(header)
    expect(screen.queryByRole('button', { name: /对话 c1/ })).toBeNull()
    expect(header).toHaveAttribute('aria-expanded', 'false')
    expect(header).toHaveTextContent('1')
    // The other group is untouched, and the folded key is persisted.
    expect(screen.getByRole('button', { name: /对话 c2/ })).toBeInTheDocument()
    expect(window.localStorage.getItem(PREF_KEY)).toBe(JSON.stringify([projectGroupKey('p-1')]))
    fireEvent.click(header)
    expect(screen.getByRole('button', { name: /对话 c1/ })).toBeInTheDocument()
    expect(header).toHaveAttribute('aria-expanded', 'true')
    expect(window.localStorage.getItem(PREF_KEY)).toBe('[]')
  })

  it('restores a folded group from storage on mount', () => {
    window.localStorage.setItem(PREF_KEY, JSON.stringify([projectGroupKey('p-1')]))
    seedActive([conversation('c1', { project_id: 'p-1' }), conversation('c2', { project_id: 'p-2' })])
    seedProjects(PROJECTS)
    renderList(false)
    // The header is still there (with its count), only the rows are folded.
    expect(screen.getByText('新项目')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /对话 c1/ })).toBeNull()
    expect(screen.getByRole('button', { name: /对话 c2/ })).toBeInTheDocument()
  })

  it('groups the 已归档 tab the same way and shares the folded set', async () => {
    seedActive([])
    seedProjects(PROJECTS)
    listConversations.mockResolvedValue([
      conversation('c9', { archived: true, project_id: 'p-2', title: '归档旧' }),
      conversation('c8', { archived: true, project_id: 'p-1', title: '归档新' }),
    ])
    window.localStorage.setItem(PREF_KEY, JSON.stringify([projectGroupKey('p-2')]))
    renderList(false)
    selectTab('已归档')
    // 旧项目 was folded on the 活跃 tab, so its archived rows start folded too.
    expect(await screen.findByRole('button', { name: /归档新/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /归档旧/ })).toBeNull()
    expect(screen.getByText('旧项目')).toBeInTheDocument()
    fireEvent.click(screen.getByText('旧项目'))
    expect(screen.getByRole('button', { name: /归档旧/ })).toBeInTheDocument()
  })
})

describe('ConversationList selected row (12-12)', () => {
  it('highlights exactly the row passed as selectedId and marks it aria-current', () => {
    seedActive([conversation('c1'), conversation('c2')])
    seedProjects(PROJECTS)
    renderList(false, 'c2')
    const selected = screen.getByRole('button', { name: /对话 c2/ })
    const other = screen.getByRole('button', { name: /对话 c1/ })
    expect(selected.getAttribute('aria-current')).toBe('true')
    expect(selected.className).toContain('bg-accent-soft')
    // The accent bar is an inset shadow (no width shift between states).
    expect(selected.className).toContain('shadow-[inset_2px_0_0_var(--accent)]')
    expect(other.getAttribute('aria-current')).toBeNull()
    expect(other.className).not.toContain('bg-accent-soft')
    expect(other.className).not.toContain('shadow-[inset_2px_0_0_var(--accent)]')
    expect(other.className).toContain('text-fg-muted')
    // The <li> keeps its data hook (no CSS rule keys on it any more).
    expect(selected.closest('li')).toHaveAttribute('data-conversation-selected')
    expect(other.closest('li')).not.toHaveAttribute('data-conversation-selected')
    // The project badge is gone: the row never guesses the project name.
    expect(within(selected.closest('li')!).queryByText('工作区')).toBeNull()
    expect(within(selected.closest('li')!).queryByText('对话')).toBeNull()
  })

  it('unfolds the group holding a newly selected conversation, then lets it fold again', () => {
    window.localStorage.setItem(PREF_KEY, JSON.stringify([projectGroupKey('p-1')]))
    seedActive([conversation('c1', { project_id: 'p-1' }), conversation('c2', { project_id: 'p-2' })])
    seedProjects(PROJECTS)
    // The right pane renders c1 even though its group starts folded; without
    // the unfold effect the list would show no highlighted row at all.
    renderList(false, 'c1')
    expect(screen.getByRole('button', { name: /对话 c1/ }).getAttribute('aria-current')).toBe('true')
    expect(screen.getByRole('button', { name: /新项目/ })).toHaveAttribute('aria-expanded', 'true')
    // The user may still fold it afterwards: the effect reacts to the
    // selection, not to every fold change.
    fireEvent.click(screen.getByRole('button', { name: /新项目/ }))
    expect(screen.queryByRole('button', { name: /对话 c1/ })).toBeNull()
    expect(screen.getByRole('button', { name: /新项目/ })).toHaveAttribute('aria-expanded', 'false')
  })

  it('highlights nothing when the page has no open conversation', () => {
    seedActive([conversation('c1')])
    seedProjects(PROJECTS)
    renderList(false, null)
    expect(screen.getByRole('button', { name: /对话 c1/ }).getAttribute('aria-current')).toBeNull()
  })

  it('a folded group still holds its highlighted row once unfolded', () => {
    seedActive([conversation('c1', { project_id: 'p-1' })])
    seedProjects(PROJECTS)
    renderList(false, 'c1')
    fireEvent.click(screen.getByText('新项目'))
    expect(screen.queryByRole('button', { name: /对话 c1/ })).toBeNull()
    fireEvent.click(screen.getByText('新项目'))
    expect(screen.getByRole('button', { name: /对话 c1/ }).getAttribute('aria-current')).toBe('true')
  })

  // 12-12 decision: 全选 = the rows you can see. A folded group is out of reach
  // for a batch archive — archiving is not undoable, so acting on rows the user
  // cannot see is the wrong trade (the alternative was「全选」covering folded
  // rows too).
  it('全选 and the bulk action skip rows folded away', async () => {
    archiveConversation.mockResolvedValue(undefined)
    seedActive([conversation('c1', { project_id: 'p-1' }), conversation('c2', { project_id: 'p-2' })])
    seedProjects(PROJECTS)
    window.localStorage.setItem(PREF_KEY, JSON.stringify([projectGroupKey('p-2')]))
    renderList()
    expect(screen.queryByRole('button', { name: /对话 c2/ })).toBeNull()
    // The bar's total is the unfolded set: 全选 is unchecked (0 of 1 selected),
    // and checking it selects exactly c1.
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    expect(screen.getByText('已选 1 项')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('bulk-action'))
    await vi.waitFor(() => expect(archiveConversation).toHaveBeenCalledTimes(1))
    expect(archiveConversation).toHaveBeenCalledWith('c1')
    // The folded row was never touched.
    expect(archiveConversation).not.toHaveBeenCalledWith('c2')
  })

  it('unfolding a group brings its still-checked rows back into the action', () => {
    seedActive([conversation('c1', { project_id: 'p-1' }), conversation('c2', { project_id: 'p-2' })])
    seedProjects(PROJECTS)
    renderList()
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    expect(screen.getByText('已选 2 项')).toBeInTheDocument()
    // Folding drops c2 from the count (the Set keeps it) …
    fireEvent.click(screen.getByRole('button', { name: /旧项目/ }))
    expect(screen.getByText('已选 1 项')).toBeInTheDocument()
    // … and unfolding brings it back, still checked.
    fireEvent.click(screen.getByRole('button', { name: /旧项目/ }))
    expect(screen.getByText('已选 2 项')).toBeInTheDocument()
  })
})
