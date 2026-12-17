// MessageStream component tests: block layout rendering (11-30-activity-
// rollup-result-split, 12-09 blocks). Intermediate text renders as its OWN
// markdown body BETWEEN the process stretches (NOT in the activity list),
// the final reply after the last tool is the round's last markdown body.
// A round still in flight (the trailing round with `running`) shows the
// activity window (newest 5 + 展开全部 / 收起); a FINISHED round folds its whole
// process (intermediate prose + every stretch) into one「执行过程 · 共 N 条」
// header and keeps only the result visible (12-13-activity-auto-collapse).
// Collapsed thinking rows summarize their LAST non-empty line (streaming
// deltas keep following the newest line), tool rows expand to INPUT/OUTPUT,
// errors render below all blocks in danger style, user messages render as
// right-aligned bubbles, and the streaming cursor appears only on the last
// round's final (non-empty) text block. react-markdown renders for real
// (jsdom-safe). The scroll window cuts on round boundaries and counts hidden
// ROUNDS, not rows (12-09-run-load-more-count).

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { MessageStream, TaskTranscriptView } from './MessageStream'
import { ACTIVITY_WINDOW } from './ActivityRollup'
import type { Message } from '../../../../shared/protocol'
import { realtimeStore } from '../../store/realtime'

const WID = '11111111-1111-4111-8111-111111111111'

// Hoisted mocks: vi.mock factories run before imports, so any referenced
// binding must come from vi.hoisted.
const { toastSpies } = vi.hoisted(() => ({
  toastSpies: {
    error: (): void => {},
    success: (): void => {},
    info: (): void => {},
    warning: (): void => {},
  },
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => toastSpies,
  }
})

function pushMessages(taskId: string, messages: Message[]): void {
  realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [] })
  realtimeStore.appendMessages(taskId, messages)
}

let seqCounter = 0

function msg(partial: Partial<Message> & { type: string }): Message {
  seqCounter += 1
  return {
    id: `m-${seqCounter}`,
    task_id: 't-render',
    seq: seqCounter,
    type: partial.type,
    tool: partial.tool ?? null,
    call_id: partial.call_id ?? null,
    content: partial.content ?? null,
    input: partial.input,
    output: partial.output ?? null,
    output_truncated: partial.output_truncated ?? null,
    created_at: '2026-01-01T00:00:00Z',
  }
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  seqCounter = 0
})

