// Secondary sidebar panel (design D5): fixed-pixel width, draggable edge,
// foldable to 0px, preference persisted by `useSidebarState`. The parent owns
// the hook so it can also render the collapsed bar over the content column.

import type { ReactNode } from 'react'
import { IconChevronLeft, IconChevronRight, IconButton } from '@non/ui'
import { SIDEBAR_MAX_WIDTH, SIDEBAR_MIN_WIDTH } from './sidebar-prefs'
import type { SidebarState } from './useSidebarState'
import { PanelHeader } from './PanelHeader'

/** Transition only while folding / unfolding; a drag must be instantaneous. */
const EDGE_CLASS =
  'group absolute inset-y-0 -right-1 z-20 w-2 cursor-col-resize touch-none select-none focus-visible:outline-none'

export function SidebarPanel({
  state,
  title,
  actions,
  children,
}: {
  state: SidebarState
  title: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  const { width, hidden, dragging } = state
  return (
    <aside
      data-testid="sidebar-panel"
      aria-label={typeof title === 'string' ? `${title}列表` : undefined}
      aria-hidden={hidden || undefined}
      inert={hidden}
      style={{ width: hidden ? 0 : width }}
      className={`relative shrink-0 overflow-hidden ${dragging ? 'transition-none' : 'transition-[width] duration-200 ease-out'}`}
    >
      <div
        className="flex h-full flex-col overflow-hidden border-r border-border"
        style={{ width }}
      >
        <PanelHeader
          title={title}
          leading={<FoldControl state={state} />}
          actions={actions}
        />
        <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">{children}</div>
        <ResizeHandle state={state} width={width} />
      </div>
    </aside>
  )
}

/** The bar that replaces the panel header over the content when folded. */
export function SidebarCollapsedBar({
  state,
  title,
  actions,
}: {
  state: SidebarState
  title: ReactNode
  actions?: ReactNode
}) {
  return (
    <PanelHeader
      title={title}
      leading={<FoldControl state={state} />}
      actions={actions}
    />
  )
}

function FoldControl({ state }: { state: SidebarState }) {
  const { hidden, canExpand, toggle } = state
  const label = hidden ? '展开列表' : '折叠列表'
  const disabled = hidden && !canExpand
  return (
    <IconButton
      aria-label={label}
      variant="ghost"
      size="md"
      onClick={toggle}
      disabled={disabled}
      title={disabled ? '窗口过窄，无法展开列表' : undefined}
    >
      {hidden ? <IconChevronRight /> : <IconChevronLeft />}
    </IconButton>
  )
}

function ResizeHandle({ state, width }: { state: SidebarState; width: number }) {
  const { hidden } = state
  return (
    <div
      data-testid="sidebar-resize-handle"
      role="separator"
      aria-orientation="vertical"
      aria-label="调整列表宽度"
      aria-valuenow={width}
      aria-valuemin={SIDEBAR_MIN_WIDTH}
      aria-valuemax={SIDEBAR_MAX_WIDTH}
      tabIndex={hidden ? -1 : 0}
      {...state.handleProps}
      className={EDGE_CLASS}
    >
      <span
        aria-hidden
        className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-transparent transition-colors group-hover:bg-accent"
      />
    </div>
  )
}
