// Markdown rendering for assistant text messages: react-markdown + remark-gfm
// with lazy shiki highlighting. `streaming` appends the kit's blinking cursor
// span (styled by @non/ui markdown.css's .streaming-cursor) at the end of the
// last line while the turn is still growing.
//
// Highlighting decision (design §3.3, verified against shiki@4.6.0 exports):
// we use `shiki/core` + `createJavaScriptRegexEngine` (pure JS, no wasm) +
// static ESM packs from `@shikijs/langs` / `@shikijs/themes`. The oniguruma
// engine would need to fetch/instantiate `onig.wasm`; under CSP
// `default-src 'self'` with `connect-src` open by scheme (`main/csp.ts`), and with
// file:// in packaged builds, a fetch()-based wasm load path is fragile — the
// JS engine avoids that entire class of problems. Verified locally:
// createHighlighterCoreSync + JS engine + static lang imports produce HTML
// with zero network access. All of this is behind a dynamic import() so it
// stays out of the first-screen bundle; until loaded, code blocks render as
// a plain <pre>.

import { memo, useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import ReactMarkdown from 'react-markdown'
import type { Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useToast } from '@non/ui'
import { IconCheck } from '@non/ui'

/** Languages registered in the lazy highlighter (keep the set small). */
type Highlighter = {
  codeToHtml: (code: string, opts: { lang: string; theme: string }) => string
}

let highlighterPromise: Promise<Highlighter | null> | null = null

/**
 * Load the highlighter once per renderer process. Resolves to null when
 * loading fails (bundle chunk error, odd CSP) — callers then keep the plain
 * <pre> rendering permanently.
 */
export function loadHighlighter(): Promise<Highlighter | null> {
  if (!highlighterPromise) {
    highlighterPromise = (async () => {
      try {
        // The pack roots (@shikijs/langs, @shikijs/themes) only export name
        // lists — the grammar/theme objects live in per-item subpaths. Import
        // those by name; Vite still puts them all in one lazy chunk because
        // every import below is dynamic.
        const [{ createHighlighterCoreSync }, { createJavaScriptRegexEngine }, langs, themes] = await Promise.all([
          import('shiki/core'),
          import('@shikijs/engine-javascript'),
          Promise.all([
            import('@shikijs/langs/javascript'),
            import('@shikijs/langs/typescript'),
            import('@shikijs/langs/bash'),
            import('@shikijs/langs/json'),
            import('@shikijs/langs/go'),
            import('@shikijs/langs/python'),
          ]),
          Promise.all([import('@shikijs/themes/github-light'), import('@shikijs/themes/github-dark')]),
        ])
        return createHighlighterCoreSync({
          themes: [themes[0].default, themes[1].default] as never,
          langs: langs.map((m) => m.default) as never,
          engine: createJavaScriptRegexEngine({ forgiving: true }),
        })
      } catch {
        // No highlighter is survivable: code blocks stay plain <pre>.
        return null
      }
    })()
  }
  return highlighterPromise
}

/** Theme name flips with <html class="dark"> via a MutationObserver. */
function useDarkMode(): boolean {
  const [dark, setDark] = useState<boolean>(() => document.documentElement.classList.contains('dark'))
  useEffect(() => {
    const observer = new MutationObserver(() => {
      setDark(document.documentElement.classList.contains('dark'))
    })
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
    return () => observer.disconnect()
  }, [])
  return dark
}

interface CodeBlockProps {
  code: string
  lang: string
}

function CodeBlockImpl({ code, lang }: CodeBlockProps) {
  const [html, setHtml] = useState<string | null>(null)
  const dark = useDarkMode()
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [copied, setCopied] = useState(false)
  const toast = useToast()
  const normalized = lang === '' ? 'text' : lang

  useEffect(() => {
    let alive = true
    void loadHighlighter().then((hl) => {
      if (!alive || !hl) return
      try {
        setHtml(hl.codeToHtml(code, { lang: normalized, theme: dark ? 'github-dark' : 'github-light' }))
      } catch {
        // Unknown lang: highlighter throws — keep plain <pre>.
      }
    })
    return () => {
      alive = false
    }
  }, [code, normalized, dark])

  useEffect(() => () => {
    if (copyTimer.current) clearTimeout(copyTimer.current)
  }, [])

  const handleCopy = (): void => {
    void navigator.clipboard.writeText(code).then(
      () => {
        toast.success('已复制')
        setCopied(true)
        if (copyTimer.current) clearTimeout(copyTimer.current)
        copyTimer.current = setTimeout(() => setCopied(false), 1500)
      },
      () => toast.error('复制失败'),
    )
  }

  return (
    <div className="group/code relative my-2">
      <div className="flex items-center justify-between rounded-t-md border border-b-0 border-border bg-surface-hover px-3 py-1 text-xs text-fg-subtle">
        <span className="font-mono">{normalized}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-fg-muted transition-colors hover:bg-surface hover:text-fg"
        >
          {copied ? <IconCheck size={12} /> : null}
          {copied ? '已复制' : '复制'}
        </button>
      </div>
      {html ? (
        // shiki output: a <pre> with inline colors; trust the generator (no user HTML).
        <div className="markdown-code overflow-x-auto rounded-b-md border border-t-0 border-border" dangerouslySetInnerHTML={{ __html: html }} />
      ) : (
        // `markdown-code` + the index.css override keeps the kit's `.markdown-body pre`
        // --code-bg (#0d1117 in both themes) off this fallback: shiki's inline colors win
        // on the highlighted path, this <pre> has no inline style and would flash dark.
        <pre className="markdown-code overflow-x-auto rounded-b-md border border-t-0 border-border bg-surface-hover p-3 font-mono text-xs leading-relaxed text-fg-muted">
          <code>{code}</code>
        </pre>
      )}
    </div>
  )
}
const CodeBlock = memo(CodeBlockImpl)

/** Extract the raw text of inline content (for headings used as anchors etc). */
function textOf(node: ReactNode): string {
  if (node === null || node === undefined || typeof node === 'boolean') return ''
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(textOf).join('')
  if (typeof node === 'object' && 'props' in (node as { props?: { children?: ReactNode } })) {
    return textOf((node as { props?: { children?: ReactNode } }).props?.children)
  }
  return ''
}

const markdownComponents: Components = {
  // Strip the <pre> wrapper; CodeBlock renders its own container.
  pre: ({ children }) => <>{children}</>,
  code: ({ node: _node, className, children, ...rest }) => {
    const raw = textOf(children)
    const match = /language-(\S+)/.exec(className ?? '')
    const isBlock = match !== null || raw.includes('\n')
    if (isBlock) {
      return <CodeBlock code={raw.replace(/\n$/, '')} lang={match?.[1] ?? ''} />
    }
    return (
      <code className="rounded-sm bg-surface-hover px-1 py-0.5 font-mono text-[0.85em] text-fg" {...rest}>
        {children}
      </code>
    )
  },
  a: ({ children }) => (
    // No target=_blank: Electron renderer has no shell.openExternal bridge.
    // Render links as plain emphasized text (not clickable) to avoid
    // navigating the app window away.
    <span className="text-accent underline decoration-accent/40">{children}</span>
  ),
}

const MarkdownImpl = memo(
  function Markdown({ content, streaming }: { content: string; streaming?: boolean }) {
    return (
      <div className="markdown-body text-sm leading-relaxed text-fg">
        <ReactMarkdown remarkPlugins={[remarkGfm]} components={markdownComponents}>
          {content}
        </ReactMarkdown>
        {streaming === true ? <span className="streaming-cursor" aria-hidden="true" /> : null}
      </div>
    )
  },
  (prev, next) => prev.content === next.content && prev.streaming === next.streaming,
)

export const Markdown = MarkdownImpl
