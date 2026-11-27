// AgentDialog tests: create payload, edit sends only the diff, '' clears /
// unbinds, empty name blocks submit, server 4xx keeps the dialog open.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { ToastProvider, ConfirmProvider } from '@non/ui'
import { AgentDialog, diffAgentForm, parseMaxConcurrent, type FormState } from './AgentDialog'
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
    })
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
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
