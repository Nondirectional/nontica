import { describe, it, expect } from 'vitest'
import { loadHighlighter } from './Markdown'

// Real shiki (no mock): this is the exact loader the renderer uses, and its
// output is injected with dangerouslySetInnerHTML, so escaping is load-bearing.
describe('loadHighlighter (real shiki, lazy pack)', () => {
  it('loads and highlights every registered language', async () => {
    const hl = await loadHighlighter()
    expect(hl).not.toBeNull()
    for (const lang of ['javascript', 'typescript', 'bash', 'json', 'go', 'python']) {
      const html = hl!.codeToHtml('x = 1', { lang, theme: 'github-dark' })
      expect(html, lang).toContain('<pre')
      expect(html, lang).toContain('shiki')
    }
  })

  it('escapes HTML metacharacters in code (innerHTML safety)', async () => {
    const hl = await loadHighlighter()
    const html = hl!.codeToHtml('const s = "<img src=x onerror=alert(1)>"; // <script>&amp;', { lang: 'javascript', theme: 'github-dark' })
    // shiki emits hex entities (&#x3C; = <, &#x26; = &); what matters is that
    // no raw tag opener survives into the string we inject via innerHTML.
    expect(html).not.toMatch(/<(img|script)\b/)
    expect(html).toContain('&#x3C;img')
    expect(html).toContain('&#x3C;script')
    expect(html).toContain('&#x26;amp;')
    // The only tags present are shiki's own scaffold.
    const tags = [...html.matchAll(/<([a-z][a-z0-9-]*)/g)].map((m) => m[1])
    expect([...new Set(tags)].sort()).toEqual(['code', 'pre', 'span'])
  })

  it('resolves the light theme too (theme follows <html class="dark">)', async () => {
    const hl = await loadHighlighter()
    expect(hl!.codeToHtml('echo hi', { lang: 'bash', theme: 'github-light' })).toContain('github-light')
  })
})
