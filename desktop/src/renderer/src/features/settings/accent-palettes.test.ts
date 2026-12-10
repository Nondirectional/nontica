import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  ACCENT_PALETTES,
  DEFAULT_ACCENT,
  isAccentColor,
  parseAccentColor,
  accentPalette,
} from './accent-palettes'

// 色板表与 index.css 的 [data-accent] 规则块是两份必须逐值一致的数据
// （PRD D1：字面量只许出现在这两处）；index.html 的内联防闪脚本无法 import，
// key 列表在那里是第三份手拷。index.css 无法在 jsdom 里求值，所以这里按文本
// 比对——不是「值出现在文件里」，而是「值出现在对的规则对的属性里」。
// 读文件走 import.meta.url（ESM 下无 __dirname），与 window-options.test.ts 同写法。
const HERE = dirname(fileURLToPath(import.meta.url))
const INDEX_CSS = readFileSync(resolve(HERE, '../../index.css'), 'utf8')
const KIT_TOKENS = readFileSync(resolve(HERE, '../../../../../node_modules/@non/ui/src/tokens.css'), 'utf8')
const INDEX_HTML = readFileSync(resolve(HERE, '../../../index.html'), 'utf8')

/** 取 `selector {` 到其闭合 `}` 的块并读出一个自定义属性（与 window-options.test.ts 同形）。 */
function cssBlockVar(css: string, selector: string, name: string): string {
  const start = css.indexOf(`${selector} {`)
  expect(start, `${selector} block not found`).toBeGreaterThanOrEqual(0)
  const end = css.indexOf('}', start)
  const block = css.slice(start, end)
  const m = block.match(new RegExp(`${name}:\\s*([^;]+);`))
  expect(m, `${name} not found in ${selector}`).not.toBeNull()
  return (m?.[1] ?? '').trim()
}

/** `selector {` 在文件里出现的次数（防重复规则：后者会静默覆盖前者）。 */
function cssBlockCount(css: string, selector: string): number {
  return css.split(`${selector} {`).length - 1
}

function lightSelector(key: string): string {
  return `[data-accent='${key}']`
}
function darkSelector(key: string): string {
  return `[data-accent='${key}'].dark`
}

