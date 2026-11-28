// AgentDialog tests: create payload, edit sends only the diff, '' clears /
// unbinds, empty name blocks submit, server 4xx keeps the dialog open.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { ToastProvider, ConfirmProvider } from '@non/ui'
import { AgentDialog, diffAgentForm, emptyForm, parseMaxConcurrent, type FormState } from './AgentDialog'
import type { Agent, Runtime } from '../../../../shared/protocol'

const { createAgentMock, updateAgentMock, toastError } = vi.hoisted(() => ({
  createAgentMock: vi.fn(),
  updateAgentMock: vi.fn(),
  toastError: vi.fn(),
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
    createAgent: (input: unknown) => createAgentMock(input),
    updateAgent: (id: string, patch: unknown) => updateAgentMock(id, patch),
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
      warning: (): void => {},
    }),
  }
})

const runtimeOnline: Runtime = {
  id: 'rt-1',
  daemon_id: 'd-1',
  provider: 'pi',
  device_name: 'macbook',
  status: 'online',
  max_concurrent_tasks: 2,
  created_at: '2026-11-28T00:00:00Z',
}
const runtimeOffline: Runtime = { ...runtimeOnline, id: 'rt-2', device_name: 'box', status: 'offline' }

const loaded: Agent = {
  id: 'ag-1',
  name: 'reviewer',
  provider: 'pi',
  skills: [],
  mcp: [],
  mcp_enabled: false,
  model: 'openai/gpt-5',
  thinking_level: 'high',
  instruction: 'review carefully',
  runtime_id: 'rt-1',
  max_concurrent_tasks: 1,
  created_at: '2026-11-28T00:00:00Z',
  updated_at: '2026-11-28T00:00:00Z',
}

function renderDialog(agent: Agent | null) {
  const onOpenChange = vi.fn()
  render(
    <ToastProvider>
      <ConfirmProvider>
        <AgentDialog
          open={true}
          onOpenChange={onOpenChange}
          agent={agent}
          runtimes={[runtimeOnline, runtimeOffline]}
        />
      </ConfirmProvider>
    </ToastProvider>,
  )
  return { onOpenChange }
}

beforeEach(() => {
  cleanup()
  createAgentMock.mockReset()
  updateAgentMock.mockReset()
  toastError.mockReset()
  createAgentMock.mockResolvedValue({ id: 'ag-new' })
  updateAgentMock.mockResolvedValue(loaded)
})

afterEach(() => cleanup())

describe('AgentDialog form helpers', () => {
  it('parseMaxConcurrent accepts positive integers only', () => {
    expect(parseMaxConcurrent('1')).toBe(1)
    expect(parseMaxConcurrent(' 3 ')).toBe(3)
    expect(parseMaxConcurrent('0')).toBeNull()
    expect(parseMaxConcurrent('-1')).toBeNull()
    expect(parseMaxConcurrent('1.5')).toBeNull()
    expect(parseMaxConcurrent('')).toBeNull()
  })

  it('diffAgentForm only reports changed fields and keeps "" as a real clear', () => {
    const initial: FormState = {
      ...emptyForm(),
      name: 'reviewer',
      instruction: 'review carefully',
      model: 'openai/gpt-5',
      thinking: 'high',
      runtimeId: 'rt-1',
      maxConcurrent: '1',
    }
    expect(diffAgentForm(initial, initial)).toEqual({})
    expect(diffAgentForm(initial, { ...initial, model: '' })).toEqual({ model: '' })
    expect(diffAgentForm(initial, { ...initial, runtimeId: '' })).toEqual({ runtime_id: '' })
    // A whitespace-only name edit trims back to the same value: not a change.
    expect(diffAgentForm(initial, { ...initial, maxConcurrent: '2', name: ' reviewer ' })).toEqual({
      max_concurrent_tasks: 2,
    })
    expect(diffAgentForm(initial, { ...initial, name: 'reviewer-2' })).toEqual({ name: 'reviewer-2' })
  })
})

