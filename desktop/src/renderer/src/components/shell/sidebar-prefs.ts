// Sidebar preference helpers for the shell's secondary panel (design §3).
// Pure functions only — the hook (`useSidebarState`) owns the React wiring.

export const SIDEBAR_DEFAULT_WIDTH = 280
export const SIDEBAR_MIN_WIDTH = 220
export const SIDEBAR_MAX_WIDTH = 420
/** Dragging below this fraction of MIN_WIDTH collapses instead of clamping. */
const COLLAPSE_DRAG_RATIO = 0.6
/** Keyboard step for ← / → on the resize handle. */
export const SIDEBAR_KEY_STEP = 16
/** Viewport at or below this width (px) forces the sidebar collapsed. */
export const SIDEBAR_NARROW_BREAKPOINT = 900

export interface SidebarPref {
  width: number
  collapsed: boolean
}

export function clampSidebarWidth(width: number): number {
  if (!Number.isFinite(width)) return SIDEBAR_DEFAULT_WIDTH
  return Math.min(SIDEBAR_MAX_WIDTH, Math.max(SIDEBAR_MIN_WIDTH, Math.round(width)))
}

/** Parse a localStorage value; anything malformed falls back to `fallback`. */
export function parseSidebarPref(raw: string | null, fallback: SidebarPref = { width: SIDEBAR_DEFAULT_WIDTH, collapsed: false }): SidebarPref {
  if (raw === null || raw === '') return fallback
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return fallback
  }
  if (typeof parsed !== 'object' || parsed === null) return fallback
  const record = parsed as Record<string, unknown>
  const width = typeof record.width === 'number' ? clampSidebarWidth(record.width) : fallback.width
  const collapsed = typeof record.collapsed === 'boolean' ? record.collapsed : fallback.collapsed
  return { width, collapsed }
}

export function serializeSidebarPref(pref: SidebarPref): string {
  return JSON.stringify({ width: pref.width, collapsed: pref.collapsed })
}

/**
 * Outcome of releasing the resize handle after a drag:
 * either a new clamped width, or "collapse" when the user dragged the edge
 * past the collapse threshold (Multica-style "drag it away to dismiss").
 */
export type DragRelease = { kind: 'width'; width: number } | { kind: 'collapse' }

export function releaseFromDrag(startWidth: number, deltaX: number): DragRelease {
  const target = startWidth + deltaX
  if (target < SIDEBAR_MIN_WIDTH * COLLAPSE_DRAG_RATIO) return { kind: 'collapse' }
  return { kind: 'width', width: clampSidebarWidth(target) }
}

export function stepSidebarWidth(width: number, direction: -1 | 1): number {
  return clampSidebarWidth(width + direction * SIDEBAR_KEY_STEP)
}

export function isNarrowViewport(width: number): boolean {
  return width <= SIDEBAR_NARROW_BREAKPOINT
}
