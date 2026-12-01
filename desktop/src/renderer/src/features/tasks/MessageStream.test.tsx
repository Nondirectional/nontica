// MessageStream component tests: round layout rendering (11-30-activity-
// rollup-result-split). Intermediate text lands in the activity list (NOT in
// .markdown-body), the final reply after the last tool renders as ONE
// markdown body, the activity window collapses to the newest 15 with
// 展开全部 / 收起, tool rows expand to INPUT/OUTPUT, errors render below the
// result in danger style, user messages render as right-aligned bubbles, and
// the streaming cursor appears only on the last round's non-empty result.
// react-markdown renders for real (jsdom-safe).

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { MessageStream } from './MessageStream'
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

  it('puts intermediate text in the activity list, not in a markdown body', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: '找一下配置' }),
      msg({ type: 'text', content: '我先看看' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/etc/hosts' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: '127.0.0.1 localhost' }),
      msg({ type: 'text', content: '找到了' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    // The reply is the ONLY markdown body; the intermediate narration stays
    // in the activity list.
    expect(container.querySelectorAll('.markdown-body')).toHaveLength(1)
    expect(container.querySelector('.markdown-body')?.textContent).toContain('找到了')
    const list = container.querySelector('[data-activity-list]')
    expect(list).not.toBeNull()
    expect(list?.textContent).toContain('我先看看')
    expect(list?.querySelectorAll('[data-activity]')).toHaveLength(2)
    expect(list?.querySelector('[data-activity="text"]')).not.toBeNull()
    expect(list?.querySelector('[data-activity="tool"]')).not.toBeNull()
  })

  it('renders thinking rows as activities with the brain icon kind', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: '内心独白' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'ok' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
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
    render(<MessageStream taskId="t-render" />)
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
    render(<MessageStream taskId="t-render" />)
    expect(screen.getAllByText('已截断').length).toBeGreaterThanOrEqual(1)

    pushMessages('t-unpaired', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_result', tool: 'solo', call_id: 'cx', output: 'orphan' }),
    ])
    cleanup()
    render(<MessageStream taskId="t-unpaired" />)
    expect(screen.getByText('无调用')).toBeInTheDocument()
  })

  it('collapses the activity list to the newest 15 rows with 展开全部 / 收起', () => {
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    // Alternating thinking / text rows, not status: status is a fallback
    // dropped once the round owns the tool row below
    // (12-02-drop-running-status-row), and same-kind neighbours merge into one
    // activity, so only the alternation keeps one row per step (26 rows).
    for (let i = 1; i <= ACTIVITY_WINDOW + 10; i++) {
      messages.push(msg({ type: i % 2 === 0 ? 'thinking' : 'text', content: `步骤 ${i}` }))
    }
    messages.push(msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }))
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" />)

    const rows = () => container.querySelectorAll('[data-activity]:not([data-activity="error"])')
    // Collapsed: newest 15 (rows 12..25 + the tool row), the older rows
    // are hidden. Row textContent doubles (summary + expanded body stay
    // mounted), so compare the trimmed single line via each row's summary
    // span instead.
    const summaries = () => [...rows()].map((r) => r.querySelector('span.truncate')?.textContent ?? '')
    expect(rows()).toHaveLength(ACTIVITY_WINDOW)
    expect(container.querySelector('[data-activity-list]')?.textContent).toContain(`共 ${ACTIVITY_WINDOW + 10 + 1} 条`)
    expect(summaries()).not.toContain('步骤 11')
    expect(summaries()).toContain('步骤 12')

    fireEvent.click(screen.getByRole('button', { name: '展开全部' }))
    expect(rows()).toHaveLength(ACTIVITY_WINDOW + 11)
    expect(summaries()).toContain('步骤 1')
    expect(summaries()).toContain('步骤 2')

    fireEvent.click(screen.getByRole('button', { name: '收起' }))
    expect(rows()).toHaveLength(ACTIVITY_WINDOW)
  })

  it('renders error rows below the result in danger style, outside the window', () => {
    pushMessages('t-render', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'ok' }),
      msg({ type: 'text', content: '最终回复' }),
      msg({ type: 'error', content: '任务执行失败' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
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
    const { container } = render(<MessageStream taskId="t-render" streaming />)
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
    rerender(<MessageStream taskId="t-render" streaming />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)

    // A non-empty result with streaming=false → no cursor either.
    pushMessages('t-render2', [
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: '完成' }),
    ])
    rerender(<MessageStream taskId="t-render2" />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)
  })

  it('shows 暂无消息 when the task has no messages', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [] })
    render(<MessageStream taskId="t-empty" />)
    expect(screen.getByText('暂无消息')).toBeInTheDocument()
  })

  it('shows 加载更多 when the backlog exceeds the window', () => {
    const messages: Message[] = [msg({ type: 'user', content: 'q' })]
    for (let i = 0; i < 501; i++) {
      messages.push(msg({ type: 'thinking', content: `行 ${i}\n` }))
    }
    pushMessages('t-render', messages)
    const { container } = render(<MessageStream taskId="t-render" />)
    const more = screen.getByRole('button', { name: /加载更多/ })
    expect(more.textContent).toContain('前 2 条')
    fireEvent.click(more)
    // All 501 thinking rows merge into ONE activity whose content carries
    // every row — the scroll window gate (加载更多) and the merge are both
    // proven by the full content being present after the click.
    const activity = container.querySelector('[data-activity="thinking"]')
    expect(activity).not.toBeNull()
    expect(activity?.textContent).toContain('行 0')
    expect(activity?.textContent).toContain('行 500')
  })
})