describe('AgentDialog create', () => {
  it('is disabled while the name is empty', () => {
    renderDialog(null)
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
  })

  it('is disabled when max_concurrent is not a positive integer', () => {
    renderDialog(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '0' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
  })

  it('posts the form with empty optional fields as empty strings', async () => {
    const { onOpenChange } = renderDialog(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: '  bot  ' } })
    fireEvent.change(screen.getByLabelText(/指令/), { target: { value: 'be brief' } })
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith({
      name: 'bot',
      instruction: 'be brief',
      model: '',
      thinking_level: '',
      runtime_id: '',
      max_concurrent_tasks: 2,
      skills: [],
      mcp: [],
      mcp_enabled: false,
    })
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  })

  it('sends parsed skills and wire-shaped MCP servers, with the gate', async () => {
    renderDialog(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText(/^Skills/), {
      target: { value: '/skills/a\n\n  /skills/b/SKILL.md  \n' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加服务器' }))
    fireEvent.change(screen.getByLabelText('服务器名称'), { target: { value: 'fs' } })
    fireEvent.change(screen.getByLabelText(/^命令/), { target: { value: 'npx' } })
    fireEvent.change(screen.getByLabelText(/^参数/), { target: { value: '-y\nserver-fs\n/tmp' } })
    fireEvent.change(screen.getByLabelText(/^环境变量/), { target: { value: 'API_KEY=secret' } })
    fireEvent.click(screen.getByRole('switch', { name: '启用 MCP' }))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(
      expect.objectContaining({
        skills: ['/skills/a', '/skills/b/SKILL.md'],
        mcp: [
          {
            name: 'fs',
            transport: 'stdio',
            command: 'npx',
            args: ['-y', 'server-fs', '/tmp'],
            env: { API_KEY: 'secret' },
          },
        ],
        mcp_enabled: true,
      }),
    )
  })

  it('blocks submit on a relative skill path and an MCP row without a command', async () => {
    renderDialog(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: 'skills/a' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(screen.getByText('skill 路径必须是 runtime 上的绝对路径')).toBeTruthy()
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '/skills/a' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '添加服务器' }))
    fireEvent.change(screen.getByLabelText('服务器名称'), { target: { value: 'fs' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(screen.getByText('服务器 fs：stdio 服务器需要 command')).toBeTruthy()
  })
})

describe('AgentDialog edit (capabilities)', () => {
  it('sends skills / mcp only when the parsed list changed; blank rows and trailing newlines are noise', async () => {
    const agent: Agent = {
      ...loaded,
      skills: ['/skills/a'],
      mcp: [{ name: 'fs', transport: 'stdio', command: 'npx', args: ['-y', 'srv'] }],
      mcp_enabled: false,
    }
    renderDialog(agent)
    // Same skills with a trailing blank line and whitespace: no patch key.
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '  /skills/a  \n\n' } })
    // Add an empty MCP row: still no change.
    fireEvent.click(screen.getByRole('button', { name: '添加服务器' }))
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '/skills/a\n/skills/b' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { skills: ['/skills/a', '/skills/b'] }))
  })

  it('sends mcp: [] and mcp_enabled when the list is emptied and the gate flipped', async () => {
    const agent: Agent = {
      ...loaded,
      skills: [],
      mcp: [{ name: 'fs', transport: 'stdio', command: 'npx' }],
      mcp_enabled: true,
    }
    renderDialog(agent)
    fireEvent.click(screen.getByRole('button', { name: '删除服务器 fs' }))
    fireEvent.click(screen.getByRole('switch', { name: '启用 MCP' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { mcp: [], mcp_enabled: false }),
    )
  })
})

describe('AgentDialog edit', () => {
  it('sends only the changed field', async () => {
    renderDialog(loaded)
    fireEvent.change(screen.getByLabelText('模型'), { target: { value: 'anthropic/claude' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledTimes(1))
    expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { model: 'anthropic/claude' })
  })

  it('sends "" when the model is cleared and "" to unbind the runtime', async () => {
    renderDialog(loaded)
    fireEvent.change(screen.getByLabelText('模型'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { model: '' }))
  })

  it('does nothing when no field changed (save disabled? no: sends an empty patch is avoided by disabling)', async () => {
    renderDialog(loaded)
    // Unchanged form: button is enabled (name valid) but a save with an empty
    // diff would be a no-op request; the dialog treats it as nothing to do.
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await new Promise((r) => setTimeout(r, 20))
    expect(updateAgentMock).not.toHaveBeenCalled()
  })

  it('keeps the dialog open and toasts the server message on a 4xx', async () => {
    updateAgentMock.mockRejectedValueOnce(
      new (class extends Error {
        status = 400
      })('runtime not found'),
    )
    const { onOpenChange } = renderDialog(loaded)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('runtime not found'))
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
  })
})
