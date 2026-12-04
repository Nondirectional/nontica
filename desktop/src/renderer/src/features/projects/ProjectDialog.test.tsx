// ProjectDialog tests, focused on the edit-mode wire contract: a PATCH sends
// only the changed fields and — because the picker starts empty on edit (the
// API echoes {path, size}, not content) — `context_files` only when the user
// touched the picker. The regression this pins: renaming a project used to
// send `context_files: []` and wipe every saved file on the server.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within } from '@testing-library/react'
import { ProjectDialog } from './ProjectDialog'
import { ToastProvider } from '@non/ui'
import type { Project } from '../../../../shared/protocol'

const { createProjectMock, updateProjectMock, bridge, toastError, toastSuccess } = vi.hoisted(() => {
  const b64 = (text: string): string => Buffer.from(text, 'utf8').toString('base64')
  return {
    createProjectMock: vi.fn(async (_input: unknown): Promise<Record<string, unknown>> => ({ id: 'p-new' })),
    updateProjectMock: vi.fn(
      async (_id: string, _input: unknown): Promise<Record<string, unknown>> => ({ id: 'p-1' }),
    ),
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

function renderDialog(project: Project | null): void {
  render(
    <ToastProvider>
      <ProjectDialog open={true} onOpenChange={() => {}} project={project} />
    </ToastProvider>,
  )
}

function nameInput(): HTMLElement {
  return screen.getByLabelText(/^名称/)
}

beforeEach(() => {
  window.nontica = bridge as unknown as typeof window.nontica
  createProjectMock.mockClear()
  updateProjectMock.mockClear()
  toastError.mockClear()
  toastSuccess.mockClear()
  bridge.selectFiles.mockReset()
  bridge.selectFiles.mockResolvedValue([])
})

afterEach(() => {
  cleanup()
})

describe('ProjectDialog edit mode', () => {
  it('an untouched form keeps 保存 disabled and never PATCHes', () => {
    renderDialog(savedProject())
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByText(/已保存 1 个文件（docs\/keep\.md）/)).toBeInTheDocument()
  })

  it('renaming sends only name — context_files must not be on the wire (data-loss regression)', async () => {
    renderDialog(savedProject())
    fireEvent.change(nameInput(), { target: { value: 'shop-2' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await vi.waitFor(() => {
      expect(updateProjectMock).toHaveBeenCalledTimes(1)
    })
    expect(updateProjectMock.mock.calls[0][0]).toBe('p-1')
    const patch = updateProjectMock.mock.calls[0][1] as Record<string, unknown>
    expect(patch).toEqual({ name: 'shop-2' })
    expect('context_files' in patch).toBe(false)
  })

  it('a relative root_path is explained inline (error takes the hint slot)', () => {
    renderDialog(null)
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: 'relative/x' } })
    // 名称 is still empty, so both fields raise — check the root_path one.
    const alerts = screen.getAllByRole('alert').map((el) => el.textContent)
    expect(alerts).toContain('root_path 必须是绝对路径')
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: '/work/repo' } })
    expect(screen.getAllByRole('alert').map((el) => el.textContent)).not.toContain('root_path 必须是绝对路径')
  })

  it('root_path row: the input shrinks (min-w-0 flex-1) and 「选择目录…」 never wraps (12-04-button-nowrap-shrink-0)', () => {
    renderDialog(null)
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
    renderDialog(savedProject())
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
    renderDialog(savedProject())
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

  it('clearing the default agent sends default_agent_id: ""', async () => {
    renderDialog(savedProject({ default_agent_id: 'ag-1' }))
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
})

describe('ProjectDialog create mode', () => {
  it('requires name and an absolute root_path; sends the full form without context_files when none picked', async () => {
    renderDialog(null)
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
  })

  it('surfaces the server error text when the root_path is a duplicate', async () => {
    createProjectMock.mockRejectedValueOnce(new Error('project root_path already exists'))
    renderDialog(null)
    fireEvent.change(nameInput(), { target: { value: 'repo' } })
    fireEvent.change(screen.getByLabelText(/root_path/), { target: { value: '/work/repo' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(toastError).toHaveBeenCalledWith('project root_path already exists')
    })
  })
})
