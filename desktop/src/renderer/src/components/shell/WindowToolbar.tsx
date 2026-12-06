// Window toolbar + titlebar (design 12-05-integrated-titlebar): 40px drag
// strip above the canvas that doubles as the window titlebar (system
// titlebar hidden, WCO window buttons overlaid). All status readouts and
// global actions live here so the canvas can stay chrome-less. Every
// interactive child is opt-ed out of the drag region.

import type { ReactNode } from 'react'
import { Button, StatusDot, type StatusDotState } from '@non/ui'
import { toolbarActionsPaddingRight, toolbarStatusPaddingLeft } from './titlebar-safe-area'

export function WindowToolbar({
  status,
  actions,
}: {
  /** Left-aligned status readouts (dots + labels + badges). */
  status: ReactNode
  /** Right-aligned actions. */
  actions?: ReactNode
}) {
  return (
    <header
      role="toolbar"
      aria-label="窗口工具栏"
      data-testid="window-toolbar"
      style={{ paddingLeft: toolbarStatusPaddingLeft(), paddingRight: 0 }}
      className="app-drag flex h-10 w-full shrink-0 items-center gap-2"
    >
      <div className="app-no-drag flex min-w-0 items-center gap-3">{status}</div>
      {actions ? (
        // Padding (not margin): a margin would sit outside the drag region
        // and create an undraggable dead zone between actions and buttons.
        <div
          className="app-no-drag ml-auto flex items-center gap-1"
          style={{ paddingRight: toolbarActionsPaddingRight(), boxSizing: 'border-box' }}
        >
          {actions}
        </div>
      ) : null}
    </header>
  )
}

/** A single "dot + text" status readout, used for runtime and WS state. */
export function StatusReadout({
  state,
  label,
  text,
}: {
  state: StatusDotState
  label: string
  text: string
}) {
  return (
    <span className="flex items-center gap-1.5 text-xs text-fg-muted">
      <StatusDot state={state} label={label} />
      {text}
    </span>
  )
}

/** A toolbar-sized ghost button. Button has no icon-only variant, so text only. */
export function ToolbarButton({
  children,
  onClick,
  disabled,
}: {
  children: ReactNode
  onClick: () => void
  disabled?: boolean
}) {
  return (
    <Button variant="ghost" size="sm" onClick={onClick} disabled={disabled}>
      {children}
    </Button>
  )
}
