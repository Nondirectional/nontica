// NewTaskDialog component tests: empty prompt blocks submit; success path
// asserts the createTask payload (including the thinking default); context
// file attachments are read through the preload bridge and sent as base64.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within } from '@testing-library/react'
import { NewTaskDialog } from './NewTaskDialog'
import { ToastProvider, ConfirmProvider } from '@non/ui'

// Hoisted: vi.mock factories run before module imports.
const { createTaskMock, bridge, toastError, toastWarning } = vi.hoisted(() => {
  const b64 = (text: string): string => Buffer.from(text, 'utf8').toString('base64')
  return {
    createTaskMock: vi.fn(),
    toastError: vi.fn(),
    toastWarning: vi.fn(),
    bridge: {
      selectDirectory: vi.fn(async () => null),
      selectFiles: vi.fn(async (): Promise<string[]> => []),
      readFileBase64: vi.fn(async (path: string): Promise<{ path: string; size: number; contentBase64: string }> => {
        if (path.endsWith('huge.bin')) throw new Error(`${path} 超过 1 MiB`)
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
    createTask: (input: unknown) => createTaskMock(input),
  }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: (): void => {},
      info: (): void => {},
      warning: toastWarning,
    }),
  }
})

function renderDialog(): void {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <NewTaskDialog open={true} onOpenChange={() => {}} />
      </ConfirmProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  createTaskMock.mockReset()
  createTaskMock.mockResolvedValue({ task_id: 't-new' })
  toastError.mockReset()
  toastWarning.mockReset()
  bridge.selectDirectory.mockReset()
  bridge.selectDirectory.mockResolvedValue(null)
  bridge.selectFiles.mockReset()
  bridge.selectFiles.mockResolvedValue([])
  bridge.pathForDroppedFile.mockClear()
  window.nontica = bridge as unknown as typeof window.nontica
  window.localStorage.clear()
})

afterEach(() => {
  cleanup()
  window.localStorage.clear()
})

describe('NewTaskDialog', () => {
  it('does not call createTask when prompt is empty', () => {
    renderDialog()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    expect(createTaskMock).not.toHaveBeenCalled()
  })

  it('does not submit on Ctrl+Enter with empty prompt', () => {
    renderDialog()
    const textarea = screen.getByLabelText(/任务描述/)
    fireEvent.keyDown(textarea, { key: 'Enter', ctrlKey: true })
    expect(createTaskMock).not.toHaveBeenCalled()
  })

  it('submits via Ctrl+Enter with the payload (thinking defaults to medium)', async () => {
    renderDialog()
    const textarea = screen.getByLabelText(/任务描述/)
    fireEvent.change(textarea, { target: { value: '跑一遍测试' } })
    const cwd = screen.getByLabelText(/工作目录/)
    fireEvent.change(cwd, { target: { value: '/tmp/project' } })
    fireEvent.keyDown(textarea, { key: 'Enter', metaKey: true })
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock).toHaveBeenCalledWith({
      prompt: '跑一遍测试',
      cwd: '/tmp/project',
      agent_id: '',
      model: '',
      thinking_level: 'medium',
    })
  })

  it('carries the model field through submit', async () => {
    renderDialog()
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'do it' } })
    fireEvent.change(screen.getByLabelText(/工作目录/), { target: { value: '/w' } })
    fireEvent.change(screen.getByLabelText(/模型/), { target: { value: 'magpie/auto' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ prompt: 'do it', cwd: '/w', model: 'magpie/auto' })
  })

  it('persists cwd to localStorage after a successful submit', async () => {
    renderDialog()
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'x' } })
    fireEvent.change(screen.getByLabelText(/工作目录/), { target: { value: '/remember/me' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(window.localStorage.getItem('nontica:last-cwd')).toBe('/remember/me')
    })
  })

  it('restores the last cwd when reopened', () => {
    window.localStorage.setItem('nontica:last-cwd', '/last/known')
    renderDialog()
    expect(screen.getByLabelText(/工作目录/)).toHaveValue('/last/known')
  })
})

describe('NewTaskDialog context files', () => {
  function fillPrompt(cwd = '/work/repo'): HTMLElement {
    const textarea = screen.getByLabelText(/任务描述/)
    fireEvent.change(textarea, { target: { value: '用这些文件' } })
    fireEvent.change(screen.getByLabelText(/工作目录/), { target: { value: cwd } })
    return textarea
  }

  it('lists picked files by target path + size and sends them as base64', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/docs/a.txt', '/elsewhere/b.md'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('docs/a.txt')).toBeTruthy()
    expect(within(list).getByText('b.md')).toBeTruthy()
    // 5 bytes "alpha" → "5 B"; 6 bytes "# beta" → "6 B"
    expect(within(list).getByText('5 B')).toBeTruthy()
    expect(within(list).getByText('6 B')).toBeTruthy()
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/work/repo/docs/a.txt')
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/elsewhere/b.md')

    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({
      context_files: [
        { path: 'docs/a.txt', content_base64: Buffer.from('alpha').toString('base64') },
        { path: 'b.md', content_base64: Buffer.from('# beta').toString('base64') },
      ],
    })
  })

  it('removes an entry and drops it from the payload', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/keep.md', '/work/repo/gone.md'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    await within(list).findByText('gone.md')
    fireEvent.click(within(list).getByRole('button', { name: '移除 gone.md' }))
    expect(within(list).queryByText('gone.md')).toBeNull()
    expect(within(list).getByText('keep.md')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    const payload = createTaskMock.mock.calls[0][0] as { context_files: Array<{ path: string }> }
    expect(payload.context_files.map((f) => f.path)).toEqual(['keep.md'])
  })

  it('does not include a context_files key when nothing is attached', async () => {
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).not.toHaveProperty('context_files')
    expect(screen.queryByRole('list', { name: '已添加的上下文文件' })).toBeNull()
  })

  it('toasts a failed read with the file name and keeps the other files', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/ok.md', '/work/repo/huge.bin'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('ok.md')).toBeTruthy()
    expect(within(list).queryByText('huge.bin')).toBeNull()
    await vi.waitFor(() => {
      expect(toastError).toHaveBeenCalledTimes(1)
    })
    expect(String(toastError.mock.calls[0][0])).toContain('/work/repo/huge.bin')
    expect(String(toastError.mock.calls[0][0])).toContain('超过 1 MiB')
  })

  it('accepts dropped files through the preload path helper', async () => {
    renderDialog()
    fillPrompt('/work/repo')
    const zone = screen.getByTestId('new-task-dropzone')
    const file = new File(['x'], 'dropped.txt')
    fireEvent.drop(zone, { dataTransfer: { files: [file] } })
    expect(bridge.pathForDroppedFile).toHaveBeenCalledWith(file)
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('dropped.txt')).toBeTruthy()
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/abs/dropped.txt')
  })

  it('warns when more than 20 files are added at once', async () => {
    const many = Array.from({ length: 23 }, (_, i) => `/work/repo/f${i}.txt`)
    bridge.selectFiles.mockResolvedValue(many)
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    await vi.waitFor(() => {
      expect(within(list).getAllByRole('listitem')).toHaveLength(20)
    })
    expect(toastWarning).toHaveBeenCalledWith('最多 20 个文件，已忽略 3 个')
  })

  it('clears attachments after a successful submit', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/one.md'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    await screen.findByRole('list', { name: '已添加的上下文文件' })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    await vi.waitFor(() => {
      expect(screen.queryByRole('list', { name: '已添加的上下文文件' })).toBeNull()
    })
  })
})
