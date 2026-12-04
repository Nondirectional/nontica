// FloatingMenu component tests (12-04-issue-composer-floating-mode-bar):
// open/close rendering, menuitemradio + aria-checked, select callback,
// outside pointerdown / Escape close + refocus, alignment classes and the
// injected aria-controls.

import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { FloatingMenu } from './FloatingMenu'

afterEach(() => {
  cleanup()
})

/** Harness: a real trigger button (the IssueDetail chip shape) + the menu. */
function Harness({
  items,
  align,
  onSelect = vi.fn(),
  onOpenChange = vi.fn(),
}: {
  items: Parameters<typeof FloatingMenu>[0]['items']
  align?: 'start' | 'center' | 'end'
  onSelect?: (value: string) => void
  onOpenChange?: (open: boolean) => void
}) {
  const [open, setOpen] = useState(false)
  // Allow tests to drive the controlled state through the spied callback.
  const change = (next: boolean): void => {
    onOpenChange(next)
    setOpen(next)
  }
  return (
    <FloatingMenu
      open={open}
      onOpenChange={change}
      label="选择 Agent"
      align={align}
      anchor={
        <button
          type="button"
          role="combobox"
          aria-label="Agent"
          aria-haspopup="menu"
          aria-expanded={open}
          onClick={() => change(!open)}
        >
          chip
        </button>
      }
      items={items}
      onSelect={onSelect}
    />
  )
}

const items = [
  { value: '__none__', label: '继承 issue（Nino）', description: '由 issue 的默认 agent / 调度器决定', selected: true },
  { value: 'a1', label: 'coder' },
  { value: 'a2', label: 'reviewer' },
]