describe('MessageStream transcript rendering', () => {
  it('renders a pure-text round as one markdown body with no activity list', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: '帮我修一下这个 bug' }),
      msg({ type: 'text', content: '# 标题\n\n正文 **加粗**' }),
      msg({ type: 'text', content: '的后半段' }),
      msg({ type: 'text', content: '，继续。' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(container.querySelectorAll('.markdown-body')).toHaveLength(1)
    expect(container.querySelector('[data-activity-list]')).toBeNull()
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('标题')
    expect(screen.getByText('加粗')).toBeInTheDocument()
    const body = container.querySelector('.markdown-body')
    expect(body?.textContent).toContain('的后半段，继续。')
  })

  it('renders intermediate text as its own markdown block between the process segments', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: '找一下配置' }),
      msg({ type: 'text', content: '我先看看' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/etc/hosts' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: '127.0.0.1 localhost' }),
      msg({ type: 'text', content: '找到了' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" running />)
    // AC4: text stretches are markdown bodies in time order, the process
    // stretch sits between them, and NO text row remains in the list.
    const bodies = container.querySelectorAll('.markdown-body')
    expect(bodies).toHaveLength(2)
    expect(bodies[0].textContent).toContain('我先看看')
    expect(bodies[1].textContent).toContain('找到了')
    expect(container.querySelectorAll('[data-activity-list]')).toHaveLength(1)
    const list = container.querySelector('[data-activity-list]')
    expect(list?.querySelectorAll('[data-activity="tool"]')).toHaveLength(1)
    expect(list?.querySelector('[data-activity="text"]')).toBeNull()
    expect(container.querySelectorAll('[data-turn="assistant"]')).toHaveLength(2)
    // DOM order: first body → list → second body (time order).
    expect(list).not.toBeNull()
    expect(bodies[0].compareDocumentPosition(list as Node) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect((list as Element).compareDocumentPosition(bodies[1]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)

    // Full five-block sequence: [text A, tool c1, text B, text C, tool c2,
    // text D] → body(A) → list(c1) → body(B+C) → list(c2) → body(D).
    // Consecutive text deltas merge into one block (B and C share a body).
    pushMessages('t-render5', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: 'A' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'x' }),
      msg({ type: 'text', content: 'B' }),
      msg({ type: 'text', content: 'C' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c2', input: { path: '/b' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c2', output: 'y' }),
      msg({ type: 'text', content: 'D' }),
    ])
    cleanup()
    const five = render(<MessageStream taskId="t-render5" running />).container
    const fiveBodies = [...five.querySelectorAll('.markdown-body')]
    const fiveLists = [...five.querySelectorAll('[data-activity-list]')]
    expect(fiveBodies).toHaveLength(3)
    expect(fiveLists).toHaveLength(2)
    expect(fiveBodies.map((b) => b.textContent)).toEqual(['A', 'BC', 'D'])
    expect(fiveBodies[0].compareDocumentPosition(fiveLists[0]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(fiveLists[0].compareDocumentPosition(fiveBodies[1]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(fiveBodies[1].compareDocumentPosition(fiveLists[1]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(fiveLists[1].compareDocumentPosition(fiveBodies[2]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('renders thinking rows as activities with the brain icon kind', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: '内心独白' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'ok' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" running />)
    expect(container.querySelector('[data-activity="thinking"]')).not.toBeNull()
    // Expand the thinking row to see its full text (the summary row and the
    // expanded body both carry the text — match on all occurrences).
    fireEvent.click(screen.getAllByText('内心独白')[0])
    const details = container.querySelector('[data-activity="thinking"] details')
    expect(details?.hasAttribute('open')).toBe(true)
  })

  it('expands a tool activity to INPUT / OUTPUT with the output text', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/etc/hosts' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: '127.0.0.1 localhost' }),
    ])
    render(<MessageStream taskId="t-render" running />)
    const toolRow = screen.getByText('read /etc/hosts')
    fireEvent.click(toolRow)
    expect(screen.getByText('OUTPUT')).toBeInTheDocument()
    expect(screen.getByText('127.0.0.1 localhost')).toBeInTheDocument()
  })

  it('shows the 已截断 / 无结果 / 无调用 badges for tool rows', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_use', tool: 'bash', call_id: 'c2', input: { command: 'cat big.log' } }),
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c2', output: 'partial…', output_truncated: true }),
    ])
    render(<MessageStream taskId="t-render" running />)
    expect(screen.getAllByText('已截断').length).toBeGreaterThanOrEqual(1)

    pushMessages('t-unpaired', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_result', tool: 'solo', call_id: 'cx', output: 'orphan' }),
    ])
    cleanup()
    render(<MessageStream taskId="t-unpaired" running />)
    expect(screen.getByText('无调用')).toBeInTheDocument()
  })

  it('collapses the activity list to the newest 5 rows with 展开全部 / 收起', () => {
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    // Alternating thinking / single-half tool rows with DIFFERENT tool names:
    // text is no longer an activity (12-09: it renders as its own markdown
    // block), same-kind neighbours merge into one activity, and consecutive
    // same-tool calls would collapse into a tool_group — so the alternation
    // plus distinct names is what keeps one row per step. The size is a
    // FIXED 25 steps + the read row (26 rows), deliberately NOT derived
    // from ACTIVITY_WINDOW: the row-number expectations below are absolute
    // (「步骤 22」, not「the newest」), and a window-sized fixture would
    // silently rescale them when the constant changes (12-12-activity-window-5
    // moved 15 → 5 and a `+ 10` fixture shrank to 16 rows, which would have
    // made「newest window = 5」and「whole list = 5 + something」the same thing).
    for (let i = 1; i <= 25; i++) {
      messages.push(
        i % 2 === 0
          ? msg({ type: 'thinking', content: `步骤 ${i}` })
          : msg({ type: 'tool_use', tool: `tool-${i}`, call_id: `cc${i}`, input: { path: '/a' } }),
      )
    }
    messages.push(msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }))
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" running />)

    const rows = () => container.querySelectorAll('[data-activity]:not([data-activity="error"])')
    // Collapsed: newest 5 (i = 22..25 + the read row), the older 21 rows
    // are hidden. Row textContent doubles (summary + expanded body stay
    // mounted), so compare the trimmed single line via each row's summary
    // span instead. i = 22 is a thinking row, i = 20 the newest HIDDEN
    // thinking row — that is the one the window must not show.
    const summaries = () => [...rows()].map((r) => r.querySelector('span.truncate')?.textContent ?? '')
    expect(rows()).toHaveLength(ACTIVITY_WINDOW)
    expect(ACTIVITY_WINDOW).toBe(5) // the absolute row numbers below assume the 12-12 window
    expect(container.querySelector('[data-activity-list]')?.textContent).toContain('共 26 条')
    expect(summaries()).not.toContain('步骤 20')
    expect(summaries()).toContain('步骤 22')
    expect(summaries()).toContain('步骤 24')

    fireEvent.click(screen.getByRole('button', { name: '展开全部' }))
    expect(rows()).toHaveLength(26)
    // Oldest rows: i=1 is a tool row (odd i), i=2 the first thinking row.
    expect(summaries()).toContain('tool-1 /a')
    expect(summaries()).toContain('步骤 2')

    fireEvent.click(screen.getByRole('button', { name: '收起' }))
    expect(rows()).toHaveLength(ACTIVITY_WINDOW)
  })

  // The window boundary itself (AC2 below, AC1 in the next case), both
  // from 12-12-activity-window-5. The header count and the 展开全部 button
  // key off the block's FULL length — exactly ACTIVITY_WINDOW rows is
  // still「everything visible, nothing to expand」, and the
  // (ACTIVITY_WINDOW + 1)-th row is what turns the list into「newest N +
  // 展开全部」. A regression that compared with `>=`, or sliced one row too
  // few / too many, turns one of these two red.
  it('shows a block of exactly ACTIVITY_WINDOW rows in full, with no 展开全部 button', () => {
    // Single-half tool rows with distinct names: one row per step, no
    // grouping, so the block is exactly ACTIVITY_WINDOW long.
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    for (let i = 1; i <= ACTIVITY_WINDOW; i++) {
      messages.push(msg({ type: 'tool_use', tool: `t-${i}`, call_id: `cb${i}`, input: { path: '/a' } }))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" running />)
    const rows = () => [...container.querySelectorAll('[data-activity-list] > ol > [data-activity]')]
    expect(rows()).toHaveLength(ACTIVITY_WINDOW)
    expect(container.querySelector('[data-activity-list]')?.textContent).toContain(`共 ${ACTIVITY_WINDOW} 条`)
    expect(screen.queryByRole('button', { name: '展开全部' })).toBeNull()
    expect(rows()[0]?.textContent).toContain('t-1') // the OLDEST row is still there — nothing was cut
  })

  it('folds a block of ACTIVITY_WINDOW + 1 rows to the newest ACTIVITY_WINDOW and offers 展开全部', () => {
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    for (let i = 1; i <= ACTIVITY_WINDOW + 1; i++) {
      messages.push(msg({ type: 'tool_use', tool: `t-${i}`, call_id: `cb${i}`, input: { path: '/a' } }))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" running />)
    const rows = () => [...container.querySelectorAll('[data-activity-list] > ol > [data-activity]')]
    expect(rows()).toHaveLength(ACTIVITY_WINDOW)
    expect(rows()[0]?.textContent).toContain('t-2') // t-1 fell out of the window
    expect(container.querySelector('[data-activity-list]')?.textContent).toContain(`共 ${ACTIVITY_WINDOW + 1} 条`)
    fireEvent.click(screen.getByRole('button', { name: '展开全部' }))
    expect(rows()).toHaveLength(ACTIVITY_WINDOW + 1)
    expect(rows()[0]?.textContent).toContain('t-1')
  })

  // AC1: a collapsed thinking row summarizes its LAST non-empty line, so a
  // streaming think keeps showing where it currently is (12-09 D1). The
  // expansion check targets the expanded-state div's own textContent: jsdom
  // keeps closed-<details> content in the DOM, so container.textContent
  // would contain the full text either way.
  it('summarizes a thinking row with its last non-empty line and expands to the full text', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: '第一行\n第二行\n\n  第三行  ' }),
    ])
    const { container, rerender } = render(<MessageStream taskId="t-render" running />)
    const summarySpan = () =>
      container.querySelector('[data-activity="thinking"]')?.querySelector('span.truncate')?.textContent ?? ''
    expect(summarySpan()).toBe('第三行')

    // A streaming delta appends ONE new row (appendMessages merges by seq,
    // like ui:messages) — the same thinking activity continues and the
    // summary follows to the newest line.
    pushMessages('t-render', [msg({ type: 'thinking', content: '\n第四行' })])
    rerender(<MessageStream taskId="t-render" running />)
    expect(summarySpan()).toBe('第四行')

    // Expanded: the whitespace-pre-wrap body carries the FULL merged text
    // (deltas concatenated — pi deltas are raw slices of one text). Target
    // the expanded body div itself (inside the kit's content wrapper — jsdom
    // keeps closed-<details> content in the DOM, so container.textContent
    // could not tell open from closed).
    const row = container.querySelector('[data-activity="thinking"]')
    expect(row?.querySelector('details')?.hasAttribute('open')).toBe(false)
    fireEvent.click(row?.querySelector('summary') as HTMLElement)
    expect(row?.querySelector('details')?.hasAttribute('open')).toBe(true)
    expect(row?.querySelector('details div.whitespace-pre-wrap')?.textContent).toBe('第一行\n第二行\n\n  第三行  \n第四行')

    // A long single line degrades to the first 60 chars (truncate → …).
    pushMessages('t-long', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: 'x'.repeat(80) }),
    ])
    cleanup()
    const long = render(<MessageStream taskId="t-long" running />)
    const longSpan = long.container
      .querySelector('[data-activity="thinking"]')
      ?.querySelector('span.truncate')?.textContent
    expect(longSpan).toHaveLength(61)
    expect(longSpan?.endsWith('…')).toBe(true)
  })

  it('renders error rows below the result in danger style, outside the window', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'ok' }),
      msg({ type: 'text', content: '最终回复' }),
      msg({ type: 'error', content: '任务执行失败' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" running />)
    const errorRow = container.querySelector('[data-activity="error"]')
    expect(errorRow).not.toBeNull()
    expect(errorRow?.textContent).toContain('任务执行失败')
    expect(errorRow?.className).toContain('py-1')
    expect(errorRow?.querySelector('.text-danger')).not.toBeNull()
    // The error is NOT one of the activity-list rows.
    expect(container.querySelector('[data-activity-list]')?.contains(errorRow as Node)).toBe(false)
    // DOM order: the error row follows the result body.
    const body = container.querySelector('.markdown-body')
    expect(body).not.toBeNull()
    expect(body !== null && (body.compareDocumentPosition(errorRow as Node) & Node.DOCUMENT_POSITION_FOLLOWING)).not.toBe(0)
  })

  it('renders user messages as right-aligned bubbles', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: '帮我修一下这个 bug' }),
      msg({ type: 'text', content: '好的' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    const bubble = screen.getByTestId('user-bubble')
    expect(bubble).toHaveTextContent('帮我修一下这个 bug')
    const row = bubble.closest('[data-turn="user"]')
    expect(row?.className).toContain('justify-end')
    expect(container.querySelectorAll('[data-turn="assistant"]')).toHaveLength(1)
  })

  it('splits a new round at a second user message (steer)', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: '第一问' }),
      msg({ type: 'text', content: '答一' }),
      msg({ type: 'user', content: '第二问' }),
      msg({ type: 'text', content: '答二' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(container.querySelectorAll('.markdown-body')).toHaveLength(2)
    expect(screen.getAllByTestId('user-bubble')).toHaveLength(2)
  })

  it('shows the streaming cursor only on the last round\'s non-empty result', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', call_id: 'c1', output: 'ok' }),
      msg({ type: 'text', content: '正在生成' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" streaming running />)
    const bodies = container.querySelectorAll('.markdown-body')
    expect(bodies).toHaveLength(1)
    expect(bodies[0].querySelector('.streaming-cursor')).not.toBeNull()
  })

  it('shows no cursor when streaming is false or the result is empty', () => {
    // No text after the tool → empty result → no cursor even while streaming.
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c3', input: { path: '/a' } }),
    ])
    const { container, rerender } = render(<MessageStream taskId="t-render" />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)
    rerender(<MessageStream taskId="t-render" streaming running />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)

    // A non-empty result with streaming=false → no cursor either.
    pushMessages('t-render2', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: '完成' }),
    ])
    rerender(<MessageStream taskId="t-render2" />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)
  })

  // AC5 (12-09 D5): the cursor follows the round's FINAL text block only —
  // intermediate text blocks render without one, and a round ending on a
  // tool (empty result) has none at all.
  it('shows the streaming cursor only on the final text block, never on intermediate ones', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: '中间' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'ok' }),
      msg({ type: 'text', content: '最终' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" streaming running />)
    const bodies = container.querySelectorAll('.markdown-body')
    expect(bodies).toHaveLength(2)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(1)
    expect(bodies[0].textContent).toContain('中间')
    expect(bodies[0].querySelector('.streaming-cursor')).toBeNull()
    expect(bodies[1].textContent).toContain('最终')
    expect(bodies[1].querySelector('.streaming-cursor')).not.toBeNull()

    // An intermediate text block followed by a trailing tool: the text block
    // is demoted (final=false, result empty) → no cursor even while streaming.
    pushMessages('t-demoted', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: '将被降级' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
    ])
    cleanup()
    const demoted = render(<MessageStream taskId="t-demoted" streaming running />).container
    expect(demoted.querySelectorAll('.markdown-body')).toHaveLength(1)
    expect(demoted.querySelector('.markdown-body')?.textContent).toContain('将被降级')
    expect(demoted.querySelectorAll('.streaming-cursor')).toHaveLength(0)
  })

  it('shows 暂无消息 when the task has no messages', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [] })
    render(<MessageStream taskId="t-empty" />)
    expect(screen.getByText('暂无消息')).toBeInTheDocument()
  })

  it('shows 加载更早的 1 轮 when more than 50 rounds exist', () => {
    // 51 rounds of [user, thinking]: the window keeps the newest 50, so the
    // button counts hidden ROUNDS (1), not the 2 hidden raw rows.
    const messages: Message[] = []
    for (let i = 0; i < 51; i++) {
      messages.push(msg({ type: 'user', content: `第 ${i} 问` }))
      messages.push(msg({ type: 'thinking', content: `行 ${i}\n` }))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" />)
    const more = screen.getByRole('button', { name: /加载更早的 1 轮/ })
    fireEvent.click(more)
    // Capacity now covers all 51 rounds: the button disappears, round 1's
    // user bubble is back in the DOM, and every round keeps its own bubble.
    expect(screen.queryByRole('button', { name: /加载更早/ })).toBeNull()
    expect(container.querySelectorAll('[data-testid="user-bubble"]')).toHaveLength(51)
    expect(container.textContent).toContain('第 0 问')
  })

  it('a 600-row round does not inflate the count (AC7)', () => {
    // Legacy fragmented data: one round holding 600 thinking rows (one per
    // pi delta) is still ONE round — 2 rounds total ≤ 50, so NO load-more
    // button despite 603 rows. The row count no longer inflates the count.
    const messages: Message[] = [msg({ type: 'user', content: '第一问' })]
    for (let i = 0; i < 600; i++) {
      messages.push(msg({ type: 'thinking', content: '碎片\n' }))
    }
    messages.push(msg({ type: 'user', content: '第二问' }))
    messages.push(msg({ type: 'text', content: '答' }))
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(screen.queryByRole('button', { name: /加载更早/ })).toBeNull()
    expect(container.querySelectorAll('[data-testid="user-bubble"]')).toHaveLength(2)
  })

  it('the window never splits a round (AC8)', () => {
    // 60 rounds with capacity 50: rounds 1..10 fall out WHOLE (the cut sits
    // on a round boundary, never mid-round), so the topmost visible bubble
    // is round 11's user and the button offers the 10 hidden rounds.
    const messages: Message[] = []
    for (let i = 0; i < 60; i++) {
      messages.push(msg({ type: 'user', content: `第 ${i} 问` }))
      messages.push(msg({ type: 'thinking', content: `过程 ${i}\n` }))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" running />)
    expect(screen.getByRole('button', { name: /加载更早的 10 轮/ })).toBeInTheDocument()
    expect(container.querySelector('[data-testid="user-bubble"]')?.textContent).toBe('第 10 问')
  })
})

