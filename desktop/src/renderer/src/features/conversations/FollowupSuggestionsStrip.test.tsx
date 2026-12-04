import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { TooltipProvider } from '@non/ui'
import { realtimeStore } from '../../store/realtime'
import { FollowupSuggestionsStrip } from './FollowupSuggestionsStrip'
import type { FollowupSuggestion } from '../../../../shared/protocol'

function renderStrip(props: Partial<Parameters<typeof FollowupSuggestionsStrip>[0]> = {}) {
  const onPick = vi.fn()
  render(
    <TooltipProvider>
      <FollowupSuggestionsStrip taskId="t1" busy={false} onPick={onPick} {...props} />
    </TooltipProvider>,
  )
  return { onPick }
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('FollowupSuggestionsStrip', () => {
  it('renders nothing when the turn has no suggestions and is not pending', () => {
    renderStrip()
    expect(screen.queryByText('接下来可以问')).toBeNull()
    expect(document.querySelector('[data-followup-suggestions]')).toBeNull()
  })

  it('shows the skeleton (aria-busy) while the turn is pending', () => {
    realtimeStore.markFollowupPending('t1', Date.now() + 75_000)
    renderStrip()
    const strip = document.querySelector('[data-followup-suggestions]') as HTMLElement
    expect(strip.getAttribute('aria-busy')).toBe('true')
    expect(strip.getAttribute('data-followup-pending')).toBe('true')
    expect(screen.getByText('接下来可以问')).toBeTruthy()
    expect(screen.getByText('正在生成后续提问建议…')).toBeTruthy()
    expect(strip.querySelectorAll('.animate-pulse').length).toBe(3)
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('the skeleton disappears once the pending deadline passes', () => {
    realtimeStore.markFollowupPending('t1', Date.now() + 1_000)
    renderStrip()
    expect(document.querySelector('[data-followup-pending="true"]')).not.toBeNull()
    act(() => {
      vi.advanceTimersByTime(1_001)
    })
    expect(document.querySelector('[data-followup-suggestions]')).toBeNull()
  })

  it('renders one pill per suggestion with the label as accessible name and the full prompt as tooltip', () => {
    const list: FollowupSuggestion[] = [
      { label: '为什么？', prompt: '请详细解释一下为什么这次修改解决了问题' },
      { label: '怎么验证？', prompt: '我应该怎么验证这个修复在所有环境下都生效？' },
    ]
    realtimeStore.setFollowupSuggestions('t1', list)
    renderStrip()
    const strip = document.querySelector('[data-followup-suggestions]') as HTMLElement
    expect(strip.getAttribute('aria-busy')).toBeNull()
    const buttons = within(strip).getAllByRole('button')
    expect(buttons.map((b) => b.textContent)).toEqual(['为什么？', '怎么验证？'])
    // The tooltip carries the full prompt (what a click will send): radix
    // mounts the content only after the hover delay, as in the kit's own test.
    expect(screen.queryByText(list[0].prompt)).toBeNull()
    fireEvent.pointerMove(buttons[0], { pointerType: 'mouse' })
    act(() => {
      vi.advanceTimersByTime(400)
    })
    expect(screen.getByRole('tooltip').textContent).toBe(list[0].prompt)
  })

  it('busy disables every pill', () => {
    realtimeStore.setFollowupSuggestions('t1', [
      { label: 'a', prompt: 'pa' },
      { label: 'b', prompt: 'pb' },
    ])
    renderStrip({ busy: true })
    for (const b of screen.getAllByRole('button')) expect(b).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'a' }))
  })

  it('clicking a pill calls onPick with the suggestion prompt', () => {
    realtimeStore.setFollowupSuggestions('t1', [{ label: 'a', prompt: 'full prompt a' }])
    const { onPick } = renderStrip()
    fireEvent.click(screen.getByRole('button', { name: 'a' }))
    expect(onPick).toHaveBeenCalledTimes(1)
    expect(onPick).toHaveBeenCalledWith('full prompt a')
  })

  it('an empty-suggestions frame after pending clears the skeleton', () => {
    realtimeStore.markFollowupPending('t1', Date.now() + 75_000)
    renderStrip()
    expect(document.querySelector('[aria-busy="true"]')).not.toBeNull()
    act(() => {
      realtimeStore.setFollowupSuggestions('t1', [])
    })
    expect(document.querySelector('[data-followup-suggestions]')).toBeNull()
  })

  it('the button keeps max-w-full so a long label truncates instead of pushing the row wider', () => {
    realtimeStore.setFollowupSuggestions('t1', [
      { label: '这是一个非常非常长的追问建议文案'.repeat(4), prompt: 'p' },
    ])
    renderStrip()
    const button = screen.getByRole('button', { name: /长/ })
    expect(button.className).toContain('max-w-full')
    expect(button.className).toContain('shrink-0')
    expect(button.querySelector('span.truncate')).not.toBeNull()
  })

  it('a suggestions frame arriving during pending replaces the skeleton with pills', () => {
    realtimeStore.markFollowupPending('t1', Date.now() + 75_000)
    renderStrip()
    act(() => {
      realtimeStore.setFollowupSuggestions('t1', [{ label: 'late', prompt: 'p' }])
    })
    expect(document.querySelector('[aria-busy="true"]')).toBeNull()
    expect(screen.getByRole('button', { name: 'late' })).toBeTruthy()
  })
})
