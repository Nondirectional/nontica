// Safe-area formula tests (12-05-integrated-titlebar). jsdom cannot resolve
// env() / calc() (design §7.4), so these assert the returned strings: which
// env vars appear, and that the fallback substitution collapses the right
// formula to exactly ACTIONS_GAP.

import { describe, expect, it } from 'vitest'
import {
  ACTIONS_GAP,
  RAIL_WIDTH,
  toolbarActionsPaddingRight,
  toolbarStatusPaddingLeft,
} from './titlebar-safe-area'

describe('toolbarActionsPaddingRight', () => {
  it('uses both env vars, relative to the window width (100vw)', () => {
    const s = toolbarActionsPaddingRight()
    expect(s).toContain('env(titlebar-area-x')
    expect(s).toContain('env(titlebar-area-width')
    expect(s).toContain('100vw')
  })

  it('fallback (WCO off: x=0px, width=100vw) collapses to the old 8px gap', () => {
    const s = toolbarActionsPaddingRight()
    // Simulate env(titlebar-area-x, 0px) → 0px, env(titlebar-area-width, 100vw) → 100vw.
    const collapsed = s.replace(/env\(titlebar-area-x,\s*[^)]*\)/g, '0px').replace(/env\(titlebar-area-width,\s*[^)]*\)/g, '100vw')
    expect(collapsed).toBe(`calc(100vw - 0px - 100vw + ${ACTIONS_GAP}px)`)
    expect(ACTIONS_GAP).toBe(8)
  })
})

describe('toolbarStatusPaddingLeft', () => {
  it('uses only titlebar-area-x (left-button themes) + 12px', () => {
    const s = toolbarStatusPaddingLeft()
    expect(s).toContain('env(titlebar-area-x')
    expect(s).not.toContain('env(titlebar-area-width')
    expect(s).toContain('12px')
  })
})

describe('geometry constants', () => {
  it('RAIL_WIDTH matches the AppRail w-14 (56px = 3.5rem)', () => {
    expect(RAIL_WIDTH).toBe(56)
  })
})
