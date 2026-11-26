// MessageStream component tests: renders text / thinking / paired tool rows /
// error lines; asserts key text and the 已截断 badge; expands a tool row and
// asserts the output appears. react-markdown renders for real (jsdom-safe).

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { MessageStream } from './MessageStream'
import type { Message } from '../../../../shared/protocol'
import { realtimeStore } from '../../store/realtime'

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
  realtimeStore.applySnapshot({ tasks: [], runtimes: [], agents: [] })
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

describe('MessageStream rendering', () => {
  it('renders markdown text content', () => {
    pushMessages('t-render', [msg({ type: 'text', content: '# 标题\n\n正文 **加粗**' })])
    render(<MessageStream taskId="t-render" />)
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('标题')
    expect(screen.getByText('加粗')).toBeInTheDocument()
  })

  it('renders thinking as a collapsed disclosure titled 思考过程', () => {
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

  it('pairs tool_use + tool_result into one row and shows output after expand', () => {
    pushMessages('t-render', [
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/etc/hosts' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: '127.0.0.1 localhost' }),
    ])
    const { container } = render(<MessageStream taskId="t-render" />)
    // Exactly one tool row: the tool name appears once as the row label.
    expect(screen.getAllByText('read').length).toBe(1)
    // jsdom has no CSS: closed <details> keeps its content in the DOM.
    const details = container.querySelector('details')
    expect(details?.hasAttribute('open')).toBe(false)
    fireEvent.click(screen.getByText('read'))
    expect(details?.hasAttribute('open')).toBe(true)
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

  it('renders error rows in a danger style with the alert icon', () => {
    pushMessages('t-render', [msg({ type: 'error', content: '任务执行失败' })])
    const { container } = render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('任务执行失败')).toBeInTheDocument()
    expect(container.querySelector('.text-danger')).not.toBeNull()
  })

  it('renders status rows as system lines', () => {
    pushMessages('t-render', [msg({ type: 'status', content: '已开始执行' })])
    render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('已开始执行')).toBeInTheDocument()
  })

  it('keeps unpaired tool results standalone with a 无调用 marker', () => {
    pushMessages('t-render', [msg({ type: 'tool_result', tool: 'solo', call_id: 'cx', output: 'orphan' })])
    render(<MessageStream taskId="t-render" />)
    expect(screen.getByText('无调用')).toBeInTheDocument()
  })

  it('shows 暂无消息 when the task has no messages', () => {
    realtimeStore.applySnapshot({ tasks: [], runtimes: [], agents: [] })
    render(<MessageStream taskId="t-empty" />)
    expect(screen.getByText('暂无消息')).toBeInTheDocument()
  })
})
