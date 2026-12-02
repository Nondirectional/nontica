// useNow tests: emits a stable Date reference between ticks, a new one
// after each interval, and cleans up on unmount (no post-unmount updates).

import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useNow } from './hooks'

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('useNow', () => {
  it('returns the same Date reference between ticks', () => {
    const { result } = renderHook(() => useNow(30_000))
    const first = result.current
    act(() => {
      vi.advanceTimersByTime(29_999)
    })
    expect(result.current).toBe(first)
  })

  it('re-emits a fresh Date every 30s', () => {
    const { result } = renderHook(() => useNow(30_000))
    const first = result.current
    act(() => {
      vi.advanceTimersByTime(30_000)
    })
    expect(result.current).not.toBe(first)
    expect(result.current.getTime()).toBeGreaterThanOrEqual(first.getTime() + 30_000)
    const second = result.current
    act(() => {
      vi.advanceTimersByTime(30_000)
    })
    expect(result.current).not.toBe(second)
  })

  it('stops ticking after unmount', () => {
    const { result, unmount } = renderHook(() => useNow(30_000))
    const first = result.current
    unmount()
    act(() => {
      vi.advanceTimersByTime(120_000)
    })
    expect(result.current).toBe(first)
  })
})
