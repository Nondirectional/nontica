// ConversationView: replay renders every turn in order; the live turn is
// rendered from the store; send goes through the API; 409 shows the busy
// toast; a running turn shows the status and the stop button.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { TooltipProvider } from '@non/ui'
import { ApiError } from '../../api/client'
import { RealtimeClient } from '../../realtime/ws'
import { ConversationView } from './ConversationView'
import { commandCatalogKey, conversationUsageKey, realtimeStore } from '../../store/realtime'
import { _resetCommandRequestsForTests } from '../composer/command-requests'
import type {
  Agent,
  CommandInfo,
  Conversation,
  ConversationMessagesResponse,
  ExecutionSession,
  Message,
  Project,
  Runtime,
  Task,
} from '../../../../shared/protocol'
import { CODEX_PERMISSION_NOTICE } from '../agents/runtime-hints'

const { api, toast, bridge } = vi.hoisted(() => ({
  bridge: {
    readFileBase64: vi.fn(),
    readClipboardImage: vi.fn(),
    readContextImage: vi.fn(),
    selectFiles: vi.fn(),
    pathForDroppedFile: vi.fn(),
  },
  api: {
    conversationMessages: vi.fn(),
    sendMessage: vi.fn(),
    cancelTask: vi.fn().mockResolvedValue(undefined),
    steerTask: vi.fn(),
    getConversationSession: vi.fn(),
    restartConversationSession: vi.fn(),
    listConversations: vi.fn().mockResolvedValue([]),
    // 斜杠命令（12-13）：首屏读缓存 + 发起探测。默认「从未探测过」。
    listCommands: vi.fn().mockResolvedValue(null),
    refreshCommands: vi.fn().mockResolvedValue({ request_id: 'r', dispatched: 0 }),
  },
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

function project(rootPath = '/repo'): Project {
  return {
    id: 'p1',
    workspace_id: WID,
    name: 'repo',
    root_path: rootPath,
    instruction: '',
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
    { task_id: 't1', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '你好', 't1'), msg(2, 'text', '在的', 't1')] },
  ],
  truncated: false,
}

// First replay page of the pagination tests: the latest window is turn t2;
// t1 is older and cut off (truncated, cursor names t1's earliest row).
const truncatedReplay: ConversationMessagesResponse = {
  conversation_id: 'c1',
  tasks: [{ task_id: 't2', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '新问题', 't2'), msg(2, 'text', '新答案', 't2')] }],
  truncated: true,
  next_after: 't1:1',
}

// The strictly-older page: the full t1 turn, nothing left above it.
const olderPage: ConversationMessagesResponse = {
  conversation_id: 'c1',
  tasks: [{ task_id: 't1', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '你好', 't1'), msg(2, 'text', '在的', 't1')] }],
  truncated: false,
}

const suggestions = [
  { label: '为什么？', prompt: '请详细解释为什么' },
  { label: '怎么验证？', prompt: '我应该怎么验证' },
]

/** The conversation's agent with the follow-up suggestions switch on; an
 * older server omits the flag, then the pending skeleton is never seeded. */
function suggestAgent(followup: boolean): Agent {
  return {
    id: 'a1',
    workspace_id: WID,
    name: '助手',
    provider: 'pi',
    instruction: '',
    extensions_inherit_pi: false,
    followup_suggestions: followup,
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    max_concurrent_tasks: 1,
    created_at: '2026-11-30T01:00:00Z',
    updated_at: '2026-11-30T01:00:00Z',
  }
}

function runningTurn(id: string, conversationId: string): Task {
  return {
    id,
    conversation_id: conversationId,
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status: 'running',
    priority: 0,
    prompt: '再来',
    cwd: '/repo',
    attempt: 0,
    max_attempts: 1,
    created_at: '2026-11-30T02:00:00Z',
  }
}

/** An agent bound to runtime r1 and a `provider/id` model selector — the two
 * fields modelSupportsImage reads to decide whether pasted images go to the
 * model as vision or land as plain files. */
function agent(id: string, model: string): Agent {
  return {
    id,
    workspace_id: WID,
    name: id,
    provider: model.split('/')[0] ?? '',
    model,
    runtime_id: 'r1',
    max_concurrent_tasks: 1,
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    extensions_inherit_pi: false,
    created_at: '2026-11-30T01:00:00Z',
    updated_at: '2026-11-30T01:00:00Z',
  }
}

function runtime(id: string, models: Array<{ model: string; provider: string; input: string[] }>): Runtime {
  return {
    id,
    daemon_id: 'd1',
    provider: 'pi',
    status: 'online',
    max_concurrent_tasks: 1,
    created_at: '2026-11-30T01:00:00Z',
    models: models.map((m) => ({
      id: m.model,
      name: m.model,
      provider: m.provider,
      api: 'openai-completions',
      reasoning: false,
      context_window: 128000,
      max_tokens: 4096,
      input: m.input,
    })),
  }
}

