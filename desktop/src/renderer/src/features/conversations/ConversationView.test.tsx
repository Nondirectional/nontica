// ConversationView: replay renders every turn in order; the live turn is
// rendered from the store; send goes through the API; 409 shows the busy
// toast; a running turn shows the status and the stop button.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ApiError } from '../../api/client'
import { ConversationList } from './ConversationList'
import { ConversationView } from './ConversationView'
import { realtimeStore } from '../../store/realtime'
import type { Conversation, ConversationMessagesResponse, Message, Task } from '../../../../shared/protocol'

const { api, toast } = vi.hoisted(() => ({
  api: { conversationMessages: vi.fn(), sendMessage: vi.fn(), cancelTask: vi.fn().mockResolvedValue(undefined) },
  toast: { error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() },
}))

vi.mock('../../api/client', () => ({
  ApiError: class ApiError extends Error {
    constructor(
      message: string,
      readonly status: number,
    ) {
      super(message)
      this.name = 'ApiError'
    }
  },
  getApi: () => api,
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return { ...actual, useToast: () => toast }
})

const WID = '11111111-1111-4111-8111-111111111111'

function conversation(id: string): Conversation {
  return {
    id,
    workspace_id: WID,
    project_id: 'p1',
    agent_id: 'a1',
    title: '计划',
    archived: false,
    created_at: '2026-11-30T01:00:00Z',
    updated_at: '2026-11-30T01:00:00Z',
  }
}

function msg(seq: number, type: string, content: string, taskId: string): Message {
  return { id: `${taskId}-${seq}`, task_id: taskId, seq, type, content, created_at: '2026-11-30T01:00:00Z' }
}

const replay: ConversationMessagesResponse = {
  conversation_id: 'c1',
  tasks: [
    { task_id: 't1', status: 'completed', messages: [msg(1, 'user', '你好', 't1'), msg(2, 'assistant', '在的', 't1')] },
  ],
  truncated: false,
}

// First replay page of the pagination tests: the latest window is turn t2;
// t1 is older and cut off (truncated, cursor names t1's earliest row).
const truncatedReplay: ConversationMessagesResponse = {
  conversation_id: 'c1',
  tasks: [{ task_id: 't2', status: 'completed', messages: [msg(1, 'user', '新问题', 't2'), msg(2, 'assistant', '新答案', 't2')] }],
  truncated: true,
  next_after: 't1:1',
}

// The strictly-older page: the full t1 turn, nothing left above it.
const olderPage: ConversationMessagesResponse = {
  conversation_id: 'c1',
  tasks: [{ task_id: 't1', status: 'completed', messages: [msg(1, 'user', '你好', 't1'), msg(2, 'assistant', '在的', 't1')] }],
  truncated: false,
}

function runningTurn(id: string, conversationId: string): Task {
  return {
    id,
    conversation_id: conversationId,
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    status: 'running',
    priority: 0,
    prompt: '再来',
    cwd: '/repo',
    attempt: 0,
    max_attempts: 1,
    created_at: '2026-11-30T02:00:00Z',
  }
}

describe('ConversationView', () => {
  beforeEach(() => {
    // jsdom has no Element.scrollTo (the stick-to-bottom hook calls it).
    Object.defineProperty(window.HTMLElement.prototype, 'scrollTo', { value: vi.fn(), configurable: true })
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID)
    vi.clearAllMocks()
    api.conversationMessages.mockResolvedValue(replay)
  })
  afterEach(() => cleanup())

  it('renders the replayed turns in order and sends a message through the API', async () => {
    const sendMock = api.sendMessage.mockResolvedValue({})
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('你好')).toBeTruthy()
    expect(screen.getByText('在的')).toBeTruthy()
    expect(screen.getByRole('heading', { name: '计划' })).toBeTruthy()

    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    fireEvent.change(textbox, { target: { value: '下一题' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(sendMock).toHaveBeenCalledWith('c1', { prompt: '下一题' }))
    expect(screen.queryByTestId('conversation-active-status')).toBeNull()
  })

  it('shows a busy status and renders the live turn from the store', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('c1', [])
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2'), msg(2, 'assistant', '正在想', 't2')])
    expect(await screen.findByText('正在想')).toBeTruthy()
    expect(screen.getByTestId('conversation-active-status').textContent).toContain('运行中')
    // Composer is busy: Enter does not send.
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    fireEvent.change(textbox, { target: { value: 'x' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    expect(api.sendMessage).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: '停止' }))
    await waitFor(() => expect(api.cancelTask).toHaveBeenCalledWith('t2'))
  })

  it('shows the queued turn as soon as it exists, before any message row arrives', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    // The daemon has not claimed the turn yet: no ui:messages, only the task row.
    const queued = { ...runningTurn('t3', 'c1'), status: 'queued', prompt: '第三题' }
    realtimeStore.upsertTask(queued)
    expect(await screen.findByText('第三题')).toBeTruthy()
    expect(screen.getByTestId('conversation-active-status').textContent).toContain('等待')
    expect(screen.getByPlaceholderText('给 Agent 发消息')).toBeTruthy()
    // Once the real user row arrives it replaces the synthesized prompt bubble (same text).
    realtimeStore.appendMessages('t3', [msg(1, 'user', '第三题', 't3')])
    await waitFor(() => expect(screen.getAllByText('第三题')).toHaveLength(1))
  })

  it('toasts the busy message on 409 and other errors verbatim', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    fireEvent.change(textbox, { target: { value: 'x' } })
    api.sendMessage.mockRejectedValueOnce(new ApiError('conversation is busy', 409))
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('上一条消息还在处理，请等它结束'))
    api.sendMessage.mockRejectedValueOnce(new ApiError('workspace not found', 404))
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('workspace not found'))
  })

  // Since 11-30-projectless-conversation: a workspace-level conversation is
  // labelled as such in the header and in the list instead of a project name.
  // Since the scroll-fight fix (11-30): stick-to-bottom is a near-bottom
  // behavior — scrolling away pauses following; the floating「回到底部」
  // button restores it. jsdom has no layout, so the scroller's metrics are
  // stubbed and the scroll event is dispatched manually.
  it('stops auto-scrolling while the user is scrolled up, and the floating button restores it', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')

    const scroller = screen.getByText('你好').closest('div.overflow-y-auto')
    if (scroller === null) throw new Error('scroll container not found')
    const scrollHeight = 1000
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, get: () => scrollHeight })
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, get: () => 200 })
    const scrollTo = vi.fn()
    Object.defineProperty(scroller, 'scrollTo', { configurable: true, value: scrollTo })

    // Scrolled 500px up: the scroll handler must mark it detached. jsdom
    // does not emit a scroll event on scrollTop changes, so drive it via
    // fireEvent (raw dispatchEvent does not reach React's onScroll).
    Object.defineProperty(scroller, 'scrollTop', { configurable: true, get: () => 300 })
    fireEvent.scroll(scroller)

    // New content arrives while detached: the layout effect must NOT stick.
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    expect(scrollTo).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '回到底部' }))
    expect(scrollTo).toHaveBeenCalledWith({ top: scrollHeight, behavior: 'smooth' })
  })

  it('keeps following while the user stays near the bottom', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const scroller = screen.getByText('你好').closest('div.overflow-y-auto')
    if (scroller === null) throw new Error('scroll container not found')
    const scrollHeight = 1000
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, get: () => scrollHeight })
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, get: () => 200 })
    const scrollTo = vi.fn()
    Object.defineProperty(scroller, 'scrollTo', { configurable: true, value: scrollTo })

    // 10px from the bottom (< 80px threshold): still following.
    Object.defineProperty(scroller, 'scrollTop', { configurable: true, get: () => 790 })
    fireEvent.scroll(scroller)
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    expect(scrollTo).toHaveBeenCalledWith({ top: scrollHeight, behavior: 'smooth' })
    expect(screen.queryByRole('button', { name: '回到底部' })).toBeNull()
  })

  it('labels a project-less conversation as 工作区对话 in the header', async () => {
    render(<ConversationView conversation={{ ...conversation('c1'), project_id: null }} />)
    await screen.findByText('你好')
    expect(screen.getByText('工作区对话')).toBeTruthy()
    expect(screen.queryByText('项目')).toBeNull()
  })

  it('labels a project-less conversation as 工作区 in the list', () => {
    realtimeStore.upsertConversation({ ...conversation('c1'), project_id: null })
    realtimeStore.upsertConversation({ ...conversation('c2'), project_id: 'p1' })
    render(<ConversationList onNewConversation={() => {}} />)
    expect(screen.getByText('工作区')).toBeTruthy()
    expect(screen.getByText('对话')).toBeTruthy()
  })

  // Older-history pagination (11-30-fix-conversation-replay-truncation):
  // the replay answers with the latest window and truncated=true; the
  //「加载更早消息」button pages strictly older-wards until truncated=false.
  it('offers 加载更早消息 when truncated and prepends the older page at the top', async () => {
    api.conversationMessages.mockReset()
    api.conversationMessages.mockResolvedValueOnce(truncatedReplay)
    api.conversationMessages.mockResolvedValueOnce(olderPage)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('新问题')).toBeTruthy()
    expect(screen.queryByText('你好')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '加载更早消息' }))
    expect(await screen.findByText('你好')).toBeTruthy()
    // The older turn renders ABOVE the latest one and the button is gone.
    const list = screen.getByRole('list', { name: '对话消息' })
    const items = [...list.querySelectorAll('li[data-turn-status]')]
    expect(items).toHaveLength(2)
    expect(items[0].textContent).toContain('你好')
    expect(items[1].textContent).toContain('新问题')
    expect(screen.queryByRole('button', { name: '加载更早消息' })).toBeNull()
    expect(api.conversationMessages).toHaveBeenCalledTimes(2)
    expect(api.conversationMessages).toHaveBeenNthCalledWith(2, 'c1', 't1:1')
  })

  it('does not offer 加载更早消息 when the replay is complete', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    expect(screen.queryByRole('button', { name: '加载更早消息' })).toBeNull()
  })

  it('keeps loaded older turns across a refetch (active turn changed)', async () => {
    api.conversationMessages.mockReset()
    api.conversationMessages.mockResolvedValueOnce(truncatedReplay)
    api.conversationMessages.mockResolvedValueOnce(olderPage)
    // A turn appears (activeId null → 't3') and later finishes ('t3' → null):
    // both transitions re-run the replay effect.
    api.conversationMessages.mockResolvedValueOnce(truncatedReplay)
    api.conversationMessages.mockResolvedValueOnce({ ...truncatedReplay, truncated: false, next_after: undefined })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('新问题')
    fireEvent.click(screen.getByRole('button', { name: '加载更早消息' }))
    await screen.findByText('你好')

    // A turn starts → the effect refetches; the server's capped window
    // (still truncated) must not evict the older page or the button.
    realtimeStore.upsertTask(runningTurn('t3', 'c1'))
    await waitFor(() => expect(api.conversationMessages).toHaveBeenCalledTimes(3))
    await waitFor(() => expect(screen.queryByRole('button', { name: '加载更早消息' })).toBeTruthy())
    expect(screen.getByText('你好')).toBeTruthy()
    expect(screen.getByText('新问题')).toBeTruthy()

    // The turn finishes → another refetch (this mock answers truncated=false):
    // the older history survives, and the button stays too — a refetch must
    // not retract the pagination entry while pages were loaded (only the
    // pagination loop itself clears the cursor when it reaches the top).
    realtimeStore.upsertTask({ ...runningTurn('t3', 'c1'), status: 'completed' })
    await waitFor(() => expect(api.conversationMessages).toHaveBeenCalledTimes(4))
    expect(screen.getByRole('button', { name: '加载更早消息' })).toBeTruthy()
    expect(screen.getByText('你好')).toBeTruthy()
    expect(screen.getByText('新问题')).toBeTruthy()
  })

  it('keeps the button and the loaded history when a page fails', async () => {
    api.conversationMessages.mockReset()
    api.conversationMessages.mockResolvedValueOnce(truncatedReplay)
    api.conversationMessages.mockRejectedValueOnce(new ApiError('boom', 500))
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('新问题')
    fireEvent.click(screen.getByRole('button', { name: '加载更早消息' }))
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('boom'))
    // Retryable: the button is still there, the loaded turns are intact.
    expect(screen.getByRole('button', { name: '加载更早消息' })).toBeTruthy()
    expect(screen.getByText('新问题')).toBeTruthy()
    expect(screen.queryByText('你好')).toBeNull()
  })
})
