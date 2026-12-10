// ProjectForm tests: the wire contract moved over from the dialog era
// (ProjectDialog.test.tsx) — an edit sends only the changed fields, and
// because the picker starts empty on edit (the API echoes {path, size}, not
// content) `context_files` only goes out when the user touched the picker.
// The regression this pins: renaming a project used to send `context_files:
// []` and wipe every saved file on the server.
//
// Embedded-form additions (12-10-projects-master-detail): success calls
// `onSaved(response)` and re-baselines from the server's response — including
// the saved-file hint, the touched flag and the picker — so the next save
// does not resend what was just committed.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within } from '@testing-library/react'
import { ToastProvider } from '@non/ui'
import { ProjectForm } from './ProjectForm'
import { realtimeStore } from '../../store/realtime'
import type { Project } from '../../../../shared/protocol'

const { createProjectMock, updateProjectMock, bridge, toastError, toastSuccess } = vi.hoisted(() => {
  const b64 = (text: string): string => Buffer.from(text, 'utf8').toString('base64')
  return {
    createProjectMock: vi.fn(),
    updateProjectMock: vi.fn(),
    toastError: vi.fn(),
    toastSuccess: vi.fn(),
    bridge: {
      selectDirectory: vi.fn(async () => null),
      selectFiles: vi.fn(async (): Promise<string[]> => []),
      readFileBase64: vi.fn(async (path: string): Promise<{ path: string; size: number; contentBase64: string }> => {
        const text = path.endsWith('b.md') ? '# beta' : 'alpha'
        return { path, size: text.length, contentBase64: b64(text) }
      }),
      pathForDroppedFile: vi.fn((file: File) => `/abs/${file.name}`),
    },
  }
})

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
    updateProject: (id: string, input: unknown) => updateProjectMock(id, input),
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
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

function savedProject(overrides: Partial<Project> = {}): Project {
  return {
    id: 'p-1',
    workspace_id: WID,
    name: 'shop',
    root_path: '/work/shop',
    default_agent_id: null,
    instruction: '',
    context_files: [{ path: 'docs/keep.md', size: 9 }],
    created_at: '2026-11-29T00:00:00Z',
    updated_at: '2026-11-29T00:00:00Z',
    ...overrides,
  }
}

function renderEdit(project: Project, onSaved = vi.fn()): ReturnType<typeof render> {
  return render(
    <ToastProvider>
      <ProjectForm mode="edit" project={project} onSaved={onSaved} />
    </ToastProvider>,
  )
}

function renderCreate(onSaved = vi.fn(), onCancel = vi.fn()): ReturnType<typeof render> {
  return render(
    <ToastProvider>
      <ProjectForm mode="create" project={null} onSaved={onSaved} onCancel={onCancel} />
    </ToastProvider>,
  )
}

function nameInput(): HTMLElement {
  return screen.getByLabelText(/^名称/)
}

