// FloatingMenu: a generic upward-opening menu anchored to a trigger element
// (hand-rolled popover family, like WorkspaceSwitcher — the kit has no menu
// widget). Controlled `open` / `onOpenChange`; the caller owns selection
// state (`selected` per item, `onSelect` callback). Renders `role="menu"`
// with `menuitemradio` items (check on the selected one, second-line
// description when provided). Closes on outside pointerdown / Escape and
// refocuses the anchor when it closes.
//
// The anchor must be a DOM element that accepts arbitrary props and a ref
// (e.g. a `<button>`): aria-controls / the focus ref are injected through
// cloneElement. A `ref` already on the anchor is kept and merged (both the
// component's focus ref and the caller's ref see the same element).

import { cloneElement, isValidElement, useEffect, useId, useRef } from 'react'
import type { ReactElement, ReactNode, Ref } from 'react'
import { cn, IconCheck } from '@non/ui'

export interface FloatingMenuItem {
  value: string
  label: ReactNode
  /** Second line inside the item (text-xs text-fg-subtle); omit for a single line. */
  description?: string
  /** Marked by the caller from its own state; the component holds no selection. */
  selected?: boolean
}

export interface FloatingMenuProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Trigger element, rendered as-is. The component injects aria-controls +
   *  the focus ref via cloneElement; the caller puts role / aria-expanded /
   *  aria-haspopup on it itself. */
  anchor: ReactNode
  /** Accessible name of the menu. */
  label: string
  items: FloatingMenuItem[]
  onSelect: (value: string) => void
  /** Menu aligned to the trigger's left edge (default) | centered | right edge. */
  align?: 'start' | 'center' | 'end'
}

/**
 * Opens upward (`absolute bottom-full mb-2`), inside the anchor's relative
 * root — no portal, no fixed positioning (callers mount it in a fixed dock,
 * so there is no scroll-with-container problem). Outside pointerdown closes
 * (window listener, WorkspaceSwitcher precedent); focus moving outside
 * (document focusin) closes; Escape closes on the document bubble phase
 * unless a Radix layer above already handled it; closing refocuses the
 * anchor.
 */
export function FloatingMenu({
  open,
  onOpenChange,
  anchor,
  label,
  items,
  onSelect,
  align = 'start',
}: FloatingMenuProps) {
  const id = useId()
  const rootRef = useRef<HTMLDivElement | null>(null)
  const anchorRef = useRef<HTMLElement | null>(null)
  const anchorPropRef = (anchor as ReactElement<{ ref?: Ref<HTMLElement> } | null> | null)?.props?.ref

  useEffect(() => {
    if (!open) return
    const onPointerDown = (event: PointerEvent): void => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) onOpenChange(false)
    }
    // Escape: bubble phase on the document, and only when nobody higher has
    // already claimed the key. Radix DismissableLayer (kit Dialog / Select /
    // Popover) listens on the document CAPTURE phase and calls preventDefault
    // when it dismisses — so a dialog opened while this menu is open wins,
    // and this menu simply stays out of the way. Never stopPropagation.
    const onKeyDown = (event: KeyboardEvent): void => {
      if (event.key === 'Escape' && !event.defaultPrevented) {
        event.preventDefault()
        onOpenChange(false)
      }
    }
    // Focus moving outside (Tab away, or a dialog autofocus-ing into itself)
    // closes the menu, like WorkspaceSwitcher / Radix DismissableLayer. No
    // refocus in that case: the user (or the dialog) chose where focus goes.
    const onFocusIn = (event: FocusEvent): void => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) {
        skipRefocusRef.current = true
        onOpenChange(false)
      }
    }
    window.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    document.addEventListener('focusin', onFocusIn)
    return () => {
      window.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
      document.removeEventListener('focusin', onFocusIn)
    }
  }, [open, onOpenChange])

  // open true → false: focus back on the trigger (selection, outside
  // pointer, Escape) — except when the close was triggered by focus already
  // moving elsewhere (focusin), which must not be overridden.
  const wasOpenRef = useRef(open)
  const skipRefocusRef = useRef(false)
  useEffect(() => {
    if (wasOpenRef.current && !open) {
      if (!skipRefocusRef.current) anchorRef.current?.focus()
      skipRefocusRef.current = false
    }
    wasOpenRef.current = open
  }, [open])

  // Widen the menu to at least the anchor's width (genuinely dynamic value —
  // the sanctioned inline style exception). Runs when the menu opens; jsdom
  // reports width 0 → 0px, harmless.
  useEffect(() => {
    if (!open) return
    const root = rootRef.current
    const anchor = anchorRef.current
    if (root === null || anchor === null) return
    root.style.setProperty('--floating-menu-anchor-width', `${anchor.getBoundingClientRect().width}px`)
  }, [open])

  // Caller ref + focus ref → one callback ref. React 19 passes a cleanup
  // function returned from a ref callback through unchanged.
  const mergedAnchorRef = (el: HTMLElement | null): void | (() => void) => {
    anchorRef.current = el
    if (typeof anchorPropRef === 'function') return anchorPropRef(el)
    if (anchorPropRef != null) anchorPropRef.current = el
  }

  const clonedAnchor = isValidElement(anchor)
    ? cloneElement(anchor as React.ReactElement<Record<string, unknown>>, {
        'aria-controls': id,
        ref: mergedAnchorRef,
    })
    : anchor

  return (
    <div ref={rootRef} className="relative" data-floating-menu="">
      {clonedAnchor}
      {open && (
        <div
          id={id}
          role="menu"
          aria-label={label}
          className={cn(
            'absolute bottom-full z-50 mb-2 min-w-(--floating-menu-anchor-width) rounded-lg border border-border bg-surface p-1 shadow-lg',
            align === 'start' && 'left-0',
            align === 'center' && 'left-1/2 -translate-x-1/2',
            align === 'end' && 'right-0',
          )}
        >
          {items.map((item) => (
            <button
              key={item.value}
              type="button"
              role="menuitemradio"
              aria-checked={item.selected === true}
              className="flex w-full cursor-pointer items-start gap-2 rounded-md px-2 py-1.5 text-left text-sm text-fg transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft"
              onClick={() => {
                onSelect(item.value)
                onOpenChange(false)
              }}
            >
              <IconCheck size={14} className={cn('mt-0.5 shrink-0', item.selected ? 'text-accent' : 'invisible')} />
              <span className="min-w-0 flex-1">
                <span className="block truncate">{item.label}</span>
                {item.description !== undefined ? (
                  <span className="block text-xs text-fg-subtle">{item.description}</span>
                ) : null}
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
