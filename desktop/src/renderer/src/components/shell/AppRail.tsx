// Vertical icon rail (design D2 / Multica AppRail): primary navigation plus
// the two global entry points (log drawer, settings) pinned at the bottom.
// 56px wide, lives outside the canvas card so it never scrolls. Settings is
// a VIEW since 12-10-settings-master-detail (the master-detail 设置页), not
// a dialog: the bottom icon reports `onOpenSettings` and the parent switches
// the store's view — this rail stays presentational and never imports the
// store; the icon just stays in the bottom tool group (设置是工具而非内容).

import type { ReactNode } from 'react'
import { IconFileText, IconSliders, IconButton, Tooltip } from '@non/ui'

/** The dedicated tasks view is gone (12-03-remove-tasks-view); a run's
 *  details expand in place inside the issue timeline's RunBlocks. 'settings'
 *  is the 设置页 (12-10) — it lives in the bottom tool group, not this
 *  content tablist, so AppRail carries it as a dedicated prop instead of a
 *  RailItem. */
export type ShellView = 'issues' | 'projects' | 'agents' | 'conversations' | 'settings'

export interface RailItem {
  view: ShellView
  label: string
  icon: ReactNode
}

const RAIL_ITEM_CLASS =
  'flex size-12 flex-col items-center justify-center gap-1 rounded-lg text-fg-muted transition-colors hover:bg-surface-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft aria-selected:bg-accent-soft aria-selected:text-accent'

export function AppRail({
  items,
  view,
  onViewChange,
  onOpenLog,
  onOpenSettings,
  settingsActive,
  railTestId = 'app-rail',
}: {
  items: readonly RailItem[]
  view: ShellView
  onViewChange: (view: ShellView) => void
  /** Omit to hide the log entry (remote mode has no local process log). */
  onOpenLog?: () => void
  onOpenSettings: () => void
  /** 设置页是否正在显示：底部工具组的按钮没有 role=tab / aria-selected，
   *  选中态用 aria-pressed + 条件类（复用 RAIL_ITEM_CLASS 的 aria-selected:
   *  变体不可行——它依赖 role="tab"）。 */
  settingsActive: boolean
  railTestId?: string
}) {
  return (
    <nav
      data-testid={railTestId}
      aria-label="主导航"
      className="flex h-full w-14 shrink-0 flex-col items-center overflow-y-auto border-r border-border bg-sidebar pb-2.5 pt-3"
    >
      <Brand />
      <div
        role="tablist"
        aria-label="主导航"
        aria-orientation="vertical"
        className="mt-4 flex flex-col items-center gap-1"
      >
        {items.map((item) => {
          const selected = item.view === view
          return (
            <Tooltip key={item.view} label={item.label} side="right">
              <button
                type="button"
                role="tab"
                aria-selected={selected}
                data-view={item.view}
                className={RAIL_ITEM_CLASS}
                onClick={() => onViewChange(item.view)}
              >
                {item.icon}
                <span className="max-w-full truncate text-[11px] leading-[14px]">{item.label}</span>
              </button>
            </Tooltip>
          )
        })}
      </div>
      <div className="mt-auto flex flex-col items-center gap-1 pt-2">
        {onOpenLog && (
          <Tooltip label="日志" side="right">
            <IconButton aria-label="日志" variant="ghost" size="md" onClick={onOpenLog}>
              <IconFileText />
            </IconButton>
          </Tooltip>
        )}
        <Tooltip label="设置" side="right">
          <IconButton
            aria-label="设置"
            variant="ghost"
            size="md"
            aria-pressed={settingsActive || undefined}
            data-view="settings"
            className={settingsActive ? 'bg-accent-soft text-accent' : undefined}
            onClick={onOpenSettings}
          >
            <IconSliders />
          </IconButton>
        </Tooltip>
      </div>
    </nav>
  )
}

/** 28px accent square with the app initial — the "workspace avatar" slot.
 *  The outer strip is a drag region (12-05 integrated titlebar): the whole
 *  top 40px moves the window; the traffic lights / WCO buttons sit above it
 *  and the system handles their hit-testing, so drag never conflicts. */
function Brand() {
  return (
    <div className="app-drag flex h-10 w-full items-center justify-center" title="nontica">
      <div
        aria-hidden
        className="flex size-7 items-center justify-center rounded-md bg-accent text-[13px] font-bold text-accent-fg"
      >
        N
      </div>
    </div>
  )
}
