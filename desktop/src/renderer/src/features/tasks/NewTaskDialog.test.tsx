// NewTaskDialog component tests: empty prompt blocks submit; success path
// asserts the createTask payload (including the thinking default).

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { NewTaskDialog } from './NewTaskDialog'
import { ToastProvider, ConfirmProvider } from '@non/ui'

// Hoisted: vi.mock factories run before module imports.
const { createTaskMock } = vi.hoisted(() => ({
  createTaskMock: vi.fn(),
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
    createTask: (input: unknown) => createTaskMock(input),
  }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: (): void => {},
      success: (): void => {},
      info: (): void => {},
      warning: (): void => {},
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