// 12-02-streaming-status-flash: a running task whose only rows are user + a
// legacy「running」status renders no「执行过程」rollup until the first delta
// lands; a finished turn with the same rows keeps the block (nothing else to
// show) — behind the round-level fold since 12-13-activity-auto-collapse. The
// user bubble is unaffected.
describe('MessageStream status-only trailing round', () => {
  const rows = [msg({ type: 'user', content: 'hi' }), msg({ type: 'status', content: 'running' })]

  it('hides the status-only rollup of a running task (AC1)', () => {
    pushMessages('t-render', rows)
    const { container } = render(<MessageStream taskId="t-render" streaming running />)
    expect(screen.queryByText(/执行过程/)).toBeNull()
    expect(container.querySelector('[data-activity-list]')).toBeNull()
    expect(container.querySelectorAll('[data-activity]')).toHaveLength(0)
    // Nothing else is hidden — the user bubble still renders.
    expect(screen.getByTestId('user-bubble')).toHaveTextContent('hi')
  })

  it('folds the status-only rollup of a finished task behind 执行过程 (AC2)', () => {
    pushMessages('t-render', rows)
    const { container } = render(<MessageStream taskId="t-render" running={false} />)
    // The finished round keeps its status row (nothing else to show), but it
    // now sits behind the round-level fold instead of an open list.
    expect(container.querySelector('[data-activity-fold]')?.textContent).toContain('执行过程 · 共 1 条')
    expect(container.querySelectorAll('[data-activity]:not([data-activity="error"])')).toHaveLength(0)
    fireEvent.click(screen.getByRole('button', { name: '展开' }))
    expect(container.querySelector('[data-activity="status"]')).not.toBeNull()

    // Omitted prop = not running, same behavior.
    pushMessages('t-omitted', rows.map((m) => ({ ...m, task_id: 't-omitted' })))
    cleanup()
    const omitted = render(<MessageStream taskId="t-omitted" />)
    expect(omitted.container.querySelector('[data-activity-fold]')?.textContent).toContain('执行过程 · 共 1 条')
  })
})

