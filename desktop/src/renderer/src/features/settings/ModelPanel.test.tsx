// ModelPanel tests: the 设置页「模型」module configures workspace title tool
// models per execution engine. Pi keeps the historical `tool_model`
// (`provider/id`), Codex uses `codex_tool_model` (bare id). Saving sends only
// changed fields ("" clears), options come from online runtimes of that engine,
// and a workspace switch remounts the form so late responses cannot leak.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { act, cleanup, render, screen, fireEvent, waitFor } from '@testing-library/react'
import { ApiError } from '../../api/client'
import type { UpdateWorkspaceInput } from '../../api/client'
import { ModelPanel } from './ModelPanel'
import { realtimeStore } from '../../store/realtime'
import type { Runtime, RuntimeModel, Workspace } from '../../../../shared/protocol'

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
    updateWorkspace: (id: string, patch: UpdateWorkspaceInput) => updateWorkspaceMock(id, patch),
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
const WID_B = '22222222-2222-4222-8222-222222222222'
const T0 = '2026-12-11T00:00:00Z'

function workspace(over: Partial<Workspace> = {}): Workspace {
  return {
    id: WID,
    name: 'ws-a',
    created_at: T0,
    updated_at: T0,
    ...over,
  }
}

function model(id: string, over: Partial<RuntimeModel> = {}): RuntimeModel {
  return {
    id,
    name: id,
    provider: 'openai',
    api: 'openai-responses',
    reasoning: true,
    context_window: 400_000,
    max_tokens: 128_000,
    ...over,
  }
}

function runtime(
  provider: 'pi' | 'codex',
  id: string,
  models: RuntimeModel[] = [],
  over: Partial<Runtime> = {},
): Runtime {
  return {
    id,
    daemon_id: `daemon-${id}`,
    provider,
    device_name: provider === 'pi' ? 'pi-mac' : 'codex-mac',
    status: 'online',
    max_concurrent_tasks: 2,
    models,
    created_at: T0,
    ...over,
  }
}

function seed(ws: Workspace | Workspace[] | null, ...runtimes: Runtime[]): void {
  realtimeStore.reset()
  if (Array.isArray(ws)) {
    for (const item of ws) realtimeStore.upsertWorkspace(item)
    realtimeStore.setCurrentWorkspace(ws[0].id)
  } else if (ws !== null) {
    realtimeStore.upsertWorkspace(ws)
    realtimeStore.setCurrentWorkspace(ws.id)
  }
  for (const rt of runtimes) realtimeStore.upsertRuntime(rt)
}

function piSelect(): HTMLElement {
  return screen.getByRole('combobox', { name: 'Pi 工具模型' })
}

function codexSelect(): HTMLElement {
  return screen.getByRole('combobox', { name: 'Codex 工具模型' })
}

function saveButton(): HTMLElement {
  return screen.getByRole('button', { name: '保存' })
}

async function pick(select: HTMLElement, label: string | RegExp): Promise<void> {
  fireEvent.click(select)
  fireEvent.click(await screen.findByRole('option', { name: label }))
}

