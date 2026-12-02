// Shared multi-select ("bulk") state + action bar, used by the task list and
// the conversation list. The selection lives in component state — it never
// touches the realtime store. Archive / restore loops rely on the per-row
// ui:task / ui:conversation frames to update the store (no optimistic
// writes); the store clears a matching selection row by row (D8 auto-close).

import { useCallback, useMemo, useState } from 'react'
import { Button, Checkbox, IconButton, IconX } from '@non/ui'

export type BulkMode = 'idle' | 'selecting'

export interface BulkSelection<K extends string> {
  /** 'selecting' while multi-select is active; rows render checkboxes. */
  mode: BulkMode
  /** Selected ids; a fresh Set per change (copy-on-write, stable between). */
  selected: ReadonlySet<K>
  enter(): void
  /** Leave select mode; clears the set. */
  exit(): void
  toggle(id: K): void
  /** Replace the set with the given ids (checkbox in the bar toggles this). */
  selectAll(ids: readonly K[]): void
  clear(): void
  isSelected(id: K): boolean
}

export function useBulkSelection<K extends string>(): BulkSelection<K> {
  const [mode, setMode] = useState<BulkMode>('idle')
  const [selected, setSelected] = useState<ReadonlySet<K>>(new Set())

  const enter = useCallback(() => {
    setMode('selecting')
  }, [])

  const exit = useCallback(() => {
    setMode('idle')
    setSelected(new Set())
  }, [])

  const toggle = useCallback((id: K) => {
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  const selectAll = useCallback((ids: readonly K[]) => {
    setSelected(new Set(ids))
  }, [])

  const clear = useCallback(() => {
    setSelected(new Set())
  }, [])

  const isSelected = useCallback((id: K) => selected.has(id), [selected])

  return useMemo(
    () => ({ mode, selected, enter, exit, toggle, selectAll, clear, isSelected }),
    [mode, selected, enter, exit, toggle, selectAll, clear, isSelected],
  )
}

export interface BulkActionBarProps {
  /** Number of currently checked rows. */
  count: number
  /** True when the select-all checkbox is checked. */
  allSelected: boolean
  onToggleSelectAll(): void
  /** Bar's main action label, e.g. 「归档」 / 「恢复」. */
  actionLabel: string
  onAction(): void
  onCancel(): void
  /** Disables the action button while an archive/restore loop is in flight. */
  busy?: boolean
  /** Total selectable rows; renders an indeterminate checkbox when 0 < count < total. */
  total?: number
}

const bulkBarLabelId = 'bulk-action-bar-label'

/** Toolbar pinned above the list while multi-select is active. The Checkbox
 * (a Radix <button>) is excluded from the "row buttons" test queries by the
 * bar's own testids. */
export function BulkActionBar({
  count,
  allSelected,
  onToggleSelectAll,
  actionLabel,
  onAction,
  onCancel,
  busy = false,
  total,
}: BulkActionBarProps) {
  const indeterminate = total !== undefined && count > 0 && count < total
  return (
    <div
      data-testid="bulk-action-bar"
      aria-labelledby={bulkBarLabelId}
      className="flex items-center gap-2 rounded-md border border-border bg-surface px-2 py-1.5"
    >
      <Checkbox
        data-testid="bulk-select-all"
        aria-label="全选"
        checked={allSelected ? true : indeterminate ? 'indeterminate' : false}
        onCheckedChange={onToggleSelectAll}
      />
      <span id={bulkBarLabelId} className="text-xs text-fg-muted">
        已选 {count} 项
      </span>
      <Button size="sm" data-testid="bulk-action" disabled={count === 0 || busy} onClick={onAction}>
        {actionLabel}
      </Button>
      <IconButton aria-label="退出多选" variant="ghost" size="sm" data-testid="bulk-cancel" onClick={onCancel}>
        <IconX />
      </IconButton>
    </div>
  )
}
