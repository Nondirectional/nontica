// IdleAutoRunDialog tests: defaults, the badge following the form state
// (including the 30s useNow tick), the save body shape ({auto_run_config}
// only, no name), inline 400 errors, and re-seeding from the store row.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ToastProvider } from '@non/ui'
import { IdleAutoRunDialog } from './IdleAutoRunDialog'
import { realtimeStore } from '../../store/realtime'
import type { Workspace } from '../../../../shared/protocol'

const { api, toast } = vi.hoisted(() => ({
  api: { updateWorkspace: vi.fn() },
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

const WS = { id: 'w1', name: '主工作区' }

function workspaceInStore(partial: Partial<Workspace> = {}): Workspace {
  return {
    id: WS.id,
    name: WS.name,
    created_at: '2026-11-30T10:00:00Z',
    updated_at: '2026-11-30T10:00:00Z',
    ...partial,
  }
}

function renderDialog(props: { workspace?: { id: string; name: string } | null } = {}): void {
  const workspace: { id: string; name: string } | null = 'workspace' in props ? (props.workspace ?? null) : WS
  render(
    <ToastProvider>
      <IdleAutoRunDialog open={true} onOpenChange={() => {}} workspace={workspace} />
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  api.updateWorkspace.mockReset()
  api.updateWorkspace.mockResolvedValue(workspaceInStore())
  toast.success.mockReset()
  toast.error.mockReset()
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

/** The badge tests need to move the clock across the 30s useNow tick and a
 *  busy window edge; the save tests need real timers (waitFor + promises). */
function withFakeClock(body: () => void): void {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-30T12:00:00Z')) // Mon 20:00 Shanghai — idle in the default config
  try {
    body()
  } finally {
    vi.useRealTimers()
  }
}

describe('IdleAutoRunDialog', () => {
  it('defaults: disabled, Asia/Shanghai, max 2, no busy rows, badge from the form', () => {
    realtimeStore.upsertWorkspace(workspaceInStore())
    renderDialog()
    expect(screen.getByRole('dialog')).toBeTruthy()
    expect(screen.getByRole('switch', { name: '启用闲时自动推进' }).getAttribute('aria-checked')).toBe('false')
    expect(screen.getByLabelText('时区').textContent).toBe('Asia/Shanghai')
    expect(screen.getByLabelText('并发上限').getAttribute('value')).toBe('2')
    expect(screen.getByText('未配置忙时 — 任意时间都会推进。')).toBeTruthy()
    // form: enabled=false → judge says busy regardless of the clock
    expect(screen.getByText('现在是忙时')).toBeTruthy()
    expect(screen.queryByText(/下个边界/)).toBeNull()
  })

  it('the badge reflects the FORM state, not the saved config', () => {
    withFakeClock(() => {
      realtimeStore.upsertWorkspace(workspaceInStore())
      renderDialog()
      // Form starts disabled → 忙时. Enabling the switch (busy=[] → always
      // idle) flips the badge without any save.
      fireEvent.click(screen.getByRole('switch', { name: '启用闲时自动推进' }))
      expect(screen.getByText('现在是闲时')).toBeTruthy()
      // enabled + no busy rows: the state never flips → no boundary hint.
      expect(screen.queryByText(/下个边界/)).toBeNull()
    })
  })

  it('the badge re-evaluates after the 30s useNow tick', () => {
    withFakeClock(() => {
      realtimeStore.upsertWorkspace(workspaceInStore())
      renderDialog()
      fireEvent.click(screen.getByRole('switch', { name: '启用闲时自动推进' }))
      // 20:00 Shanghai idle; add a busy row 21:00–22:00 → still idle at 20:00
      fireEvent.click(screen.getByRole('button', { name: /添加时段/ }))
      const startInput = screen.getByLabelText('开始时间') as HTMLInputElement
      fireEvent.change(startInput, { target: { value: '21:00' } })
      fireEvent.change(screen.getByLabelText('结束时间'), { target: { value: '22:00' } })
      expect(screen.getByText('现在是闲时')).toBeTruthy()
      // Cross into the busy window: 21:00 Shanghai = 13:00 UTC
      act(() => {
        vi.setSystemTime(new Date('2026-11-30T13:00:00Z'))
        vi.advanceTimersByTime(30_000)
      })
      expect(screen.getByText('现在是忙时')).toBeTruthy()
    })
  })

  it('save sends only { auto_run_config } (no name) and closes with a toast', async () => {
    realtimeStore.upsertWorkspace(workspaceInStore())
    renderDialog()
    fireEvent.click(screen.getByRole('switch', { name: '启用闲时自动推进' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => {
      expect(api.updateWorkspace).toHaveBeenCalledTimes(1)
    })
    expect(api.updateWorkspace).toHaveBeenCalledWith('w1', {
      auto_run_config: { enabled: true, timezone: 'Asia/Shanghai', max_in_flight: 2, busy: [] },
    })
    expect(toast.success).toHaveBeenCalledWith('闲时推进设置已保存')
  })

  it('busy rows are serialised into the config', async () => {
    realtimeStore.upsertWorkspace(workspaceInStore())
    renderDialog()
    fireEvent.click(screen.getByRole('button', { name: /添加时段/ }))
    // default row is Mon–Fri; ticking 周日 extends it; set 09:00–12:00
    fireEvent.click(screen.getByRole('checkbox', { name: '周日' }))
    fireEvent.change(screen.getByLabelText('开始时间'), { target: { value: '09:00' } })
    fireEvent.change(screen.getByLabelText('结束时间'), { target: { value: '12:00' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => {
      expect(api.updateWorkspace).toHaveBeenCalledTimes(1)
    })
    expect(api.updateWorkspace).toHaveBeenCalledWith('w1', {
      auto_run_config: {
        enabled: false,
        timezone: 'Asia/Shanghai',
        max_in_flight: 2,
        busy: [{ days: [1, 2, 3, 4, 5, 7], start: '09:00', end: '12:00' }],
      },
    })
  })

  it('a 400 error is surfaced inline (no toast)', async () => {
    realtimeStore.upsertWorkspace(workspaceInStore())
    renderDialog()
    api.updateWorkspace.mockRejectedValue(new Error('max_in_flight 必须在 1-10 之间'))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => {
      expect(screen.getByRole('alert').textContent).toContain('max_in_flight 必须在 1-10 之间')
    })
    expect(toast.success).not.toHaveBeenCalled()
  })

  it('re-seeds from the store row when opened: enabled config + busy rows', () => {
    realtimeStore.upsertWorkspace(
      workspaceInStore({
        auto_run_config: { enabled: true, timezone: 'Europe/Berlin', max_in_flight: 3, busy: [{ days: [6, 7], start: '23:00', end: '02:00' }] },
      }),
    )
    renderDialog()
    expect(screen.getByRole('switch', { name: '启用闲时自动推进' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByLabelText('时区').textContent).toBe('Europe/Berlin')
    expect(screen.getByLabelText('并发上限').getAttribute('value')).toBe('3')
    // two weekend-day checkboxes checked, the rest unchecked
    expect(screen.getByRole('checkbox', { name: '周六' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('checkbox', { name: '周日' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('checkbox', { name: '周一' }).getAttribute('aria-checked')).toBe('false')
    expect((screen.getByLabelText('开始时间') as HTMLInputElement).value).toBe('23:00')
  })

  it('workspace=null renders nothing', () => {
    renderDialog({ workspace: null })
    // The early return keeps even the AppDialog shell out of the DOM.
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