describe('FloatingMenu', () => {
  it('closed renders no menu; open renders role=menu with the label', () => {
    render(<Harness items={items} />)
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    const menu = screen.getByRole('menu', { name: '选择 Agent' })
    expect(menu).toBeTruthy()
  })

  it('items render as menuitemradio with aria-checked matching selected; description is the second line', () => {
    render(<Harness items={items} />)
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    const menu = screen.getByRole('menu')
    const radios = within(menu).getAllByRole('menuitemradio')
    expect(radios).toHaveLength(3)
    expect(radios[0]?.getAttribute('aria-checked')).toBe('true')
    expect(radios[1]?.getAttribute('aria-checked')).toBe('false')
    expect(radios[2]?.getAttribute('aria-checked')).toBe('false')
    // The description renders as a second line inside the first item.
    expect(radios[0]?.textContent).toContain('继承 issue（Nino）')
    expect(radios[0]?.textContent).toContain('由 issue 的默认 agent / 调度器决定')
  })

  it('clicking an item calls onSelect(value) then onOpenChange(false)', () => {
    const onSelect = vi.fn()
    const onOpenChange = vi.fn()
    render(<Harness items={items} onSelect={onSelect} onOpenChange={onOpenChange} />)
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: 'coder' }))
    expect(onSelect).toHaveBeenCalledWith('a1')
    expect(onOpenChange).toHaveBeenLastCalledWith(false)
  })

  it('pointerdown outside closes; pointerdown inside does not', () => {
    const onOpenChange = vi.fn()
    render(<Harness items={items} onOpenChange={onOpenChange} />)
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    fireEvent.click(chip)
    expect(screen.getByRole('menu')).toBeTruthy()
    // Outside (body) → close.
    fireEvent.pointerDown(document.body)
    expect(onOpenChange).toHaveBeenCalledWith(false)
    // Reopen; pointerdown on the trigger itself (inside the root) → stays open.
    fireEvent.click(chip)
    onOpenChange.mockClear()
    fireEvent.pointerDown(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: 'coder' }))
    expect(onOpenChange).not.toHaveBeenCalled()
  })

  it('Escape closes the menu', () => {
    const onOpenChange = vi.fn()
    render(<Harness items={items} onOpenChange={onOpenChange} />)
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    expect(screen.getByRole('menu')).toBeTruthy()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('Escape closes the menu and a Radix-like capture listener above still sees the un-prevented key', () => {
    const onOpenChange = vi.fn()
    // A document-capture listener is what a Radix DismissableLayer (Dialog /
    // Select) looks like. It runs before the menu's bubble listener and must
    // see the key un-prevented so it gets the chance to dismiss its own layer.
    const seen: boolean[] = []
    const documentCapture = (event: KeyboardEvent): void => {
      seen.push(event.defaultPrevented)
    }
    document.addEventListener('keydown', documentCapture, true)
    try {
      render(<Harness items={items} onOpenChange={onOpenChange} />)
      fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
      expect(screen.getByRole('menu')).toBeTruthy()
      fireEvent.keyDown(document.body, { key: 'Escape' })
      expect(onOpenChange).toHaveBeenCalledWith(false)
      expect(seen).toEqual([false])
    } finally {
      document.removeEventListener('keydown', documentCapture, true)
    }
  })

  it('focus moving outside the menu closes it (Tab away, or a dialog autofocus-ing into itself)', () => {
    const onOpenChange = vi.fn()
    render(
      <>
        <Harness items={items} onOpenChange={onOpenChange} />
        <button type="button">elsewhere</button>
      </>,
    )
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    fireEvent.click(chip)
    expect(screen.getByRole('menu')).toBeTruthy()
    // Focus inside (a menu item) keeps it open.
    fireEvent.focusIn(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: 'coder' }))
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
    const elsewhere = screen.getByRole('button', { name: 'elsewhere' })
    fireEvent.focusIn(elsewhere)
    expect(onOpenChange).toHaveBeenCalledWith(false)
    // Closing because focus left must not drag focus back onto the chip.
    expect(chip).not.toHaveFocus()
  })

  it('Escape already claimed by a layer above (Radix dismisses on document capture) leaves the menu alone', () => {
    const onOpenChange = vi.fn()
    const dialogLike = (event: KeyboardEvent): void => event.preventDefault()
    document.addEventListener('keydown', dialogLike, true)
    try {
      render(<Harness items={items} onOpenChange={onOpenChange} />)
      fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
      fireEvent.keyDown(document.body, { key: 'Escape' })
      // (the one call on the spy is the chip's own onOpenChange(true).)
      expect(onOpenChange).not.toHaveBeenCalledWith(false)
    } finally {
      document.removeEventListener('keydown', dialogLike, true)
    }
  })

  it('a ref already on the anchor keeps seeing the element', () => {
    const callerRef = { current: null as HTMLButtonElement | null }
    const [open, setOpen] = [false, (v: boolean) => v]
    void open
    void setOpen
    render(
      <FloatingMenu
        open={false}
        onOpenChange={() => {}}
        label="选择 Agent"
        anchor={<button type="button" ref={callerRef}>chip</button>}
        items={items}
        onSelect={() => {}}
      />,
    )
    const chip = screen.getByRole('button', { name: 'chip' })
    expect(callerRef.current).toBe(chip)
  })

  it('closing refocuses the trigger', async () => {
    render(<Harness items={items} />)
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    fireEvent.click(chip)
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: 'reviewer' }))
    expect(screen.queryByRole('menu')).toBeNull()
    expect(chip).toHaveFocus()
  })

  it('align classes: default left-0, center left-1/2, end right-0; menu is bottom-full', () => {
    const { rerender } = render(
      <FloatingMenu
        open
        onOpenChange={() => {}}
        label="选择 Agent"
        anchor={
          <button type="button" aria-label="Agent">
            chip
          </button>
        }
        items={items}
        onSelect={() => {}}
      />,
    )
    expect(screen.getByRole('menu').className).toContain('bottom-full')
    expect(screen.getByRole('menu').className).toContain('left-0')
    rerender(
      <FloatingMenu
        open
        onOpenChange={() => {}}
        label="选择 Agent"
        align="center"
        anchor={
          <button type="button" aria-label="Agent">
            chip
          </button>
        }
        items={items}
        onSelect={() => {}}
      />,
    )
    expect(screen.getByRole('menu').className).toContain('left-1/2')
    rerender(
      <FloatingMenu
        open
        onOpenChange={() => {}}
        label="选择 Agent"
        align="end"
        anchor={
          <button type="button" aria-label="Agent">
            chip
          </button>
        }
        items={items}
        onSelect={() => {}}
      />,
    )
    expect(screen.getByRole('menu').className).toContain('right-0')
  })

  it('the trigger receives aria-controls pointing at the menu id', () => {
    render(<Harness items={items} />)
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    const controls = chip.getAttribute('aria-controls')
    expect(controls).toBeTruthy()
    fireEvent.click(chip)
    expect(screen.getByRole('menu').id).toBe(controls)
  })
})
