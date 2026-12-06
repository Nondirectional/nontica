// WindowToolbar tests (12-05-integrated-titlebar): drag-region wiring and the
// WCO safe-area inline styles. jsdom cannot resolve env()/calc(), so the
// styles are asserted as raw `style` attribute fragments (design §7.4).
// Each test renders in isolation — the toolbar is a singleton landmark, so
// queries are scoped to this test's container.

import { render, screen, cleanup } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { WindowToolbar } from './WindowToolbar'

// The toolbar is a singleton landmark: without cleanup every test would
// accumulate another `role="toolbar" name="窗口工具栏"` in document.body
// (vitest globals are off, so auto-cleanup does not run).
afterEach(cleanup)

function renderToolbar() {
  const result = render(
    <WindowToolbar
      status={<span>状态</span>}
      actions={<button type="button">动作</button>}
    />,
  )
  const header = screen.getByRole('toolbar', { name: '窗口工具栏' })
  return { ...result, header }
}

describe('WindowToolbar', () => {
  it('renders the toolbar landmark with status and actions', () => {
    renderToolbar()
    expect(screen.getByRole('toolbar', { name: '窗口工具栏' })).toBeInTheDocument()
    expect(screen.getByText('状态')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '动作' })).toBeInTheDocument()
  })

  it('applies the titlebar safe-area paddings as inline styles', () => {
    const { header } = renderToolbar()
    // Left inset follows the left-side window buttons (titlebar-area-x).
    // jsdom's cssstyle keeps the declaration but rewrites `env(...)` into
    // `env(0px * , * titlebar-area-x)` (design §7.4), so match the var name
    // and require it to be wrapped in env().
    expect(header.getAttribute('style')).toMatch(/env\([^)]*titlebar-area-x[^)]*\)/)

    const actionsButton = screen.getByRole('button', { name: '动作' })
    const actionsContainer = actionsButton.parentElement
    expect(actionsContainer).not.toBeNull()
    // Right inset clears the right-side buttons (titlebar-area-width).
    expect(actionsContainer?.getAttribute('style')).toMatch(/env\([^)]*titlebar-area-width[^)]*\)/)
  })

  it('marks the drag regions and opts the interactive children out', () => {
    const { header } = renderToolbar()
    expect(header).toHaveClass('app-drag')

    const status = screen.getByText('状态')
    // `app-no-drag` rides on the status wrapper, not the text node's span.
    expect(status.closest('.app-no-drag')).not.toBeNull()

    const actionsContainer = screen.getByRole('button', { name: '动作' }).parentElement
    expect(actionsContainer).toHaveClass('app-no-drag')
  })

  it('renders no actions container when actions are absent', () => {
    render(<WindowToolbar status={<span>状态</span>} />)
    expect(screen.getByRole('toolbar', { name: '窗口工具栏' })).toBeInTheDocument()
    expect(screen.getByText('状态')).toBeInTheDocument()
    // No action button, and no wrapper carrying the right-side inset.
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(document.querySelector('[style*="titlebar-area-width"]')).toBeNull()
  })
})
