// useCollapsedGroups (12-12): localStorage-backed folded-group set.
// Asserted through the hook (there is no visible DOM of its own): the write
// must land on every toggle, a remount must read it back, and unusable
// storage must degrade to「全部展开」instead of throwing.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook } from '@testing-library/react'
import { COLLAPSED_GROUPS_KEY } from './conversation-groups'
import { useCollapsedGroups } from './useCollapsedGroups'

const KEY = 'project:p-1'

beforeEach(() => {
  window.localStorage.clear()
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('useCollapsedGroups', () => {
  it('starts fully expanded and toggles a group on and off', () => {
    const { result } = renderHook(() => useCollapsedGroups())
    expect(result.current.isCollapsed(KEY)).toBe(false)
    act(() => result.current.toggle(KEY))
    expect(result.current.isCollapsed(KEY)).toBe(true)
    expect(result.current.collapsed.has(KEY)).toBe(true)
    act(() => result.current.toggle(KEY))
    expect(result.current.isCollapsed(KEY)).toBe(false)
    expect(result.current.collapsed.size).toBe(0)
  })

  it('persists every toggle, so a remount (or an app restart) reads it back', () => {
    const first = renderHook(() => useCollapsedGroups())
    act(() => first.result.current.toggle(KEY))
    expect(window.localStorage.getItem(COLLAPSED_GROUPS_KEY)).toBe(JSON.stringify([KEY]))
    first.unmount()

    const second = renderHook(() => useCollapsedGroups())
    expect(second.result.current.isCollapsed(KEY)).toBe(true)
    act(() => second.result.current.toggle(KEY))
    expect(window.localStorage.getItem(COLLAPSED_GROUPS_KEY)).toBe('[]')
  })

  it('treats a malformed stored value as「全部展开」', () => {
    window.localStorage.setItem(COLLAPSED_GROUPS_KEY, '{"nope":true}')
    const { result } = renderHook(() => useCollapsedGroups())
    expect(result.current.collapsed.size).toBe(0)
  })

  it('re-reads when the storage key changes (workspace switch does not inherit folds)', () => {
    const A = `${COLLAPSED_GROUPS_KEY}.ws-a`
    const B = `${COLLAPSED_GROUPS_KEY}.ws-b`
    window.localStorage.setItem(A, JSON.stringify([KEY]))
    const { result, rerender } = renderHook(({ key }: { key: string }) => useCollapsedGroups(key), {
      initialProps: { key: A },
    })
    expect(result.current.isCollapsed(KEY)).toBe(true)
    rerender({ key: B })
    // B has nothing stored: ws-a's folds must not follow the switch.
    expect(result.current.isCollapsed(KEY)).toBe(false)
    rerender({ key: A })
    expect(result.current.isCollapsed(KEY)).toBe(true)
  })

  it('survives storage that throws on read and on write', () => {
    vi.spyOn(window.localStorage, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })
    const { result } = renderHook(() => useCollapsedGroups())
    expect(result.current.collapsed.size).toBe(0)
    vi.spyOn(window.localStorage, 'setItem').mockImplementation(() => {
      throw new Error('denied')
    })
    // The write fails but the in-memory state still flips: folding a group is
    // never blocked by a storage error.
    act(() => result.current.toggle(KEY))
    expect(result.current.isCollapsed(KEY)).toBe(true)
  })
})
