// Shell sidebar behaviour: fold / unfold, drag-to-resize, keyboard resizing,
// persistence and the forced fold on narrow viewports.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { TooltipProvider } from '@non/ui'
import {
  SIDEBAR_DEFAULT_WIDTH,
  SIDEBAR_MAX_WIDTH,
  SIDEBAR_MIN_WIDTH,
  serializeSidebarPref,
} from './sidebar-prefs'
import { SidebarCollapsedBar, SidebarPanel } from './SidebarPanel'

function Probe() {
  return <div>probe</div>
}

function Harness({ storageKey = 'nontica.sidebar.test' }: { storageKey?: string }) {
  const state = useSidebarState(storageKey)
  return (
    <>
      <SidebarPanel state={state} title="任务" actions={<button type="button">新建任务</button>}>
        <Probe />
      </SidebarPanel>
      {state.hidden && <SidebarCollapsedBar state={state} title="任务" />}
      <output data-testid="width-out">{state.width}</output>
    </>
  )
}

import { useSidebarState } from './useSidebarState'

function renderPanel(storageKey?: string) {
  const utils = render(
    <TooltipProvider>
      <Harness storageKey={storageKey} />
    </TooltipProvider>,
  )
  const panel = screen.getByTestId('sidebar-panel')
  return { ...utils, panel }
}