describe('accent-palettes', () => {
  it('has 6 palettes with unique keys, 紫 first and equal to the default', () => {
    expect(ACCENT_PALETTES).toHaveLength(6)
    const keys = ACCENT_PALETTES.map((palette) => palette.key)
    expect(new Set(keys).size).toBe(keys.length)
    expect(keys[0]).toBe('purple')
    expect(DEFAULT_ACCENT).toBe('purple')
    expect(ACCENT_PALETTES.map((palette) => palette.label)).toEqual(['紫', '蓝', '青', '绿', '橙', '红'])
  })

  it('the 紫 palette is byte-identical to @non/ui tokens.css (:root / .dark)', () => {
    const purple = accentPalette('purple')
    expect(purple.light.accent).toBe(cssBlockVar(KIT_TOKENS, ':root', '--accent'))
    expect(purple.light.accentFg).toBe(cssBlockVar(KIT_TOKENS, ':root', '--accent-fg'))
    expect(purple.light.accentSoft).toBe(cssBlockVar(KIT_TOKENS, ':root', '--accent-soft'))
    expect(purple.dark.accent).toBe(cssBlockVar(KIT_TOKENS, '.dark', '--accent'))
    expect(purple.dark.accentFg).toBe(cssBlockVar(KIT_TOKENS, '.dark', '--accent-fg'))
    expect(purple.dark.accentSoft).toBe(cssBlockVar(KIT_TOKENS, '.dark', '--accent-soft'))
  })

  it('index.css carries every palette value in ITS OWN rule and property (no swaps, no dupes)', () => {
    for (const palette of ACCENT_PALETTES) {
      const light = lightSelector(palette.key)
      const dark = darkSelector(palette.key)
      // 每个 key 恰一条亮色规则 + 一条 `.dark` 组合规则：重复规则会让后者静默
      // 覆盖前者，丢 `.dark` 则暗色值会以 (0,1,0) 与亮色规则打架。
      expect(cssBlockCount(INDEX_CSS, light), `${light} must appear once`).toBe(1)
      expect(cssBlockCount(INDEX_CSS, dark), `${dark} must appear once`).toBe(1)
      // 值在对的属性里：accent 与 accent-fg 对调会变成白底彩字按钮。
      expect(cssBlockVar(INDEX_CSS, light, '--accent')).toBe(palette.light.accent)
      expect(cssBlockVar(INDEX_CSS, light, '--accent-fg')).toBe(palette.light.accentFg)
      expect(cssBlockVar(INDEX_CSS, light, '--accent-soft')).toBe(palette.light.accentSoft)
      expect(cssBlockVar(INDEX_CSS, dark, '--accent')).toBe(palette.dark.accent)
      expect(cssBlockVar(INDEX_CSS, dark, '--accent-fg')).toBe(palette.dark.accentFg)
      expect(cssBlockVar(INDEX_CSS, dark, '--accent-soft')).toBe(palette.dark.accentSoft)
    }
  })

  it('index.css declares no [data-accent] rule outside the palette table', () => {
    // 表外的孤儿规则（比如改 key 时忘了删旧规则）会是一个谁也选不到的死值，
    // 只认行首的选择器（规则在顶层，注释里的示例不在行首）。
    const declared = new Set([...INDEX_CSS.matchAll(/^\[data-accent='([a-z]+)'\]/gm)].map((m) => m[1]))
    expect([...declared].sort()).toEqual(ACCENT_PALETTES.map((p) => p.key).sort())
  })

  it('the [data-accent] rules are top-level: not inside any @layer (a layered rule loses to unlayered kit tokens)', () => {
    // 层叠依据（index.css 注释 / spec §Settings page）：kit 的 :root / .dark 令牌是无
    // layer 的顶层规则；我们的覆盖若进了 @layer，无论特异性多高都会输。文本判断：
    // 首条规则出现位置之前，最后一个 `@layer` 的闭合必须在它之前（即深度已回 0）。
    const first = INDEX_CSS.indexOf("[data-accent='purple'] {")
    expect(first).toBeGreaterThan(0)
    const before = INDEX_CSS.slice(0, first)
    let depth = 0
    for (const ch of before) {
      if (ch === '{') depth += 1
      else if (ch === '}') depth -= 1
    }
    expect(depth, '[data-accent] rules must sit outside every @layer / block').toBe(0)
  })

  it('the index.html anti-flash script lists exactly these keys, in order, and defaults to 紫', () => {
    // 内联脚本无法 import：key 列表与默认值在那里是手写拷贝，加第 7 个色板时
    // 漏改这里就会「首帧闪紫一下再变色」。按脚本的字面写法比对。
    const keysLiteral = `[${ACCENT_PALETTES.map((p) => `'${p.key}'`).join(', ')}]`
    expect(INDEX_HTML).toContain(keysLiteral)
    expect(INDEX_HTML).toContain("localStorage.getItem('accent')")
    expect(INDEX_HTML).toContain("palettes.indexOf(a) >= 0 ? a : 'purple'")
    expect(INDEX_HTML).toContain("setAttribute('data-accent'")
  })

  it('all colour literals are well-formed hex / rgba', () => {
    const hex = /^#[0-9a-f]{6}$/
    const rgba = /^rgba\(\d+, \d+, \d+, 0\.\d+\)$/
    for (const palette of ACCENT_PALETTES) {
      for (const values of [palette.light, palette.dark]) {
        expect(values.accent).toMatch(hex)
        expect(values.accentFg).toMatch(hex)
        expect(values.accentSoft).toMatch(rgba)
      }
    }
  })

  it('every palette meets WCAG AA 4.5:1 in both modes (PRD D5)', () => {
    // 主按钮 / 选中的 Tab / 选中日都用 accent 底 + accent-fg 字（kit Button 是
    // text-sm/xs 普通字重，不适用大字 3:1 例外）；暗色下 accent 还要能当文字
    // 读（text-accent 在 --surface 上）。第一版 teal #0e8a84 (4.21) / orange
    // #d9600a (3.73) 不达标，12-10 评审发现后调深——这条测试让 D5 的承诺可执行。
    const lum = (hex: string): number => {
      const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
        .map((v) => (v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)))
      return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }
    const contrast = (a: string, b: string): number => {
      const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x)
      return (hi + 0.05) / (lo + 0.05)
    }
    const DARK_SURFACE = '#101114' // kit tokens.css .dark --surface
    for (const palette of ACCENT_PALETTES) {
      expect(contrast(palette.light.accent, palette.light.accentFg), `${palette.key} light accent-fg on accent`).toBeGreaterThanOrEqual(4.5)
      expect(contrast(palette.dark.accent, palette.dark.accentFg), `${palette.key} dark accent-fg on accent`).toBeGreaterThanOrEqual(4.5)
      expect(contrast(palette.dark.accent, DARK_SURFACE), `${palette.key} dark accent as text on surface`).toBeGreaterThanOrEqual(4.5)
      expect(contrast(palette.light.accent, '#ffffff'), `${palette.key} light accent as text on surface`).toBeGreaterThanOrEqual(4.5)
    }
  })

  it('isAccentColor accepts only table keys', () => {
    for (const palette of ACCENT_PALETTES) expect(isAccentColor(palette.key)).toBe(true)
    expect(isAccentColor('neon')).toBe(false)
    expect(isAccentColor('')).toBe(false)
    expect(isAccentColor(undefined)).toBe(false)
    expect(isAccentColor(42)).toBe(false)
  })

  it('parseAccentColor falls back to the default on anything unknown', () => {
    expect(parseAccentColor('blue')).toBe('blue')
    expect(parseAccentColor('neon')).toBe(DEFAULT_ACCENT)
    expect(parseAccentColor(null)).toBe(DEFAULT_ACCENT)
    expect(parseAccentColor(undefined)).toBe(DEFAULT_ACCENT)
  })

  it('accentPalette throws on an unknown key instead of silently falling back', () => {
    expect(() => accentPalette('blue')).not.toThrow()
    expect(() => accentPalette('neon' as never)).toThrow(/unknown accent palette/)
  })
})