beforeEach(() => {
  cleanup()
  window.nontica = bridge as unknown as typeof window.nontica
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  createProjectMock.mockClear()
  updateProjectMock.mockClear()
  toastError.mockClear()
  toastSuccess.mockClear()
  bridge.selectFiles.mockReset()
  bridge.selectFiles.mockResolvedValue([])
  // 默认响应 = 载入的对象本身（未改字段的回显）。
  updateProjectMock.mockImplementation(async () => savedProject())
  createProjectMock.mockImplementation(async (input: { name: string; root_path: string }) =>
    savedProject({ id: 'p-new', name: input.name, root_path: input.root_path, context_files: [] }),
  )
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('ProjectForm edit mode', () => {
  it('an untouched form keeps 保存 / 放弃更改 disabled and never PATCHes', () => {
    renderEdit(savedProject())
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
    expect(screen.getByText(/已保存 1 个文件（docs\/keep\.md）/)).toBeInTheDocument()
    expect(updateProjectMock).not.toHaveBeenCalled()
  })

  it('renaming sends only name — context_files must not be on the wire (data-loss regression)', async () => {
    renderEdit(savedProject())
    fireEvent.change(nameInput(), { target: { value: 'shop-2' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(updateProjectMock).toHaveBeenCalledTimes(1)
    })
    expect(updateProjectMock.mock.calls[0][0]).toBe('p-1')
    expect(updateProjectMock.mock.calls[0][1]).toEqual({ name: 'shop-2' })
  })

  it('a relative root_path is explained inline (error takes the hint slot)', () => {
    renderEdit(savedProject())
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: 'relative/x' } })
    expect(screen.getByText('root_path 必须是绝对路径')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('root_path row: the input shrinks (min-w-0 flex-1) and 「选择目录…」 never wraps (12-04-button-nowrap-shrink-0)', () => {
    renderCreate()
    const input = screen.getByLabelText(/root_path/)
    expect(input).toHaveClass('min-w-0', 'flex-1')
    // The no-wrap / no-shrink guarantee lives in the kit's Button base classes
    // (v0.7.1), not per call site — jsdom cannot lay out, so the class names
    // are the contract.
    const pick = screen.getByRole('button', { name: '选择目录…' })
    expect(pick).toHaveClass('shrink-0', 'whitespace-nowrap')
  })

  it('touching the picker replaces the list with what it shows (saved files are not re-sent)', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/shop/docs/new.md'])
    renderEdit(savedProject())
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('docs/new.md')).toBeTruthy()
    // The hint about saved files disappears once the list is going to change.
    expect(screen.queryByText(/已保存 1 个文件/)).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(updateProjectMock).toHaveBeenCalledTimes(1)
    })
    const patch = updateProjectMock.mock.calls[0][1] as Record<string, unknown>
    expect(patch).toEqual({
      context_files: [{ path: 'docs/new.md', content_base64: Buffer.from('alpha').toString('base64') }],
    })
  })

  it('adding then removing every file is an explicit clear (context_files: [])', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/shop/docs/new.md'])
    renderEdit(savedProject())
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    await screen.findByRole('button', { name: '移除 docs/new.md' })
    fireEvent.click(screen.getByRole('button', { name: '移除 docs/new.md' }))
    // Still submittable: the user's intent is "replace with nothing".
    const save = screen.getByRole('button', { name: '保存' })
    expect(save).not.toBeDisabled()
    fireEvent.click(save)
    await vi.waitFor(() => {
      expect(updateProjectMock).toHaveBeenCalledTimes(1)
    })
    expect(updateProjectMock.mock.calls[0][1]).toEqual({ context_files: [] })
  })

  it('dropping a file onto the dropzone is a touch (sends the list even when a field did not change)', async () => {
    // 回归（评审 M9）：onDrop 必须置位 filesTouched——这是 context_files 的唯一触发。
    bridge.selectFiles.mockResolvedValue([]) // 拖放不走 selectFiles
    bridge.pathForDroppedFile.mockImplementation((file: File) => `/work/shop/docs/${file.name}`)
    renderEdit(savedProject())
    const zone = screen.getByTestId('project-dropzone')
    const file = new File(['# dropped'], 'dropped.md', { type: 'text/markdown' })
    const dt = { files: [file] }
    const dropEvent = new Event('drop', { bubbles: true })
    Object.defineProperty(dropEvent, 'dataTransfer', { value: dt })
    fireEvent(zone, dropEvent)
    await screen.findByRole('button', { name: '移除 docs/dropped.md' })
    // 没改任何字段，但列表变了 → 保存可用。
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(updateProjectMock).toHaveBeenCalledTimes(1)
    })
    expect(updateProjectMock.mock.calls[0][1]).toEqual({
      context_files: [{ path: 'docs/dropped.md', content_base64: Buffer.from('alpha').toString('base64') }],
    })
  })

  it('clearing the default agent sends default_agent_id: ""', async () => {
    renderEdit(savedProject({ default_agent_id: 'ag-1' }))
    const agent = screen.getByRole('combobox', { name: '默认 Agent' })
    // Radix Select in jsdom: open and pick the 不指定 item through keyboard.
    fireEvent.keyDown(agent, { key: 'ArrowDown' })
    const none = await screen.findByRole('option', { name: '不指定' })
    fireEvent.click(none)
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(updateProjectMock).toHaveBeenCalledTimes(1)
    })
    expect(updateProjectMock.mock.calls[0][1]).toEqual({ default_agent_id: '' })
  })

  it('a successful save re-baselines from the server response, hands it to onSaved, and re-arms the picker', async () => {
    // 服务端把名字规范化了（去掉了首尾空格）并回显了上下文文件列表。
    const responded = savedProject({
      name: 'shop-2',
      instruction: '规范',
      context_files: [{ path: 'docs/new.md', size: 5 }],
    })
    updateProjectMock.mockImplementation(async () => responded)
    const onSaved = vi.fn()
    bridge.selectFiles.mockResolvedValue(['/work/shop/docs/new.md'])
    renderEdit(savedProject(), onSaved)
    fireEvent.change(nameInput(), { target: { value: 'shop-2  ' } })
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    await screen.findByRole('button', { name: '移除 docs/new.md' })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(onSaved).toHaveBeenCalledTimes(1)
    })
    expect(onSaved).toHaveBeenCalledWith(responded)
    expect(toastSuccess).toHaveBeenCalledWith('项目已保存')
    // 以响应为新基线：名称输入框是规范化后的值。
    expect(nameInput()).toHaveValue('shop-2')
    // 选择器清空、touched 复位：提示回到「已保存」态，两个按钮再次禁用
    // （再点保存不会把刚提交的列表重发一遍）。
    expect(screen.queryByRole('list', { name: '已添加的上下文文件' })).not.toBeInTheDocument()
    expect(screen.getByText(/已保存 1 个文件（docs\/new\.md）/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
  })

  it('a 4xx toasts the server message verbatim and keeps the form value', async () => {
    updateProjectMock.mockRejectedValueOnce(new Error('project root_path already exists'))
    renderEdit(savedProject())
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: '/work/other' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(toastError).toHaveBeenCalledWith('project root_path already exists')
    })
    expect(screen.getByLabelText(/root_path/)).toHaveValue('/work/other')
    expect(screen.getByRole('button', { name: '保存' })).not.toBeDisabled()
  })

  it('放弃更改 restores the loaded values and disables both buttons', () => {
    renderEdit(savedProject())
    fireEvent.change(nameInput(), { target: { value: 'other' } })
    fireEvent.click(screen.getByRole('button', { name: '放弃更改' }))
    expect(nameInput()).toHaveValue('shop')
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
  })

  it('edit renders the delete button only when onDelete is given and holds it disabled while the request is in flight', async () => {
    let release: () => void = (): void => {}
    const onDelete = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          release = resolve
        }),
    )
    render(
      <ToastProvider>
        <ProjectForm mode="edit" project={savedProject()} onSaved={vi.fn()} onDelete={onDelete} />
      </ToastProvider>,
    )
    const del = screen.getByRole('button', { name: '删除项目 shop' })
    fireEvent.click(del)
    expect(onDelete).toHaveBeenCalledTimes(1)
    expect(del).toBeDisabled()
    release()
    await vi.waitFor(() => {
      expect(del).not.toBeDisabled()
    })
  })

  it('edit without onDelete renders no delete button', () => {
    renderEdit(savedProject())
    expect(screen.queryByRole('button', { name: /^删除项目/ })).not.toBeInTheDocument()
  })
})