beforeEach(() => {
  localStorage.clear()
  window.localStorage.clear()
  // jsdom default is 1024px wide → not narrow.
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('SidebarPanel', () => {
  it('renders expanded with the default width and the stored title', () => {
    const { panel } = renderPanel()
    expect(panel).not.toHaveAttribute('aria-hidden')
    expect(panel.style.width).toBe(`${SIDEBAR_DEFAULT_WIDTH}px`)
    expect(screen.getByRole('heading', { name: '任务' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '折叠列表' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '展开列表' })).not.toBeInTheDocument()
  })

  it('folds to 0px on the fold button and restores the width on unfold', () => {
    const { panel } = renderPanel()
    fireEvent.click(screen.getByRole('button', { name: '折叠列表' }))
    expect(panel.style.width).toBe('0px')
    expect(panel).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByRole('button', { name: '展开列表' })).toBeInTheDocument()
    // Collapsed bar shows the same title so the user knows what to unfold; the
    // folded panel itself is aria-hidden so only one heading is exposed.
    expect(screen.getAllByRole('heading', { name: '任务' })).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(panel.style.width).toBe(`${SIDEBAR_DEFAULT_WIDTH}px`)
    expect(screen.getAllByRole('heading', { name: '任务' })).toHaveLength(1)
    expect(screen.getByRole('button', { name: '折叠列表' })).toBeInTheDocument()
  })

  it('persists the fold state', () => {
    renderPanel()
    fireEvent.click(screen.getByRole('button', { name: '折叠列表' }))
    const stored = JSON.parse(window.localStorage.getItem('nontica.sidebar.test') ?? '{}')
    expect(stored.collapsed).toBe(true)
    expect(stored.width).toBe(SIDEBAR_DEFAULT_WIDTH)
  })

  it('restores a stored preference', () => {
    window.localStorage.setItem(
      'nontica.sidebar.test',
      serializeSidebarPref({ width: 360, collapsed: true }),
    )
    const { panel } = renderPanel()
    expect(panel.style.width).toBe('0px')
    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(panel.style.width).toBe('360px')
  })

  it('resizes by pointer drag and persists the new width', () => {
    const { panel } = renderPanel()
    const handle = screen.getByTestId('sidebar-resize-handle')
    handle.setPointerCapture = vi.fn()
    handle.releasePointerCapture = vi.fn()
    fireEvent.pointerDown(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH })
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH + 60 })
    expect(panel.style.width).toBe(`${SIDEBAR_DEFAULT_WIDTH + 60}px`)
    expect(document.documentElement.classList.contains('sidebar-resizing')).toBe(true)
    fireEvent.pointerUp(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH + 60 })
    expect(document.documentElement.classList.contains('sidebar-resizing')).toBe(false)
    const stored = JSON.parse(window.localStorage.getItem('nontica.sidebar.test') ?? '{}')
    expect(stored.width).toBe(SIDEBAR_DEFAULT_WIDTH + 60)
    expect(stored.collapsed).toBe(false)
  })

  it('folds when dragged past the collapse threshold', () => {
    const { panel } = renderPanel()
    const handle = screen.getByTestId('sidebar-resize-handle')
    handle.setPointerCapture = vi.fn()
    handle.releasePointerCapture = vi.fn()
    fireEvent.pointerDown(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH })
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: 10 })
    // Preview clamps at MIN while dragging, never to 0.
    expect(panel.style.width).toBe(`${SIDEBAR_MIN_WIDTH}px`)
    fireEvent.pointerUp(handle, { pointerId: 1, clientX: 10 })
    expect(panel.style.width).toBe('0px')
    const stored = JSON.parse(window.localStorage.getItem('nontica.sidebar.test') ?? '{}')
    expect(stored.collapsed).toBe(true)
  })

  it('clamps a drag at MAX_WIDTH', () => {
    const { panel } = renderPanel()
    const handle = screen.getByTestId('sidebar-resize-handle')
    handle.setPointerCapture = vi.fn()
    handle.releasePointerCapture = vi.fn()
    fireEvent.pointerDown(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH })
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH + 2000 })
    fireEvent.pointerUp(handle, { pointerId: 1, clientX: SIDEBAR_DEFAULT_WIDTH + 2000 })
    expect(panel.style.width).toBe(`${SIDEBAR_MAX_WIDTH}px`)
  })

  it('resizes from the keyboard and toggles with Enter', () => {
    const { panel } = renderPanel()
    const handle = screen.getByTestId('sidebar-resize-handle') as HTMLElement
    handle.focus()
    fireEvent.keyDown(handle, { key: 'ArrowRight' })
    expect(panel.style.width).toBe(`${SIDEBAR_DEFAULT_WIDTH + 16}px`)
    fireEvent.keyDown(handle, { key: 'ArrowLeft' })
    fireEvent.keyDown(handle, { key: 'ArrowLeft' })
    expect(panel.style.width).toBe(`${SIDEBAR_DEFAULT_WIDTH - 16}px`)
    fireEvent.keyDown(handle, { key: 'End' })
    expect(panel.style.width).toBe(`${SIDEBAR_MAX_WIDTH}px`)
    fireEvent.keyDown(handle, { key: 'Home' })
    expect(panel.style.width).toBe(`${SIDEBAR_MIN_WIDTH}px`)
    fireEvent.keyDown(handle, { key: 'Enter' })
    expect(panel.style.width).toBe('0px')
  })

  it('hides the resize handle from the tab order while folded', () => {
    const { panel } = renderPanel()
    fireEvent.click(screen.getByRole('button', { name: '折叠列表' }))
    expect(screen.getByTestId('sidebar-resize-handle').tabIndex).toBe(-1)
    expect(panel.style.width).toBe('0px')
  })

  it('forces the fold on a narrow viewport and disables unfolding', () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 800 })
    const matchMedia = window.matchMedia('(max-width: 899px)') as MediaQueryList & { __fire?: () => void }
    // matchMedia polyfill in setup.ts always reports matches=false; stub it to report narrow.
    const narrowMql = { ...matchMedia, matches: true } as MediaQueryList
    const originalMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => (query.includes('899px') ? narrowMql : originalMatchMedia(query))) as typeof window.matchMedia
    const { panel } = renderPanel()
    expect(panel.style.width).toBe('0px')
    const expand = screen.getByRole('button', { name: '展开列表' })
    expect(expand).toBeDisabled()
    fireEvent.click(expand)
    expect(panel.style.width).toBe('0px')
    // The forced fold is not written as a user preference.
    expect(JSON.parse(window.localStorage.getItem('nontica.sidebar.test') ?? '{}').collapsed).toBe(false)
    window.matchMedia = originalMatchMedia
  })

  it('keeps the children mounted but inert while folded', () => {
    const { panel } = renderPanel()
    fireEvent.click(screen.getByRole('button', { name: '折叠列表' }))
    expect(panel).toHaveAttribute('inert')
    expect(screen.getByText('probe')).toBeInTheDocument()
  })
})