// 12-02-group-consecutive-tool-calls: consecutive same-tool calls collapse to
// ONE「bash ×N  a · b · c」row that expands to the per-call ActivityRows.
describe('MessageStream tool grouping', () => {
  function bash(callId: string, command: string, output?: string): Message[] {
    const rows = [msg({ type: 'tool_use', tool: 'bash', call_id: callId, input: { command } })]
    if (output !== undefined) rows.push(msg({ type: 'tool_result', tool: 'bash', call_id: callId, output }))
    return rows
  }

  function listRows(container: HTMLElement): Element[] {
    // DIRECT children of the activity list only — a closed <details> keeps
    // its member tool rows in the DOM, so a nested query would over-count.
    return [...container.querySelectorAll('[data-activity-list] > ol > [data-activity]')]
  }

  it('collapses three bash calls into one group row with ×3 and the three summaries (AC4)', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      ...bash('c1', 'ls -la', 'a'),
      ...bash('c2', 'rg foo', 'b'),
      ...bash('c3', 'cat bar.ts', 'c'),
    ])
    const { container } = render(<MessageStream taskId="t-render" running />)
    const groups = container.querySelectorAll('[data-activity="tool_group"]')
    expect(groups).toHaveLength(1)
    const group = groups[0] as HTMLElement
    expect(group.textContent).toContain('bash')
    expect(group.textContent).toContain('×3')
    expect(group.textContent).toContain('ls -la')
    expect(group.textContent).toContain('rg foo')
    expect(group.textContent).toContain('cat bar.ts')
    // Collapsed summary line: icon + name + badge + ONE truncated span
    // reading「ls -la · rg foo · cat bar.ts」— the leading tool name is NOT
    // repeated per member.
    const summary = group.querySelector('summary span.truncate')
    expect(summary?.textContent).toBe('ls -la · rg foo · cat bar.ts')
    // Closed: members are in the DOM but inside a non-open <details>.
    const details = group.querySelector(':scope > details')
    expect(details?.hasAttribute('open')).toBe(false)

    // Expand the group → exactly three tool rows.
    fireEvent.click(group.querySelector('summary') as HTMLElement)
    expect(details?.hasAttribute('open')).toBe(true)
    const members = group.querySelectorAll(':scope > details > div > ol > [data-activity="tool"]')
    expect(members).toHaveLength(3)

    // Each member keeps its own Disclosure + INPUT/OUTPUT detail.
    fireEvent.click(members[1].querySelector('summary') as HTMLElement)
    expect(members[1].textContent).toContain('OUTPUT')
    expect(members[1].textContent).toContain('rg foo')
    expect(members[1].textContent).toContain('b')
  })

  it('a fully resolved group starts closed, a group with a pending member starts open (AC6)', () => {
    pushMessages('t-done', [msg({ type: 'user', content: 'q' }), ...bash('c1', 'ls', 'a'), ...bash('c2', 'pwd', '/tmp')])
    const { container, unmount } = render(<MessageStream taskId="t-done" running />)
    expect(container.querySelector('[data-activity="tool_group"] > details')?.hasAttribute('open')).toBe(false)
    unmount()

    pushMessages('t-pending', [msg({ type: 'user', content: 'q' }), ...bash('c1', 'ls', 'a'), ...bash('c2', 'sleep 9')])
    const second = render(<MessageStream taskId="t-pending" running />)
    const pending = second.container.querySelector('[data-activity="tool_group"]')
    expect(pending?.querySelector(':scope > details')?.hasAttribute('open')).toBe(true)
    // Group-level badge roll-up: a member without result → 无结果 on the group row.
    expect(pending?.querySelector('summary')?.textContent).toContain('无结果')
    expect(second.container.querySelectorAll('[data-activity-list] > ol > [data-activity="tool_group"]')).toHaveLength(1)
  })

  it('rolls 已截断 up to the group row when any member output is truncated', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      ...bash('c1', 'ls', 'a'),
      msg({ type: 'tool_use', tool: 'bash', call_id: 'c2', input: { command: 'cat big.log' } }),
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c2', output: 'partial…', output_truncated: true }),
    ])
    const { container } = render(<MessageStream taskId="t-render" running />)
    expect(container.querySelector('[data-activity="tool_group"] > details > summary')?.textContent).toContain('已截断')
  })

  it('shows only the name and ×N when no member has an argument (no dangling · separator)', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      ...bash('c1', '', 'a'),
      ...bash('c2', '', 'b'),
    ])
    const { container } = render(<MessageStream taskId="t-render" running />)
    const summary = container.querySelector('[data-activity="tool_group"] > details > summary')
    expect(summary?.textContent).toContain('×2')
    expect(summary?.textContent).not.toContain('·')
    // No empty truncating span either: badge is the last text-bearing child before the roll-up badges.
    expect(summary?.querySelectorAll('span.truncate')).toHaveLength(0)
  })

  it('counts groups, not members, towards the 5-row window (AC5)', () => {
    // 16 INDEPENDENT pairs of bash calls. Pairs must be separated by a
    // non-tool activity or they would merge into ONE ×32 run (that IS the
    // rule — 32 consecutive bash calls are a single group); a thinking row
    // is the separator. The header therefore counts 16 groups + 16 thinking
    // rows = 32 activities, NOT the 32 member tool calls + 16 = 48 that the
    // ungrouped layout would show, and the collapsed window holds exactly
    // ACTIVITY_WINDOW direct rows.
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    for (let i = 1; i <= 16; i++) {
      messages.push(msg({ type: 'thinking', content: `想 ${i}` }), ...bash(`g${i}a`, `ls ${i}a`, 'x'), ...bash(`g${i}b`, `cat ${i}b`, 'y'))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" running />)
    const direct = listRows(container)
    expect(direct).toHaveLength(ACTIVITY_WINDOW)
    const header = container.querySelector('[data-activity-list]')?.textContent ?? ''
    expect(header).toContain('共 32 条')
    expect(header).toContain('展开全部')
    // The window's newest 5 rows end on a group (the sequence is
    // thinking, group, thinking, group, …, thinking, group), so 5 direct
    // rows = 2 thinking + 3 groups (the other 16 − 2 thinking + 16 − 3 groups
    // are hidden) — and the nested member rows (closed <details>) are NOT
    // counted, which is the point of AC5.
    expect(direct.filter((r) => r.getAttribute('data-activity') === 'tool_group')).toHaveLength(3)
    expect(direct.filter((r) => r.getAttribute('data-activity') === 'thinking')).toHaveLength(2)
    expect(direct.every((r) => r.getAttribute('data-activity') !== 'tool')).toBe(true)
    // Only the 3 in-window groups mount their members (3 × 2 = 6 member
    // rows, inside closed <details>); the hidden groups are not rendered.
    expect(container.querySelectorAll('[data-activity="tool"]').length).toBe(6)

    fireEvent.click(screen.getByRole('button', { name: '展开全部' }))
    expect(listRows(container)).toHaveLength(32)
    expect(listRows(container).filter((r) => r.getAttribute('data-activity') === 'tool_group')).toHaveLength(16)
    fireEvent.click(screen.getByRole('button', { name: '收起' }))
    expect(listRows(container)).toHaveLength(ACTIVITY_WINDOW)
  })

  it('merges 32 consecutive bash calls into ONE group (the rule, not 16 groups)', () => {
    // The literal AC5 fixture「16 组 bash ×2 = 32 tool rows」without any
    // separator is a single consecutive run — one ×32 group, header 共 1 条.
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    for (let i = 1; i <= 16; i++) {
      messages.push(...bash(`g${i}a`, `ls ${i}a`, 'x'), ...bash(`g${i}b`, `cat ${i}b`, 'y'))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" running />)
    expect(container.querySelectorAll('[data-activity="tool_group"]')).toHaveLength(1)
    expect(container.querySelector('[data-activity="tool_group"] > details > summary')?.textContent).toContain('×32')
    expect(container.querySelector('[data-activity-list]')?.textContent).toContain('共 1 条')
    expect(container.querySelector('[data-activity="tool_group"] > details > summary span.truncate')?.textContent).toBe(
      'ls 1a · cat 1b · ls 2a · cat 2b · ls 3a · cat 3b · ls 4a · c…',
    )
  })
})

