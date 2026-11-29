// MessageStream component tests: transcript rendering. Consecutive text
// chunks merge into ONE assistant turn (single .markdown-body), thinking
// stays a collapsed disclosure at the top of its turn, tool rows sit between
// surrounding text turns, user messages render as right-aligned bubbles, and
// the streaming cursor appears only on the last assistant turn. react-markdown
// renders for real (jsdom-safe).

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { MessageStream } from './MessageStream'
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
})

describe('MessageStream transcript rendering', () => {
  it('merges consecutive text chunks into one markdown body', () => {
    pushMessages('t-render', [
      msg({ type: 'text', content: '# 标题\n\n正文 **加粗**' }),
      msg({ type: 'text', content: '的后半段' }),
      msg({ type: 'text', content: '，继续。' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(container.querySelectorAll('.markdown-body')).toHaveLength(1)
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('标题')
    expect(screen.getByText('加粗')).toBeInTheDocument()
    // react-markdown splits the paragraph into multiple text nodes, so match
    // on the merged body's full text instead of a single element.
    const body = container.querySelector('.markdown-body')
    expect(body?.textContent).toContain('的后半段，继续。')
  })

  it('renders thinking as a collapsed disclosure inside the assistant turn', () => {
    pushMessages('t-render', [msg({ type: 'thinking', content: '内心独白' })])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('思考过程')).toBeInTheDocument()
    // jsdom has no CSS: closed <details> content stays in the DOM, so assert
    // the open attribute rather than absence from the document.
    const details = container.querySelector('details')
    expect(details?.hasAttribute('open')).toBe(false)
    fireEvent.click(screen.getByText('思考过程'))
    expect(details?.hasAttribute('open')).toBe(true)
  })

  it('places tool rows between the surrounding assistant turns in DOM order', () => {
    pushMessages('t-render', [
      msg({ type: 'text', content: '我先看看' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/etc/hosts' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: '127.0.0.1 localhost' }),
      msg({ type: 'text', content: '找到了' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    const turns = container.querySelectorAll('[data-turn]')
    expect(turns).toHaveLength(3)
    expect(turns[0].getAttribute('data-turn')).toBe('assistant')
    expect(turns[1].getAttribute('data-turn')).toBe('tool')
    expect(turns[2].getAttribute('data-turn')).toBe('assistant')

    // Two separate markdown bodies (text on each side of the tool row).
    const markdownBodies = container.querySelectorAll('.markdown-body')
    expect(markdownBodies).toHaveLength(2)
    expect(markdownBodies[0]).toHaveTextContent('我先看看')
    expect(markdownBodies[1]).toHaveTextContent('找到了')

    // The tool row sits between them in DOM order.
    const toolRow = turns[1]
    expect(toolRow.compareDocumentPosition(markdownBodies[1]) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(markdownBodies[0].compareDocumentPosition(toolRow) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)

    // Expand the tool row to see its output.
    fireEvent.click(screen.getByText('read'))
    expect(screen.getByText('127.0.0.1 localhost')).toBeInTheDocument()
    expect(screen.getByText('OUTPUT')).toBeInTheDocument()
  })

  it('shows the 已截断 badge for truncated tool output', () => {
    pushMessages('t-render', [
      msg({ type: 'tool_use', tool: 'bash', call_id: 'c2', input: { command: 'cat big.log' } }),
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c2', output: 'partial…', output_truncated: true }),
    ])
    render(<MessageStream taskId="t-render" />)
    // The badge appears in the collapsed head; jsdom keeps the output area
    // mounted too, so match on ≥1 occurrence instead of uniqueness.
    expect(screen.getAllByText('已截断').length).toBeGreaterThanOrEqual(1)
  })

  it('renders error lines in a danger style with the alert icon', () => {
    pushMessages('t-render', [msg({ type: 'error', content: '任务执行失败' })])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('任务执行失败')).toBeInTheDocument()
    expect(container.querySelector('.text-danger')).not.toBeNull()
    expect(container.querySelector('[data-turn="system"]')).not.toBeNull()
  })

  it('renders status lines as system rows', () => {
    pushMessages('t-render', [msg({ type: 'status', content: '已开始执行' })])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('已开始执行')).toBeInTheDocument()
    expect(container.querySelector('[data-turn="system"]')).not.toBeNull()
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
    // The following assistant text is its own turn.
    expect(container.querySelectorAll('[data-turn="assistant"]')).toHaveLength(1)
  })

  it('shows the streaming cursor only on the last assistant turn', () => {
    pushMessages('t-render', [
      msg({ type: 'text', content: '第一段' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c2', input: { path: '/a' } }),
      msg({ type: 'tool_result', call_id: 'c2', output: 'ok' }),
      msg({ type: 'text', content: '第二段，正在生成' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" streaming />)
    const bodies = container.querySelectorAll('.markdown-body')
    expect(bodies).toHaveLength(2)
    // Finished turn before the tool row: no cursor.
    expect(bodies[0].querySelector('.streaming-cursor')).toBeNull()
    // Growing last turn: cursor present.
    expect(bodies[1].querySelector('.streaming-cursor')).not.toBeNull()
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(1)
  })

  it('shows no cursor when streaming is false or the last turn is a tool', () => {
    pushMessages('t-render', [
      msg({ type: 'text', content: '正文' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c3', input: { path: '/a' } }),
    ])
    const { container, rerender } = render(<MessageStream taskId="t-render" />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)

    // streaming=true but the last turn is a tool → still no cursor.
    rerender(<MessageStream taskId="t-render" streaming />)
    expect(container.querySelectorAll('.streaming-cursor')).toHaveLength(0)
  })

  it('keeps unpaired tool results standalone with a 无调用 marker', () => {
    pushMessages('t-render', [msg({ type: 'tool_result', tool: 'solo', call_id: 'cx', output: 'orphan' })])
    render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('无调用')).toBeInTheDocument()
  })

  it('shows 暂无消息 when the task has no messages', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [] })
    render(<MessageStream taskId="t-empty" />)
    expect(screen.getByText('暂无消息')).toBeInTheDocument()
  })
})
