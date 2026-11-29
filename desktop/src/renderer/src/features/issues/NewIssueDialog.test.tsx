// NewIssueDialog tests: the create payload, the empty-title guard, and that a
// created issue becomes the selected one (so the detail pane opens on it).

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ConfirmProvider, ToastProvider } from '@non/ui'
import { NewIssueDialog } from './NewIssueDialog'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Issue } from '../../../../shared/protocol'

const { api, toast } = vi.hoisted(() => ({
  api: { createIssue: vi.fn(), listAgents: vi.fn() },
  toast: { error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() },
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
  getApi: () => api,
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return { ...actual, useToast: () => toast }
})

const agent: Agent = {
  id: 'a1',
  name: 'coder',
  provider: 'pi',
  max_concurrent_tasks: 1,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  created_at: '2026-11-28T10:00:00Z',
  updated_at: '2026-11-28T10:00:00Z',
}

const ninoAgent: Agent = {
  ...agent,
  id: 'a-nino',
  name: 'Nino',
  system_key: 'nino',
}

// Radix Select is not a native <select>: open the trigger with ArrowDown,
// move to the option, confirm with Enter.
function selectCombobox(label: string, option: string): void {
  const trigger = screen.getByLabelText(label)
  trigger.focus()
  fireEvent.keyDown(trigger, { key: 'ArrowDown' })
  const item = screen.getByRole('option', { name: option })
  fireEvent.keyDown(item, { key: 'Enter' })
}

function renderDialog(): void {
  realtimeStore.upsertAgent(agent)
  render(
    <ToastProvider>
      <ConfirmProvider>
        <NewIssueDialog open onOpenChange={() => {}} />
      </ConfirmProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  localStorage.clear()
  api.createIssue.mockReset()
  api.createIssue.mockResolvedValue({
    id: 'i-new',
    title: '新需求',
    description: '',
    status: 'open',
    cwd: '/repo',
    created_at: '2026-11-28T10:00:00Z',
    updated_at: '2026-11-28T10:00:00Z',
  } satisfies Issue)
  Object.values(toast).forEach((fn) => fn.mockClear())
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('NewIssueDialog', () => {
  it('defaults the agent to Nino when the store has the workspace agent', async () => {
    realtimeStore.upsertAgent(ninoAgent)
    render(
      <ToastProvider>
        <ConfirmProvider>
          <NewIssueDialog open onOpenChange={() => {}} />
        </ConfirmProvider>
      </ToastProvider>,
    )
    fireEvent.change(screen.getByLabelText(/标题/), { target: { value: 'Nino 接单' } })
    fireEvent.change(screen.getByLabelText('工作目录 (cwd)'), { target: { value: '/repo' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => {
      expect(api.createIssue).toHaveBeenCalledTimes(1)
    })
    expect(api.createIssue).toHaveBeenCalledWith(
      expect.objectContaining({ default_agent_id: 'a-nino' }),
    )
  })

  it('keeps 不指定 when the store has no workspace agent', () => {
    renderDialog()
    // Only the generic agent is offered; nothing is auto-selected.
    fireEvent.change(screen.getByLabelText(/标题/), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    expect(api.createIssue).toHaveBeenCalledWith(
      expect.objectContaining({ default_agent_id: '' }),
    )
  })

  it('posts title/description/cwd/default_agent_id and closes with the new issue selected', async () => {
    renderDialog()
    fireEvent.change(screen.getByLabelText(/标题/), { target: { value: '  支持暗色模式  ' } })
    fireEvent.change(screen.getByLabelText(/描述/), { target: { value: '详见设计稿' } })
    fireEvent.change(screen.getByLabelText('工作目录 (cwd)'), { target: { value: '/repo' } })
    selectCombobox('默认 Agent', 'coder')
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => {
      expect(api.createIssue).toHaveBeenCalledTimes(1)
    })
    expect(api.createIssue).toHaveBeenCalledWith({
      title: '支持暗色模式',
      description: '详见设计稿',
      cwd: '/repo',
      default_agent_id: 'a1',
    })
    await waitFor(() => {
      expect(realtimeStore.getSelectedIssueId()).toBe('i-new')
    })
  })

  it('blocks an empty title with a warning and never calls the API', () => {
    renderDialog()
    fireEvent.change(screen.getByLabelText(/标题/), { target: { value: '   ' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    expect(toast.warning).toHaveBeenCalledWith('请填写标题')
    expect(api.createIssue).not.toHaveBeenCalled()
  })

  it('omits context_files when no file is attached', async () => {
    renderDialog()
    fireEvent.change(screen.getByLabelText(/标题/), { target: { value: 'x' } })
    fireEvent.change(screen.getByLabelText('工作目录 (cwd)'), { target: { value: '/repo' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => {
      expect(api.createIssue).toHaveBeenCalledTimes(1)
    })
    expect(api.createIssue.mock.calls[0][0]).not.toHaveProperty('context_files')
  })
})