describe('ConversationView', () => {
  beforeEach(() => {
    // jsdom has no Element.scrollTo (the stick-to-bottom hook calls it).
    Object.defineProperty(window.HTMLElement.prototype, 'scrollTo', { value: vi.fn(), configurable: true })
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID)
    _resetCommandRequestsForTests()
    vi.clearAllMocks()
    // 附件走 preload bridge（renderer 是 sandbox）；默认「什么都读不到」。
    window.nontica = bridge as unknown as typeof window.nontica
    bridge.pathForDroppedFile.mockReturnValue('')
    bridge.selectFiles.mockResolvedValue([])
    bridge.readClipboardImage.mockResolvedValue(null)
    bridge.readContextImage.mockResolvedValue(null)
    api.conversationMessages.mockResolvedValue(replay)
    api.getConversationSession.mockReset()
    api.getConversationSession.mockResolvedValue({
      provider: 'pi',
      agent_id: 'a1',
      generation: 1,
      state: 'confirmed',
    })
    api.restartConversationSession.mockReset()
    api.steerTask.mockReset().mockResolvedValue(undefined)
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

  // 12-13-activity-auto-collapse AC6: a completed replayed turn is FINISHED —
  // its whole process folds into one header and only the result body stays
  // visible. This locks the ConversationView entry point (finished turns pass
  // `running: false`), not just the shared MessageStream component.
  it('folds a completed replayed turn to its result (12-13 AC6)', async () => {
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        {
          task_id: 't1',
          status: 'completed',
          cwd: '/repo',
          messages: [
            msg(1, 'user', '你好', 't1'),
            msg(2, 'thinking', '想一想', 't1'),
            { ...msg(3, 'tool_use', '', 't1'), tool: 'read', call_id: 'c1', input: { path: '/a' } },
            { ...msg(4, 'tool_result', '', 't1'), tool: 'read', call_id: 'c1', output: 'ok' },
            msg(5, 'text', '在的', 't1'),
          ],
        },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('在的')).toBeTruthy()
    expect(document.querySelector('[data-activity-fold]')?.textContent).toContain('执行过程 · 共 2 条')
    // Collapsed: no process row and no live rollup anywhere in the DOM.
    expect(document.querySelector('[data-activity="thinking"]')).toBeNull()
    expect(document.querySelector('[data-activity-list]')).toBeNull()
    expect(document.querySelectorAll('.markdown-body')).toHaveLength(1)
    // Expanding returns the completed turn's process rows.
    fireEvent.click(screen.getByRole('button', { name: '展开' }))
    expect(document.querySelector('[data-activity="thinking"]')).not.toBeNull()
  })

  it('keeps a turn that failed before its first transcript row (prompt bubble + why)', async () => {
    // 12-01: a missing project root_path fails the task before pi starts, so
    // the replay carries the turn with messages: [] plus prompt/error. The
    // view used to drop every row-less turn, which made the failed send
    // vanish and the view fall back to「发一条消息开始对话」.
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        { task_id: 't1', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '你好', 't1'), msg(2, 'text', '在的', 't1')] },
        {
          task_id: 't2',
          status: 'failed',
          cwd: '/repo',
          messages: [],
          prompt: '在当前目录创建 hello.txt',
          failure_reason: 'agent_error',
          error: 'project root_path does not exist on this runtime: /tmp/nontica-e2e-cwd',
        },
        { task_id: 't3', status: 'completed', cwd: '/repo', messages: [] },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('在当前目录创建 hello.txt')).toBeTruthy()
    const note = screen.getByTestId('conversation-turn-note')
    expect(note.textContent).toContain('这一轮执行失败')
    expect(screen.getByTestId('conversation-turn-error').textContent).toContain('root_path does not exist')
    // A completed turn with no rows has nothing to show and stays hidden.
    expect(document.querySelector('[data-turn-status="completed"]')).toBeTruthy() // t1
    expect(document.querySelectorAll('ol > li').length).toBe(2)
  })

  it('shows a busy status and renders the live turn from the store', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('c1', [])
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2'), msg(2, 'text', '正在想', 't2')])
    expect(await screen.findByText('正在想')).toBeTruthy()
    expect(screen.getByTestId('conversation-active-status').textContent).toContain('运行中')
    // While the turn runs, Enter steers it (插话) instead of starting a new
    // message — the 409 busy path only applies when the turn is not running.
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    fireEvent.change(textbox, { target: { value: 'x' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(api.steerTask).toHaveBeenCalledWith('t2', 'x'))
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('已发送插话'))
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox).toHaveProperty('value', '')
    fireEvent.click(screen.getByRole('button', { name: '停止' }))
    await waitFor(() => expect(api.cancelTask).toHaveBeenCalledWith('t2'))
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('已请求取消，等待本轮结束'))
  })

  it('shows the live turn\'s attachments from the store row (before the replay refetches)', async () => {
    // The running turn is not in the replay DTO, so its chips must come from
    // the store's Task (what sendMessage returned / ui:task keeps current).
    // Without the store path the chips only appeared once the turn ended.
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask({
      ...runningTurn('t4', 'c1'),
      context_files: [{ path: 'notes.txt', size: 3 }],
    })
    realtimeStore.appendMessages('c1', [])
    realtimeStore.appendMessages('t4', [msg(1, 'user', '再来', 't4')])
    expect(await screen.findByText('再来')).toBeTruthy()
    expect(screen.getByTestId('user-attachment').getAttribute('data-path')).toBe('notes.txt')
  })

  it('merges replay rows and live deltas for an active turn on first open', async () => {
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [
      msg(2, 'text', '回放中段', 't2'),
      msg(4, 'text', '实时尾段', 't2'),
    ])
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        replay.tasks[0],
        {
          task_id: 't2',
          status: 'running',
          provider: 'pi',
          cwd: '/repo',
          messages: [msg(1, 'user', '继续', 't2'), msg(2, 'text', '回放中段', 't2')],
          context_files: [{ path: 'notes.txt', size: 5 }],
        },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)

    expect(await screen.findByText('继续')).toBeTruthy()
    // seq 2 is present in both sources and must not be duplicated; seq 4 is
    // live-only and must survive the replay merge.
    expect(screen.getByText('回放中段实时尾段')).toBeTruthy()
    expect(screen.getByTestId('user-attachment').getAttribute('data-path')).toBe('notes.txt')
  })

  it('keeps the active turn\'s replayed history and attachments across a reconnect snapshot', async () => {
    const activeTask: Task = { ...runningTurn('t3', 'c1'), provider: 'pi', runtime_id: 'r1' }
    realtimeStore.upsertTask(activeTask)
    realtimeStore.appendMessages('t3', [
      msg(2, 'text', '回放补全', 't3'),
      msg(4, 'text', '实时额外', 't3'),
    ])
    const reconnected: ConversationMessagesResponse = {
      conversation_id: 'c1',
      tasks: [
        replay.tasks[0],
        {
          task_id: 't3',
          status: 'running',
          provider: 'pi',
          cwd: '/repo',
          messages: [
            msg(1, 'user', '运行轮问题', 't3'),
            msg(2, 'text', '回放补全', 't3'),
            msg(3, 'text', '重连补回', 't3'),
          ],
          context_files: [{ path: 'reconnect.txt', size: 7 }],
        },
      ],
      truncated: false,
    }
    api.conversationMessages.mockReset()
    api.conversationMessages.mockResolvedValueOnce(replay).mockResolvedValueOnce(reconnected)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('你好')).toBeTruthy()
    expect(screen.getByText('回放补全实时额外')).toBeTruthy()

    act(() => {
      realtimeStore.applySnapshot({
        workspace_id: WID,
        tasks: [],
        active_turns: [activeTask],
        runtimes: [],
        agents: [],
      })
    })
    await waitFor(() => expect(api.conversationMessages).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('运行轮问题')).toBeTruthy()
    expect(screen.getByText('回放补全重连补回实时额外')).toBeTruthy()
    expect(screen.getByTestId('user-attachment').getAttribute('data-path')).toBe('reconnect.txt')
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
    api.sendMessage.mockRejectedValueOnce(new ApiError('conversation is archived', 409))
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('conversation is archived'))
    expect(toast.warning).toHaveBeenCalledTimes(1)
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
  // Since 12-15-fix-jump-to-bottom the button restores the follow by writing
  // scrollTop DIRECTLY (no smooth scroll): the old `stick.stick()` animated
  // there, and the scroll events it emits mid-flight flipped the hook's stuck
  // flag back to false (button re-appeared) while the animated target went
  // stale under streaming — so one click often did not reach the bottom.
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
    // scrollTop must be WRITABLE like in a browser (the fix assigns it); jsdom
    // leaves it 0, so back it with a variable the test can read back.
    let scrollTop = 300
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (v: number) => {
        scrollTop = v
      },
    })

    // Scrolled 500px up: the scroll handler must mark it detached. jsdom
    // does not emit a scroll event on scrollTop changes, so drive it via
    // fireEvent (raw dispatchEvent does not reach React's onScroll).
    fireEvent.scroll(scroller)
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()

    // New content arrives while detached: the layout effect must NOT stick.
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    expect(scrollTo).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()

    // Click 回到底部: the container is placed at the bottom synchronously
    // (scrollTop === scrollHeight, the browser clamps to the real max), the
    // button goes away, and the follow is restored: the next structural
    // change re-sticks through the hook's layout effect.
    fireEvent.click(screen.getByRole('button', { name: '回到底部' }))
    expect(scroller.scrollTop).toBe(scrollHeight)
    expect(screen.queryByRole('button', { name: '回到底部' })).toBeNull()

    // The follow must be RESTORED, not just the button hidden: count from
    // here (the click itself calls stick() once) — the next structural change
    // must re-stick through the hook's layout effect, which only fires while
    // its private stuckRef is true.
    const callsAfterClick = scrollTo.mock.calls.length
    realtimeStore.appendMessages('t2', [msg(2, 'text', '收到', 't2')])
    await screen.findByText('收到')
    expect(scrollTo.mock.calls.length).toBeGreaterThan(callsAfterClick)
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

  // 切换会话（keyed remount）：首屏 replay 落地必须瞬时贴底并恢复跟随态。
  // 切会话时 hook 的自动 re-stick 是 smooth 滚动，途中离底很远的 scroll 事件会
  // 把私有 stuckRef 判回 false；这里先制造这一帧（模拟平滑滚动途中），再验证
  // replay 落地后 scrollTop 被瞬时写到 scrollHeight、按钮收回、下一次结构性
  // 变化仍继续贴底。
  it('pins to the bottom immediately when switching conversations, then keeps following', async () => {
    let resolveC2!: (value: ConversationMessagesResponse) => void
    const c2Promise = new Promise<ConversationMessagesResponse>((resolve) => {
      resolveC2 = resolve
    })
    api.conversationMessages.mockReset()
    api.conversationMessages.mockImplementation((id: string) => (id === 'c2' ? c2Promise : Promise.resolve(replay)))
    const { rerender } = render(<ConversationView key="c1" conversation={conversation('c1')} />)
    await screen.findByText('你好')

    rerender(<ConversationView key="c2" conversation={conversation('c2')} />)
    const scroller = screen.getByTestId('conversation-view').querySelector<HTMLDivElement>('div.overflow-y-auto')
    if (scroller === null) throw new Error('scroll container not found')
    const scrollHeight = 1000
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, get: () => scrollHeight })
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, get: () => 200 })
    let scrollTop = 0
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (v: number) => {
        scrollTop = v
      },
    })
    const scrollTo = vi.fn()
    Object.defineProperty(scroller, 'scrollTo', { configurable: true, value: scrollTo })

    // 模拟平滑滚动途中的一帧：离底 800px，hook 把跟随态判回 false。
    fireEvent.scroll(scroller)
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()

    await act(async () => {
      resolveC2({
        conversation_id: 'c2',
        tasks: [
          {
            task_id: 't2',
            status: 'completed',
            cwd: '/repo',
            messages: [msg(1, 'user', '第二条', 't2'), msg(2, 'text', '答二', 't2')],
          },
        ],
        truncated: false,
      })
    })
    expect(await screen.findByText('第二条')).toBeTruthy()
    expect(scrollTop).toBe(scrollHeight)
    expect(screen.queryByRole('button', { name: '回到底部' })).toBeNull()

    // The follow must be RESTORED, not just the position written: the next
    // structural change re-sticks through the hook's layout effect.
    const callsAfterPin = scrollTo.mock.calls.length
    realtimeStore.upsertTask(runningTurn('t3', 'c2'))
    realtimeStore.appendMessages('t3', [msg(1, 'user', '再来', 't3')])
    await screen.findByText('再来')
    expect(scrollTo.mock.calls.length).toBeGreaterThan(callsAfterPin)
  })

  it('renders no shortcut hint under the composer', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByTestId('conversation-view')
    expect(screen.queryByText(/Enter 发送/)).toBeNull()
    expect(screen.queryByText(/Shift\+Enter/)).toBeNull()
  })

  it('labels a project-less conversation as 工作区对话 in the header', async () => {
    render(<ConversationView conversation={{ ...conversation('c1'), project_id: null }} />)
    await screen.findByText('你好')
    expect(screen.getByText('工作区对话')).toBeTruthy()
    expect(screen.queryByText('项目')).toBeNull()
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

  // Follow-up suggestions (12-01-chat-followup-suggestions): pills under a
  // completed turn, inert while a turn runs, the local pending skeleton when
  // the watched turn finishes with the agent's switch on, nothing under a
  // failed turn. Tooltip content needs a Provider (the app mounts one).
  describe('follow-up suggestions', () => {
    const pill = (name: string) => screen.getByRole('button', { name })

    it('renders replayed suggestions as pills under the completed turn; a click sends the prompt', async () => {
      api.conversationMessages.mockResolvedValue({
        ...replay,
        tasks: [{ ...replay.tasks[0], followup_suggestions: suggestions }],
      })
      render(<TooltipProvider><ConversationView conversation={conversation('c1')} /></TooltipProvider>)
      expect(await screen.findByText('在的')).toBeTruthy()
      expect(screen.getByText('接下来可以问')).toBeTruthy()
      expect(pill('为什么？').textContent).toBe('为什么？')
      fireEvent.click(pill('怎么验证？'))
      await waitFor(() => expect(api.sendMessage).toHaveBeenCalledWith('c1', { prompt: '我应该怎么验证' }))
    })

    it('keeps the pills inert while a turn is running', async () => {
      api.conversationMessages.mockResolvedValue({
        ...replay,
        tasks: [{ ...replay.tasks[0], followup_suggestions: suggestions }],
      })
      render(<TooltipProvider><ConversationView conversation={conversation('c1')} /></TooltipProvider>)
      expect(await screen.findByText('在的')).toBeTruthy()
      expect(pill('为什么？')).toBeEnabled()
      realtimeStore.upsertTask(runningTurn('t2', 'c1'))
      await waitFor(() => expect(pill('为什么？')).toBeDisabled())
      fireEvent.click(pill('为什么？'))
      expect(api.sendMessage).not.toHaveBeenCalled()
    })

    it('seeds the pending skeleton when the watched turn completes with the agent switch on, until the frame lands', async () => {
      realtimeStore.upsertAgent(suggestAgent(true))
      api.sendMessage.mockResolvedValue({})
      render(<TooltipProvider><ConversationView conversation={conversation('c1')} /></TooltipProvider>)
      await screen.findByText('在的')
      // The user sends a message; the turn goes live and is watched.
      fireEvent.change(screen.getByPlaceholderText('给 Agent 发消息'), { target: { value: '下一题' } })
      fireEvent.keyDown(screen.getByPlaceholderText('给 Agent 发消息'), { key: 'Enter' })
      await waitFor(() => expect(api.sendMessage).toHaveBeenCalled())
      realtimeStore.upsertTask(runningTurn('t2', 'c1'))
      realtimeStore.appendMessages('t2', [msg(1, 'user', '下一题', 't2'), msg(2, 'text', '答完了', 't2')])
      await screen.findByText('下一题')
      expect(realtimeStore.getFollowupPending('t2')).toBeNull()
      // The turn finishes: not active any more, status completed → the view
      // refetches the replay (as before), which now carries the stored turn.
      const finishedTurn = { task_id: 't2', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '下一题', 't2'), msg(2, 'text', '答完了', 't2')] }
      api.conversationMessages.mockResolvedValue({ ...replay, tasks: [...replay.tasks, finishedTurn] })
      realtimeStore.upsertTask({ ...runningTurn('t2', 'c1'), status: 'completed' })
      expect(await screen.findByText('正在生成后续提问建议…')).toBeTruthy()
      expect(realtimeStore.getFollowupPending('t2')).not.toBeNull()
      // The frame replaces the skeleton with pills (no extra request).
      api.conversationMessages.mockClear()
      realtimeStore.setFollowupSuggestions('t2', suggestions)
      await waitFor(() => expect(pill('为什么？')).toBeTruthy())
      expect(screen.queryByText('正在生成后续提问建议…')).toBeNull()
      expect(realtimeStore.getFollowupPending('t2')).toBeNull()
      expect(api.conversationMessages).not.toHaveBeenCalled()
    })

    it('does not seed the skeleton when the agent switch is off', async () => {
      realtimeStore.upsertAgent(suggestAgent(false))
      render(<TooltipProvider><ConversationView conversation={conversation('c1')} /></TooltipProvider>)
      await screen.findByText('在的')
      realtimeStore.upsertTask(runningTurn('t2', 'c1'))
      realtimeStore.appendMessages('t2', [msg(1, 'user', '下一题', 't2')])
      await screen.findByText('下一题')
      realtimeStore.upsertTask({ ...runningTurn('t2', 'c1'), status: 'completed' })
      await waitFor(() => expect(realtimeStore.getActiveConversationTurn('c1')).toBeNull())
      expect(realtimeStore.getFollowupPending('t2')).toBeNull()
      expect(screen.queryByText('正在生成后续提问建议…')).toBeNull()
    })

    it('renders no strip under a failed turn', async () => {
      api.conversationMessages.mockResolvedValue({
        ...replay,
        tasks: [
          { ...replay.tasks[0], followup_suggestions: suggestions },
          { task_id: 't9', status: 'failed', cwd: '/repo', messages: [msg(1, 'user', '坏问题', 't9')], followup_suggestions: suggestions },
        ],
      })
      render(<TooltipProvider><ConversationView conversation={conversation('c1')} /></TooltipProvider>)
      await screen.findByText('坏问题')
      expect(document.querySelectorAll('[data-followup-suggestions]').length).toBe(1)
      expect(screen.getAllByText('接下来可以问').length).toBe(1)
    })
  })

  // 12-13-context-usage-ring：输入框右下角的上下文使用率圆环。样本来自
  // conversation DTO（REST 首屏就带）与 ui:context_usage 帧，两者都折进 store
  // 的同一张 map，视图只按 conversation.id 读它。
  describe('上下文圆环', () => {
    it('对话行带 context_usage 时，composer 里出现圆环并显示该百分比', async () => {
      realtimeStore.upsertConversation({
        ...conversation('c1'),
        context_usage: { tokens: 6200, context_window: 10000, sampled_at: '2026-12-13T10:00:00Z' },
      })
      render(<ConversationView conversation={conversation('c1')} />)
      await screen.findByText('你好')
      const ring = screen.getByTestId('context-ring')
      expect(ring.getAttribute('data-percent')).toBe('62')
      // 无障碍名带上作用域，读屏时能分清「本对话」而不是某个 issue。
      expect(ring.getAttribute('aria-label')).toContain('本对话上下文已用 62%')
    })

    it('store 收到新样本后圆环跟着更新；压缩后的 null 样本回落到占位', async () => {
      render(<ConversationView conversation={conversation('c1')} />)
      await screen.findByText('你好')
      expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe('')

      // 与 realtime/ws.ts 的帧分支同一条 store 路径（帧本身在 ws.test.ts 里钉住）。
      act(() => {
        realtimeStore.upsertContextUsage(conversationUsageKey('c1'), {
          tokens: 6200,
          context_window: 10000,
          sampled_at: '2026-12-13T10:00:01Z',
        })
      })
      await waitFor(() => expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe('62'))

      // 压缩后 pi 报 tokens=null：必须退回占位，而不是继续显示 62%。
      act(() => {
        realtimeStore.upsertContextUsage(conversationUsageKey('c1'), {
          tokens: null,
          context_window: 10000,
          sampled_at: '2026-12-13T10:00:02Z',
        })
      })
      await waitFor(() => expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe(''))
    })

    it('没有样本时圆环仍在，但 data-percent 为空串（占位而不是 0%）', async () => {
      render(<ConversationView conversation={conversation('c1')} />)
      await screen.findByText('你好')
      const ring = screen.getByTestId('context-ring')
      expect(ring.getAttribute('data-percent')).toBe('')
      expect(ring.textContent).toBe('–')
    })
  })
})

