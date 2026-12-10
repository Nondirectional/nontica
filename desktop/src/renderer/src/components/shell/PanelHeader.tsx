// Panel header row (design D5): fold toggle + title + actions slot.
// Used by SidebarPanel, the collapsed bar and the single-column Projects page so
// every top row in the canvas shares one height and alignment.

import type { ReactNode } from 'react'

export const PANEL_HEADER_HEIGHT_CLASS = 'h-12'

export function PanelHeader({
  title,
  actions,
  leading,
  className = '',
}: {
  title: ReactNode
  /** Right-aligned action slot (IconButtons with an aria-label each). */
  actions?: ReactNode
  /** Optional leading control, e.g. the fold/unfold IconButton. */
  leading?: ReactNode
  className?: string
}) {
  return (
    <div
      className={`${PANEL_HEADER_HEIGHT_CLASS} flex shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5 ${className}`}
    >
      {leading}
      <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">{title}</h2>
      <div className="ml-auto flex items-center gap-1">{actions}</div>
    </div>
  )
}