// 12-13-activity-auto-collapse: a round that is no longer in flight folds its
// WHOLE process — intermediate prose and every process stretch — into one
//「执行过程 · 共 N 条」header; only the user bubble, the final result and the
// error rows stay visible. Expanding replays the pre-result blocks in time
// order with every row at once (no second window). A live trailing round keeps
// the per-stretch newest-5 window and folds by itself when it finishes.
describe('MessageStream finished-round fold', () => {
  function fold(container: HTMLElement): Element | null {
    return container.querySelector('[data-activity-fold]')
  }

  function expand(): void {
    fireEvent.click(screen.getByRole('button', { name: '展开' }))
  }

  it('folds a finished round to its result with one 执行过程 header (AC1)', () => {
    pushMessages('t-fold', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: '想一想' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'f1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'f1', output: 'ok' }),
      msg({ type: 'text', content: '中间叙述' }),
      msg({ type: 'tool_use', tool: 'bash', call_id: 'f2', input: { command: 'ls' } }),
      msg({ type: 'tool_result', tool: 'bash', call_id: 'f2', output: 'a' }),
      msg({ type: 'text', content: '最终回复' }),
    ])
    const { container } = render(<MessageStream taskId="t-fold" />)
    // Only the result body stays: the intermediate prose is inside the fold.
    const bodies = [...container.querySelectorAll('.markdown-body')]
    expect(bodies).toHaveLength(1)
    expect(bodies[0].textContent).toContain('最终回复')
    // Process rows are not rendered at all while collapsed.
    expect(container.querySelectorAll('[data-activity]:not([data-activity="error"])')).toHaveLength(0)
    expect(container.querySelector('[data-activity-list]')).toBeNull()
    expect(fold(container)?.textContent).toContain('执行过程 · 共 3 条')
    expect(screen.getByRole('button', { name: '展开' })).toBeInTheDocument()
  })

  it('expands a folded round with every row and no second window (AC2)', () => {
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    // 26 process rows (25 alternating steps + the read row), well above
    // ACTIVITY_WINDOW: the round-level expansion must list all of them.
    for (let i = 1; i <= 25; i++) {
      messages.push(
        i % 2 === 0
          ? msg({ type: 'thinking', content: `步骤 ${i}` })
          : msg({ type: 'tool_use', tool: `tool-${i}`, call_id: `cf${i}`, input: { path: '/a' } }),
      )
    }
    messages.push(msg({ type: 'tool_use', tool: 'read', call_id: 'cfr', input: { path: '/a' } }))
    pushMessages('t-fold-expand', messages)
    const { container } = render(<MessageStream taskId="t-fold-expand" />)
    // The absolute numbers below assume the 12-12 window; pin it here so a
    // later window bump cannot make「26 rows > the window」untrue silently.
    expect(ACTIVITY_WINDOW).toBe(5)
    expect(fold(container)?.textContent).toContain('共 26 条')
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(0)

    expand()
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(26)
    // No second layer: the round-level expand is the whole process.
    expect(screen.queryByRole('button', { name: '展开全部' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '收起' }))
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(0)
  })

  it('replays intermediate prose between the process rows when expanded (AC2)', () => {
    pushMessages('t-fold-order', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: 'A' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'o1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'o1', output: 'x' }),
      msg({ type: 'text', content: 'B' }),
      msg({ type: 'tool_use', tool: 'bash', call_id: 'o2', input: { command: 'ls' } }),
      msg({ type: 'tool_result', tool: 'bash', call_id: 'o2', output: 'y' }),
      msg({ type: 'text', content: 'C' }),
    ])
    const { container } = render(<MessageStream taskId="t-fold-order" />)
    expect([...container.querySelectorAll('.markdown-body')].map((b) => b.textContent)).toEqual(['C'])

    expand()
    const bodies = [...container.querySelectorAll('.markdown-body')]
    expect(bodies.map((b) => b.textContent)).toEqual(['A', 'B', 'C'])
    const rows = [...container.querySelectorAll('[data-activity-fold] [data-activity]')]
    expect(rows).toHaveLength(2)
    // Time order: body A → row 1 → body B → row 2 → body C.
    expect(bodies[0].compareDocumentPosition(rows[0]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(rows[0].compareDocumentPosition(bodies[1]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(bodies[1].compareDocumentPosition(rows[1]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(rows[1].compareDocumentPosition(bodies[2]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('keeps the live trailing round windowed and folds it when the task finishes (AC3)', () => {
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    for (let i = 1; i <= 25; i++) {
      messages.push(
        i % 2 === 0
          ? msg({ type: 'thinking', content: `步骤 ${i}` })
          : msg({ type: 'tool_use', tool: `tool-${i}`, call_id: `cl${i}`, input: { path: '/a' } }),
      )
    }
    messages.push(msg({ type: 'tool_use', tool: 'read', call_id: 'clr', input: { path: '/a' } }))
    pushMessages('t-fold-live', messages)
    const { container, rerender } = render(<MessageStream taskId="t-fold-live" streaming running />)
    // The absolute numbers below assume the 12-12 window; pin it here so a
    // later window bump cannot make the live/collapsed contrast vacuously true.
    expect(ACTIVITY_WINDOW).toBe(5)
    // Live: the per-stretch window, no round-level fold.
    expect(container.querySelector('[data-activity-list]')).not.toBeNull()
    expect(container.querySelectorAll('[data-activity-list] > ol > [data-activity]')).toHaveLength(ACTIVITY_WINDOW)
    expect(fold(container)).toBeNull()

    // The task finishes with the SAME messages: the round folds itself, with
    // no explicit interaction.
    rerender(<MessageStream taskId="t-fold-live" />)
    expect(container.querySelector('[data-activity-list]')).toBeNull()
    expect(container.querySelectorAll('[data-activity]:not([data-activity="error"])')).toHaveLength(0)
    expect(fold(container)?.textContent).toContain('共 26 条')
  })

  it('keeps a manually expanded finished round open across new messages (AC4)', () => {
    pushMessages('t-fold-keep', [
      msg({ type: 'user', content: '第一问' }),
      msg({ type: 'thinking', content: '想' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'k1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'k1', output: 'ok' }),
      msg({ type: 'text', content: '答一' }),
    ])
    const { container, rerender } = render(<MessageStream taskId="t-fold-keep" />)
    expand()
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(2)

    pushMessages('t-fold-keep', [msg({ type: 'user', content: '第二问' }), msg({ type: 'text', content: '答二' })])
    rerender(<MessageStream taskId="t-fold-keep" />)
    // The first round's fold state survives the rebuild (stable round key).
    expect(screen.getAllByTestId('user-bubble')).toHaveLength(2)
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(2)
  })

  it('renders a block after the result in time order instead of dropping it (R1)', () => {
    // layoutRounds only guarantees `final` is the last TEXT block: a no-tool
    // round with text then thinking yields [text(final), activity(thinking)].
    // The result stays visible and the trailing process block renders AFTER
    // it — never silently disappears (review finding, 12-13).
    pushMessages('t-fold-trailing', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: '答' }),
      msg({ type: 'thinking', content: '再想' }),
    ])
    const { container } = render(<MessageStream taskId="t-fold-trailing" />)
    const bodies = [...container.querySelectorAll('.markdown-body')]
    expect(bodies.map((b) => b.textContent)).toEqual(['答'])
    // Nothing before the result → no fold header; the trailing thinking row
    // keeps its own (live-style) rollup, in DOM order after the result.
    expect(fold(container)).toBeNull()
    const thinking = container.querySelector('[data-activity="thinking"]')
    expect(thinking?.textContent).toContain('再想')
    expect(bodies[0].compareDocumentPosition(thinking as Node) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('counts only the rows the fold holds when a block follows the result (R2)', () => {
    pushMessages('t-fold-count', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: '先想' }),
      msg({ type: 'text', content: '答' }),
      msg({ type: 'thinking', content: '再想' }),
    ])
    const { container } = render(<MessageStream taskId="t-fold-count" />)
    // The fold holds only「先想」 — the trailing「再想」 renders on its own, so
    // the header must NOT claim both (the earlier `segment.activities` count
    // did).
    expect(fold(container)?.textContent).toContain('执行过程 · 共 1 条')
    expect(fold(container)?.textContent).not.toContain('共 2 条')
    fireEvent.click(screen.getByRole('button', { name: '展开' }))
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(1)
    expect(container.querySelectorAll('[data-activity="thinking"]')).toHaveLength(2)
  })

  it('renders no fold header for a round with nothing to fold (AC5)', () => {
    pushMessages('t-fold-pure', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: '直接回答' }),
    ])
    const { container } = render(<MessageStream taskId="t-fold-pure" />)
    expect(fold(container)).toBeNull()
    expect(container.querySelectorAll('.markdown-body')).toHaveLength(1)
  })

  it('renders no fold header for a user-only round (AC5)', () => {
    pushMessages('t-fold-user', [msg({ type: 'user', content: '只说一句' })])
    const { container } = render(<MessageStream taskId="t-fold-user" />)
    expect(fold(container)).toBeNull()
    expect(screen.getByTestId('user-bubble')).toHaveTextContent('只说一句')
  })

  it('keeps error rows visible outside the fold (R7)', () => {
    pushMessages('t-fold-err', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: '想' }),
      msg({ type: 'error', content: '任务执行失败' }),
    ])
    const { container } = render(<MessageStream taskId="t-fold-err" />)
    const error = container.querySelector('[data-activity="error"]')
    expect(error).not.toBeNull()
    expect(fold(container)?.contains(error as Node)).toBe(false)
    expect(container.querySelectorAll('[data-activity-fold] [data-activity]')).toHaveLength(0)
  })
})

it.each([true, false])('attaches files only to the initial input, never a steer (live=%s)', (running) => {
  const messages = [
    msg({ type: 'user', content: 'initial' }),
    msg({ type: 'text', content: 'answer' }),
    msg({ type: 'user', content: 'steer' }),
  ]
  render(<TaskTranscriptView messages={messages} running={running} attachments={[{ path: 'file.txt', size: 9 }]} />)
  expect(screen.getAllByTestId('user-bubble')).toHaveLength(2)
  expect(screen.getByTestId('user-attachment').closest('[data-turn="user"]')).toHaveTextContent('initial')
})