// 12-13-composer-slash-commands：斜杠命令菜单的 wiring 边。spec 明文要求这条
// 边有跨组件测试（component-guidelines §斜杠命令菜单）：输入 `/` → 菜单弹出 →
// **Enter 只补全不发送** → 再按 Enter 才发送。纯函数与菜单组件的单测都覆盖不到
// 「capture 抢在 kit 的 onKeyDown 之前」这一点——只有真渲染 ChatComposer 才能验。
describe('ConversationView 斜杠命令菜单（12-13）', () => {
  const catalog = {
    commands: [
      { name: 'review', description: '审查代码', source: 'prompt', path: '/p/review.md', scope: 'user', origin: 'top-level' },
      { name: 'skill:ship', description: '', source: 'skill', path: '/s/ship', scope: 'user', origin: 'top-level' },
    ],
    fetchedAt: '2026-12-13T10:00:00Z',
    runtimeId: 'rt1',
    piVersion: 'pi 1.2.3',
  }

  /** 受控 textarea 换值后光标在末尾；keyUp 让 hook 读到 selectionStart。 */
  function typeInto(textbox: HTMLElement, text: string): void {
    fireEvent.change(textbox, { target: { value: text } })
    ;(textbox as HTMLTextAreaElement).setSelectionRange(text.length, text.length)
    fireEvent.keyUp(textbox, { key: text.slice(-1) })
  }

  beforeEach(() => {
    // 目录直接写进 store（等价于 ui:commands 帧 / REST 首屏落库）。
    realtimeStore.upsertProject(project())
    realtimeStore.setCommandCatalog(commandCatalogKey(conversationUsageKey('c1'), 'pi', '', '/repo'), catalog)
  })
  afterEach(() => cleanup())

  it('opens on a leading slash, completes on Enter without sending, sends on the next Enter', async () => {
    const sendMock = api.sendMessage.mockResolvedValue({})
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')

    typeInto(textbox, '/')
    const listbox = await screen.findByRole('listbox', { name: '命令' })
    expect(listbox).toBeInTheDocument()
    expect(screen.getByTestId('command-item-review')).toBeInTheDocument()
    // 对话页没有 /note（内置命令只在 issue 页出现）。
    expect(screen.queryByTestId('command-item-note')).toBeNull()

    // Enter 落在第一条：只补全，绝不发送。
    fireEvent.keyDown(textbox, { key: 'Enter' })
    expect(sendMock).not.toHaveBeenCalled()
    await waitFor(() => expect(textbox).toHaveValue('/review '))
    // 菜单随之关闭，光标落在尾空格之后。
    expect(screen.queryByRole('listbox')).toBeNull()
    await waitFor(() => expect((textbox as HTMLTextAreaElement).selectionStart).toBe(8))

    // 第二次 Enter 才真正发送，prompt 以 `/review` 开头（kit trim 掉尾空格）。
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(sendMock).toHaveBeenCalledWith('c1', { prompt: '/review' }))
  })

  it('does not open for a slash in the middle of a line', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    typeInto(textbox, '路径 /Users/x')
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('closes on Escape and leaves the focus in the textarea', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    textbox.focus()
    typeInto(textbox, '/rev')
    await screen.findByRole('listbox', { name: '命令' })

    fireEvent.keyDown(textbox, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(document.activeElement).toBe(textbox)
    // 同一个片段不再自动弹回来（Esc 是明确的「别烦我」）。
    fireEvent.keyUp(textbox, { key: 'v' })
    expect(screen.queryByRole('listbox')).toBeNull()
    // 片段一变（继续打字）就重新弹。
    typeInto(textbox, '/revi')
    expect(await screen.findByRole('listbox', { name: '命令' })).toBeInTheDocument()
  })
  // ---- 附件（12-13-conversation-attachments）--------------------------------
  // 这三条是规范要求的「真入口 wiring」用例：组件级测试覆盖不到 ChatComposer 的
  // onPaste / onDrop / attachments 插槽接线，也覆盖不到 sendMessage 的 payload。

  /** 一个带文件的 paste 事件（jsdom 没有真实 ClipboardEvent，手工挂 clipboardData）。 */
  function pasteFiles(target: HTMLElement, files: File[]): Event {
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.assign(event, { clipboardData: { files } })
    target.dispatchEvent(event)
    return event
  }

  it('pastes a file into the composer and sends it as an image attachment', async () => {
    const sendMock = api.sendMessage.mockResolvedValue({})
    // 有磁盘路径的粘贴（从文件管理器复制的图片）走 readFileBase64。
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 4, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')

    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    const event = pasteFiles(textbox, [new File(['x'], 'shot.png', { type: 'image/png' })])
    // 有文件 → 接管粘贴（否则文字会被粘进输入框）。
    expect(event.defaultPrevented).toBe(true)
    expect(bridge.pathForDroppedFile).toHaveBeenCalled()
    await waitFor(() => expect(bridge.readFileBase64).toHaveBeenCalledWith('/repo/shot.png', 5 << 20))

    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('image')
    expect(chip.getAttribute('data-path')).toBe('shot.png')

    fireEvent.change(textbox, { target: { value: '这张图说明什么' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() =>
      expect(sendMock).toHaveBeenCalledWith('c1', {
        prompt: '这张图说明什么',
        context_files: [{ path: 'shot.png', content_base64: 'YWJj', kind: 'image' }],
      }),
    )
    // 发送成功 → 附件清空。
    await waitFor(() => expect(screen.queryByTestId('composer-attachment')).toBeNull())
  })

  it('degrades pasted images to plain files when the bound model cannot see images', async () => {
    // The supportsImage decision is made in ConversationView (agent.model →
    // runtime.models[…].input). This wiring case is what turns red if someone
    // hardcodes `true` there — the hook-level test alone cannot.
    const sendMock = api.sendMessage.mockResolvedValue({})
    realtimeStore.upsertAgent(agent('a1', 'openai/gpt-4o'))
    realtimeStore.upsertRuntime(runtime('r1', [{ model: 'gpt-4o', provider: 'openai', input: ['text'] }]))
    // The session snapshot fixes the model for this conversation (it does not
    // follow the Agent's later model edits).
    api.getConversationSession.mockResolvedValue({
      provider: 'pi',
      agent_id: 'a1',
      generation: 1,
      state: 'confirmed',
      model: 'openai/gpt-4o',
      runtime_id: 'r1',
    })
    // This describe has no store reset of its own (it rides on the previous
    // describe's last state), so the model rows are removed here rather than
    // leaking a "no vision" verdict into the paste cases below.
    const restoreModel = () => {
      realtimeStore.removeAgent('a1')
      realtimeStore.upsertRuntime(runtime('r1', []))
    }
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    try {
      render(<ConversationView conversation={conversation('c1')} />)
      await screen.findByText('你好')

      const textbox = screen.getByPlaceholderText('给 Agent 发消息')
      pasteFiles(textbox, [new File(['x'], 'shot.png', { type: 'image/png' })])
      const chip = await screen.findByTestId('composer-attachment')
      expect(chip.getAttribute('data-kind')).toBe('file')
      await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('当前模型不支持图片，图片将作为文件附带'))

      fireEvent.change(textbox, { target: { value: '看看' } })
      fireEvent.keyDown(textbox, { key: 'Enter' })
      await waitFor(() =>
        expect(sendMock).toHaveBeenCalledWith('c1', {
          prompt: '看看',
          // No `kind` — it goes as a plain context file, so the prompt frame
          // carries no images for a text-only model.
          context_files: [{ path: 'shot.png', content_base64: 'YWJj' }],
        }),
      )
    } finally {
      restoreModel()
    }
  })

  it('keeps the attachments when the send fails so the user can resend', async () => {
    // Failed sends must not drop what the user picked — the only place the
    // list is cleared is the success path.
    api.sendMessage.mockRejectedValue(new ApiError('boom', 500))
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    pasteFiles(textbox, [new File(['x'], 'shot.png', { type: 'image/png' })])
    expect(await screen.findByTestId('composer-attachment')).toBeTruthy()

    fireEvent.change(textbox, { target: { value: '再试' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(api.sendMessage).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(toast.error).toHaveBeenCalled())
    expect(screen.getByTestId('composer-attachment').getAttribute('data-path')).toBe('shot.png')
  })

  it('falls back to the main-process clipboard read when the pasted file has no path', async () => {
    // 截图（⌘⇧4 之类）粘出来的是没有磁盘路径的 File —— 只有 main 能读剪贴板位图。
    bridge.pathForDroppedFile.mockReturnValue('')
    bridge.readClipboardImage.mockResolvedValue({ contentBase64: 'YWJj', mime: 'image/png' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')

    const event = pasteFiles(screen.getByPlaceholderText('给 Agent 发消息'), [
      new File(['x'], 'image.png', { type: 'image/png' }),
    ])
    expect(event.defaultPrevented).toBe(true)
    await waitFor(() => expect(bridge.readClipboardImage).toHaveBeenCalled())
    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('image')
    expect(chip.getAttribute('data-path')).toMatch(/^clipboard-\d{8}-\d{6}\.png$/)
    // 没有走文件读取。
    expect(bridge.readFileBase64).not.toHaveBeenCalled()
  })

  it('leaves a text-only paste to the composer (no preventDefault, no attachment)', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const event = pasteFiles(screen.getByPlaceholderText('给 Agent 发消息'), [])
    expect(event.defaultPrevented).toBe(false)
    expect(bridge.readFileBase64).not.toHaveBeenCalled()
    expect(bridge.readClipboardImage).not.toHaveBeenCalled()
  })

  it('drops a dragged file onto the textarea into the composer', async () => {
    bridge.pathForDroppedFile.mockReturnValue('/repo/notes.md')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/notes.md', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    const event = new Event('drop', { bubbles: true, cancelable: true })
    Object.assign(event, { dataTransfer: { files: [new File(['x'], 'notes.md', { type: 'text/markdown' })] } })
    textbox.dispatchEvent(event)
    // 总是 preventDefault：否则 Electron 会导航到被拖入的文件。
    expect(event.defaultPrevented).toBe(true)
    await waitFor(() => expect(bridge.readFileBase64).toHaveBeenCalledWith('/repo/notes.md'))
    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('file')
  })

  it('adds images through the 📎 menu with the image file filter', async () => {
    // 菜单 → 文件选择框 → addPaths 的接线：filters 传错（或干脆不传）会让
    // 「选择图片」变成「选择任意文件」，而图片通道是 5 MiB——这类接线只有真
    // 渲染 ChatComposer 才能锁住。
    realtimeStore.upsertProject({
      id: 'p1',
      workspace_id: WID,
      name: 'repo',
      root_path: '/repo',
      instruction: '',
      created_at: '2026-11-30T01:00:00Z',
      updated_at: '2026-11-30T01:00:00Z',
    })
    bridge.selectFiles.mockResolvedValue(['/repo/shot.png'])
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 4, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')

    fireEvent.click(screen.getByTestId('composer-attach'))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: '选择图片…' }))
    await waitFor(() => expect(bridge.selectFiles).toHaveBeenCalledWith('/repo', [{ name: '图片', extensions: ['png', 'jpg', 'jpeg', 'webp', 'gif'] }]))
    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('image')
    expect(chip.getAttribute('data-path')).toBe('shot.png')
  })

  it('shows attachments on a synthesized turn too (failed before its first row)', async () => {
    // AC3 的后半条：早退失败的 turn 没有 message 行，气泡是从 task.prompt 合成的，
    // 附件照样要显示——合成轮走的是另一条渲染分支（promptOnlySegment）。
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        {
          task_id: 't9',
          status: 'failed',
          cwd: '/repo',
          messages: [],
          prompt: '看这张图',
          error: 'boom',
          context_files: [{ path: 'notes.txt', size: 3 }],
        },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('看这张图')).toBeTruthy()
    expect(screen.getByTestId('user-attachment').getAttribute('data-path')).toBe('notes.txt')
  })

  it('shows a replayed turn\'s attachments under the user bubble', async () => {
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        {
          task_id: 't1',
          status: 'completed',
          cwd: '/repo',
          messages: [msg(1, 'user', '看图', 't1'), msg(2, 'text', '看完了', 't1')],
          context_files: [
            { path: 'shot.png', size: 4, kind: 'image' },
            { path: 'notes.md', size: 1536 },
          ],
        },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('看完了')).toBeTruthy()
    // 文件 chip 直接渲染；图片要先经 IPC 读本机文件（一次微任务），所以等到
    // 两个 chip 都在再断言 —— 只等文本会出现「图片还在 pending」的竞态。
    await waitFor(() => expect(screen.getAllByTestId('user-attachment')).toHaveLength(2))
    const chips = screen.getAllByTestId('user-attachment')
    expect(chips.map((c) => c.getAttribute('data-path'))).toEqual(['shot.png', 'notes.md'])
    expect(chips[1].getAttribute('data-kind')).toBe('file')
    expect(chips[1].textContent).toContain('notes.md')
    expect(chips[1].textContent).toContain('1.5 KiB')
    expect(bridge.readContextImage).toHaveBeenCalledWith({ cwd: '/repo', taskId: 't1', path: 'shot.png' })
    // 读不到内容（本机没有这个文件）→ 图片退化成文件 chip，而不是一个破图。
    await waitFor(() => expect(chips[0].getAttribute('data-kind')).toBe('file'))
    expect(chips[0].getAttribute('data-fallback')).toBe('true')
  })
})

