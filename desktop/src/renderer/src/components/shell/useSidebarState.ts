// Sidebar width / collapse state for the shell's secondary panel.
// Persistence is localStorage (design D3): a device-level UI preference that
// has nothing to do with the WS data flow, same layer as the theme key.

import { useCallback, useEffect, useRef, useState } from 'react'
import type { KeyboardEvent, PointerEvent } from 'react'
import {
  SIDEBAR_DEFAULT_WIDTH,
  SIDEBAR_MAX_WIDTH,
  SIDEBAR_MIN_WIDTH,
  clampSidebarWidth,
  isNarrowViewport,
  parseSidebarPref,
  releaseFromDrag,
  serializeSidebarPref,
  stepSidebarWidth,
  type DragRelease,
} from './sidebar-prefs'

const NARROW_QUERY = '(max-width: 899px)'

export type SidebarPointerHandler = (event: PointerEvent<HTMLElement>) => void
export type SidebarKeyHandler = (event: KeyboardEvent<HTMLElement>) => void

export interface SidebarState {
  /** Settled width in px (clamped). The panel renders at 0 when `hidden`. */
  width: number
  /** User preference: the panel is folded away. */
  collapsed: boolean
  /** True while the viewport is too narrow to show the panel (forced fold). */
  narrow: boolean
  /** Rendered as folded = collapsed || narrow. */
  hidden: boolean
  dragging: boolean
  /** The user may unfold the panel (false while the viewport is narrow). */
  canExpand: boolean
  setWidth: (width: number) => void
  toggle: () => void
  collapse: () => void
  expand: () => void
  /** Spread onto the resize handle element. */
  handleProps: {
    onPointerDown: SidebarPointerHandler
    onPointerMove: SidebarPointerHandler
    onPointerUp: SidebarPointerHandler
    onPointerCancel: SidebarPointerHandler
    onKeyDown: SidebarKeyHandler
  }
}

function defaultPref(): { width: number; collapsed: boolean } {
  return { width: SIDEBAR_DEFAULT_WIDTH, collapsed: false }
}

function readPref(key: string): { width: number; collapsed: boolean } {
  try {
    return parseSidebarPref(window.localStorage.getItem(key))
  } catch {
    return defaultPref()
  }
}

function writePref(key: string, pref: { width: number; collapsed: boolean }): void {
  try {
    window.localStorage.setItem(key, serializeSidebarPref(pref))
  } catch {
    // Storage full / disabled: the preference is best-effort.
  }
}

function useNarrowViewport(): boolean {
  const [narrow, setNarrow] = useState(() =>
    typeof window.matchMedia === 'function' ? isNarrowViewport(window.innerWidth) : false,
  )
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return
    const mql = window.matchMedia(NARROW_QUERY)
    const onChange = (): void => setNarrow(mql.matches)
    onChange()
    mql.addEventListener('change', onChange)
    return () => mql.removeEventListener('change', onChange)
  }, [])
  return narrow
}

export function useSidebarState(storageKey: string): SidebarState {
  const initial = useRef(readPref(storageKey))
  const [width, setWidthState] = useState(initial.current.width)
  const [collapsed, setCollapsed] = useState(initial.current.collapsed)
  const [dragging, setDragging] = useState(false)
  const narrow = useNarrowViewport()
  const drag = useRef<{ pointerId: number; startX: number; startWidth: number } | null>(null)

  // Persist whenever the settled preference changes (width moves during a drag
  // go through the same setter; a few extra writes per drag are harmless).
  useEffect(() => {
    writePref(storageKey, { width, collapsed })
  }, [storageKey, width, collapsed])

  // While dragging, take over the cursor / selection for the whole document so
  // the handle can be moved outside its 6px hit area without losing it.
  useEffect(() => {
    if (!dragging) return
    const body = document.body
    const prevCursor = body.style.cursor
    const prevSelect = body.style.userSelect
    body.style.cursor = 'col-resize'
    body.style.userSelect = 'none'
    document.documentElement.classList.add('sidebar-resizing')
    return () => {
      body.style.cursor = prevCursor
      body.style.userSelect = prevSelect
      document.documentElement.classList.remove('sidebar-resizing')
    }
  }, [dragging])

  const hidden = collapsed || narrow
  const canExpand = !narrow

  const finishDrag = (outcome: DragRelease): void => {
    const current = drag.current
    drag.current = null
    setDragging(false)
    if (outcome.kind === 'collapse') {
      setCollapsed(true)
      // Restore the pre-drag width so the next expand returns to what the user had.
      setWidthState(clampSidebarWidth(current?.startWidth ?? width))
    } else {
      setWidthState(outcome.width)
    }
  }

  const setWidth = useCallback((next: number) => {
    setWidthState(clampSidebarWidth(next))
  }, [])

  const collapse = useCallback(() => setCollapsed(true), [])
  const expand = useCallback(() => {
    if (narrow) return
    setCollapsed(false)
  }, [narrow])
  const toggle = useCallback(() => {
    setCollapsed((prev) => (narrow ? prev : !prev))
  }, [narrow])

  const onPointerDown = useCallback((event: PointerEvent<HTMLElement>): void => {
    if (hidden) return
    event.preventDefault()
    event.currentTarget.setPointerCapture?.(event.pointerId)
    drag.current = { pointerId: event.pointerId, startX: event.clientX, startWidth: width }
    setDragging(true)
  }, [hidden, width])

  const onPointerMove = useCallback((event: PointerEvent<HTMLElement>): void => {
    const current = drag.current
    if (current === null || event.pointerId !== current.pointerId) return
    const outcome = releaseFromDrag(current.startWidth, event.clientX - current.startX)
    // Below the collapse threshold the panel previews as MIN_WIDTH; the real
    // collapse lands on release.
    setWidthState(outcome.kind === 'collapse' ? SIDEBAR_MIN_WIDTH : outcome.width)
  }, [])

  const onPointerUp = useCallback((event: PointerEvent<HTMLElement>): void => {
    const current = drag.current
    if (current === null || event.pointerId !== current.pointerId) return
    event.currentTarget.releasePointerCapture?.(event.pointerId)
    finishDrag(releaseFromDrag(current.startWidth, event.clientX - current.startX))
  }, [])

  const onKeyDown = useCallback((event: KeyboardEvent<HTMLElement>): void => {
    switch (event.key) {
      case 'ArrowLeft':
        event.preventDefault()
        if (hidden) return
        setWidth(stepSidebarWidth(width, -1))
        break
      case 'ArrowRight':
        event.preventDefault()
        if (hidden) return
        setWidth(stepSidebarWidth(width, 1))
        break
      case 'Home':
        event.preventDefault()
        if (hidden) return
        setWidth(SIDEBAR_MIN_WIDTH)
        break
      case 'End':
        event.preventDefault()
        if (hidden) return
        setWidth(SIDEBAR_MAX_WIDTH)
        break
      case 'Enter':
      case ' ':
        event.preventDefault()
        toggle()
        break
      default:
        break
    }
  }, [hidden, width, toggle])

  return {
    width,
    collapsed,
    narrow,
    hidden,
    dragging,
    canExpand,
    setWidth,
    toggle,
    collapse,
    expand,
    handleProps: {
      onPointerDown,
      onPointerMove,
      onPointerUp,
      onPointerCancel: onPointerUp,
      onKeyDown,
    },
  }
}
