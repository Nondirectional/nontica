// ProjectsPage tests (master-detail, 12-10-projects-master-detail): list row
// shape (two lines, 指令 badge, no status dot, full title), selection /
// creating states, empty states on both sides, create → auto-select from the
// response, edit save (diff, success toast, 4xx verbatim), responses that
// land after the user switched rows (local half dropped, toast kept), delete
// confirm + 409, ui:project_deleted fallback, folded sidebar bar.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within, waitFor, act } from '@testing-library/react'
import { ToastProvider, ConfirmProvider, TooltipProvider } from '@non/ui'
import { ProjectsPage } from './ProjectsPage'
import { ApiError } from '../../api/client'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Project } from '../../../../shared/protocol'

const { createProjectMock, updateProjectMock, deleteProjectMock, toastError, toastSuccess, confirmMock, bridge } =
  vi.hoisted(() => ({
    createProjectMock: vi.fn(),
    updateProjectMock: vi.fn(),
    deleteProjectMock: vi.fn(),
    toastError: vi.fn(),
    toastSuccess: vi.fn(),
    confirmMock: vi.fn(),
    bridge: {
      selectDirectory: vi.fn(async () => null),
      selectFiles: vi.fn(async (): Promise<string[]> => []),
      readFileBase64: vi.fn(async (path: string) => ({ path, size: 1, contentBase64: 'YQ==' })),
      pathForDroppedFile: vi.fn((file: File) => `/abs/${file.name}`),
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
  getApi: () => ({
    createProject: (input: unknown) => createProjectMock(input),
    updateProject: (id: string, patch: unknown) => updateProjectMock(id, patch),
    deleteProject: (id: string) => deleteProjectMock(id),
  }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: toastSuccess,
      info: (): void => {},
      warning: (): void => {},
    }),
    useConfirm: () => ({ confirm: confirmMock }),
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

function project(id: string, name: string, over: Partial<Project> = {}): Project {
  return {
    id,
    workspace_id: WID,
    name,
    root_path: `/work/${id}`,
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
    ...over,
  }
}

function agent(id: string, name: string): Agent {
  return {
    id,
    workspace_id: WID,
    name,
    provider: 'pi',
    max_concurrent_tasks: 1,
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    extensions_inherit_pi: false,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
  }
}

/** A full Project row (the create response is upserted into the store). */
const savedProject: Project = project('p-new', 'created', { created_at: '2026-12-10T00:00:00Z' })

function seed(projects: Project[], agents: Agent[] = []): void {
  realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents, projects })
}

function renderPage() {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <TooltipProvider>
          <ProjectsPage />
        </TooltipProvider>
      </ConfirmProvider>
    </ToastProvider>,
  )
}

/** 行 accessible name 是两行文本的拼接（无分隔符）；用正则匹配，不写全名。
 *  必须限定在列表内：右侧表单头部的「删除项目 <名称>」按钮也含行名。 */
function row(name: string | RegExp): HTMLElement {
  return within(screen.getByRole('list', { name: '项目 列表' })).getByRole('button', { name })
}

beforeEach(() => {
  cleanup()
  window.nontica = bridge as unknown as typeof window.nontica
  window.localStorage.removeItem('nontica.sidebar.projects')
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  createProjectMock.mockReset()
  updateProjectMock.mockReset()
  deleteProjectMock.mockReset()
  createProjectMock.mockResolvedValue(savedProject)
  updateProjectMock.mockResolvedValue(project('p-1', 'shop'))
  deleteProjectMock.mockResolvedValue(undefined)
  toastError.mockReset()
  toastSuccess.mockReset()
  confirmMock.mockReset()
  confirmMock.mockResolvedValue(true)
})

afterEach(() => {
  cleanup()
  window.localStorage.removeItem('nontica.sidebar.projects')
  realtimeStore.reset()
})

