import { describe, expect, it } from 'vitest'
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
} from './sidebar-prefs'

describe('clampSidebarWidth', () => {
  it('keeps widths inside [MIN, MAX]', () => {
    expect(clampSidebarWidth(300)).toBe(300)
    expect(clampSidebarWidth(SIDEBAR_MIN_WIDTH)).toBe(SIDEBAR_MIN_WIDTH)
    expect(clampSidebarWidth(SIDEBAR_MAX_WIDTH)).toBe(SIDEBAR_MAX_WIDTH)
  })
  it('clamps both ends and rounds', () => {
    expect(clampSidebarWidth(10)).toBe(SIDEBAR_MIN_WIDTH)
    expect(clampSidebarWidth(9999)).toBe(SIDEBAR_MAX_WIDTH)
    expect(clampSidebarWidth(300.6)).toBe(301)
  })
  it('falls back to the default for non-finite input', () => {
    expect(clampSidebarWidth(Number.NaN)).toBe(SIDEBAR_DEFAULT_WIDTH)
    expect(clampSidebarWidth(Number.POSITIVE_INFINITY)).toBe(SIDEBAR_DEFAULT_WIDTH)
  })
})

describe('parseSidebarPref / serializeSidebarPref', () => {
  it('returns the fallback for null / empty / malformed JSON', () => {
    const fallback = { width: 300, collapsed: true }
    expect(parseSidebarPref(null, fallback)).toEqual(fallback)
    expect(parseSidebarPref('', fallback)).toEqual(fallback)
    expect(parseSidebarPref('{nope', fallback)).toEqual(fallback)
  })
  it('returns the fallback for non-object JSON', () => {
    expect(parseSidebarPref('42')).toEqual({ width: SIDEBAR_DEFAULT_WIDTH, collapsed: false })
    expect(parseSidebarPref('null')).toEqual({ width: SIDEBAR_DEFAULT_WIDTH, collapsed: false })
    expect(parseSidebarPref('"x"')).toEqual({ width: SIDEBAR_DEFAULT_WIDTH, collapsed: false })
  })
  it('clamps a stored width and drops wrong-typed fields', () => {
    expect(parseSidebarPref('{"width": 5000}')).toEqual({ width: SIDEBAR_MAX_WIDTH, collapsed: false })
    expect(parseSidebarPref('{"width": "280"}')).toEqual({ width: SIDEBAR_DEFAULT_WIDTH, collapsed: false })
    expect(parseSidebarPref('{"collapsed": "yes"}')).toEqual({ width: SIDEBAR_DEFAULT_WIDTH, collapsed: false })
  })
  it('round-trips through serialize', () => {
    const pref = { width: 333, collapsed: true }
    expect(parseSidebarPref(serializeSidebarPref(pref))).toEqual(pref)
  })
})

describe('releaseFromDrag', () => {
  it('returns a clamped width when dragged within range', () => {
    expect(releaseFromDrag(280, 40)).toEqual({ kind: 'width', width: 320 })
  })
  it('clamps at MAX', () => {
    expect(releaseFromDrag(400, 500)).toEqual({ kind: 'width', width: SIDEBAR_MAX_WIDTH })
  })
  it('clamps at MIN when dragged slightly below it', () => {
    expect(releaseFromDrag(280, -70)).toEqual({ kind: 'width', width: SIDEBAR_MIN_WIDTH })
  })
  it('collapses when dragged past the collapse threshold', () => {
    expect(releaseFromDrag(280, -200)).toEqual({ kind: 'collapse' })
  })
})

describe('stepSidebarWidth', () => {
  it('moves by the key step and clamps', () => {
    expect(stepSidebarWidth(280, 1)).toBe(296)
    expect(stepSidebarWidth(280, -1)).toBe(264)
    expect(stepSidebarWidth(SIDEBAR_MAX_WIDTH, 1)).toBe(SIDEBAR_MAX_WIDTH)
    expect(stepSidebarWidth(SIDEBAR_MIN_WIDTH, -1)).toBe(SIDEBAR_MIN_WIDTH)
  })
})

describe('isNarrowViewport', () => {
  it('is true at or below the breakpoint', () => {
    expect(isNarrowViewport(900)).toBe(true)
    expect(isNarrowViewport(901)).toBe(false)
  })
})
