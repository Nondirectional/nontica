// ContextRing 组件测试（12-13-context-usage-ring）：百分比纯函数的边界、
// 未知值/已知值的渲染形态（占位「–」vs 整数百分比）、颜色档位，以及
// aria-label / title 里「百分比 + token 明细」的可读文案。

import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { ContextRing, contextUsagePercent } from './ContextRing'
import type { ContextUsageSample } from '../../../shared/protocol'

afterEach(() => {
  cleanup()
})

/** 一条已知值的样本：6200 / 10000 = 62%（用整数百分比，避免四舍五入误差）。 */
function sample(tokens: number | null, window: number | null, at = '2026-12-13T10:00:00Z'): ContextUsageSample {
  return { tokens, context_window: window, sampled_at: at }
}

const known = sample(6200, 10000)

function ringSvg(): SVGSVGElement {
  const svg = screen.getByTestId('context-ring').querySelector('svg')
  if (svg === null) throw new Error('ring svg not found')
  return svg
}

describe('contextUsagePercent', () => {
  it('tokens / context_window 都能算出来时返回百分比', () => {
    expect(contextUsagePercent(sample(6200, 10000))).toBeCloseTo(62, 10)
    expect(contextUsagePercent(sample(0, 10000))).toBe(0)
  })

  it('tokens 为 null（刚压缩完、pi 还答不出来）时返回 null 而不是 0', () => {
    expect(contextUsagePercent(sample(null, 10000))).toBeNull()
  })

  it('context_window 为 0 / null 时返回 null（分母无效，不能编一个百分比）', () => {
    expect(contextUsagePercent(sample(6200, 0))).toBeNull()
    expect(contextUsagePercent(sample(6200, null))).toBeNull()
  })

  it('tokens 超过 context_window 时钳到 100（pi 估算可能略微超出窗口）', () => {
    expect(contextUsagePercent(sample(15000, 10000))).toBe(100)
  })

  it('没有样本（sample=null）时返回 null', () => {
    expect(contextUsagePercent(null)).toBeNull()
  })
})

describe('ContextRing 0%', () => {
  it('0% 只画 track，不画进度弧（round linecap 会在 12 点画出一个点）', () => {
    render(<ContextRing sample={sample(0, 10000)} scopeLabel="本对话" />)
    const ring = screen.getByTestId('context-ring')
    expect(ring.getAttribute('data-percent')).toBe('0')
    expect(ringSvg().querySelectorAll('circle')).toHaveLength(1)
  })
})

describe('ContextRing 未知值', () => {
  it('渲染占位「–」、data-percent 为空串、环上只有 track 一个 circle', () => {
    render(<ContextRing sample={null} scopeLabel="本对话" />)
    const ring = screen.getByTestId('context-ring')
    expect(ring.textContent).toBe('–')
    expect(ring.getAttribute('data-percent')).toBe('')
    // 只有底槽：没有进度弧可以画。
    expect(ringSvg().querySelectorAll('circle')).toHaveLength(1)
    // 未知值用低调色，而不是把它画成一个「健康」的 accent 环。
    expect(ring.className).toContain('text-fg-subtle')
  })
})

describe('ContextRing 已知值', () => {
  it('圆心渲染整数百分比、data-percent 同步，进度弧长度大于 0', () => {
    render(<ContextRing sample={known} scopeLabel="本对话" />)
    const ring = screen.getByTestId('context-ring')
    expect(ring.textContent).toBe('62')
    expect(ring.getAttribute('data-percent')).toBe('62')

    const circles = ringSvg().querySelectorAll('circle')
    expect(circles).toHaveLength(2) // track + progress
    // React 把 strokeDasharray 写成 DOM 属性 stroke-dasharray。
    const dash = circles[1].getAttribute('stroke-dasharray') ?? ''
    const [drawn] = dash.split(' ')
    expect(Number.parseFloat(drawn)).toBeGreaterThan(0)
  })

  it('颜色按档位切：30% accent、70% warning、90% error，未知走 subtle', () => {
    const cases: [ContextUsageSample | null, string][] = [
      [sample(300, 1000), 'text-accent'],
      [sample(700, 1000), 'text-warning'],
      [sample(900, 1000), 'text-error'],
      [null, 'text-fg-subtle'],
    ]
    for (const [s, klass] of cases) {
      render(<ContextRing sample={s} scopeLabel="本对话" />)
      expect(screen.getByTestId('context-ring').className).toContain(klass)
      cleanup()
    }
  })

  it('aria-label 与 title 都带上百分比和 token 明细（悬停能读到真实数字）', () => {
    render(<ContextRing sample={known} scopeLabel="本对话" />)
    const ring = screen.getByTestId('context-ring')
    // formatTokens: 6200 → 6.2k，10000 → 10.0k（10 < 100 所以保留一位小数）
    expect(ring.getAttribute('aria-label')).toBe('本对话上下文已用 62%（6.2k / 10.0k tokens）')
    expect(ring.getAttribute('title')).toBe('上下文已用 62% · 6.2k / 10.0k tokens')
    expect(ring.getAttribute('role')).toBe('img')
  })
})