describe('ProjectsPage', () => {
  it('shows empty states on both sides when no projects exist', () => {
    seed([])
    renderPage()
    expect(screen.queryByRole('list', { name: '项目 列表' })).toBeNull()
    expect(screen.getAllByText('还没有项目')).toHaveLength(2)
    // 右侧空态带新建入口；没有表单。
    expect(screen.getByRole('button', { name: '新建第一个项目' })).toBeTruthy()
    expect(screen.queryByLabelText(/^名称/)).toBeNull()
  })

  it('renders a two-line row: name (+ 指令 badge) over the root path, with no status dot', () => {
    seed([project('p-1', 'shop', { instruction: '先跑测试', root_path: '/work/shop' })])
    renderPage()
    const r = row(/shop/)
    expect(within(r).getByText('shop')).toBeTruthy()
    expect(within(r).getByText('指令')).toBeTruthy()
    expect(within(r).getByText('/work/shop')).toBeTruthy()
    // 项目没有在线语义：行内没有状态点（StatusDot 的 sr-only label）。
    expect(within(r).queryByText(/在线|离线/)).toBeNull()
    // 行内不显示默认 agent 名 / 更新时间——它们在 title 里。
    expect(within(r).queryByText(/工作区 agent/)).toBeNull()
  })

  it('a project without instruction renders no badge', () => {
    seed([project('p-1', 'shop')])
    renderPage()
    expect(within(row(/shop/)).queryByText('指令')).toBeNull()
  })

  it('lists every field across multiple lines in the row title', () => {
    seed(
      [project('p-1', 'shop', { instruction: 'x', context_files: [{ path: 'a.md', size: 1 }], default_agent_id: 'a-1' })],
      [agent('a-1', 'reviewer')],
    )
    renderPage()
    const lines = (row(/shop/).getAttribute('title') ?? '').split('\n')
    expect(lines[0]).toBe('shop')
    expect(lines[1]).toBe('根目录：/work/p-1')
    expect(lines[2]).toBe('默认 Agent：reviewer')
    expect(lines[3]).toBe('指令：有')
    expect(lines[4]).toBe('上下文文件：1 个')
    expect(lines[5]).toMatch(/^更新于 /)
  })

  it('keeps the store order (created_at desc) and shows only the current workspace', () => {
    realtimeStore.upsertProject(project('other-ws', 'alien', { workspace_id: '22222222-2222-4222-8222-222222222222' }))
    seed([
      project('p-old', 'old', { created_at: '2026-11-01T00:00:00Z' }),
      project('p-new', 'new', { created_at: '2026-12-01T00:00:00Z' }),
    ])
    renderPage()
    const names = within(screen.getByRole('list', { name: '项目 列表' }))
      .getAllByRole('button')
      .map((b) => b.textContent ?? '')
    expect(names[0]).toMatch(/^new/)
    expect(names[1]).toMatch(/^old/)
    expect(names.some((n) => n.includes('alien'))).toBe(false)
  })

  it('selects the first row by fallback, switches on click, and the form follows', () => {
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    renderPage()
    expect(row(/shop/)).toHaveAttribute('aria-current', 'true')
    expect(row(/zzz/)).not.toHaveAttribute('aria-current')
    expect(screen.getByLabelText(/^名称/)).toHaveValue('shop')
    fireEvent.click(row(/zzz/))
    expect(row(/zzz/)).toHaveAttribute('aria-current', 'true')
    expect(row(/shop/)).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('heading', { name: 'zzz' })).toBeTruthy()
    expect(screen.getByLabelText(/root_path/)).toHaveValue('/work/p-2')
  })

  it('renders the saved-file hint and the delete action in the form header', () => {
    seed([project('p-1', 'shop', { context_files: [{ path: 'docs/keep.md', size: 9 }] })])
    renderPage()
    expect(screen.getByRole('button', { name: '删除项目 shop' })).toBeTruthy()
    expect(screen.getByText(/已保存 1 个文件（docs\/keep\.md）/)).toBeInTheDocument()
    expect(screen.getByText(/任务与 issue 的 cwd 来自项目根目录/)).toBeInTheDocument()
  })

  it('create: the header button shows a blank form and dims the list selection', () => {
    seed([project('p-1', 'shop')])
    renderPage()
    expect(row(/shop/)).toHaveAttribute('aria-current', 'true')
    fireEvent.click(screen.getAllByRole('button', { name: '新建项目' })[0])
    expect(screen.getByRole('heading', { name: '新建项目' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(row(/shop/)).not.toHaveAttribute('aria-current')
  })

  it('create: cancel returns to the previously selected row', () => {
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    renderPage()
    fireEvent.click(row(/zzz/))
    fireEvent.click(screen.getAllByRole('button', { name: '新建项目' })[0])
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    expect(row(/zzz/)).toHaveAttribute('aria-current', 'true')
    expect(screen.getByLabelText(/^名称/)).toHaveValue('zzz')
  })

  it('create: submitting calls createProject, upserts + selects the response row (no flash to the first row)', async () => {
    seed([project('p-1', 'shop')])
    renderPage()
    fireEvent.click(screen.getAllByRole('button', { name: '新建项目' })[0])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'created' } })
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: '/work/created' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createProjectMock).toHaveBeenCalledTimes(1))
    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'created' })).toBeTruthy()
      expect(row(/created/)).toHaveAttribute('aria-current', 'true')
    })
    expect(row(/shop/)).not.toHaveAttribute('aria-current')
    expect(screen.queryByRole('button', { name: '创建' })).toBeNull()
    expect(toastSuccess).toHaveBeenCalledWith('项目已创建')
  })

  it('create: clicking a row while creating leaves the create form and selects that row', () => {
    // 回归（评审 M13）：selectRow 必须退出新建态，否则点行后右侧仍是「新建项目」。
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    renderPage()
    fireEvent.click(screen.getAllByRole('button', { name: '新建项目' })[0])
    expect(screen.getByRole('heading', { name: '新建项目' })).toBeTruthy()
    fireEvent.click(row(/zzz/))
    expect(screen.queryByRole('heading', { name: '新建项目' })).toBeNull()
    expect(screen.getByRole('heading', { name: 'zzz' })).toBeTruthy()
    expect(row(/zzz/)).toHaveAttribute('aria-current', 'true')
  })

  it('edit: a change enables 保存 / 放弃更改, the save sends only the diff, success re-baselines', async () => {
    seed([project('p-1', 'shop', { context_files: [{ path: 'docs/keep.md', size: 9 }] })])
    updateProjectMock.mockResolvedValue(project('p-1', 'shop-2', { context_files: [{ path: 'docs/keep.md', size: 9 }] }))
    renderPage()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'shop-2' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateProjectMock).toHaveBeenCalledTimes(1))
    // 改名不发 context_files（data-loss 回归）。
    expect(updateProjectMock.mock.calls[0]).toEqual(['p-1', { name: 'shop-2' }])
    expect(toastSuccess).toHaveBeenCalledWith('项目已保存')
    // 头部标题跟随已保存的名称；按钮回到禁用。
    await waitFor(() => expect(screen.getByRole('heading', { name: 'shop-2' })).toBeTruthy())
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('edit: the response is upserted into the store so a later switch back uses the new baseline', async () => {
    // 回归（PRD D4）：keyed 表单从 prop 取初值；store 里不换新对象的话
    // 「保存后切走再切回」会基于旧基线算 diff。
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    updateProjectMock.mockResolvedValue(project('p-1', 'shop-2'))
    renderPage()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'shop-2' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('项目已保存'))
    fireEvent.click(row(/zzz/))
    fireEvent.click(row(/shop-2/))
    expect(screen.getByLabelText(/^名称/)).toHaveValue('shop-2')
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('edit: a save response that lands after the user switched to 新建 is dropped (typed input survives)', async () => {
    let resolveSave: (p: Project) => void = () => {}
    updateProjectMock.mockReturnValueOnce(
      new Promise<Project>((resolve) => {
        resolveSave = resolve
      }),
    )
    seed([project('p-1', 'shop')])
    renderPage()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(updateProjectMock).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getAllByRole('button', { name: '新建项目' })[0])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'half-typed' } })
    await act(async () => {
      resolveSave(project('p-1', 'renamed'))
      await Promise.resolve()
    })
    expect(screen.getByRole('heading', { name: '新建项目' })).toBeTruthy()
    expect(screen.getByLabelText(/^名称/)).toHaveValue('half-typed')
    expect(row(/shop|renamed/)).not.toHaveAttribute('aria-current')
  })

  it('edit: a 4xx that lands after the user left the row still toasts (global feedback survives the unmount)', async () => {
    updateProjectMock.mockReturnValueOnce(
      new Promise<Project>((_, reject) => setTimeout(() => reject(new ApiError('project root_path already exists', 400)), 0)),
    )
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    renderPage()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    fireEvent.click(row(/zzz/))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('project root_path already exists'))
    expect(screen.getByRole('heading', { name: 'zzz' })).toBeTruthy()
  })

  it('edit: revert restores the loaded values and disables both buttons', () => {
    seed([project('p-1', 'shop')])
    renderPage()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'other' } })
    fireEvent.click(screen.getByRole('button', { name: '放弃更改' }))
    expect(screen.getByLabelText(/^名称/)).toHaveValue('shop')
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
  })

  it('delete: confirms, calls deleteProject and the row stays until the frame', async () => {
    seed([project('p-1', 'shop')])
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除项目 shop' }))
    expect(confirmMock).toHaveBeenCalledTimes(1)
    const opts = confirmMock.mock.calls[0][0] as { title: string; danger: boolean }
    expect(opts.title).toContain('shop')
    expect(opts.danger).toBe(true)
    await waitFor(() => expect(deleteProjectMock).toHaveBeenCalledWith('p-1'))
    expect(toastSuccess).toHaveBeenCalledWith('项目已删除')
    expect(row(/shop/)).toBeTruthy()
  })

  it('delete: a dismissed confirmation does nothing', async () => {
    confirmMock.mockResolvedValue(false)
    seed([project('p-1', 'shop')])
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除项目 shop' }))
    expect(deleteProjectMock).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.getByRole('button', { name: '删除项目 shop' })).toBeEnabled())
  })

  it('delete: the in-flight disable is local to the row — switching rows keeps the other delete button enabled', async () => {
    // 回归（评审 M17）：页面的 remove 必须把请求 Promise 返回给表单，表单才能在
    // 请求期间禁用删除按钮；切到别的行时那个按钮不受影响。
    let resolveDelete: () => void = () => {}
    deleteProjectMock.mockReturnValueOnce(
      new Promise<void>((resolve) => {
        resolveDelete = resolve
      }),
    )
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除项目 shop' }))
    await waitFor(() => expect(deleteProjectMock).toHaveBeenCalledWith('p-1'))
    expect(screen.getByRole('button', { name: '删除项目 shop' })).toBeDisabled()
    fireEvent.click(row(/zzz/))
    expect(screen.getByRole('button', { name: '删除项目 zzz' })).toBeEnabled()
    await act(async () => {
      resolveDelete()
      await Promise.resolve()
    })
    fireEvent.click(row(/shop/))
    expect(screen.getByRole('button', { name: '删除项目 shop' })).toBeEnabled()
  })

  it('delete: a 409 toasts the server message verbatim and keeps the row', async () => {
    deleteProjectMock.mockRejectedValueOnce(new ApiError('project has active tasks', 409))
    seed([project('p-1', 'shop')])
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除项目 shop' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('project has active tasks'))
    expect(row(/shop/)).toBeTruthy()
  })

  it('delete: the ui:project_deleted frame removes the row and falls back to the first (or empty state)', () => {
    seed([project('p-1', 'shop'), project('p-2', 'zzz')])
    renderPage()
    fireEvent.click(row(/zzz/))
    expect(row(/zzz/)).toHaveAttribute('aria-current', 'true')
    act(() => realtimeStore.removeProject('p-2'))
    expect(screen.queryByRole('button', { name: /zzz/ })).toBeNull()
    expect(row(/shop/)).toHaveAttribute('aria-current', 'true')
    expect(screen.getByLabelText(/^名称/)).toHaveValue('shop')
    act(() => realtimeStore.removeProject('p-1'))
    expect(screen.queryByRole('list', { name: '项目 列表' })).toBeNull()
    expect(screen.getAllByText('还没有项目')).toHaveLength(2)
  })

  it('shows the collapsed bar with the create action when the sidebar is folded', () => {
    seed([project('p-1', 'shop')])
    window.localStorage.setItem('nontica.sidebar.projects', JSON.stringify({ width: 280, collapsed: true }))
    renderPage()
    expect(screen.getByRole('button', { name: '展开列表' })).toBeTruthy()
    const bar = screen.getByRole('button', { name: '展开列表' }).closest('div') as HTMLElement
    expect(within(bar).getByRole('button', { name: '新建项目' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')
    expect(row(/shop/)).toBeTruthy()
  })

  it('renders no table and no dialog', () => {
    seed([project('p-1', 'shop')])
    renderPage()
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
