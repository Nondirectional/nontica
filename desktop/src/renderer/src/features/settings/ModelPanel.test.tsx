// ModelPanel tests (12-11-conversation-title-tool-model): the 设置页「模型」
// module. The value comes from the current workspace (realtime store), save
// PATCHes only { tool_model } — "" clears it — an unknown selector is flagged
// but still savable, a failed save toasts the server message, and no current
// workspace degrades to a disabled panel instead of blocking the page.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { ApiError } from '../../api/client'
import { ModelPanel } from './ModelPanel'
import { realtimeStore } from '../../store/realtime'
import type { Runtime, Workspace } from '../../../../shared/protocol'

const { updateWorkspaceMock, toastError, toastSuccess } = vi.hoisted(() => ({
  updateWorkspaceMock: vi.fn(),
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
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
    updateWorkspace: (id: string, patch: unknown) => updateWorkspaceMock(id, patch),
  }),
}))

// 只 mock useToast（断言失败文案与成功反馈），kit 其余组件保持真实。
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

function workspace(over: Partial<Workspace> = {}): Workspace {
  return {
    id: WID,
    name: 'ws-a',
    created_at: '2026-12-11T00:00:00Z',
    updated_at: '2026-12-11T00:00:00Z',
    ...over,
  }
}

function runtime(over: Partial<Runtime> = {}): Runtime {
  return {
    id: 'rt-1',
    daemon_id: 'd-1',
    provider: 'pi',
    device_name: 'macbook',
    status: 'online',
    max_concurrent_tasks: 2,
    models: [
      {
        id: 'tiny-model',
        name: 'Tiny',
        provider: 'fake',
        api: 'openai',
        reasoning: false,
        context_window: 1000,
        max_tokens: 100,
        input: ['text'],
      },
    ],
    created_at: '2026-12-11T00:00:00Z',
    ...over,
  }
}

function seed(ws: Workspace | null, ...runtimes: Runtime[]): void {
  realtimeStore.reset()
  for (const rt of runtimes) realtimeStore.upsertRuntime(rt)
  if (ws !== null) {
    realtimeStore.upsertWorkspace(ws)
    realtimeStore.setCurrentWorkspace(ws.id)
  }
}

function toolModelSelect(): HTMLElement {
  return screen.getByRole('combobox', { name: '工具模型' })
}

async function pickOption(label: string | RegExp): Promise<void> {
  fireEvent.click(toolModelSelect())
  fireEvent.click(await screen.findByRole('option', { name: label }))
}

beforeEach(() => {
  cleanup()
  updateWorkspaceMock.mockReset()
  toastError.mockReset()
  toastSuccess.mockReset()
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('ModelPanel', () => {
  it('shows the workspace tool model and saves only { tool_model } ("" clears)', async () => {
    seed(workspace({ tool_model: 'fake/tiny-model' }), runtime())
    render(<ModelPanel />)

    expect(toolModelSelect()).toHaveTextContent('tiny-model')
    // Unchanged form: nothing to submit yet.
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    await pickOption('不配置（首行截断兜底）')
    expect(toolModelSelect()).toHaveTextContent('不配置')
    const save = screen.getByRole('button', { name: '保存' })
    expect(save).toBeEnabled()

    updateWorkspaceMock.mockResolvedValue({ ...workspace(), tool_model: '' })
    fireEvent.click(save)
    await waitFor(() => expect(updateWorkspaceMock).toHaveBeenCalledWith(WID, { tool_model: '' }))
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('工具模型已保存'))
    // The saved value becomes the new baseline: the button is disabled again.
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeDisabled())
  })

  it('sets a model and flags a saved selector no online runtime offers', async () => {
    seed(workspace({ tool_model: 'gone/model' }), runtime())
    render(<ModelPanel />)

    expect(toolModelSelect()).toHaveTextContent('（当前值，不在列表中）')
    expect(screen.getByText(/当前在线的 runtime 都没有提供该模型/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    await pickOption(/tiny-model/)
    expect(screen.queryByText(/当前在线的 runtime 都没有提供该模型/)).not.toBeInTheDocument()
    updateWorkspaceMock.mockResolvedValue({ ...workspace(), tool_model: 'fake/tiny-model' })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateWorkspaceMock).toHaveBeenCalledWith(WID, { tool_model: 'fake/tiny-model' }))
  })

  it('flags a saved selector while no runtime list has arrived yet', () => {
    // Same degradation as an unknown selector: the value is kept, the warning
    // explains that no online runtime currently offers it (D3 is decided on
    // the machine that runs the turn, so saving stays allowed).
    seed(workspace({ tool_model: 'fake/tiny-model' }))
    render(<ModelPanel />)

    expect(toolModelSelect()).toHaveTextContent('（当前值，不在列表中）')
    expect(screen.getByText(/当前在线的 runtime 都没有提供该模型/)).toBeInTheDocument()
  })

  it('degrades to a disabled panel when there is no current workspace', () => {
    seed(null)
    render(<ModelPanel />)

    expect(screen.getByRole('heading', { name: '模型' })).toBeInTheDocument()
    expect(screen.getByText(/先选择一个工作区/)).toBeInTheDocument()
    expect(screen.queryByRole('combobox', { name: '工具模型' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('toasts the server message when the save fails', async () => {
    seed(workspace(), runtime())
    render(<ModelPanel />)

    await pickOption(/tiny-model/)
    updateWorkspaceMock.mockRejectedValue(new ApiError('tool_model must be provider/id', 400))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('tool_model must be provider/id'))
    expect(toastSuccess).not.toHaveBeenCalled()
  })
})