describe('ProjectForm create mode', () => {
  it('requires name and an absolute root_path; sends the full form without context_files when none picked', async () => {
    const onSaved = vi.fn()
    renderCreate(onSaved)
    const create = screen.getByRole('button', { name: '创建' })
    expect(create).toBeDisabled()
    fireEvent.change(nameInput(), { target: { value: 'repo' } })
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: 'relative/x' } })
    expect(create).toBeDisabled()
    expect(screen.getByText('root_path 必须是绝对路径')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: '/work/repo' } })
    expect(create).not.toBeDisabled()
    fireEvent.click(create)
    await vi.waitFor(() => {
      expect(createProjectMock).toHaveBeenCalledTimes(1)
    })
    expect(createProjectMock.mock.calls[0][0]).toEqual({
      name: 'repo',
      root_path: '/work/repo',
      default_agent_id: '',
      instruction: '',
    })
    expect(toastSuccess).toHaveBeenCalledWith('项目已创建')
    // 页面从响应拿到完整对象（它要 upsert + select）。
    expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'p-new', name: 'repo', root_path: '/work/repo' }))
  })

  it('create mode shows 取消 instead of 放弃更改 / 删除 and calls onCancel', () => {
    const onCancel = vi.fn()
    renderCreate(vi.fn(), onCancel)
    expect(screen.getByRole('button', { name: '取消' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '放弃更改' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^删除项目/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    expect(onCancel).toHaveBeenCalledTimes(1)
  })

  it('surfaces the server error text when the root_path is a duplicate', async () => {
    createProjectMock.mockRejectedValueOnce(new Error('project root_path already exists'))
    renderCreate()
    fireEvent.change(nameInput(), { target: { value: 'repo' } })
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: '/work/repo' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(toastError).toHaveBeenCalledWith('project root_path already exists')
    })
  })
})