function switchToWorkspace(workspaceId: string, runtimes: Runtime[]): void {
  act(() => {
    realtimeStore.setCurrentWorkspace(workspaceId)
    for (const rt of runtimes) realtimeStore.upsertRuntime(rt)
  })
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
  it('keeps the historical Pi tool_model and clears Pi and Codex independently', async () => {
    seed(
      workspace({ tool_model: 'openai/legacy-pi' }),
      runtime('pi', 'rt-pi', [model('legacy-pi')]),
      runtime('codex', 'rt-codex', [model('gpt-5-codex')]),
    )
    render(<ModelPanel />)

    expect(screen.getByText(/仅支持无需凭据的自定义 Responses 服务/)).toBeInTheDocument()
    expect(piSelect()).toHaveTextContent('legacy-pi')
    expect(codexSelect()).toHaveTextContent('不配置')
    expect(saveButton()).toBeDisabled()
    expect(screen.getByText(/仅用于新会话的首轮标题/)).toHaveTextContent(
      /后续建议仍沿用 Agent 的对话模型与「后续建议」开关/,
    )

    await pick(piSelect(), '不配置（首行截断兜底）')
    expect(saveButton()).toBeEnabled()
    updateWorkspaceMock.mockResolvedValueOnce({ ...workspace(), tool_model: '' })
    fireEvent.click(saveButton())
    await waitFor(() => expect(updateWorkspaceMock).toHaveBeenCalledWith(WID, { tool_model: '' }))
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('工具模型已保存'))
    await waitFor(() => expect(piSelect()).toBeEnabled())
    expect(piSelect()).toHaveTextContent('不配置')
    expect(codexSelect()).toHaveTextContent('不配置')
    expect(saveButton()).toBeDisabled()

    await pick(codexSelect(), 'gpt-5-codex · 400K')
    updateWorkspaceMock.mockResolvedValueOnce({
      ...workspace(),
      codex_tool_model: 'gpt-5-codex',
    })
    fireEvent.click(saveButton())
    await waitFor(() =>
      expect(updateWorkspaceMock).toHaveBeenLastCalledWith(WID, {
        codex_tool_model: 'gpt-5-codex',
      }),
    )
    await waitFor(() => expect(codexSelect()).toBeEnabled())
    expect(codexSelect()).toHaveTextContent('gpt-5-codex')

    await pick(codexSelect(), '不配置（首行截断兜底）')
    updateWorkspaceMock.mockResolvedValueOnce({
      ...workspace(),
      codex_tool_model: '',
    })
    fireEvent.click(saveButton())
    await waitFor(() =>
      expect(updateWorkspaceMock).toHaveBeenLastCalledWith(WID, { codex_tool_model: '' }),
    )
    expect(piSelect()).toHaveTextContent('不配置')
    expect(codexSelect()).toHaveTextContent('不配置')
  })

  it('uses online same-engine models with Pi provider/id and Codex bare ids, even when selectors collide', async () => {
    const runtimes = [
      runtime('pi', 'rt-pi', [model('shared')]),
      runtime('codex', 'rt-codex', [model('shared'), model('openai/shared')]),
      runtime('pi', 'rt-pi-offline', [model('offline-pi')], {
        status: 'offline',
        device_name: 'pi-offline',
      }),
      runtime('codex', 'rt-codex-offline', [model('offline-codex')], {
        status: 'offline',
        device_name: 'codex-offline',
      }),
    ]
    seed(workspace(), ...runtimes)
    render(<ModelPanel />)

    fireEvent.click(piSelect())
    expect(await screen.findByRole('option', { name: 'shared · 400K' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /offline-pi/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('option', { name: 'shared · 400K' }))

    updateWorkspaceMock.mockResolvedValueOnce({ ...workspace(), tool_model: 'openai/shared' })
    fireEvent.click(saveButton())
    await waitFor(() =>
      expect(updateWorkspaceMock).toHaveBeenLastCalledWith(WID, { tool_model: 'openai/shared' }),
    )
    await waitFor(() => expect(codexSelect()).toBeEnabled())

    fireEvent.click(codexSelect())
    expect(await screen.findByRole('option', { name: 'shared · 400K' })).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'openai/shared · 400K' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /offline-codex/ })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('option', { name: 'shared · 400K' }))

    updateWorkspaceMock.mockResolvedValueOnce({
      ...workspace(),
      tool_model: 'openai/shared',
      codex_tool_model: 'shared',
    })
    fireEvent.click(saveButton())
    await waitFor(() =>
      expect(updateWorkspaceMock).toHaveBeenLastCalledWith(WID, { codex_tool_model: 'shared' }),
    )
    await waitFor(() => expect(codexSelect()).toBeEnabled())
    expect(piSelect()).toHaveTextContent('shared · 400K')
    expect(codexSelect()).toHaveTextContent('shared · 400K')

    // Pi's stored selector `openai/shared` collides with this Codex bare id.
    await pick(codexSelect(), 'openai/shared · 400K')
    updateWorkspaceMock.mockResolvedValueOnce({
      ...workspace(),
      tool_model: 'openai/shared',
      codex_tool_model: 'openai/shared',
    })
    fireEvent.click(saveButton())
    await waitFor(() =>
      expect(updateWorkspaceMock).toHaveBeenLastCalledWith(WID, {
        codex_tool_model: 'openai/shared',
      }),
    )
    expect(piSelect()).toHaveTextContent('shared · 400K')
    expect(codexSelect()).toHaveTextContent('openai/shared · 400K')
  })

  it('flags each engine missing from online runtimes while keeping it savable', async () => {
    seed(
      workspace({ tool_model: 'openai/gone-pi', codex_tool_model: 'gone-codex' }),
      runtime('pi', 'rt-pi', [model('other-pi')]),
      runtime('codex', 'rt-codex', [model('other-codex')]),
    )
    render(<ModelPanel />)

    expect(piSelect()).toHaveTextContent('openai/gone-pi（当前值，不在列表中）')
    expect(codexSelect()).toHaveTextContent('gone-codex（当前值，不在列表中）')
    expect(screen.getByText(/在线的 Pi 执行机都没有提供该模型/)).toBeInTheDocument()
    expect(screen.getByText(/在线的 Codex 执行机都没有提供该模型/)).toBeInTheDocument()
    expect(piSelect()).toBeEnabled()
    expect(codexSelect()).toBeEnabled()
    expect(saveButton()).toBeDisabled()

    await pick(piSelect(), '不配置（首行截断兜底）')
    updateWorkspaceMock.mockResolvedValueOnce({
      ...workspace(),
      tool_model: '',
      codex_tool_model: 'gone-codex',
    })
    fireEvent.click(saveButton())
    await waitFor(() => expect(updateWorkspaceMock).toHaveBeenCalledWith(WID, { tool_model: '' }))
    expect(codexSelect()).toHaveTextContent('gone-codex（当前值，不在列表中）')
  })

  it('disables both selects with engine-specific hints when no online runtime reports models', () => {
    seed(
      workspace(),
      runtime('pi', 'rt-pi', [model('offline-pi')], { status: 'offline' }),
      runtime('codex', 'rt-codex', [model('offline-codex')], { status: 'offline' }),
    )
    render(<ModelPanel />)

    expect(piSelect()).toBeDisabled()
    expect(codexSelect()).toBeDisabled()
    expect(
      screen.getByText('当前没有在线 Pi 执行机提供模型列表，稍后刷新再选'),
    ).toBeInTheDocument()
    expect(
      screen.getByText('当前没有在线 Codex 执行机提供模型列表，稍后刷新再选'),
    ).toBeInTheDocument()
  })

  it('degrades to a disabled panel when there is no current workspace', () => {
    seed(null)
    render(<ModelPanel />)

    expect(screen.getByRole('heading', { name: '模型' })).toBeInTheDocument()
    expect(screen.getByText(/先选择一个工作区/)).toBeInTheDocument()
    expect(screen.queryByRole('combobox', { name: 'Pi 工具模型' })).not.toBeInTheDocument()
    expect(screen.queryByRole('combobox', { name: 'Codex 工具模型' })).not.toBeInTheDocument()
    expect(saveButton()).toBeDisabled()
  })

  it('toasts the server message when saving fails and keeps the draft for retry', async () => {
    seed(
      workspace(),
      runtime('codex', 'rt-codex', [model('gpt-5-codex')]),
    )
    render(<ModelPanel />)

    await pick(codexSelect(), 'gpt-5-codex · 400K')
    updateWorkspaceMock.mockRejectedValueOnce(
      new ApiError('codex_tool_model must be a bare model id', 400),
    )
    fireEvent.click(saveButton())
    await waitFor(() =>
      expect(toastError).toHaveBeenCalledWith('codex_tool_model must be a bare model id'),
    )
    expect(toastSuccess).not.toHaveBeenCalled()
    expect(codexSelect()).toHaveTextContent('gpt-5-codex')
    expect(saveButton()).toBeEnabled()
  })

  it('remounts on workspace switch and drops a late response from the old workspace', async () => {
    const wsA = workspace({
      id: WID,
      name: 'ws-a',
      tool_model: 'openai/pi-a',
      codex_tool_model: 'codex-a',
    })
    const wsB = workspace({
      id: WID_B,
      name: 'ws-b',
      tool_model: 'openai/pi-b',
      codex_tool_model: 'codex-b',
    })
    const runtimes = [
      runtime('pi', 'rt-pi', [model('pi-a'), model('pi-b'), model('pi-c')]),
      runtime('codex', 'rt-codex', [model('codex-a'), model('codex-b')]),
    ]
    seed([wsA, wsB], ...runtimes)
    render(<ModelPanel />)

    expect(piSelect()).toHaveTextContent('pi-a')
    expect(codexSelect()).toHaveTextContent('codex-a')

    let resolveA: (updated: Workspace) => void = () => {}
    let resolveB: (updated: Workspace) => void = () => {}
    const requestA = new Promise<Workspace>((resolve) => {
      resolveA = resolve
    })
    const requestB = new Promise<Workspace>((resolve) => {
      resolveB = resolve
    })
    updateWorkspaceMock.mockReturnValueOnce(requestA).mockReturnValueOnce(requestB)

    await pick(piSelect(), 'pi-c · 400K')
    fireEvent.click(saveButton())
    expect(updateWorkspaceMock).toHaveBeenCalledWith(WID, { tool_model: 'openai/pi-c' })
    expect(piSelect()).toBeDisabled()
    expect(codexSelect()).toBeDisabled()

    switchToWorkspace(WID_B, runtimes)
    expect(piSelect()).toHaveTextContent('pi-b')
    expect(codexSelect()).toHaveTextContent('codex-b')
    expect(piSelect()).toBeEnabled()
    expect(codexSelect()).toBeEnabled()
    expect(saveButton()).toBeDisabled()

    await pick(piSelect(), 'pi-a · 400K')
    fireEvent.click(saveButton())
    expect(updateWorkspaceMock).toHaveBeenLastCalledWith(WID_B, { tool_model: 'openai/pi-a' })
    expect(piSelect()).toBeDisabled()

    await act(async () => {
      resolveA({ ...wsA, tool_model: 'openai/pi-c' })
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(piSelect()).toHaveTextContent('pi-a')
    expect(codexSelect()).toHaveTextContent('codex-b')
    expect(piSelect()).toBeDisabled()
    expect(toastSuccess).not.toHaveBeenCalled()

    await act(async () => {
      resolveB({ ...wsB, tool_model: 'openai/pi-a' })
      await Promise.resolve()
      await Promise.resolve()
    })
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('工具模型已保存'))
    await waitFor(() => expect(piSelect()).toBeEnabled())
    expect(piSelect()).toHaveTextContent('pi-a')
    expect(codexSelect()).toHaveTextContent('codex-b')
    expect(saveButton()).toBeDisabled()
  })

  it('keeps an unsaved draft when the same workspace receives an unrelated update', async () => {
    const initial = workspace({ tool_model: 'openai/pi-a' })
    seed(
      initial,
      runtime('pi', 'rt-pi', [model('pi-a'), model('pi-b')]),
    )
    render(<ModelPanel />)

    await pick(piSelect(), 'pi-b · 400K')
    act(() => {
      realtimeStore.upsertWorkspace({
        ...initial,
        tool_model: 'openai/pi-a',
        name: 'ws-renamed',
        updated_at: '2026-12-12T00:00:00Z',
      })
    })
    expect(piSelect()).toHaveTextContent('pi-b')
    expect(saveButton()).toBeEnabled()
  })
})
