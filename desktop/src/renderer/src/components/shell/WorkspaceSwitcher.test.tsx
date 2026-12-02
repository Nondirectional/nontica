// WorkspaceSwitcher tests: the 「闲时推进设置」 menu item opens the
// IdleAutoRunDialog seeded with the right workspace's config. (Create /
// delete flows keep their own coverage patterns — only the new entry is
// exercised here.)

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ConfirmProvider, ToastProvider } from '@non/ui'
import { WorkspaceSwitcher } from './WorkspaceSwitcher'
import { realtimeStore } from '../../store/realtime'
import type { Workspace } from '../../../../shared/protocol'

const { api, toast } = vi.hoisted(() => ({
  api: { createWorkspace: vi.fn(), deleteWorkspace: vi.fn(), updateWorkspace: vi.fn() },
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
  return {
    ...actual,
    useToast: () => toast,
  }
})

function ws(id: string, name: string, autoRun = false): Workspace {
  return {
    id,
    name,
    created_at: '2026-11-30T10:00:00Z',
    updated_at: '2026-11-30T10:00:00Z',
    ...(autoRun ? { auto_run_config: { enabled: true, timezone: 'Europe/Berlin', max_in_flight: 3, busy: [] } } : {}),
  }
}

function renderSwitcher(): void {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <WorkspaceSwitcher onSwitch={() => {}} />
      </ConfirmProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  api.updateWorkspace.mockReset()
  api.updateWorkspace.mockResolvedValue(ws('w2', '第二个'))
  toast.success.mockReset()
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('WorkspaceSwitcher 闲时推进设置', () => {
  it('the dropdown entry opens the dialog for that workspace', () => {
    realtimeStore.upsertWorkspace(ws('w1', '第一个'))
    realtimeStore.upsertWorkspace(ws('w2', '第二个'))
    realtimeStore.setCurrentWorkspace('w1')
    renderSwitcher()
    fireEvent.click(screen.getByRole('button', { name: '切换 workspace' }))
    fireEvent.click(screen.getByRole('button', { name: '闲时推进设置 第二个' }))
    const dialog = screen.getByRole('dialog')
    expect(dialog).toBeTruthy()
    // Seeded from w2's store row (disabled default here, NOT w1's state).
    expect(screen.getByRole('switch', { name: '启用闲时自动推进' }).getAttribute('aria-checked')).toBe('false')
    expect(screen.getByText('闲时推进设置')).toBeTruthy()
  })

  it('the dialog is seeded with the target workspace auto-run config', () => {
    realtimeStore.upsertWorkspace(ws('w1', '第一个'))
    realtimeStore.upsertWorkspace(ws('w2', '第二个', true))
    realtimeStore.setCurrentWorkspace('w1')
    renderSwitcher()
    fireEvent.click(screen.getByRole('button', { name: '切换 workspace' }))
    fireEvent.click(screen.getByRole('button', { name: '闲时推进设置 第二个' }))
    expect(screen.getByRole('switch', { name: '启用闲时自动推进' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByLabelText('时区').textContent).toBe('Europe/Berlin')
    expect(screen.getByLabelText('并发上限').getAttribute('value')).toBe('3')
  })

  it('saving inside the dialog PATCHes the right workspace id', async () => {
    realtimeStore.upsertWorkspace(ws('w1', '第一个'))
    realtimeStore.upsertWorkspace(ws('w2', '第二个', true))
    realtimeStore.setCurrentWorkspace('w1')
    renderSwitcher()
    fireEvent.click(screen.getByRole('button', { name: '切换 workspace' }))
    fireEvent.click(screen.getByRole('button', { name: '闲时推进设置 第二个' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => {
      expect(api.updateWorkspace).toHaveBeenCalledWith('w2', {
        auto_run_config: { enabled: true, timezone: 'Europe/Berlin', max_in_flight: 3, busy: [] },
      })
    })
  })
})