// 12-17-codex-05-clients: conversation session state, manual restart, original
// machine / blockers / permission notice, historical engine, image capability
// by the effective engine/model, steering and cancellation.
describe('ConversationView 会话状态与运行时（12-17）', () => {
  function piSession(overrides: Partial<ExecutionSession> = {}): ExecutionSession {
    return { provider: 'pi', agent_id: 'a1', generation: 1, state: 'confirmed', ...overrides }
  }

  function codexConversation(id = 'c1'): Conversation {
    return { ...conversation(id), provider: 'codex' }
  }

  function codexAgent(id = 'a1', model = 'gpt-5-codex'): Agent {
    return { ...agent(id, ''), provider: 'codex', model, runtime_id: 'r1' }
  }

  function codexRuntime(id = 'r1', input: string[] = ['text']): Runtime {
    return {
      ...runtime(id, [{ model: 'gpt-5-codex', provider: 'openai', input }]),
      provider: 'codex',
    }
  }

  function pasteImage(target: HTMLElement): Event {
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.assign(event, { clipboardData: { files: [new File(['x'], 'shot.png', { type: 'image/png' })] } })
    target.dispatchEvent(event)
    return event
  }

  beforeEach(() => {
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID)
    _resetCommandRequestsForTests()
    vi.clearAllMocks()
    window.nontica = bridge as unknown as typeof window.nontica
    bridge.pathForDroppedFile.mockReturnValue('')
    bridge.selectFiles.mockResolvedValue([])
    bridge.readClipboardImage.mockResolvedValue(null)
    bridge.readContextImage.mockResolvedValue(null)
    api.conversationMessages.mockReset().mockResolvedValue(replay)
    api.sendMessage.mockReset()
    api.cancelTask.mockReset().mockResolvedValue(undefined)
    api.steerTask.mockReset().mockResolvedValue(undefined)
    api.getConversationSession.mockReset().mockResolvedValue(piSession())
    api.restartConversationSession.mockReset()
  })
  afterEach(() => cleanup())

  it('shows the Codex state, original machine, blockers, model and permission notice', async () => {
    realtimeStore.upsertRuntime({
      ...codexRuntime('r1', []),
      device_name: 'mac-mini',
      status: 'offline',
      blocked_reason: 'models_unavailable',
    })
    api.getConversationSession.mockResolvedValue(
      piSession({
        provider: 'codex',
        generation: 4,
        state: 'confirmed',
        runtime_id: 'r1',
        model: 'gpt-5-codex',
        blocked_reason: 'original_runtime_offline',
      }),
    )
    api.conversationMessages.mockResolvedValue({
      ...replay,
      tasks: [{ ...replay.tasks[0], provider: 'codex' }],
    })
    render(<ConversationView conversation={codexConversation()} />)
    expect(await screen.findByText('在的')).toBeTruthy()
    await waitFor(() => expect(screen.getByTestId('execution-session-state').textContent).toBe('可恢复'))
    expect(screen.getByTestId('execution-session-status').getAttribute('data-provider')).toBe('codex')
    expect(screen.getByTestId('execution-session-provider').textContent).toBe('Codex')
    const machine = screen.getByTestId('execution-session-runtime').textContent ?? ''
    expect(machine).toContain('原机：mac-mini')
    expect(machine).toContain('离线')
    const blocker = screen.getByTestId('execution-session-blocked-original_runtime_offline')
    expect(blocker.textContent).toContain('原执行机离线')
    expect(blocker.textContent).toContain('原执行机离线，排队任务会等待它上线')
    expect(screen.getByTestId('execution-session-blocked-models_unavailable').textContent).toContain('未上报模型列表')
    expect(screen.getByTestId('execution-session-permission').textContent).toBe(CODEX_PERMISSION_NOTICE)
    expect(screen.getByTestId('conversation-session-model').textContent).toContain('gpt-5-codex')
    expect(screen.getByTestId('conversation-turn-provider').textContent).toBe('Codex')
  })

  it('shows a queued turn waiting for the original machine and refreshes on task/runtime changes', async () => {
    const macBook: Runtime = {
      ...codexRuntime('r1', []),
      device_name: 'Mac-Book',
      status: 'online',
    }
    realtimeStore.upsertRuntime(macBook)
    api.getConversationSession.mockResolvedValue(
      piSession({ provider: 'codex', runtime_id: 'r1' }),
    )
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledTimes(1))

    act(() => {
      realtimeStore.upsertTask({
        ...runningTurn('t2', 'c1'),
        status: 'queued',
        provider: 'codex',
        target_runtime_id: 'r1',
        prompt: '等待原机',
      })
    })
    expect(await screen.findByText('等待原机')).toBeTruthy()
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledTimes(2))
    // Waiting for the original machine on an online daemon is not itself
    // "waiting" in the label; only the offline suffix is appended.
    expect(screen.getByTestId('execution-session-runtime').textContent).toBe('等待原机：Mac-Book')

    act(() => realtimeStore.upsertRuntime({ ...macBook, status: 'offline' }))
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledTimes(3))
    await waitFor(() =>
      expect(screen.getByTestId('execution-session-runtime').textContent).toBe('等待原机：Mac-Book（离线）'),
    )
  })

  it('shows Pi without the Codex YOLO notice or a restart button', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    expect(screen.getByTestId('execution-session-provider').textContent).toBe('Pi')
    expect(screen.queryByTestId('execution-session-permission')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新开始会话' })).toBeNull()
  })

  it('treats a missing conversation session (404) as absent without an error', async () => {
    api.getConversationSession.mockRejectedValue(new ApiError('session not found', 404))
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    expect(screen.queryByTestId('execution-session-error')).toBeNull()
    expect(screen.getByTestId('execution-session-provider').textContent).toBe('Pi')
    expect(screen.queryByRole('button', { name: '重新开始会话' })).toBeNull()
  })

  it('shows a session read error and retries on demand', async () => {
    api.getConversationSession
      .mockRejectedValueOnce(new ApiError('boom', 500))
      .mockResolvedValue(piSession({ provider: 'codex' }))
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    const err = await screen.findByTestId('execution-session-error')
    expect(err.textContent).toContain('boom')
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() => expect(screen.queryByTestId('execution-session-error')).toBeNull())
    expect(api.getConversationSession).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(screen.getByTestId('execution-session-state').textContent).toBe('可恢复'))
  })

  it('refreshes when the conversation row is replaced or a related runtime changes', async () => {
    const offline: Runtime = { ...codexRuntime('r1', []), device_name: 'mac-mini', status: 'offline' }
    realtimeStore.upsertRuntime(offline)
    api.getConversationSession
      .mockResolvedValueOnce(piSession({ provider: 'codex', runtime_id: 'r1', blocked_reason: 'original_runtime_offline' }))
      .mockResolvedValueOnce(piSession({ provider: 'codex', runtime_id: 'r1', blocked_reason: 'original_runtime_offline' }))
      .mockResolvedValue(piSession({ provider: 'codex', runtime_id: 'r1' }))
    const { rerender } = render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    expect(await screen.findByTestId('execution-session-blocked-original_runtime_offline')).toBeTruthy()
    expect(api.getConversationSession).toHaveBeenCalledTimes(1)

    // ui:conversation replaces the row: new object identity triggers a GET.
    rerender(<ConversationView conversation={{ ...codexConversation(), title: '重命名' }} />)
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledTimes(2))

    // A runtime status push on the bound machine refreshes the session state.
    act(() => realtimeStore.upsertRuntime({ ...offline, status: 'online' }))
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledTimes(3))
    await waitFor(() => expect(screen.queryByTestId('execution-session-blocked-original_runtime_offline')).toBeNull())
  })

  it('restarts a Codex session through the confirm step and keeps the old history', async () => {
    const before = piSession({
      provider: 'codex',
      generation: 2,
      state: 'confirmed',
      runtime_id: 'r1',
      model: 'gpt-5-codex',
      blocked_reason: 'session_unrecoverable',
    })
    const after = piSession({ provider: 'codex', generation: 3, state: 'fresh' })
    api.getConversationSession.mockResolvedValueOnce(before).mockResolvedValue(after)
    api.restartConversationSession.mockResolvedValue(after)
    render(<ConversationView conversation={codexConversation()} />)
    await waitFor(() => expect(screen.getByTestId('execution-session-state').textContent).toBe('可恢复'))
    expect(screen.getByTestId('execution-session-blocked-session_unrecoverable').textContent).toContain('历史不可恢复')

    fireEvent.click(screen.getByRole('button', { name: '重新开始会话' }))
    expect(api.restartConversationSession).not.toHaveBeenCalled()
    expect(await screen.findByTestId('execution-session-restart-confirm')).toBeTruthy()
    // Replayed history is still on screen while confirming.
    expect(screen.getByText('你好')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '确认重开' }))
    await waitFor(() => expect(api.restartConversationSession).toHaveBeenCalledWith('c1', 2))
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('会话已重新开始'))
    await waitFor(() => expect(screen.getByTestId('execution-session-state').textContent).toBe('新会话'))
    expect(screen.queryByTestId('execution-session-blocked-session_unrecoverable')).toBeNull()
    expect(api.getConversationSession).toHaveBeenCalledTimes(2)
    // Restart never drops the transcript.
    expect(screen.getByText('你好')).toBeTruthy()
    expect(screen.getByText('在的')).toBeTruthy()
  })

  it('toasts a failed restart and leaves the old session and history in place', async () => {
    api.getConversationSession.mockResolvedValue(
      piSession({ provider: 'codex', generation: 5, state: 'confirmed', runtime_id: 'r1', model: 'gpt-5-codex' }),
    )
    api.restartConversationSession.mockRejectedValue(new ApiError('stale session', 409))
    render(<ConversationView conversation={codexConversation()} />)
    await waitFor(() => expect(screen.getByTestId('execution-session-state').textContent).toBe('可恢复'))
    fireEvent.click(screen.getByRole('button', { name: '重新开始会话' }))
    fireEvent.click(await screen.findByRole('button', { name: '确认重开' }))
    await waitFor(() => expect(api.restartConversationSession).toHaveBeenCalledWith('c1', 5))
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('stale session'))
    expect(screen.getByText('你好')).toBeTruthy()
    expect(screen.getByTestId('execution-session-state').textContent).toBe('可恢复')
  })

  it('disables manual restart while an active turn exists', async () => {
    api.getConversationSession.mockResolvedValue(
      piSession({ provider: 'codex', generation: 1, state: 'confirmed', runtime_id: 'r1' }),
    )
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask({ ...runningTurn('t2', 'c1'), provider: 'codex', target_runtime_id: 'r1' })
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    const button = await screen.findByRole('button', { name: '重新开始会话' })
    expect(button).toBeDisabled()
    expect(screen.getByTestId('execution-session-restart-busy').textContent).toContain('有活跃任务')
    fireEvent.click(button)
    expect(screen.queryByTestId('execution-session-restart-confirm')).toBeNull()
    expect(api.restartConversationSession).not.toHaveBeenCalled()
  })

  it('resets the pending restart confirmation when the conversation target changes', async () => {
    api.getConversationSession.mockImplementation((id: string) =>
      Promise.resolve(piSession({ provider: 'codex', generation: id === 'c1' ? 1 : 2 })),
    )
    const { rerender } = render(<ConversationView conversation={codexConversation('c1')} />)
    await waitFor(() => expect(screen.getByRole('button', { name: '重新开始会话' })).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: '重新开始会话' }))
    expect(screen.getByTestId('execution-session-restart-confirm')).toBeTruthy()

    rerender(<ConversationView conversation={codexConversation('c2')} />)
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledWith('c2'))
    await waitFor(() => expect(screen.queryByTestId('execution-session-restart-confirm')).toBeNull())
    expect(screen.getByRole('button', { name: '重新开始会话' })).toBeTruthy()
  })

  it('replays REST history on a reconnect snapshot even when the active turn id is unchanged', async () => {
    const activeTask: Task = { ...runningTurn('t3', 'c1'), provider: 'pi', runtime_id: 'r1' }
    realtimeStore.upsertTask(activeTask)
    realtimeStore.appendMessages('t3', [msg(1, 'user', '继续这一轮', 't3')])
    const secondReplay: ConversationMessagesResponse = {
      conversation_id: 'c1',
      tasks: [
        replay.tasks[0],
        {
          task_id: 't2',
          status: 'completed',
          provider: 'pi',
          cwd: '/repo',
          messages: [msg(1, 'user', '断线时结束的一轮', 't2'), msg(2, 'text', '补回的历史回复', 't2')],
        },
      ],
      truncated: false,
    }
    api.conversationMessages.mockReset()
    api.conversationMessages.mockResolvedValueOnce(replay).mockResolvedValue(secondReplay)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('你好')).toBeTruthy()
    expect(screen.getByText('继续这一轮')).toBeTruthy()
    expect(api.conversationMessages).toHaveBeenCalledTimes(1)

    act(() => {
      realtimeStore.applySnapshot({
        workspace_id: WID,
        tasks: [],
        active_turns: [activeTask],
        runtimes: [],
        agents: [],
      })
    })
    await waitFor(() => expect(api.conversationMessages).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('补回的历史回复')).toBeTruthy()
    // activeId never changed; the live turn and its store messages survive.
    expect(screen.getByText('继续这一轮')).toBeTruthy()
    expect(screen.getByTestId('conversation-active-status').textContent).toContain('运行中')
  })

  it('ignores an older replay response that arrives after a newer one', async () => {
    let resolveFirst!: (value: ConversationMessagesResponse) => void
    let resolveSecond!: (value: ConversationMessagesResponse) => void
    api.conversationMessages.mockReset()
    api.conversationMessages
      .mockImplementationOnce(() => new Promise((resolve) => { resolveFirst = resolve }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSecond = resolve }))
    render(<ConversationView conversation={conversation('c1')} />)
    await waitFor(() => expect(api.conversationMessages).toHaveBeenCalledTimes(1))
    act(() => {
      realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [] })
    })
    await waitFor(() => expect(api.conversationMessages).toHaveBeenCalledTimes(2))
    await act(async () => {
      resolveSecond({
        conversation_id: 'c1',
        tasks: [{ task_id: 't2', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '重连后', 't2'), msg(2, 'text', '最新回复', 't2')] }],
        truncated: false,
      })
    })
    expect(await screen.findByText('最新回复')).toBeTruthy()
    await act(async () => {
      resolveFirst({
        conversation_id: 'c1',
        tasks: [{ task_id: 't1', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '旧的请求', 't1'), msg(2, 'text', '过期结果', 't1')] }],
        truncated: false,
      })
    })
    expect(screen.queryByText('过期结果')).toBeNull()
    expect(screen.getByText('最新回复')).toBeTruthy()
  })

  it('shows each historical turn engine and defaults legacy rows to Pi', async () => {
    api.getConversationSession.mockRejectedValue(new ApiError('session not found', 404))
    realtimeStore.upsertAgent(codexAgent())
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        { task_id: 't1', status: 'completed', provider: 'pi', cwd: '/repo', messages: [msg(1, 'user', '第一轮', 't1'), msg(2, 'text', '老的 Pi 回复', 't1')] },
        { task_id: 't2', status: 'failed', provider: 'codex', cwd: '/repo', messages: [], prompt: '失败的 Codex 轮', error: 'boom' },
        { task_id: 't3', status: 'completed', cwd: '/repo', messages: [msg(1, 'user', '第三轮', 't3'), msg(2, 'text', '旧服务端回复', 't3')] },
      ],
      truncated: false,
    })
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('老的 Pi 回复')).toBeTruthy()
    await waitFor(() => expect(screen.getAllByTestId('conversation-turn-provider')).toHaveLength(3))
    const shown = screen.getAllByTestId('conversation-turn-provider').map((el) => [el.textContent, el.getAttribute('data-provider')])
    expect(shown).toEqual([['Pi', 'pi'], ['Codex', 'codex'], ['Pi', 'pi']])
    expect(screen.getByTestId('conversation-turn-note').textContent).toContain('这一轮执行失败')
    expect(screen.getByTestId('conversation-turn-error').textContent).toContain('boom')
  })

  it('keeps failure_reason and terminal error for a failed turn that has a transcript, without duplicating its error row', async () => {
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        {
          task_id: 't1',
          status: 'failed',
          provider: 'pi',
          cwd: '/repo',
          messages: [msg(1, 'user', '跑一下', 't1'), msg(2, 'error', 'quota exhausted', 't1')],
          failure_reason: 'provider_quota',
          error: 'quota exhausted',
        },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('跑一下')).toBeTruthy()

    const note = screen.getByTestId('conversation-turn-note')
    expect(note.textContent).toContain('这一轮执行失败')
    const reason = screen.getByTestId('conversation-turn-failure-reason')
    expect(reason.textContent).toBe('用量耗尽')
    expect(reason.getAttribute('data-reason')).toBe('provider_quota')
    expect(screen.getByTestId('conversation-turn-failure-hint').textContent).toContain('额度')
    expect(screen.queryByTestId('conversation-turn-error')).toBeNull()
    expect(screen.getAllByText('quota exhausted')).toHaveLength(1)
  })

  it('shows the terminal error as well when a failed turn with transcript has no matching error row', async () => {
    api.conversationMessages.mockResolvedValue({
      conversation_id: 'c1',
      tasks: [
        {
          task_id: 't1',
          status: 'failed',
          provider: 'pi',
          cwd: '/repo',
          messages: [msg(1, 'user', '跑一下', 't1'), msg(2, 'text', '已输出部分', 't1')],
          failure_reason: 'provider_quota',
          error: 'provider returned 429',
        },
      ],
      truncated: false,
    } satisfies ConversationMessagesResponse)
    render(<ConversationView conversation={conversation('c1')} />)
    expect(await screen.findByText('已输出部分')).toBeTruthy()
    expect(screen.getByTestId('conversation-turn-failure-reason').textContent).toBe('用量耗尽')
    expect(screen.getByTestId('conversation-turn-error').textContent).toContain('provider returned 429')
  })

  it('resolves image support from the Codex session model using its bare id', async () => {
    realtimeStore.upsertAgent(codexAgent())
    realtimeStore.upsertRuntime(codexRuntime('r1', ['text']))
    api.getConversationSession.mockResolvedValue(
      piSession({ provider: 'codex', runtime_id: 'r1', model: 'gpt-5-codex' }),
    )
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    pasteImage(screen.getByPlaceholderText('给 Agent 发消息'))
    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('file')
    expect(toast.warning).toHaveBeenCalledWith('当前模型不支持图片，图片将作为文件附带')
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/repo/shot.png')
  })

  it('treats an omitted session model as the runtime default instead of the Agent model', async () => {
    realtimeStore.upsertAgent(agent('a1', 'openai/gpt-4o'))
    realtimeStore.upsertRuntime(runtime('r1', [{ model: 'gpt-4o', provider: 'openai', input: ['text'] }]))
    // Go omitempty: model absent = inherit the runtime default, not the Agent's
    // (possibly changed) model.
    api.getConversationSession.mockResolvedValue(piSession({ runtime_id: 'r1' }))
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    pasteImage(screen.getByPlaceholderText('给 Agent 发消息'))
    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('image')
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/repo/shot.png', 5 << 20)
  })

  it('falls back to the Agent model only on a legacy server with no session or recorded provider', async () => {
    realtimeStore.upsertAgent({ ...agent('a1', 'openai/gpt-4o'), provider: 'pi' })
    realtimeStore.upsertRuntime(runtime('r1', [{ model: 'gpt-4o', provider: 'openai', input: ['text'] }]))
    api.getConversationSession.mockRejectedValue(new ApiError('session not found', 404))
    api.conversationMessages.mockResolvedValue({
      ...replay,
      tasks: replay.tasks.map((t) => ({ ...t, provider: undefined })),
    })
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    pasteImage(screen.getByPlaceholderText('给 Agent 发消息'))
    const chip = await screen.findByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('file')
    expect(toast.warning).toHaveBeenCalledWith('当前模型不支持图片，图片将作为文件附带')
  })

  it('refreshes the session and keeps draft and attachments on 409 session_unrecoverable', async () => {
    realtimeStore.upsertAgent(codexAgent())
    realtimeStore.upsertRuntime(codexRuntime('r1', ['image']))
    const first = piSession({
      provider: 'codex',
      generation: 3,
      state: 'confirmed',
      runtime_id: 'r1',
      model: 'gpt-5-codex',
    })
    const refreshed = piSession({
      provider: 'codex',
      generation: 3,
      state: 'confirmed',
      runtime_id: 'r1',
      model: 'gpt-5-codex',
      blocked_reason: 'session_unrecoverable',
    })
    api.getConversationSession.mockResolvedValueOnce(first).mockResolvedValueOnce(refreshed)
    api.sendMessage.mockRejectedValueOnce(new ApiError('session_unrecoverable', 409))
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.getByRole('button', { name: '重新开始会话' })).toBeTruthy())

    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    pasteImage(textbox)
    expect((await screen.findByTestId('composer-attachment')).getAttribute('data-kind')).toBe('image')
    fireEvent.change(textbox, { target: { value: '保留的草稿' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })

    await waitFor(() => expect(api.sendMessage).toHaveBeenCalledWith('c1', {
      prompt: '保留的草稿',
      context_files: [{ path: 'shot.png', content_base64: 'YWJj', kind: 'image' }],
    }))
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('会话历史不可恢复，请手动重开会话'))
    await waitFor(() => expect(api.getConversationSession).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.getByTestId('execution-session-blocked-session_unrecoverable')).toBeTruthy())
    expect(textbox.value).toBe('保留的草稿')
    expect(screen.getByTestId('composer-attachment').getAttribute('data-kind')).toBe('image')
  })

  it('re-checks image support after a delayed session query and degrades within plain-file limits', async () => {
    let resolveSession!: (session: ExecutionSession) => void
    api.getConversationSession.mockReturnValue(
      new Promise<ExecutionSession>((resolve) => {
        resolveSession = resolve
      }),
    )
    realtimeStore.upsertRuntime(
      runtime('r1', [
        { model: 'vision', provider: 'openai', input: ['text', 'image'] },
        { model: 'text-only', provider: 'openai', input: ['text'] },
      ]),
    )
    api.sendMessage.mockResolvedValue({})
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')

    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    pasteImage(textbox)
    expect((await screen.findByTestId('composer-attachment')).getAttribute('data-kind')).toBe('image')

    await act(async () => {
      resolveSession(piSession({ runtime_id: 'r1', model: 'openai/text-only' }))
    })
    await waitFor(() =>
      expect(screen.getByTestId('conversation-session-model').textContent).toContain('openai/text-only'),
    )
    fireEvent.change(textbox, { target: { value: '看看这张图' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })

    await waitFor(() =>
      expect(api.sendMessage).toHaveBeenCalledWith('c1', {
        prompt: '看看这张图',
        context_files: [{ path: 'shot.png', content_base64: 'YWJj' }],
      }),
    )
    expect(toast.warning).toHaveBeenCalledWith('当前模型不支持图片，图片将作为普通文件发送')
  })

  it('re-checks image support after an active turn override ends and blocks an oversized downgrade', async () => {
    realtimeStore.upsertRuntime(
      runtime('r1', [
        { model: 'vision', provider: 'openai', input: ['text', 'image'] },
        { model: 'text-only', provider: 'openai', input: ['text'] },
      ]),
    )
    api.getConversationSession.mockResolvedValue(
      piSession({ runtime_id: 'r1', model: 'openai/text-only' }),
    )
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({
      path: '/repo/shot.png',
      size: 2 << 20,
      contentBase64: 'YWJj',
    })
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    await waitFor(() =>
      expect(screen.getByTestId('conversation-session-model').textContent).toContain('openai/text-only'),
    )

    const active: Task = {
      ...runningTurn('t6', 'c1'),
      provider: 'pi',
      model: 'openai/vision',
      runtime_id: 'r1',
    }
    act(() => realtimeStore.upsertTask(active))
    await waitFor(() => expect(screen.getByTestId('conversation-active-status')).toBeTruthy())
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    pasteImage(textbox)
    expect((await screen.findByTestId('composer-attachment')).getAttribute('data-kind')).toBe('image')
    fireEvent.change(textbox, { target: { value: '发这张大图' } })

    act(() => realtimeStore.upsertTask({ ...active, status: 'completed' }))
    await waitFor(() => expect(screen.queryByTestId('conversation-active-status')).toBeNull())
    fireEvent.keyDown(textbox, { key: 'Enter' })

    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith(expect.stringContaining('1 MiB')))
    expect(toast.warning).toHaveBeenCalledWith(expect.stringContaining('移除'))
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox.value).toBe('发这张大图')
    expect(screen.getByTestId('composer-attachment').getAttribute('data-kind')).toBe('image')
  })

  it('steers a running turn with Enter and keeps the draft when the turn already ended', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    api.steerTask.mockRejectedValueOnce(new ApiError('task is not running', 409))
    fireEvent.change(textbox, { target: { value: '先别改这个文件' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(api.steerTask).toHaveBeenCalledWith('t2', '先别改这个文件'))
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('本轮已结束，请重新发送'))
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox.value).toBe('先别改这个文件')
  })

  it('does not steer while the active turn is still queued', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask({ ...runningTurn('t2', 'c1'), status: 'queued', prompt: '排队中' })
    await screen.findByText('排队中')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    fireEvent.change(textbox, { target: { value: '补充' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('本轮尚未开始运行，开始后再插话'))
    expect(api.steerTask).not.toHaveBeenCalled()
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox.value).toBe('补充')
  })

  it('keeps the draft and attachments when a steer cannot carry an attachment', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    bridge.pathForDroppedFile.mockReturnValue('/repo/shot.png')
    bridge.readFileBase64.mockResolvedValue({ path: '/repo/shot.png', size: 3, contentBase64: 'YWJj' })
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    pasteImage(textbox)
    expect((await screen.findByTestId('composer-attachment')).getAttribute('data-kind')).toBe('image')
    fireEvent.change(textbox, { target: { value: '先看这张图' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('插话暂不支持附件，请等本轮结束后再发送'))
    expect(api.steerTask).not.toHaveBeenCalled()
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox.value).toBe('先看这张图')
    expect(screen.getByTestId('composer-attachment')).toBeTruthy()
  })

  it('ignores a second stop click in flight and reports a cancel failure without dropping the turn', async () => {
    let rejectCancel!: (reason: unknown) => void
    api.cancelTask.mockReset().mockImplementationOnce(
      () => new Promise((_, reject) => { rejectCancel = reject }),
    )
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask(runningTurn('t2', 'c1'))
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    const stop = screen.getByRole('button', { name: '停止' })
    fireEvent.click(stop)
    fireEvent.click(stop)
    expect(api.cancelTask).toHaveBeenCalledTimes(1)
    await act(async () => rejectCancel(new ApiError('cannot cancel', 500)))
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('cannot cancel'))
    expect(screen.getByText('再来')).toBeTruthy()
    // The guard resets after a failure, so the user can try again.
    api.cancelTask.mockResolvedValueOnce(undefined)
    fireEvent.click(stop)
    await waitFor(() => expect(api.cancelTask).toHaveBeenCalledTimes(2))
  })

  it('refuses to steer or cancel again once cancellation is already requested', async () => {
    render(<ConversationView conversation={conversation('c1')} />)
    await screen.findByText('你好')
    realtimeStore.upsertTask({
      ...runningTurn('t2', 'c1'),
      cancel_requested_at: '2026-11-30T02:01:00Z',
    })
    realtimeStore.appendMessages('t2', [msg(1, 'user', '再来', 't2')])
    await screen.findByText('再来')
    expect(screen.getByTestId('conversation-active-status').textContent).toContain('取消中')
    fireEvent.click(screen.getByRole('button', { name: '停止' }))
    expect(api.cancelTask).not.toHaveBeenCalled()
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    fireEvent.change(textbox, { target: { value: '还在吗' } })
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith('本轮正在取消，等它结束再发送'))
    expect(api.steerTask).not.toHaveBeenCalled()
    expect(textbox.value).toBe('还在吗')
  })
})

