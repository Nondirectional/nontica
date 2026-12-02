import { describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach } from 'vitest'
import { BulkActionBar, useBulkSelection } from './bulk-selection'

// The hook drives a component; render it through a tiny harness that
// forwards the api to the test. Every state mutation goes through act() so
// the harness re-renders and `api` reflects the new state.
let api: ReturnType<typeof useBulkSelection<string>> | null = null
function Harness() {
  api = useBulkSelection<string>()
  return null
}

function mutate(fn: () => void): void {
  act(fn)
}

afterEach(() => {
  cleanup()
  api = null
})

describe('useBulkSelection', () => {
  it('enter/exit switch the mode; exit clears the set', () => {
    render(<Harness />)
    expect(api?.mode).toBe('idle')
    expect(api?.selected.size).toBe(0)
    mutate(() => api!.enter())
    expect(api?.mode).toBe('selecting')
    mutate(() => api!.toggle('a'))
    mutate(() => api!.toggle('b'))
    expect(api?.selected.has('a')).toBe(true)
    mutate(() => api!.exit())
    expect(api?.mode).toBe('idle')
    expect(api?.selected.size).toBe(0)
    expect(api?.isSelected('a')).toBe(false)
  })

  it('toggle adds and removes; isSelected reflects membership', () => {
    render(<Harness />)
    mutate(() => api!.enter())
    mutate(() => api!.toggle('a'))
    expect(api?.isSelected('a')).toBe(true)
    expect(api?.isSelected('b')).toBe(false)
    // Idempotent re-toggle removes.
    mutate(() => api!.toggle('a'))
    expect(api?.isSelected('a')).toBe(false)
    expect(api?.selected.size).toBe(0)
  })

  it('selectAll replaces the set; clear empties it', () => {
    render(<Harness />)
    mutate(() => api!.enter())
    mutate(() => api!.toggle('z'))
    mutate(() => api!.selectAll(['a', 'b']))
    expect([...api!.selected]).toEqual(['a', 'b'])
    // Copy-on-write: repeated selectAll with the same ids keeps a fresh Set.
    const first = api!.selected
    mutate(() => api!.selectAll(['a', 'b']))
    expect(api!.selected).not.toBe(first)
    mutate(() => api!.clear())
    expect(api?.selected.size).toBe(0)
  })

  it('selected is a stable reference between unrelated changes', () => {
    render(<Harness />)
    mutate(() => api!.enter())
    const initial = api!.selected
    mutate(() => api!.selectAll(['a']))
    expect(api!.selected).not.toBe(initial)
    const afterSelect = api!.selected
    // Clearing rewrites the Set even though it is empty afterwards.
    mutate(() => api!.clear())
    expect(api!.selected).not.toBe(afterSelect)
    expect(api!.selected.size).toBe(0)
  })
})

function renderBar(props: Partial<Parameters<typeof BulkActionBar>[0]> = {}): void {
  const {
    count = 1,
    total,
    allSelected = false,
    onToggleSelectAll = vi.fn(),
    actionLabel = '归档 (1)',
    onAction = vi.fn(),
    onCancel = vi.fn(),
    busy = false,
  } = props
  render(
    <BulkActionBar
      count={count}
      total={total}
      allSelected={allSelected}
      onToggleSelectAll={onToggleSelectAll}
      actionLabel={actionLabel}
      onAction={onAction}
      onCancel={onCancel}
      busy={busy}
    />,
  )
}

describe('BulkActionBar', () => {
  it('renders the count, checkbox, action and cancel controls', () => {
    renderBar({ count: 2, total: 5, actionLabel: '归档 (2)' })
    expect(screen.getByText('已选 2 项')).toBeTruthy()
    expect(screen.getByTestId('bulk-select-all')).toBeTruthy()
    expect(screen.getByTestId('bulk-action')).toHaveTextContent('归档 (2)')
    expect(screen.getByTestId('bulk-cancel')).toBeTruthy()
  })

  it('disables the action at count 0 and while busy', () => {
    renderBar({ count: 0 })
    expect((screen.getByTestId('bulk-action') as HTMLButtonElement).disabled).toBe(true)
    cleanup()
    renderBar({ count: 2, busy: true })
    expect((screen.getByTestId('bulk-action') as HTMLButtonElement).disabled).toBe(true)
    cleanup()
    renderBar({ count: 2, busy: false })
    expect((screen.getByTestId('bulk-action') as HTMLButtonElement).disabled).toBe(false)
  })

  it('wires checkbox, action and cancel clicks', () => {
    const onToggleSelectAll = vi.fn()
    const onAction = vi.fn()
    const onCancel = vi.fn()
    renderBar({ count: 1, total: 3, onToggleSelectAll, onAction, onCancel })
    fireEvent.click(screen.getByTestId('bulk-select-all'))
    expect(onToggleSelectAll).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByTestId('bulk-action'))
    expect(onAction).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByTestId('bulk-cancel'))
    expect(onCancel).toHaveBeenCalledTimes(1)
  })
})
