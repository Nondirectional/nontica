// Collapsed conversation groups (12-12): localStorage-backed set of folded
// project groups. Same shape of persistence as `useSidebarState` (device-level
// UI preference, parse/serialize in `conversation-groups.ts`), but kept in a
// hook of its own because it is a plain set with no viewport/drag logic.
//
// Persistence is written on every toggle (not on unmount): the renderer may
// reload with the window, and a preference that only survives a graceful
// teardown is a preference that does not survive Electron.

import { useCallback, useEffect, useRef, useState } from 'react'
import {
  COLLAPSED_GROUPS_KEY,
  parseCollapsedGroups,
  serializeCollapsedGroups,
} from './conversation-groups'

export interface CollapsedGroups {
  collapsed: ReadonlySet<string>
  isCollapsed: (key: string) => boolean
  toggle: (key: string) => void
}

function readCollapsed(key: string): Set<string> {
  try {
    return new Set(parseCollapsedGroups(window.localStorage.getItem(key)))
  } catch {
    // localStorage can throw (disabled storage / quota) — behave as「全部展开」.
    return new Set()
  }
}

function writeCollapsed(key: string, collapsed: ReadonlySet<string>): void {
  try {
    window.localStorage.setItem(key, serializeCollapsedGroups([...collapsed]))
  } catch {
    // Best effort: a failed write only costs persistence, never the UI state.
  }
}

export function useCollapsedGroups(storageKey: string = COLLAPSED_GROUPS_KEY): CollapsedGroups {
  const [collapsed, setCollapsed] = useState<Set<string>>(() => readCollapsed(storageKey))
  // Mirror of the committed set for the toggle: the write must happen exactly
  // once per click with the newest value, so the state updater stays a pure
  // function (StrictMode invokes updaters twice; side effects inside would be
  // replayed) and a double click cannot read a stale set.
  const current = useRef(collapsed)
  current.current = collapsed

  // A new storage key (workspace switch) re-reads instead of inheriting the
  // previous workspace's folds.
  useEffect(() => {
    const next = readCollapsed(storageKey)
    current.current = next
    setCollapsed(next)
  }, [storageKey])

  const toggle = useCallback(
    (key: string) => {
      const prev = current.current
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      current.current = next
      writeCollapsed(storageKey, next)
      setCollapsed(next)
    },
    [storageKey],
  )
  const isCollapsed = useCallback((key: string) => collapsed.has(key), [collapsed])
  return { collapsed, isCollapsed, toggle }
}