describe('ConversationView Codex 技能目录与选择', () => {
  const skill: CommandInfo = {
    name: 'review',
    description: '审查代码',
    source: 'skill',
    path: '/home/u/.codex/skills/review/SKILL.md',
    scope: 'user',
    origin: 'codex',
  }
  const codexSkill = {
    name: 'review',
    path: skill.path,
    runtime_id: 'rt1',
  }
  const cwd = '/repo'
  const target = {
    provider: 'codex' as const,
    runtime_id: 'rt1',
    conversation_id: 'c1',
  }

  function codexConversation(): Conversation {
    return { ...conversation('c1'), provider: 'codex' }
  }

  function session(): ExecutionSession {
    return {
      provider: 'codex',
      agent_id: 'a1',
      generation: 1,
      state: 'confirmed',
      runtime_id: 'rt1',
      model: 'gpt-5-codex',
    }
  }

  function catalog(
    fetchedAt = '2026-12-18T10:00:00Z',
    commands: CommandInfo[] = [skill],
    directory = cwd,
    runtimeId = 'rt1',
  ) {
    return {
      provider: 'codex' as const,
      commands,
      fetchedAt,
      runtimeId,
      cwd: directory,
      piVersion: '',
    }
  }

  function key(): string {
    return commandCatalogKey(conversationUsageKey('c1'), 'codex', 'rt1', cwd)
  }

  function typeInto(textbox: HTMLElement, text: string): void {
    fireEvent.change(textbox, { target: { value: text } })
    ;(textbox as HTMLTextAreaElement).setSelectionRange(text.length, text.length)
    fireEvent.keyUp(textbox, { key: text.slice(-1) })
  }

  async function renderReady(): Promise<{ textbox: HTMLTextAreaElement; sendMock: ReturnType<typeof vi.fn> }> {
    realtimeStore.setCommandCatalog(key(), catalog())
    api.sendMessage.mockResolvedValue({})
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.getByTestId('execution-session-provider').textContent).toBe('Codex'))
    await waitFor(() =>
      expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', target),
    )
    return {
      textbox: screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement,
      sendMock: api.sendMessage,
    }
  }

  beforeEach(() => {
    Object.defineProperty(window.HTMLElement.prototype, 'scrollTo', { value: vi.fn(), configurable: true })
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID)
    realtimeStore.upsertProject(project())
    _resetCommandRequestsForTests()
    vi.clearAllMocks()
    api.listCommands.mockReset().mockResolvedValue(null)
    api.refreshCommands.mockReset().mockResolvedValue({ request_id: 'r', dispatched: 0 })
    api.conversationMessages.mockReset().mockResolvedValue(replay)
    window.nontica = bridge as unknown as typeof window.nontica
    bridge.pathForDroppedFile.mockReturnValue('')
    bridge.selectFiles.mockResolvedValue([])
    bridge.readClipboardImage.mockResolvedValue(null)
    bridge.readContextImage.mockResolvedValue(null)
    api.cancelTask.mockReset().mockResolvedValue(undefined)
    api.restartConversationSession.mockReset()
    api.steerTask.mockReset().mockResolvedValue(undefined)
    api.getConversationSession.mockReset().mockResolvedValue(session())
  })
  afterEach(() => {
    cleanup()
    realtimeStore.reset()
    _resetCommandRequestsForTests()
  })

  it.each(['rt1', ''])('waits for the owner before showing WS skills (binding %s)', async (binding) => {
    let resolveSession!: (value: ExecutionSession) => void
    api.getConversationSession.mockReturnValue(new Promise<ExecutionSession>((resolve) => {
      resolveSession = resolve
    }))
    const row = codexConversation()
    realtimeStore.upsertConversation(row)
    realtimeStore.upsertConversation({ ...row, id: 'c2' })
    const client = new RealtimeClient({ url: 'ws://test', store: realtimeStore })
    for (const [index, machine] of ['rt1', 'rt2'].entries()) {
      client.handleFrame({
        type: 'ui:commands',
        payload: {
          workspace_id: WID, agent_id: 'a1', project_id: 'p1', cwd,
          provider: 'codex', runtime_id: machine,
          commands: [{ ...skill, name: machine }],
          fetched_at: `2026-12-18T10:00:0${index}Z`,
        },
      }, WID)
    }
    expect(realtimeStore.getCommandCatalog(commandCatalogKey(conversationUsageKey('c1'), 'codex', '', cwd))?.runtimeId).toBe('rt2')
    render(<ConversationView conversation={row} />)
    await screen.findByText('你好')
    typeInto(screen.getByPlaceholderText('给 Agent 发消息'), '/')
    expect(screen.queryByTestId('command-item-rt2')).toBeNull()
    expect(api.refreshCommands).not.toHaveBeenCalled()
    await act(async () => resolveSession({ ...session(), runtime_id: binding || undefined }))
    expect(await screen.findByTestId(binding ? 'command-item-rt1' : 'command-item-rt2')).toBeInTheDocument()
    expect(screen.queryByTestId(binding ? 'command-item-rt2' : 'command-item-rt1')).toBeNull()
  })

  it('selects a raw Codex skill, sends it as metadata, and clears it after success', async () => {
    const { textbox, sendMock } = await renderReady()
    typeInto(textbox, '/')
    const row = await screen.findByTestId('command-item-review')
    expect(row.textContent).toContain('review')
    expect(row.textContent).not.toContain('/review')

    fireEvent.click(row)
    await waitFor(() => expect(textbox).toHaveValue(''))
    const chip = screen.getByTestId('selected-codex-skill')
    expect(chip).toHaveAttribute('data-skill-name', 'review')
    expect(chip).toHaveAttribute('data-skill-runtime', 'rt1')

    typeInto(textbox, '检查这段改动')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(sendMock).toHaveBeenCalledWith('c1', {
        prompt: '检查这段改动',
        codex_skill: codexSkill,
      }),
    )
    await waitFor(() => expect(screen.queryByTestId('selected-codex-skill')).toBeNull())
  })

  it('blocks a selected skill on a busy turn instead of steering it or degrading the input', async () => {
    const { textbox } = await renderReady()
    typeInto(textbox, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')

    act(() => {
      realtimeStore.upsertTask({
        ...runningTurn('t2', 'c1'),
        provider: 'codex',
        runtime_id: 'rt1',
      })
    })
    await waitFor(() =>
      expect(screen.getByTestId('codex-skill-blocked').textContent).toContain('空闲时发起新轮次'),
    )
    typeInto(textbox, '补充一点')
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() =>
      expect(toast.warning).toHaveBeenCalledWith(
        'Codex 技能仅支持空闲时发起新轮次，请等本轮结束后再发送',
      ),
    )
    expect(api.steerTask).not.toHaveBeenCalled()
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox).toHaveValue('补充一点')
    expect(screen.getByTestId('selected-codex-skill')).toBeInTheDocument()
  })

  it.each(['rt1', 'rt2'])('keeps an unbound skill when another client starts a turn on %s', async (machine) => {
    api.getConversationSession.mockResolvedValue({ ...session(), runtime_id: undefined })
    const unboundKey = commandCatalogKey(conversationUsageKey('c1'), 'codex', '', cwd)
    realtimeStore.setCommandCatalog(unboundKey, catalog())
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    const textbox = screen.getByPlaceholderText('给 Agent 发消息')
    typeInto(textbox, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')
    act(() => {
      realtimeStore.upsertTask({ ...runningTurn('t2', 'c1'), provider: 'codex', runtime_id: machine })
    })
    await screen.findByTestId('codex-skill-blocked')
    typeInto(textbox, '保留我的草稿')
    fireEvent.keyDown(textbox, { key: 'Enter' })
    expect(screen.getByTestId('selected-codex-skill')).toHaveAttribute('data-skill-runtime', 'rt1')
    expect(api.steerTask).not.toHaveBeenCalled()
    expect(api.sendMessage).not.toHaveBeenCalled()
    expect(textbox).toHaveValue('保留我的草稿')
  })

  it('invalidates the selection on a new catalog and never silently sends plain text', async () => {
    const { textbox, sendMock } = await renderReady()
    typeInto(textbox, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')

    act(() => {
      realtimeStore.setCommandCatalog(key(), catalog('2026-12-18T10:05:00Z', []))
    })
    await waitFor(() =>
      expect(screen.getByTestId('codex-skill-blocked').textContent).toContain('技能目录已变化'),
    )
    typeInto(textbox, '普通文本')
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() =>
      expect(toast.warning).toHaveBeenCalledWith('技能目录已变化，请取消选择或刷新后重试'),
    )
    expect(sendMock).not.toHaveBeenCalled()
    expect(textbox).toHaveValue('普通文本')

    fireEvent.click(screen.getByTestId('clear-codex-skill'))
    expect(screen.queryByTestId('selected-codex-skill')).toBeNull()
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(sendMock).toHaveBeenCalledWith('c1', { prompt: '普通文本' }))
  })

  it('passes the effective runtime/history target to manual refresh', async () => {
    const { textbox } = await renderReady()
    // A completed frame clears loading so the manual refresh button is usable.
    act(() => {
      realtimeStore.setCommandCatalog(key(), catalog('2026-12-18T10:01:00Z'))
    })
    typeInto(textbox, '/')
    await screen.findByTestId('command-menu-refresh')
    fireEvent.click(screen.getByTestId('command-menu-refresh'))
    await waitFor(() =>
      expect(api.refreshCommands).toHaveBeenLastCalledWith('a1', 'p1', target),
    )
  })

  it('revalidates a matching cached catalog and re-probes after reconnect', async () => {
    await renderReady()
    api.listCommands.mockClear()
    api.refreshCommands.mockClear()
    api.listCommands.mockResolvedValue({
      provider: 'codex',
      commands: [skill],
      fetched_at: '2026-12-18T10:05:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd,
    })

    act(() => {
      realtimeStore.applySnapshot({
        workspace_id: WID,
        tasks: [],
        runtimes: [],
        agents: [],
        projects: [project()],
      })
    })

    await waitFor(() => expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1', target))
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', target))
    await waitFor(() =>
      expect(realtimeStore.getCommandCatalog(key())?.fetchedAt).toBe('2026-12-18T10:05:00Z'),
    )
  })

  it('revalidates a cached catalog when the view mounts after a reconnect snapshot', async () => {
    realtimeStore.setCommandCatalog(key(), catalog())
    api.sendMessage.mockResolvedValue({})
    const first = render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', target))
    first.unmount()

    api.listCommands.mockClear()
    api.refreshCommands.mockClear()
    api.listCommands.mockResolvedValue({
      provider: 'codex',
      commands: [skill],
      fetched_at: '2026-12-18T10:06:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd,
    })
    act(() => {
      realtimeStore.applySnapshot({
        workspace_id: WID,
        tasks: [],
        runtimes: [],
        agents: [],
        projects: [project()],
      })
    })
    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(api.listCommands).toHaveBeenCalledWith('a1', 'p1', target))
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', target))
    await waitFor(() =>
      expect(realtimeStore.getCommandCatalog(key())?.fetchedAt).toBe('2026-12-18T10:06:00Z'),
    )
  })

  it('uses the current project root rather than a historical replay cwd for the catalog scope', async () => {
    const currentRoot = '/new-repo'
    realtimeStore.upsertProject(project(currentRoot))
    api.listCommands.mockResolvedValue({
      provider: 'codex',
      commands: [skill],
      fetched_at: '2026-12-18T10:00:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd: currentRoot,
    })
    api.sendMessage.mockResolvedValue({})

    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.getByTestId('execution-session-provider').textContent).toBe('Codex'))
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', target))

    const currentKey = commandCatalogKey(conversationUsageKey('c1'), 'codex', 'rt1', currentRoot)
    await waitFor(() => expect(realtimeStore.getCommandCatalog(currentKey)?.commands).toHaveLength(1))
    expect(realtimeStore.getCommandCatalog(key())).toBeNull()
  })

  it('keeps a selected skill bound to its runtime when a catalog reports another machine', async () => {
    api.getConversationSession.mockResolvedValue({
      provider: 'codex',
      agent_id: 'a1',
      generation: 1,
      state: 'confirmed',
    })
    const unboundKey = commandCatalogKey(conversationUsageKey('c1'), 'codex', '', cwd)
    realtimeStore.setCommandCatalog(unboundKey, catalog())
    api.sendMessage.mockResolvedValue({})

    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.getByTestId('execution-session-provider').textContent).toBe('Codex'))
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    typeInto(textbox, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    const chip = await screen.findByTestId('selected-codex-skill')
    expect(chip).toHaveAttribute('data-skill-runtime', 'rt1')

    act(() => {
      realtimeStore.setCommandCatalog(
        unboundKey,
        catalog('2026-12-18T10:05:00Z', [skill], cwd, 'rt2'),
      )
    })
    await waitFor(() =>
      expect(screen.getByTestId('codex-skill-blocked').textContent).toContain('技能目录已变化'),
    )
    expect(chip).toHaveAttribute('data-skill-runtime', 'rt1')

    typeInto(textbox, '不要换机')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(toast.warning).toHaveBeenCalledWith('技能目录已变化，请取消选择或刷新后重试'),
    )
    expect(api.sendMessage).not.toHaveBeenCalled()
  })

  it('switches command scope and clears selection when the project root changes while open', async () => {
    const oldRoot = '/old-repo'
    const newRoot = '/new-repo'
    const oldSkill: CommandInfo = {
      ...skill,
      name: 'old-skill',
      path: '/home/u/.codex/skills/old-skill/SKILL.md',
    }
    const newSkill: CommandInfo = {
      ...skill,
      name: 'new-skill',
      path: '/home/u/.codex/skills/new-skill/SKILL.md',
    }
    realtimeStore.upsertProject(project(oldRoot))
    const oldKey = commandCatalogKey(conversationUsageKey('c1'), 'codex', 'rt1', oldRoot)
    const newKey = commandCatalogKey(conversationUsageKey('c1'), 'codex', 'rt1', newRoot)
    realtimeStore.setCommandCatalog(oldKey, catalog('2026-12-18T10:00:00Z', [oldSkill], oldRoot))
    api.listCommands.mockResolvedValue({
      provider: 'codex',
      commands: [newSkill],
      fetched_at: '2026-12-18T10:05:00Z',
      runtime_id: 'rt1',
      pi_version: '',
      cwd: newRoot,
    })
    api.sendMessage.mockResolvedValue({})

    render(<ConversationView conversation={codexConversation()} />)
    await screen.findByText('你好')
    await waitFor(() => expect(screen.getByTestId('execution-session-provider').textContent).toBe('Codex'))
    const textbox = screen.getByPlaceholderText('给 Agent 发消息') as HTMLTextAreaElement
    typeInto(textbox, '/')
    fireEvent.click(await screen.findByTestId('command-item-old-skill'))
    await screen.findByTestId('selected-codex-skill')

    act(() => {
      realtimeStore.upsertProject(project(newRoot))
    })
    await waitFor(() => expect(screen.queryByTestId('selected-codex-skill')).toBeNull())
    await waitFor(() =>
      expect(realtimeStore.getCommandCatalog(newKey)?.commands.map((command) => command.name)).toEqual([
        'new-skill',
      ]),
    )
    expect(realtimeStore.getCommandCatalog(oldKey)?.commands.map((command) => command.name)).toEqual([
      'old-skill',
    ])

    typeInto(textbox, '/')
    expect(await screen.findByTestId('command-item-new-skill')).toBeInTheDocument()
    expect(screen.queryByTestId('command-item-old-skill')).toBeNull()
  })
})
