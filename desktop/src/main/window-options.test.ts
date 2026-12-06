// Tests for the integrated-titlebar window options (12-05) and the overlay
// color table's agreement with @non/ui tokens.css. Pure module — no electron
// mock needed (window-options.ts only imports types from electron).

import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { TOOLBAR_HEIGHT, titleBarOptions, overlayOptions, isResolvedTheme } from './window-options'

describe('titleBarOptions', () => {
  it('darwin: hidden titlebar, WCO height, traffic lights right of the AppRail Brand', () => {
    const opts = titleBarOptions('darwin')
    expect(opts.titleBarStyle).toBe('hidden')
    expect(opts.titleBarOverlay.height).toBe(40)
    expect(opts.titleBarOverlay.height).toBe(TOOLBAR_HEIGHT)
    // Close-button left edge = AppRail 56 + 12 gap; y = 13 centers the
    // ~12-14px buttons in the 40px container (offset from container bottom).
    expect(opts.trafficLightPosition).toEqual({ x: 68, y: 13 })
    // mac carries no overlay colors — setTitleBarOverlay is not called there.
    expect(opts.titleBarOverlay).not.toHaveProperty('color')
    expect(opts.titleBarOverlay).not.toHaveProperty('symbolColor')
  })

  it('linux and win32: WCO height only, no traffic-light position', () => {
    for (const platform of ['linux', 'win32']) {
      const opts = titleBarOptions(platform)
      expect(opts.titleBarStyle).toBe('hidden')
      expect(opts.titleBarOverlay.height).toBe(40)
      expect(opts.trafficLightPosition).toBeUndefined()
    }
  })
})

/** Read the tokens.css block (`:root {` or `.dark {`) up to its closing `}`
 *  and pull one custom property out of it. Simple on purpose: the file is a
 *  flat list of `--name: value;` lines. */
function cssBlockVar(css: string, selector: string, name: string): string {
  const start = css.indexOf(`${selector} {`)
  expect(start, `${selector} block not found`).toBeGreaterThanOrEqual(0)
  const end = css.indexOf('}', start)
  const block = css.slice(start, end)
  const m = block.match(new RegExp(`${name}:\\s*([^;]+);`))
  expect(m, `${name} not found in ${selector}`).not.toBeNull()
  return (m?.[1] ?? '').trim()
}

describe('isResolvedTheme', () => {
  it('accepts the two literal themes and narrows to ResolvedTheme', () => {
    expect(isResolvedTheme('light')).toBe(true)
    expect(isResolvedTheme('dark')).toBe(true)
  })

  it('rejects everything else the renderer could send', () => {
    for (const bad of [undefined, null, '', 'LIGHT', 'system', 0, {}, ['dark']]) {
      expect(isResolvedTheme(bad)).toBe(false)
    }
  })
})

describe('overlayOptions matches @non/ui tokens.css', () => {
  // Located from this test file (src/main/) — desktop/node_modules/@non/ui.
  const tokensPath = resolve(dirname(fileURLToPath(import.meta.url)), '../../node_modules/@non/ui/src/tokens.css')
  const css = readFileSync(tokensPath, 'utf8')

  it('light: color = :root --bg, symbolColor = :root --fg-muted', () => {
    const light = overlayOptions('light')
    expect(light.height).toBe(TOOLBAR_HEIGHT)
    expect(light.color).toBe(cssBlockVar(css, ':root', '--bg'))
    expect(light.symbolColor).toBe(cssBlockVar(css, ':root', '--fg-muted'))
  })

  it('dark: color = .dark --bg, symbolColor = .dark --fg-muted', () => {
    const dark = overlayOptions('dark')
    expect(dark.height).toBe(TOOLBAR_HEIGHT)
    expect(dark.color).toBe(cssBlockVar(css, '.dark', '--bg'))
    expect(dark.symbolColor).toBe(cssBlockVar(css, '.dark', '--fg-muted'))
  })
})
