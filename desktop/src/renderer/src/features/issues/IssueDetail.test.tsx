// IssueDetail component tests (rewritten in 12-03-issue-as-thread): the
// comment timeline (member / agent / system rows in order), the dispatch
// receipt, the comment composer payload, the /note hint, transcript
// expansion + the subscribe-on-expand wiring, and status / auto-run / cancel.
// 12-04-issue-detail-chat-layout adds the chat-first layout describe:
// header transition buttons, meta chips + 详情 Disclosure and the
// stick-to-bottom timeline. 12-04-issue-composer-floating-mode-bar moves
// the composer toolbar into a floating mode bar (dock above the timeline
// bottom edge: Agent chip + FloatingMenu, 仅记录 toggle chip, two-state
// note hint, 回到底部 at the dock's right end; composer = ChatComposer only).

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider } from '@non/ui'
import { IssueDetail, runDuration, runsUsageTotal } from './IssueDetail'
import { formatBytes } from '../tasks/usage-summary'
import { commandCatalogKey, issueUsageKey, realtimeStore } from '../../store/realtime'
import { _resetCommandRequestsForTests } from '../composer/command-requests'
import { CODEX_PERMISSION_NOTICE } from '../agents/runtime-hints'
import type {
  Agent,
  Comment,
  ExecutionSession,
  Issue,
  IssueDetail as IssueDetailType,
  Message,
  Project,
  Runtime,
  Task,
} from '../../../../shared/protocol'
import { ApiError } from '../../api/client'

const { api, toastError, toastWarning, toastSuccess, subscribeSpy } = vi.hoisted(() => ({
  api: {
    getIssue: vi.fn(),
    getIssueSession: vi.fn(),
    restartIssueSession: vi.fn(),
    createComment: vi.fn(),
    updateIssue: vi.fn(),
    cancelTask: vi.fn(),
    // 斜杠命令（12-13）：首屏读缓存 + 发起探测。默认「从未探测过」。
    listCommands: vi.fn().mockResolvedValue(null),
    refreshCommands: vi.fn().mockResolvedValue({ request_id: 'r', dispatched: 0 }),
  },
  toastError: vi.fn(),
  toastWarning: vi.fn(),
  toastSuccess: vi.fn(),
  subscribeSpy: vi.fn(),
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

// Transcript expansion goes RunBlock → requestTaskSubscribe (ws.ts channel)
// → client.subscribe. Spy on the module function instead of the socket.
vi.mock('../../realtime/ws', () => ({
  requestTaskSubscribe: subscribeSpy,
  requestRealtimeRedial: vi.fn(),
  onTaskSubscribe: vi.fn(() => () => {}),
  onRealtimeRedial: vi.fn(() => () => {}),
  connectRealtime: vi.fn(),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: toastSuccess,
      info: (): void => {},
      warning: toastWarning,
    }),
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

const agent: Agent = {
  id: 'a1',
  workspace_id: WID,
  name: 'coder',
  provider: 'pi',
  max_concurrent_tasks: 1,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  created_at: '2026-11-28T10:00:00Z',
  updated_at: '2026-11-28T10:00:00Z',
}

function comment(partial: Partial<Comment> & { id: string }): Comment {
  return {
    issue_id: 'i1',
    author_type: 'member',
    type: 'comment',
    body: '第一轮意见',
    agent_id: null,
    source_task_id: null,
    trigger_task_id: null,
    dispatch: 'queued',
    parent_id: null,
    created_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

function issue(partial: Partial<Issue> = {}): Issue {
  return {
    id: 'i1',
    workspace_id: WID,
    project_id: 'p1',
    title: '修复登录崩溃',
    description: '步骤：…',
    status: 'in_progress',
    cwd: '/repo',
    default_agent_id: 'a1',
    created_at: '2026-11-28T10:00:00Z',
    updated_at: '2026-11-28T10:05:00Z',
    ...partial,
  }
}

function run(partial: Partial<Task> & { id: string }): Task {
  return {
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status: 'completed',
    priority: 0,
    prompt: 'first pass',
    cwd: '/repo',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-28T10:01:00Z',
    started_at: '2026-11-28T10:01:05Z',
    completed_at: '2026-11-28T10:02:05Z',
    issue_id: 'i1',
    trigger_comment_id: null,
    coalesced_comment_ids: [],
    ...partial,
  }
}

function runtime(partial: Partial<Runtime> & { id: string }): Runtime {
  return {
    daemon_id: 'd1',
    provider: 'codex',
    status: 'online',
    max_concurrent_tasks: 1,
    created_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

function session(partial: Partial<ExecutionSession> = {}): ExecutionSession {
  return {
    provider: 'pi',
    agent_id: 'a1',
    generation: 1,
    state: 'confirmed',
    ...partial,
  }
}

function project(partial: Partial<Project> = {}): Project {
  return {
    id: 'p1',
    workspace_id: WID,
    name: '主仓库',
    root_path: '/repo',
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T10:00:00Z',
    updated_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

function detailTree(issueRow: Issue) {
  return (
    <ToastProvider>
      <ConfirmProvider>
        <IssueDetail issue={issueRow} />
      </ConfirmProvider>
    </ToastProvider>
  )
}

function renderDetail(partial: Partial<Issue> = {}, projectPartial: Partial<Project> = {}) {
  realtimeStore.upsertAgent(agent)
  realtimeStore.upsertProject(project(projectPartial))
  return render(detailTree(issue(partial)))
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  toastError.mockReset()
  toastWarning.mockReset()
  toastSuccess.mockReset()
  api.getIssue.mockReset()
  api.getIssue.mockResolvedValue({
    ...issue(),
    comments: [
      comment({ id: 'c-member', created_at: '2026-11-28T10:00:00Z' }),
      comment({
        id: 'c-result',
        created_at: '2026-11-28T10:02:00Z',
        author_type: 'agent',
        type: 'run_result',
        body: '改完了',
        agent_id: 'a1',
        source_task_id: 'r1',
        parent_id: 'c-member',
      }),
      comment({
        id: 'c-error',
        created_at: '2026-11-28T10:03:00Z',
        author_type: 'system',
        type: 'run_error',
        body: 'provider 超时',
        source_task_id: 'r2',
        parent_id: 'c-member',
      }),
      comment({
        id: 'c-status',
        created_at: '2026-11-28T10:04:00Z',
        author_type: 'system',
        type: 'status_change',
        body: 'open → in_progress',
      }),
    ],
    runs: [
      run({ id: 'r1', trigger_comment_id: 'c-member' }),
      run({ id: 'r2', status: 'failed', failure_reason: 'agent_error', trigger_comment_id: 'c-member' }),
    ],
  })
  api.getIssueSession.mockReset()
  api.getIssueSession.mockResolvedValue(session())
  api.restartIssueSession.mockReset()
  api.restartIssueSession.mockResolvedValue(session({ generation: 2 }))
  api.createComment.mockReset()
  api.createComment.mockResolvedValue(comment({ id: 'c-new', dispatch: 'queued' }))
  api.updateIssue.mockReset()
  api.updateIssue.mockResolvedValue(issue({ status: 'done' }))
  api.cancelTask.mockReset()
  api.cancelTask.mockResolvedValue({})
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('IssueDetail', () => {
  it('falls back to the workspace agent name when the issue has no default agent or history', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-nino', name: 'Nino', system_key: 'nino' })
    api.getIssue.mockResolvedValue({ ...issue({ default_agent_id: null }), comments: [], runs: [] })
    renderDetail({ default_agent_id: null })
    await screen.findByTestId('issue-session-bar')
    // Meta row shows the resolved workspace agent.
    expect(screen.getAllByText('Nino').length).toBeGreaterThanOrEqual(1)
    // The agent chip inherits: label = 继承 issue · Nino.
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    expect(chip.textContent).toContain('继承 issue')
    expect(chip.textContent).toContain('Nino')
    // The menu's inherit item carries the（Nino）form.
    fireEvent.click(chip)
    expect(
      within(screen.getByRole('menu', { name: '选择 Agent' })).getByRole('menuitemradio', { name: /继承 issue（Nino）/ }),
    ).toBeTruthy()
  })

  it('shows 调度器选择 when no default agent, history, project default or Nino exists', async () => {
    api.getIssue.mockResolvedValue({ ...issue({ default_agent_id: null }), comments: [], runs: [] })
    renderDetail({ default_agent_id: null })
    await screen.findByTestId('issue-timeline-empty')
    await waitFor(() =>
      expect(screen.getByTestId('issue-timeline-empty').textContent).toContain('还没有发言'),
    )
    expect(screen.getAllByText('调度器选择').length).toBeGreaterThanOrEqual(1)
    expect(screen.queryByTestId('issue-session-bar')).toBeNull()
  })

  it('renders the timeline rows in order: member, agent run_result, system run_error, status_change', async () => {
    renderDetail()
    const member = await screen.findByTestId('comment-row-c-member')
    const agentRow = screen.getByTestId('comment-row-c-result')
    const errorRow = screen.getByTestId('comment-row-c-error')
    const statusRow = screen.getByTestId('comment-row-c-status')
    // Oldest → newest visual order.
    expect(member.compareDocumentPosition(agentRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(agentRow.compareDocumentPosition(errorRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(errorRow.compareDocumentPosition(statusRow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // Member bubble author is 我; agent bubble shows the agent name.
    expect(within(member).getByText('我')).toBeTruthy()
    expect(within(agentRow).getByText('coder')).toBeTruthy()
    // run_error renders the plain-text body in an error-styled row.
    expect(within(errorRow).getByText('provider 超时')).toBeTruthy()
    // status_change is the centered divider with the body text.
    expect(within(statusRow).getByText('open → in_progress')).toBeTruthy()
  })

  it('renders a run block under the member comment that triggered it', async () => {
    renderDetail()
    const member = await screen.findByTestId('comment-row-c-member')
    expect(within(member).getByTestId('run-block-r1')).toBeTruthy()
    expect(within(member).getByTestId('run-block-r2')).toBeTruthy()
  })

  it('shows the steer receipt only (no run block) for a steered member comment', async () => {
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [
        comment({ id: 'c-trigger', created_at: '2026-11-28T10:00:00Z' }),
        comment({ id: 'c-steer', created_at: '2026-11-28T10:01:00Z', dispatch: 'steered', body: '再紧凑一点' }),
      ],
      runs: [run({ id: 'r1', trigger_comment_id: 'c-trigger', status: 'running' })],
    })
    renderDetail()
    const steer = await screen.findByTestId('comment-row-c-steer')
    expect(within(steer).getByTestId('comment-dispatch-c-steer').textContent).toContain('已注入运行中的 run')
    expect(within(steer).queryByTestId('run-block-r1')).toBeNull()
    // The run itself lives under its own trigger comment.
    expect(within(screen.getByTestId('comment-row-c-trigger')).getByTestId('run-block-r1')).toBeTruthy()
  })

  it('the composer calls createComment with the typed body and the inherited agent', async () => {
    renderDetail()
    await screen.findByTestId('comment-row-c-member')
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '再来一轮' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => {
      expect(api.createComment).toHaveBeenCalledTimes(1)
    })
    expect(api.createComment).toHaveBeenCalledWith('i1', { body: '再来一轮', agent_id: 'a1' })
    // The optimistic row lands in the timeline via the store.
    await waitFor(() => {
      expect(screen.getByTestId('comment-row-c-new')).toBeTruthy()
    })
    // A follow-up ui:comment frame with the same id is an id-dedupe no-op.
    realtimeStore.upsertComment('i1', comment({ id: 'c-new', body: '再来一轮' }))
    expect(screen.getAllByTestId('comment-row-c-new')).toHaveLength(1)
  })

  it('does not send when the composer is empty', async () => {
    renderDetail()
    await screen.findByTestId('comment-row-c-member')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    expect(api.createComment).not.toHaveBeenCalled()
  })

  it('/note prefix shows the record-only hint and the body is sent as typed', async () => {
    renderDetail()
    await screen.findByTestId('comment-row-c-member')
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '/note 只记录不改代码' } })
    expect(screen.getByTestId('issue-note-hint').textContent).toContain('只记录不触发 run')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => {
      // As typed — the server strips the prefix; /note implies record-only so
      // no notify:false needs to be sent.
      expect(api.createComment).toHaveBeenCalledWith('i1', { body: '/note 只记录不改代码', agent_id: 'a1' })
    })
  })

  it('the 仅记录 toggle sets notify:false', async () => {
    renderDetail()
    await screen.findByTestId('comment-row-c-member')
    fireEvent.click(screen.getByTestId('issue-notify-only'))
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '记一下' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => {
      expect(api.createComment).toHaveBeenCalledWith('i1', {
        body: '记一下',
        agent_id: 'a1',
        notify: false,
      })
    })
  })

  it('expanding a run transcript subscribes to that task (wiring: RunBlock → ws channel → subscribe)', async () => {
    renderDetail()
    const member = await screen.findByTestId('comment-row-c-member')
    fireEvent.click(within(member).getByTestId('run-block-toggle-r1'))
    expect(subscribeSpy).toHaveBeenCalledWith('r1')
    // The transcript region mounted for r1.
    expect(screen.getByTestId('run-block-transcript-r1')).toBeTruthy()
  })

  it('expanding a run shows its transcript (messages from the store)', async () => {
    realtimeStore.appendMessages('r1', [
      {
        id: 'm1',
        task_id: 'r1',
        seq: 1,
        type: 'text',
        content: '第一轮输出',
        created_at: '2026-11-28T10:01:30Z',
      } satisfies Message,
    ])
    renderDetail()
    const member = await screen.findByTestId('comment-row-c-member')
    fireEvent.click(within(member).getByTestId('run-block-toggle-r1'))
    expect(screen.getByTestId('run-block-transcript-r1').textContent).toContain('第一轮输出')
  })

  it('cancel flows through confirm → cancelTask for an active run', async () => {
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member', created_at: '2026-11-28T10:00:00Z' })],
      runs: [run({ id: 'r-active', status: 'running', trigger_comment_id: 'c-member' })],
    })
    renderDetail()
    const sidebar = await screen.findByTestId('issue-runs-sidebar')
    // The sidebar row cancel (the timeline RunBlock has its own button too).
    fireEvent.click(within(sidebar).getByRole('button', { name: '取消 run r-active' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: '取消 run' }))
    await waitFor(() => {
      expect(api.cancelTask).toHaveBeenCalledWith('r-active')
    })
  })

  it('sidebar lists every run newest first with status and duration', async () => {
    renderDetail()
    const sidebar = await screen.findByTestId('issue-runs-sidebar')
    expect(within(sidebar).getByTestId('issue-run-r1')).toBeTruthy()
    expect(within(sidebar).getByTestId('issue-run-r2')).toBeTruthy()
    // r1 duration = 60s → "1m".
    expect(within(sidebar).getByTestId('issue-run-r1').textContent).toContain('1m')
    // Newest first: the r2 row (text "run r2") precedes the r1 row ("run r1").
    const text = sidebar.textContent ?? ''
    expect(text.indexOf('run r2')).toBeGreaterThan(-1)
    expect(text.indexOf('run r2')).toBeLessThan(text.indexOf('run r1'))
  })

  it('clicking a Runs sidebar row expands the matching RunBlock in the timeline (R2)', async () => {
    renderDetail()
    await screen.findByTestId('issue-runs-sidebar')
    // Collapsed: no transcript yet.
    expect(screen.queryByTestId('run-block-transcript-r1')).toBeNull()
    // The sidebar row is a button-like row (click = expand, R2 parity with
    // the timeline run link).
    const row = within(screen.getByTestId('issue-runs-sidebar')).getByTestId('issue-run-r1')
    expect(row.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(row)
    expect(screen.getByTestId('run-block-transcript-r1')).toBeTruthy()
    expect(subscribeSpy).toHaveBeenCalledWith('r1')
    expect(row.getAttribute('aria-expanded')).toBe('true')
    // Same row again collapses it (toggle semantics, AC3).
    fireEvent.click(row)
    expect(screen.queryByTestId('run-block-transcript-r1')).toBeNull()
  })

  it('clicking a Runs sidebar row cancel button cancels without expanding the run', async () => {
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member', created_at: '2026-11-28T10:00:00Z' })],
      runs: [run({ id: 'r-active', status: 'running', trigger_comment_id: 'c-member' })],
    })
    renderDetail()
    const sidebar = await screen.findByTestId('issue-runs-sidebar')
    fireEvent.click(within(sidebar).getByRole('button', { name: '取消 run r-active' }))
    // The confirm dialog opened, and the row did not toggle its RunBlock.
    await screen.findByRole('dialog')
    expect(screen.queryByTestId('run-block-transcript-r-active')).toBeNull()
    expect(within(sidebar).getByTestId('issue-run-r-active').getAttribute('aria-expanded')).toBe('false')
  })

  it('in_review shows 验收通过 / 打回; done shows 重新打开; in_progress shows 还回队列; open shows none', async () => {
    render(
      <ToastProvider>
        <ConfirmProvider>
          <IssueDetail issue={issue({ status: 'in_progress' })} />
        </ConfirmProvider>
      </ToastProvider>,
    )
    await screen.findByTestId('issue-detail')
    expect(screen.queryByRole('button', { name: '验收通过' })).toBeNull()
    expect(screen.queryByRole('button', { name: '打回' })).toBeNull()
    expect(screen.getByRole('button', { name: '还回队列' })).toBeTruthy()
    cleanup()
    render(
      <ToastProvider>
        <ConfirmProvider>
          <IssueDetail issue={issue({ status: 'in_review' })} />
        </ConfirmProvider>
      </ToastProvider>,
    )
    await screen.findByTestId('issue-detail')
    expect(screen.getByRole('button', { name: '验收通过' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '打回' })).toBeTruthy()
    cleanup()
    render(
      <ToastProvider>
        <ConfirmProvider>
          <IssueDetail issue={issue({ status: 'done' })} />
        </ConfirmProvider>
      </ToastProvider>,
    )
    await screen.findByTestId('issue-detail')
    expect(screen.getByRole('button', { name: '重新打开' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: '验收通过' })).toBeNull()
    cleanup()
    render(
      <ToastProvider>
        <ConfirmProvider>
          <IssueDetail issue={issue({ status: 'open' })} />
        </ConfirmProvider>
      </ToastProvider>,
    )
    await screen.findByTestId('issue-detail')
    expect(screen.queryByRole('button', { name: '验收通过' })).toBeNull()
    expect(screen.queryByRole('button', { name: '打回' })).toBeNull()
    expect(screen.queryByRole('button', { name: '重新打开' })).toBeNull()
  })

  it('验收通过 confirms then PATCHes status=done', async () => {
    renderDetail({ status: 'in_review' })
    await screen.findByTestId('issue-detail')
    fireEvent.click(screen.getByRole('button', { name: '验收通过' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: '验收通过' }))
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { status: 'done' })
    })
  })

  it('Escape still closes a confirm dialog opened while the agent menu is open (menu key handling never cuts off Radix)', async () => {
    renderDetail({ status: 'in_review' })
    await screen.findByTestId('issue-detail')
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    expect(screen.getByRole('menu')).toBeTruthy()
    // Keyboard path: Tab from the open menu reaches the header actions.
    fireEvent.click(screen.getByRole('button', { name: '打回' }))
    const dialog = await screen.findByRole('dialog')
    // Radix listens on document capture, the menu on document bubble: the
    // dialog wins and the menu must not have swallowed the key.
    fireEvent.keyDown(dialog, { key: 'Escape' })
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull()
    })
    expect(screen.queryByRole('menu')).toBeNull()
    expect(api.updateIssue).not.toHaveBeenCalled()
  })

  it('the header 自动推进 switch PATCHes {auto_run} and updates only via the store', async () => {
    renderDetail({ auto_run: false })
    await screen.findByTestId('issue-detail')
    const toggle = screen.getByRole('switch', { name: '自动推进' })
    expect(toggle.getAttribute('aria-checked')).toBe('false')
    fireEvent.click(toggle)
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { auto_run: true })
    })
    expect(toastError).not.toHaveBeenCalled()
  })

  it('an auto-run toggle failure surfaces the error message', async () => {
    api.updateIssue.mockRejectedValue(new Error('数据库忙'))
    renderDetail({ auto_run: true })
    await screen.findByTestId('issue-detail')
    fireEvent.click(screen.getByRole('switch', { name: '自动推进' }))
    await waitFor(() => {
      expect(toastError).toHaveBeenCalledWith('数据库忙')
    })
  })

  it('reloads when a task frame arrives (tasks revision bump)', async () => {
    renderDetail()
    await screen.findByTestId('comment-row-c-member')
    const before = api.getIssue.mock.calls.length
    realtimeStore.upsertTask(run({ id: 'r9', status: 'running' }))
    await waitFor(() => {
      expect(api.getIssue.mock.calls.length).toBeGreaterThan(before)
    })
  })

  it('keeps historical Pi runs and send target across a same-issue reload, dropping them on issue switch', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-proj', name: '项目默认', provider: 'codex' })
    const history = run({
      id: 'r-hist',
      agent_id: 'a1',
      provider: 'pi',
      trigger_comment_id: 'c-member',
    })
    const original: IssueDetailType = {
      ...issue({ default_agent_id: null }),
      comments: [comment({ id: 'c-member' })],
      runs: [history],
    }
    let resolveReload!: (detail: IssueDetailType) => void
    api.getIssue
      .mockReset()
      .mockResolvedValueOnce(original)
      .mockImplementationOnce(
        () =>
          new Promise<IssueDetailType>((resolve) => {
            resolveReload = resolve
          }),
      )
    api.getIssueSession.mockImplementation(async (_id: string, agentId: string) =>
      session({
        provider: agentId === 'a-proj' ? 'codex' : 'pi',
        agent_id: agentId,
        state: 'confirmed',
      }),
    )
    const view = renderDetail({ default_agent_id: null }, { default_agent_id: 'a-proj' })

    await screen.findByTestId('comment-row-c-member')
    expect(screen.getByTestId('issue-meta').textContent).toContain('coder')
    expect(within(screen.getByTestId('issue-session-bar')).getByTestId('execution-session-provider').textContent).toBe('Pi')

    const before = api.getIssue.mock.calls.length
    const projectDefaultSessions = api.getIssueSession.mock.calls.filter(
      ([, agentId]) => agentId === 'a-proj',
    ).length
    act(() => {
      realtimeStore.upsertTask(run({ id: 'r-other', status: 'running' }))
    })
    await waitFor(() => expect(api.getIssue.mock.calls.length).toBe(before + 1))

    // The same-issue reload is still in flight: keep history, its engine and
    // its send target instead of falling back to the project default.
    expect(screen.getByTestId('issue-meta').textContent).toContain('coder')
    expect(screen.getByTestId('issue-meta').textContent).not.toContain('项目默认')
    expect(screen.getByTestId('issue-run-r-hist')).toBeTruthy()
    expect(within(screen.getByTestId('issue-session-bar')).getByTestId('execution-session-provider').textContent).toBe('Pi')
    expect(screen.queryByTestId('execution-session-permission')).toBeNull()
    expect(
      api.getIssueSession.mock.calls.filter(([, agentId]) => agentId === 'a-proj'),
    ).toHaveLength(projectDefaultSessions)

    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '继续历史' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenCalledWith('i1', { body: '继续历史', agent_id: 'a1' }),
    )

    await act(async () => {
      resolveReload({ ...original, runs: [{ ...history, status: 'running' }] })
    })

    // A different issue must drop the previous issue's runs while its own
    // detail response is still pending.
    let resolveOther!: (detail: IssueDetailType) => void
    api.getIssue.mockImplementationOnce(
      () =>
        new Promise<IssueDetailType>((resolve) => {
          resolveOther = resolve
        }),
    )
    view.rerender(detailTree(issue({ id: 'i2', default_agent_id: null })))
    await waitFor(() => expect(api.getIssue).toHaveBeenLastCalledWith('i2'))
    expect(screen.queryByTestId('issue-run-r-hist')).toBeNull()
    expect(screen.getByTestId('issue-meta').textContent).not.toContain('coder')
    await act(async () => {
      resolveOther({ ...original, runs: [], comments: [] })
    })
  })

  it('defers inherited sends until first issue detail resolves while keeping manual pick and record-only', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-proj', name: '项目默认', provider: 'codex' })
    realtimeStore.upsertAgent({ ...agent, id: 'a2', name: 'reviewer', provider: 'pi' })
    let resolveDetail!: (detail: IssueDetailType) => void
    api.getIssue
      .mockReset()
      .mockImplementationOnce(
        () =>
          new Promise<IssueDetailType>((resolve) => {
            resolveDetail = resolve
          }),
      )
    api.getIssueSession.mockImplementation(async (_id: string, agentId: string) =>
      session({ provider: agentId === 'a-proj' ? 'codex' : 'pi', agent_id: agentId }),
    )
    renderDetail({ default_agent_id: null }, { default_agent_id: 'a-proj' })
    await waitFor(() => expect(api.getIssue).toHaveBeenCalledWith('i1'))

    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    fireEvent.change(textarea, { target: { value: '自动继承先别发' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    expect(api.createComment).not.toHaveBeenCalled()
    expect(toastWarning).toHaveBeenCalledWith(
      'Issue 历史尚未就绪，请稍候，或手动选择 Agent / 仅记录',
    )
    expect(textarea.value).toBe('自动继承先别发')

    // Record-only remains available while history is pending.
    fireEvent.click(screen.getByTestId('issue-notify-only'))
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenCalledWith('i1', {
        body: '自动继承先别发',
        notify: false,
      }),
    )
    await waitFor(() => expect(textarea.value).toBe(''))
    fireEvent.click(screen.getByTestId('issue-notify-only'))

    // An explicit pick also remains available while history is pending.
    fireEvent.change(textarea, { target: { value: '手选发送' } })
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(
      within(screen.getByRole('menu', { name: '选择 Agent' })).getByRole('menuitemradio', {
        name: /reviewer/,
      }),
    )
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenLastCalledWith('i1', {
        body: '手选发送',
        agent_id: 'a2',
      }),
    )
    await waitFor(() => expect(textarea.value).toBe(''))

    // Back to inherit; the resolved history pins the historical agent.
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(
      within(screen.getByRole('menu', { name: '选择 Agent' })).getByRole('menuitemradio', {
        name: /继承 issue/,
      }),
    )
    await act(async () => {
      resolveDetail({
        ...issue({ default_agent_id: null }),
        comments: [comment({ id: 'c-member' })],
        runs: [run({ id: 'r-hist', agent_id: 'a1', provider: 'pi', trigger_comment_id: 'c-member' })],
      })
    })
    await screen.findByTestId('comment-row-c-member')
    fireEvent.change(textarea, { target: { value: '历史就绪后发送' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenLastCalledWith('i1', {
        body: '历史就绪后发送',
        agent_id: 'a1',
      }),
    )
  })

  it('defers inherited sends after switching issues until the new issue detail resolves', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-proj', name: '项目默认', provider: 'codex' })
    const first: IssueDetailType = {
      ...issue({ id: 'i1', default_agent_id: null }),
      comments: [comment({ id: 'c-member' })],
      runs: [run({ id: 'r1', agent_id: 'a1', provider: 'pi', trigger_comment_id: 'c-member' })],
    }
    let resolveSecond!: (detail: IssueDetailType) => void
    api.getIssue
      .mockReset()
      .mockResolvedValueOnce(first)
      .mockImplementationOnce(
        () =>
          new Promise<IssueDetailType>((resolve) => {
            resolveSecond = resolve
          }),
      )
    const view = renderDetail({ default_agent_id: null }, { default_agent_id: 'a-proj' })
    await screen.findByTestId('comment-row-c-member')

    view.rerender(detailTree(issue({ id: 'i2', default_agent_id: null })))
    await waitFor(() => expect(api.getIssue).toHaveBeenLastCalledWith('i2'))
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    fireEvent.change(textarea, { target: { value: '切换后发送' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    expect(api.createComment).not.toHaveBeenCalled()
    expect(toastWarning).toHaveBeenCalledWith(
      'Issue 历史尚未就绪，请稍候，或手动选择 Agent / 仅记录',
    )

    await act(async () => {
      resolveSecond({ ...first, id: 'i2', comments: [], runs: [] })
    })
    await waitFor(() =>
      expect(screen.getByTestId('issue-timeline-empty').textContent).toContain('还没有发言'),
    )
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenCalledWith('i2', { body: '切换后发送' }),
    )
    expect(api.createComment.mock.calls[0]?.[1]).not.toHaveProperty('agent_id')
  })
})

describe('IssueDetail 首次发言 Agent 解析（评审 P1）', () => {
  it('shows the project default agent and Codex YOLO notice on a fresh issue while sending inherits', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-proj', name: '项目默认', provider: 'codex' })
    realtimeStore.upsertAgent({ ...agent, id: 'a-nino', name: 'Nino', provider: 'pi', system_key: 'nino' })
    api.getIssue.mockResolvedValue({ ...issue({ default_agent_id: null }), comments: [], runs: [] })
    api.getIssueSession.mockRejectedValue(new ApiError('session not found', 404))
    renderDetail({ default_agent_id: null })
    // Before the project default arrives, Nino is the fallback.
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a-nino'))

    // Delayed project data: the project default takes over from Nino and the
    // session strip must appear with its actual engine and YOLO permission.
    act(() => {
      realtimeStore.upsertProject(project({ default_agent_id: 'a-proj' }))
    })
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a-proj'))
    const bar = screen.getByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-provider').textContent).toBe('Codex'),
    )
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    expect(within(bar).getByTestId('execution-session-permission').textContent).toBe(
      CODEX_PERMISSION_NOTICE,
    )
    expect(within(bar).queryByTestId('execution-session-error')).toBeNull()
    // The header/chip show the project default instead of Nino.
    expect(screen.getByTestId('issue-meta').textContent).toContain('项目默认')
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    expect(chip.textContent).toContain('继承 issue')
    expect(chip.textContent).toContain('项目默认')
    expect(chip.textContent).not.toContain('Nino')

    // First comment keeps the original inheritance payload: no agent_id is
    // pinned for the project-default fallback.
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '首次发言' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(api.createComment).toHaveBeenCalledWith('i1', { body: '首次发言' }))
    expect(api.createComment.mock.calls[0]?.[1]).not.toHaveProperty('agent_id')
  })

  it('resolves Nino on a fresh issue without a project default, including when Nino arrives later', async () => {
    api.getIssue.mockResolvedValue({ ...issue({ default_agent_id: null }), comments: [], runs: [] })
    api.getIssueSession.mockRejectedValue(new ApiError('session not found', 404))
    renderDetail({ default_agent_id: null })
    await waitFor(() =>
      expect(screen.getByTestId('issue-timeline-empty').textContent).toContain('还没有发言'),
    )
    expect(screen.queryByTestId('issue-session-bar')).toBeNull()

    // Nino is lazily bootstrapped after the first frame; the strip must
    // appear and follow it once the agent row lands.
    act(() => {
      realtimeStore.upsertAgent({
        ...agent,
        id: 'a-nino',
        name: 'Nino',
        provider: 'codex',
        system_key: 'nino',
      })
    })
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a-nino'))
    const bar = screen.getByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-provider').textContent).toBe('Codex'),
    )
    expect(within(bar).getByTestId('execution-session-permission').textContent).toBe(
      CODEX_PERMISSION_NOTICE,
    )
    expect(screen.getByTestId('issue-meta').textContent).toContain('Nino')
    expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).toContain('Nino')

    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '找 Nino' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(api.createComment).toHaveBeenCalledWith('i1', { body: '找 Nino' }))
  })

  it('keeps historical agent ownership over the project default for display, session and send', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-proj', name: '项目默认', provider: 'codex' })
    realtimeStore.upsertAgent({ ...agent, id: 'a-nino', name: 'Nino', provider: 'codex', system_key: 'nino' })
    api.getIssue.mockResolvedValue({
      ...issue({ default_agent_id: null }),
      comments: [comment({ id: 'c-member' })],
      runs: [run({ id: 'r1', agent_id: 'a1', provider: 'pi', trigger_comment_id: 'c-member' })],
    })
    api.getIssueSession.mockImplementation(async (_id: string, agentId: string) =>
      session({ provider: agentId === 'a-proj' ? 'codex' : 'pi', agent_id: agentId, generation: 1 }),
    )
    renderDetail({ default_agent_id: null }, { default_agent_id: 'a-proj' })

    await screen.findByTestId('comment-row-c-member')
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a1'))
    const bar = screen.getByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-provider').textContent).toBe('Pi'),
    )
    expect(within(bar).queryByTestId('execution-session-permission')).toBeNull()
    expect(screen.getByTestId('issue-meta').textContent).toContain('coder')
    expect(screen.getByTestId('issue-meta').textContent).not.toContain('项目默认')
    expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).toContain('coder')

    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '接着历史' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenCalledWith('i1', { body: '接着历史', agent_id: 'a1' }),
    )
  })
})

describe('对话优先布局', () => {
  // AC1: transition buttons live in the header per status; open has none and
  // the composer area never carries them.
  it('header holds the status transition buttons per status, and the composer area has none (AC1)', async () => {
    const scenarios: { status: Issue['status']; present: string[]; absent: string[] }[] = [
      { status: 'in_progress', present: ['还回队列'], absent: ['验收通过', '打回', '重新打开'] },
      { status: 'in_review', present: ['验收通过', '打回'], absent: ['还回队列', '重新打开'] },
      { status: 'done', present: ['重新打开'], absent: ['验收通过', '打回', '还回队列'] },
      { status: 'open', present: [], absent: ['验收通过', '打回', '重新打开', '还回队列'] },
    ]
    for (const { status, present, absent } of scenarios) {
      cleanup()
      renderDetail({ status })
      await screen.findByTestId('issue-detail')
      const header = screen.getByTestId('issue-header')
      for (const label of present) {
        const button = within(header).getByRole('button', { name: label })
        expect(button).toBeTruthy()
        // Non-transitioning: the kit Button renders enabled with its label text.
        expect((button as HTMLButtonElement).disabled).toBe(false)
        expect(button.textContent).toContain(label)
      }
      for (const label of absent) {
        expect(within(header).queryByRole('button', { name: label })).toBeNull()
      }
      // R2.2: none of the transitions render inside the composer area
      // (the ChatComposer-only div below the dock).
      const composerArea = screen.getByTestId('issue-composer-dock').parentElement?.nextElementSibling
      if (composerArea === null || composerArea === undefined) throw new Error('composer area not found')
      const composerAreaEl = composerArea as HTMLElement
      for (const label of ['验收通过', '打回', '重新打开', '还回队列']) {
        expect(within(composerAreaEl).queryByRole('button', { name: label })).toBeNull()
      }
    }
  })

  // AC2: the meta chip line shows only values (agent · project · cwd); the
  //「详情」summary is its last child and the old <dl> labels are gone.
  it('meta chip line shows agent/project/cwd values only, 详情 is last, old dl labels are gone (AC2)', async () => {
    renderDetail({ default_agent_id: 'a1', status: 'in_progress' })
    realtimeStore.upsertAgent(agent)
    await screen.findByTestId('issue-run-r1')
    const meta = screen.getByTestId('issue-meta')
    const text = meta.textContent ?? ''
    expect(text).toContain('coder')
    expect(text).toContain('主仓库')
    expect(text).toContain('/repo')
    expect(text).toContain('·')
    // Chip line carries no old <dl> label words.
    expect(text).not.toContain('描述')
    expect(text).not.toContain('上下文')
    expect(text).not.toContain('项目')
    expect(text).not.toContain('cwd')
    expect(text).not.toContain('Agent')
    // 详情 summary is the last visible child of the chip line.
    expect(meta.lastElementChild?.tagName).toBe('DETAILS')
    expect(within(meta.lastElementChild as HTMLElement).getByText('详情')).toBeTruthy()
    // The whole header carries none of the old dl labels as text either.
    const headerText = screen.getByTestId('issue-header').textContent ?? ''
    expect(headerText).not.toContain('描述')
    expect(headerText).not.toContain('上下文')
    expect(headerText).not.toContain('cwd')
    expect(headerText).not.toContain('Agent')
  })

  // AC3: the description Disclosure is collapsed by default and expands via
  // a summary click (jsdom 29 implements details/summary toggling).
  it('描述 Disclosure starts collapsed, expands on summary click and shows the description (AC3)', async () => {
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    const details = screen.getByTestId('issue-meta').querySelector('details')
    if (details === null) throw new Error('details not found')
    expect(details.open).toBe(false)
    expect(details.textContent).toContain('步骤：…')
    fireEvent.click(within(details).getByText('详情'))
    expect(details.open).toBe(true)
    expect(details.textContent).toContain('步骤：…')
  })

  // AC3: an empty description renders「（无）」and context file rows show
  // path + formatBytes size.
  it('empty description shows （无） and context files show path + size after expanding (AC3)', async () => {
    const contextFile = { path: 'docs/spec.md', size: 2048 }
    renderDetail({ description: '  ', context_files: [contextFile] })
    await screen.findByTestId('issue-run-r1')
    const details = screen.getByTestId('issue-meta').querySelector('details')
    if (details === null) throw new Error('details not found')
    expect(details.open).toBe(false)
    fireEvent.click(within(details).getByText('详情'))
    expect(details.open).toBe(true)
    expect(details.textContent).toContain('（无）')
    expect(details.textContent).toContain('docs/spec.md')
    expect(details.textContent).toContain(formatBytes(contextFile.size))
  })

  // AC4 (new): the dock is a sibling of the timeline scroller inside the
  // relative wrapper; the mode bar (role=toolbar) sits inside the 限宽 wrapper
  // and carries the agent chip, the 仅记录 chip and no hint by default; the
  // textarea stays outside in the composer area below.
  it('floating dock: relative wrapper sibling, toolbar inside 限宽 wrapper with both chips, no default hint (AC2/AC3/AC4)', async () => {
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')

    const scroller = screen.getByTestId('issue-timeline')
    const wrapper = scroller.parentElement
    if (wrapper === null) throw new Error('timeline wrapper not found')
    expect(wrapper.className).toContain('relative')

    const dock = screen.getByTestId('issue-composer-dock')
    expect(dock.parentElement).toBe(wrapper)
    expect(dock.className).toContain('pointer-events-none')
    expect(dock.className).toContain('absolute')
    expect(dock.className).toContain('inset-x-0')
    expect(dock.className).toContain('bottom-3')
    expect(dock.className).toContain('justify-center')

    const toolbar = screen.getByTestId('issue-composer-toolbar')
    expect(within(dock).getByRole('toolbar', { name: '发送模式' })).toBe(toolbar)
    expect(toolbar.className).toContain('rounded-lg')
    expect(toolbar.className).toContain('border')
    expect(toolbar.className).toContain('bg-surface')
    expect(toolbar.className).toContain('shadow-lg')
    expect(toolbar.parentElement?.className).toContain('max-w-[calc(100%-7rem)]')
    expect(toolbar.parentElement?.className).toContain('pointer-events-auto')

    expect(within(toolbar).getByRole('combobox', { name: 'Agent' })).toBeTruthy()
    expect(within(toolbar).getByRole('button', { name: '仅记录', pressed: false })).toBeTruthy()
    // Default state: no hint at all and no key hints anywhere.
    expect(screen.queryByTestId('issue-note-hint')).toBeNull()
    expect(screen.queryByText('Enter 发送 · Shift+Enter 换行')).toBeNull()

    // The textarea is NOT inside the toolbar (composer sits below the dock).
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    expect(textarea.closest('[data-testid="issue-composer-toolbar"]')).toBeNull()
    expect(toolbar.querySelector('textarea')).toBeNull()
  })

  // AC4 (new): the agent chip opens the FloatingMenu upward; picking an
  // agent closes the menu and switches the chip to the active style; picking
  // 继承 restores the inherit label.
  it('agent chip opens the menu, picking an agent marks it active, picking 继承 restores the label (AC4)', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-nino', name: 'Nino', system_key: 'nino' })
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    const chip = screen.getByRole('combobox', { name: 'Agent' })
    expect(chip.getAttribute('aria-expanded')).toBe('false')
    expect(chip.className).not.toContain('bg-accent-soft')

    fireEvent.click(chip)
    const menu = screen.getByRole('menu', { name: '选择 Agent' })
    expect(chip.getAttribute('aria-expanded')).toBe('true')
    const items = within(menu).getAllByRole('menuitemradio')
    expect(items).toHaveLength(3) // 继承 + coder + Nino
    expect(items[0]?.getAttribute('aria-checked')).toBe('true')

    fireEvent.click(within(menu).getByRole('menuitemradio', { name: 'coder' }))
    expect(screen.queryByRole('menu')).toBeNull()
    const active = screen.getByRole('combobox', { name: 'Agent' })
    expect(active.textContent).toContain('coder')
    expect(active.getAttribute('aria-expanded')).toBe('false')
    expect(active.className).toContain('bg-accent-soft')

    fireEvent.click(active)
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitemradio', { name: /继承 issue/ }))
    expect(screen.queryByRole('menu')).toBeNull()
    expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).toContain('继承 issue · coder')
  })

  // AC5 (new): the 仅记录 chip is an aria-pressed toggle button; active adds
  // the accent-soft style; the notify:false payload test above keeps covering
  // the wire behaviour.
  it('仅记录 toggle chip flips aria-pressed and takes the accent-soft active style (AC5)', async () => {
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    const chip = screen.getByRole('button', { name: '仅记录', pressed: false })
    expect(chip.className).not.toContain('bg-accent-soft')
    fireEvent.click(chip)
    const active = screen.getByRole('button', { name: '仅记录', pressed: true })
    expect(active).toBe(chip)
    expect(active.className).toContain('bg-accent-soft')
    fireEvent.click(chip)
    const inactive = screen.getByRole('button', { name: '仅记录', pressed: false })
    expect(inactive).toBe(chip)
    expect(inactive.className).not.toContain('bg-accent-soft')
  })

  // AC6 (new): only two hint states — /note prefix and notify-only; the
  // default state renders neither a hint nor the old key hints (AC1).
  it('hint covers /note prefix and notify-only mode; default state has no hint and no key hints (AC1/AC6)', async () => {
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    // Default state: no hint testid, no key hints.
    expect(screen.queryByTestId('issue-note-hint')).toBeNull()
    expect(screen.queryByText('Enter 发送 · Shift+Enter 换行')).toBeNull()
    // /note prefix → record-only hint.
    fireEvent.change(textarea, { target: { value: '/note 只记录' } })
    expect(screen.getByTestId('issue-note-hint').textContent).toContain('只记录不触发 run')
    // Clear back to default: hint disappears entirely.
    fireEvent.change(textarea, { target: { value: '' } })
    expect(screen.queryByTestId('issue-note-hint')).toBeNull()
    // 仅记录 chip → notify-only hint.
    fireEvent.click(screen.getByTestId('issue-notify-only'))
    const hint = screen.getByTestId('issue-note-hint')
    expect(hint.textContent).toContain('仅记录模式')
    expect(hint.textContent).toContain('不触发 run')
  })

  // AC7: stick-to-bottom (same jsdom recipe as ConversationView.test —
  // stub the scroller metrics, drive scroll via fireEvent). Covers: new
  // comment sticks while at the bottom; scrolled-up pauses the follow and
  // shows 回到底部; clicking it scrolls to the bottom and restores the
  // follow; sending a comment re-sticks.
  // Since 12-15-fix-jump-to-bottom 回到底部 / submit write scrollTop DIRECTLY
  // instead of the hook's smooth `stick()`: the animation's mid-flight scroll
  // events flipped the hook's stuck flag back to false (button re-appeared)
  // while its target went stale under streaming, so one click did not reach
  // the bottom. scrollTop is therefore stubbed WRITABLE, as in a browser.
  it('timeline sticks to the bottom, pauses when scrolled up, and 回到底部 / sending restore it (AC7)', async () => {
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')

    const scroller = screen.getByTestId('issue-timeline')
    const scrollHeight = 1000
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, get: () => scrollHeight })
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, get: () => 200 })
    const scrollTo = vi.fn()
    Object.defineProperty(scroller, 'scrollTo', { configurable: true, value: scrollTo })
    let scrollTop = 800
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (v: number) => {
        scrollTop = v
      },
    })

    // At the bottom: a new comment arrival sticks (layout effect scrollTo).
    realtimeStore.upsertComment('i1', comment({ id: 'c-live', body: '新评论到达', created_at: '2026-11-28T10:05:00Z' }))
    await screen.findByText('新评论到达')
    expect(scrollTo).toHaveBeenCalledWith({ top: scrollHeight, behavior: 'smooth' })
    expect(screen.queryByRole('button', { name: '回到底部' })).toBeNull()

    // Scroll 300px up (< 1000 - 200 - 80): detached → button appears.
    scrollTop = 300
    fireEvent.scroll(scroller)
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()

    // New comment while detached: no stick, button stays.
    const callsBefore = scrollTo.mock.calls.length
    realtimeStore.upsertComment('i1', comment({ id: 'c-live-2', body: '上滚期间的评论', created_at: '2026-11-28T10:06:00Z' }))
    await screen.findByText('上滚期间的评论')
    expect(scrollTo.mock.calls.length).toBe(callsBefore)
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()

    // Click 回到底部: placed at the bottom synchronously (scrollTop ===
    // scrollHeight, clamped to the real max in a browser), button disappears.
    fireEvent.click(screen.getByRole('button', { name: '回到底部' }))
    expect(scroller.scrollTop).toBe(scrollHeight)
    expect(screen.queryByRole('button', { name: '回到底部' })).toBeNull()

    // The follow is restored, not just the button hidden: the next structural
    // change re-sticks through the hook's layout effect (private stuckRef true).
    const callsAfterClick = scrollTo.mock.calls.length
    realtimeStore.upsertComment('i1', comment({ id: 'c-live-3', body: '回底后的评论', created_at: '2026-11-28T10:06:30Z' }))
    await screen.findByText('回底后的评论')
    expect(scrollTo.mock.calls.length).toBeGreaterThan(callsAfterClick)

    // Sending a comment (from any scroll state) forces the follow again.
    scrollTop = 300
    fireEvent.scroll(scroller)
    expect(screen.getByRole('button', { name: '回到底部' })).toBeTruthy()
    const callsBeforeSend = scrollTo.mock.calls.length
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '贴底发言' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => {
      expect(api.createComment).toHaveBeenCalledWith('i1', { body: '贴底发言', agent_id: 'a1' })
    })
    // submit() calls jumpToBottom() before the request goes out.
    expect(scroller.scrollTop).toBe(scrollHeight)
    expect(scrollTo.mock.calls.length).toBeGreaterThan(callsBeforeSend)
    expect(screen.queryByRole('button', { name: '回到底部' })).toBeNull()
  })

  // AC8 (new): structural classes — scroller scrolls with pb-14 in a relative
  // wrapper; 回到底部 lives at the dock's right end and both it and the mode
  // bar carry the fade-up animation with the motion-reduce off switch; the
  // composer area below holds ONLY the ChatComposer (no toolbar row, no hint).
  it('timeline structure: pb-14 scroller, dock carries jump button + animation, composer only ChatComposer (AC7/AC8)', async () => {
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')

    const scroller = screen.getByTestId('issue-timeline')
    expect(scroller.className).toContain('overflow-y-auto')
    expect(scroller.className).toContain('min-h-0')
    expect(scroller.className).toContain('flex-1')
    expect(scroller.className).toContain('pb-14')
    const wrapper = scroller.parentElement
    if (wrapper === null) throw new Error('timeline wrapper not found')
    expect(wrapper.className).toContain('relative')

    // Render the button by scrolling away, then check it lives at the dock's
    // right end (right-3, no left-1/2) with the animation classes.
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, get: () => 1000 })
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, get: () => 200 })
    Object.defineProperty(scroller, 'scrollTop', { configurable: true, get: () => 300 })
    fireEvent.scroll(scroller)
    const button = screen.getByRole('button', { name: '回到底部' })
    expect(button.closest('[data-testid="issue-composer-dock"]')).not.toBeNull()
    expect(button.parentElement?.className).toContain('absolute')
    expect(button.parentElement?.className).toContain('right-3')
    expect(button.parentElement?.className).not.toContain('left-1/2')
    expect(button.className).toContain('animate-nontica-fade-up')
    expect(button.className).toContain('motion-reduce:animate-none')

    // The mode bar animates too.
    const toolbar = screen.getByTestId('issue-composer-toolbar')
    expect(toolbar.className).toContain('animate-nontica-fade-up')
    expect(toolbar.className).toContain('motion-reduce:animate-none')

    // Composer area (the dock wrapper's next sibling) holds only the
    // ChatComposer root, and that root has no hint row inside.
    const composerArea = wrapper.nextElementSibling
    if (composerArea === null) throw new Error('composer area not found')
    expect(composerArea.className).toContain('shrink-0')
    expect(composerArea.className).toContain('border-t')
    expect(composerArea.childElementCount).toBe(1)
    const chatRoot = composerArea.children[0] as HTMLElement
    expect(within(chatRoot).getByPlaceholderText('发言，agent 会接着推进')).toBeTruthy()
    expect(chatRoot.childElementCount).toBe(1)
  })
})

describe('runDuration / runsUsageTotal', () => {
  it('formats seconds, minutes and hours', () => {
    expect(runDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:00:45Z' })).toBe('45s')
    expect(runDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:03:07Z' })).toBe('3m7s')
    expect(runDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:01:00Z' })).toBe('1m')
    expect(runDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T11:02:00Z' })).toBe('1h2m')
    expect(runDuration({ started_at: null, completed_at: null })).toBe('')
  })

  it('sums tokens across runs that reported usage', () => {
    const withUsage = run({
      id: 'u',
      result: { usage: [{ model: 'm', input: 1000, output: 500 }] },
    })
    expect(runsUsageTotal([withUsage, run({ id: 'none' })])).toBe('1.5k tokens')
  })
})

// 12-13-context-usage-ring：issue 的 pi 会话按 (issue, agent) 区分，圆环跟着
// composer 当前选中的 agent 走（composerAgentId → issue 默认 agent → 首个 run）。
describe('IssueDetail 上下文圆环', () => {
  it('按当前 agent 显示百分比，切换 Agent chip 后切到另一个 agent 的样本', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a2', name: 'reviewer' })
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [],
      runs: [run({ id: 'r1' })],
      context_usage: [
        { agent_id: 'a1', tokens: 600, context_window: 1000, sampled_at: '2026-12-13T10:00:01Z' },
        { agent_id: 'a2', tokens: 300, context_window: 1000, sampled_at: '2026-12-13T10:00:01Z' },
      ],
    })
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    // 默认 agent a1 的样本：600 / 1000 = 60%。
    expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe('60')

    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(
      within(screen.getByRole('menu', { name: '选择 Agent' })).getByRole('menuitemradio', { name: 'reviewer' }),
    )
    // a2 的样本：300 / 1000 = 30%，圆环必须跟着选中 agent 切。
    await waitFor(() => expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe('30'))
  })

  it('「仅记录」评论不改变圆环值（没有 run，也就没有新采样）', async () => {
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [],
      runs: [run({ id: 'r1' })],
      context_usage: [{ agent_id: 'a1', tokens: 600, context_window: 1000, sampled_at: '2026-12-13T10:00:01Z' }],
    })
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe('60')

    fireEvent.click(screen.getByTestId('issue-notify-only'))
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进')
    fireEvent.change(textarea, { target: { value: '只留个记录' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(api.createComment).toHaveBeenCalled())

    // 仅记录不触发 run：没有新的采样，环必须停在 60%（而不是被清成占位或 0%）。
    expect(screen.getByTestId('context-ring').getAttribute('data-percent')).toBe('60')
  })

  it('该 agent 没有样本时圆环显示占位（data-percent 空串），不是 0%', async () => {
    api.getIssue.mockResolvedValue({ ...issue(), comments: [], runs: [run({ id: 'r1' })] })
    renderDetail({ default_agent_id: 'a1' })
    await screen.findByTestId('issue-run-r1')
    const ring = screen.getByTestId('context-ring')
    expect(ring.getAttribute('data-percent')).toBe('')
    expect(ring.textContent).toBe('–')
  })
})

// 12-13-composer-slash-commands：issue 页的 wiring。`/` 的第一项必须是内置
// `/note`（它有服务端语义：body 原样交给服务端、剥前缀、不触发 run），补全后
// `issue-note-hint` 才出现，第二次 Enter 才真的 createComment。
describe('IssueDetail 斜杠命令菜单（12-13）', () => {
  /** 受控 textarea 换值后光标在末尾；keyUp 让 hook 读到 selectionStart。 */
  function typeInto(textbox: HTMLElement, text: string): void {
    fireEvent.change(textbox, { target: { value: text } })
    ;(textbox as HTMLTextAreaElement).setSelectionRange(text.length, text.length)
    fireEvent.keyUp(textbox, { key: text.slice(-1) })
  }

  it('lists /note first, completes without sending, and sends only on the second Enter', async () => {
    renderDetail()
    await screen.findByTestId('comment-row-c-member')
    const textbox = screen.getByPlaceholderText('发言，agent 会接着推进')

    typeInto(textbox, '/')
    const listbox = await screen.findByRole('listbox', { name: '命令' })
    expect(listbox).toBeInTheDocument()
    // 第一项就是 /note（内置排在最前），来源标签按内置命令的 scopeLabel。
    const options = within(listbox).getAllByRole('option')
    expect(options[0]).toHaveAttribute('data-testid', 'command-item-note')
    expect(options[0]?.textContent).toContain('/note')
    expect(listbox).toHaveAttribute('aria-activedescendant', options[0]?.id)
    // 还没补全：hint 不出现。
    expect(screen.queryByTestId('issue-note-hint')).toBeNull()

    // Enter 只补全：不 createComment，文本变 `/note `，hint 出现。
    fireEvent.keyDown(textbox, { key: 'Enter' })
    expect(api.createComment).not.toHaveBeenCalled()
    await waitFor(() => expect(textbox).toHaveValue('/note '))
    expect(screen.getByTestId('issue-note-hint').textContent).toContain('只记录不触发 run')
    expect(screen.queryByRole('listbox')).toBeNull()

    // 第二次 Enter 才发送，body 以 /note 开头（server 剥前缀后不触发 run）。
    fireEvent.keyDown(textbox, { key: 'Enter' })
    await waitFor(() => expect(api.createComment).toHaveBeenCalled())
    expect(api.createComment.mock.calls[0]?.[1]).toMatchObject({ body: '/note' })
  })
})

describe('IssueDetail 会话状态与重开（5.5）', () => {
  function sessionBar(): HTMLElement {
    return screen.getByTestId('issue-session-bar')
  }

  function pickAgent(name: RegExp): void {
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(
      within(screen.getByRole('menu', { name: '选择 Agent' })).getByRole('menuitemradio', {
        name,
      }),
    )
  }

  it('drives the session by nextAgentId (earliest run fallback / composer pick) and shows engine-specific status', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a2', name: 'codexer', provider: 'codex' })
    api.getIssue.mockResolvedValue({
      ...issue({ default_agent_id: null }),
      comments: [comment({ id: 'c-member' })],
      runs: [run({ id: 'r1', provider: 'pi', trigger_comment_id: 'c-member' })],
    })
    api.getIssueSession.mockImplementation(async (_id: string, agentId: string) =>
      agentId === 'a2'
        ? session({ provider: 'codex', agent_id: 'a2', generation: 4, state: 'confirmed' })
        : session({ provider: 'pi', agent_id: 'a1', generation: 1 }),
    )
    renderDetail({ default_agent_id: null })
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a1'))
    await waitFor(() =>
      expect(within(sessionBar()).getByTestId('execution-session-provider').textContent).toBe('Pi'),
    )
    expect(within(sessionBar()).queryByTestId('execution-session-permission')).toBeNull()
    expect(within(sessionBar()).queryByRole('button', { name: '重新开始会话' })).toBeNull()

    pickAgent(/codexer/)
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a2'))
    await waitFor(() =>
      expect(within(sessionBar()).getByTestId('execution-session-provider').textContent).toBe('Codex'),
    )
    expect(within(sessionBar()).getByTestId('execution-session-state').textContent).toBe('可恢复')
    expect(within(sessionBar()).getByTestId('execution-session-permission').textContent).toBe(
      CODEX_PERMISSION_NOTICE,
    )
    expect(within(sessionBar()).getByRole('button', { name: '重新开始会话' })).toBeTruthy()
  })

  it('treats 404 as an absent session, keeps the historical engine, and refreshes when related changes', async () => {
    realtimeStore.upsertRuntime(runtime({ id: 'rt1', device_name: 'Mac-Studio' }))
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member' })],
      runs: [
        run({
          id: 'r-queued',
          provider: 'codex',
          status: 'queued',
          target_runtime_id: 'rt1',
          trigger_comment_id: 'c-member',
        }),
      ],
    })
    api.getIssueSession.mockRejectedValue(new ApiError('session not found', 404))
    const view = renderDetail({ default_agent_id: 'a1' })
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a1'))
    await waitFor(() =>
      expect(within(sessionBar()).getByTestId('execution-session-runtime').textContent).toBe(
        '等待指定执行机：Mac-Studio',
      ),
    )
    expect(within(sessionBar()).getByTestId('execution-session-provider').textContent).toBe('Codex')
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    expect(screen.queryByTestId('execution-session-error')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新开始会话' })).toBeNull()

    const before = api.getIssueSession.mock.calls.length
    view.rerender(detailTree(issue({ default_agent_id: 'a1', title: '更新后的标题' })))
    await waitFor(() => expect(api.getIssueSession.mock.calls.length).toBeGreaterThan(before))
    await waitFor(() => expect(screen.queryByTestId('execution-session-loading')).toBeNull())
    expect(screen.queryByTestId('execution-session-error')).toBeNull()
  })

  it('labels queued original / designated machines and execution machines, blocking manual restart while active', async () => {
    realtimeStore.upsertRuntime(runtime({ id: 'rt-orig', device_name: 'Mac-Book' }))
    realtimeStore.upsertRuntime(runtime({ id: 'rt-exec', device_name: 'Mac-Studio' }))
    const comments = [
      comment({ id: 'c-member' }),
      comment({
        id: 'c-result',
        created_at: '2026-11-28T10:02:00Z',
        author_type: 'agent',
        type: 'run_result',
        body: '改完了',
        agent_id: 'a1',
        source_task_id: 'r-done',
      }),
    ]
    const completedRun = run({
      id: 'r-done',
      provider: 'codex',
      runtime_id: 'rt-exec',
      trigger_comment_id: 'c-member',
    })
    const queuedRun = run({
      id: 'r-queued',
      provider: 'codex',
      status: 'queued',
      target_runtime_id: 'rt-orig',
      trigger_comment_id: 'c-member',
    })
    api.getIssue.mockResolvedValue({ ...issue(), comments, runs: [completedRun, queuedRun] })
    api.getIssueSession.mockResolvedValue(
      session({ provider: 'codex', agent_id: 'a1', generation: 5, state: 'confirmed', runtime_id: 'rt-orig' }),
    )
    renderDetail({ default_agent_id: 'a1' })
    const bar = await screen.findByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-runtime').textContent).toBe('等待原机：Mac-Book'),
    )
    expect(within(bar).getByTestId('execution-session-provider').textContent).toBe('Codex')
    expect(within(bar).getByTestId('execution-session-permission').textContent).toBe(
      CODEX_PERMISSION_NOTICE,
    )
    expect(
      (within(bar).getByRole('button', { name: '重新开始会话' }) as HTMLButtonElement).disabled,
    ).toBe(true)
    expect(within(bar).getByTestId('execution-session-restart-busy').textContent).toBe(
      '有活跃任务，结束后可重开',
    )

    const sidebar = await screen.findByTestId('issue-runs-sidebar')
    expect(within(sidebar).getByTestId('run-row-engine-r-done').textContent).toBe('Codex')
    expect(within(sidebar).getByTestId('run-row-machine-r-done').textContent).toBe('执行机：Mac-Studio')
    expect(within(sidebar).getByTestId('run-row-engine-r-queued').textContent).toBe('Codex')
    expect(within(sidebar).getByTestId('run-row-machine-r-queued').textContent).toBe(
      '等待指定执行机：Mac-Book',
    )
    expect(screen.getByTestId('run-block-engine-r-queued').textContent).toBe('Codex')
    expect(screen.getByTestId('run-block-machine-r-queued').textContent).toBe(
      '等待指定执行机：Mac-Book',
    )
    expect(screen.getByTestId('run-block-machine-r-done').textContent).toBe('执行机：Mac-Studio')

    // The active task settles: activity refreshes and manual restart unlocks.
    const before = api.getIssueSession.mock.calls.length
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments,
      runs: [
        completedRun,
        run({
          id: 'r-queued',
          provider: 'codex',
          status: 'completed',
          runtime_id: 'rt-orig',
          trigger_comment_id: 'c-member',
        }),
      ],
    })
    realtimeStore.upsertTask(
      run({
        id: 'r-queued',
        provider: 'codex',
        status: 'completed',
        runtime_id: 'rt-orig',
        trigger_comment_id: 'c-member',
      }),
    )
    await waitFor(() =>
      expect(
        (within(sessionBar()).getByRole('button', { name: '重新开始会话' }) as HTMLButtonElement)
          .disabled,
      ).toBe(false),
    )
    await waitFor(() => expect(api.getIssueSession.mock.calls.length).toBeGreaterThan(before))
    expect(within(sessionBar()).getByTestId('execution-session-runtime').textContent).toBe(
      '原机：Mac-Book',
    )
  })

  it('restarts with the current session generation, refreshes on success, and surfaces conflicts', async () => {
    realtimeStore.upsertRuntime(runtime({ id: 'rt1', device_name: 'Mac-Studio' }))
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member' })],
      runs: [run({ id: 'r1', provider: 'codex', runtime_id: 'rt1', trigger_comment_id: 'c-member' })],
    })
    api.getIssueSession.mockResolvedValue(
      session({ provider: 'codex', agent_id: 'a1', generation: 2, state: 'confirmed', runtime_id: 'rt1' }),
    )
    api.restartIssueSession.mockResolvedValueOnce(
      session({ provider: 'codex', agent_id: 'a1', generation: 3, state: 'fresh', runtime_id: 'rt1' }),
    )
    renderDetail({ default_agent_id: 'a1' })
    const bar = await screen.findByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-state').textContent).toBe('可恢复'),
    )

    fireEvent.click(within(bar).getByRole('button', { name: '重新开始会话' }))
    expect(within(bar).getByText('新会话不会继承当前上下文，旧消息仍可查看。')).toBeTruthy()
    api.getIssueSession.mockResolvedValue(
      session({ provider: 'codex', agent_id: 'a1', generation: 3, state: 'fresh', runtime_id: 'rt1' }),
    )
    fireEvent.click(within(bar).getByRole('button', { name: '确认重开' }))
    await waitFor(() => expect(api.restartIssueSession).toHaveBeenCalledWith('i1', 'a1', 2))
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('已重新开始会话'))
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-state').textContent).toBe('新会话'),
    )

    api.restartIssueSession.mockRejectedValueOnce(new ApiError('session busy', 409))
    fireEvent.click(within(bar).getByRole('button', { name: '重新开始会话' }))
    fireEvent.click(within(bar).getByRole('button', { name: '确认重开' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('session busy'))
    expect(api.restartIssueSession).toHaveBeenNthCalledWith(2, 'i1', 'a1', 3)
  })

  it('clears an unconfirmed restart when the session target changes with the Agent chip', async () => {
    realtimeStore.upsertRuntime(runtime({ id: 'rt1', device_name: 'Mac-Studio' }))
    realtimeStore.upsertAgent({ ...agent, id: 'a2', name: 'codexer', provider: 'codex' })
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member' })],
      runs: [run({ id: 'r1', provider: 'codex', runtime_id: 'rt1', trigger_comment_id: 'c-member' })],
    })
    api.getIssueSession.mockImplementation(async (_id: string, agentId: string) =>
      session({ provider: 'codex', agent_id: agentId, generation: 2, state: 'confirmed', runtime_id: 'rt1' }),
    )
    renderDetail({ default_agent_id: 'a1' })
    const bar = await screen.findByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByRole('button', { name: '重新开始会话' })).toBeTruthy(),
    )
    fireEvent.click(within(bar).getByRole('button', { name: '重新开始会话' }))
    expect(within(bar).getByRole('button', { name: '确认重开' })).toBeTruthy()

    pickAgent(/codexer/)
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalledWith('i1', 'a2'))
    await waitFor(() =>
      expect(within(sessionBar()).getByRole('button', { name: '重新开始会话' })).toBeTruthy(),
    )
    expect(within(sessionBar()).queryByRole('button', { name: '确认重开' })).toBeNull()

    pickAgent(/继承 issue/)
    await waitFor(() =>
      expect(within(sessionBar()).getByRole('button', { name: '重新开始会话' })).toBeTruthy(),
    )
    expect(within(sessionBar()).queryByRole('button', { name: '确认重开' })).toBeNull()
  })

  it('warns to restart manually, refreshes to lost, and keeps the draft on 409 session_unrecoverable', async () => {
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member' })],
      runs: [run({ id: 'r1', provider: 'codex', trigger_comment_id: 'c-member' })],
    })
    api.getIssueSession
      .mockResolvedValueOnce(session({ provider: 'codex', state: 'confirmed' }))
      .mockResolvedValue(
        session({
          provider: 'codex',
          state: 'lost',
          blocked_reason: 'session_unrecoverable',
        }),
      )
    api.createComment.mockRejectedValueOnce(new ApiError('session_unrecoverable', 409))
    renderDetail({ default_agent_id: 'a1' })

    const bar = await screen.findByTestId('issue-session-bar')
    await waitFor(() =>
      expect(within(bar).getByTestId('execution-session-state').textContent).toBe('可恢复'),
    )
    const before = api.getIssueSession.mock.calls.length
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    fireEvent.change(textarea, { target: { value: '保留的草稿' } })
    fireEvent.click(screen.getByRole('button', { name: '发送' }))

    await waitFor(() =>
      expect(toastWarning).toHaveBeenCalledWith('会话历史不可恢复，请手动重开会话'),
    )
    expect(toastError).not.toHaveBeenCalledWith('session_unrecoverable')
    await waitFor(() => expect(api.getIssueSession.mock.calls.length).toBeGreaterThan(before))
    await waitFor(() =>
      expect(within(sessionBar()).getByTestId('execution-session-state').textContent).toBe(
        '历史不可恢复',
      ),
    )
    expect(textarea.value).toBe('保留的草稿')
  })
})

describe('IssueDetail Codex 技能目录与选择', () => {
  const skill = {
    name: 'review',
    description: '审查代码',
    source: 'skill' as const,
    path: '/home/u/.codex/skills/review/SKILL.md',
    scope: 'user' as const,
    origin: 'codex' as const,
  }
  const codexSkill = {
    name: 'review',
    path: skill.path,
    runtime_id: 'rt1',
  }
  const target = {
    provider: 'codex' as const,
    runtime_id: 'rt1',
    issue_id: 'i1',
  }

  function key(cwd = '/repo', runtimeId = 'rt1'): string {
    return commandCatalogKey(issueUsageKey('i1', 'a1'), 'codex', runtimeId, cwd)
  }

  function catalog(
    fetchedAt = '2026-12-18T10:00:00Z',
    commands = [skill],
    cwd = '/repo',
  ) {
    return {
      provider: 'codex' as const,
      commands,
      fetchedAt,
      runtimeId: 'rt1',
      cwd,
      piVersion: '',
    }
  }

  async function renderReady(cwd = '/repo') {
    api.getIssueSession.mockResolvedValue(
      session({ provider: 'codex', runtime_id: 'rt1', model: 'gpt-5-codex' }),
    )
    realtimeStore.setCommandCatalog(key(cwd), catalog('2026-12-18T10:00:00Z', [skill], cwd))
    renderDetail(cwd === '/repo' ? {} : { cwd })
    await waitFor(() =>
      expect(within(screen.getByTestId('issue-session-bar')).getByTestId('execution-session-provider').textContent)
        .toBe('Codex'),
    )
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    return { textarea }
  }

  beforeEach(() => {
    _resetCommandRequestsForTests()
    api.listCommands.mockReset().mockResolvedValue(null)
    api.refreshCommands.mockReset().mockResolvedValue({ request_id: 'r', dispatched: 0 })
  })

  afterEach(() => {
    _resetCommandRequestsForTests()
  })

  function typeInto(textarea: HTMLTextAreaElement, text: string): void {
    fireEvent.change(textarea, { target: { value: text } })
    textarea.setSelectionRange(text.length, text.length)
    fireEvent.keyUp(textarea, { key: text.slice(-1) })
  }

  it('selects a skill on an idle new turn and attaches it to createComment', async () => {
    const { textarea } = await renderReady()
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', target))
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await waitFor(() => expect(textarea).toHaveValue(''))
    expect(screen.getByTestId('selected-codex-skill')).toHaveAttribute('data-skill-name', 'review')

    typeInto(textarea, '检查这条 issue')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenCalledWith('i1', {
        body: '检查这条 issue',
        agent_id: 'a1',
        codex_skill: codexSkill,
      }),
    )
    await waitFor(() => expect(screen.queryByTestId('selected-codex-skill')).toBeNull())
  })

  it('withholds the unbound catalog until the Issue session resolves', async () => {
    let resolveSession!: (value: ExecutionSession) => void
    api.getIssueSession.mockReturnValue(new Promise<ExecutionSession>((resolve) => {
      resolveSession = resolve
    }))
    const old = run({ id: 'old', agent_id: 'a1', provider: 'codex' })
    api.getIssue.mockResolvedValue({ ...issue(), comments: [], runs: [old] })
    realtimeStore.setCommandCatalog(key('/repo', ''), { ...catalog(), runtimeId: 'rt2' })
    realtimeStore.setCommandCatalog(key(), catalog())
    renderDetail()
    await waitFor(() => expect(api.getIssueSession).toHaveBeenCalled())
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    typeInto(textarea, '/')
    expect(screen.queryByTestId('command-item-review')).toBeNull()
    expect(api.refreshCommands).not.toHaveBeenCalled()
    await act(async () => resolveSession(session({ provider: 'codex', runtime_id: 'rt1' })))
    fireEvent.click(await screen.findByTestId('command-item-review'))
    expect(screen.getByTestId('selected-codex-skill')).toHaveAttribute('data-skill-runtime', 'rt1')
  })

  it('respects an empty binding after restart instead of targeting the previous generation', async () => {
    const previous = run({ id: 'old', agent_id: 'a1', provider: 'codex', runtime_id: 'rt1', session_generation: 1 })
    api.getIssue.mockResolvedValue({ ...issue(), comments: [], runs: [previous] })
    api.getIssueSession.mockResolvedValue(session({ provider: 'codex', generation: 2, state: 'fresh' }))
    realtimeStore.upsertRuntime(runtime({ id: 'rt2' }))
    renderDetail()
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('a1', 'p1', {
      provider: 'codex', issue_id: 'i1',
    }))
    act(() => {
      realtimeStore.setCommandCatalog(key('/repo', ''), { ...catalog(), runtimeId: 'rt2' })
    })
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    typeInto(textarea, '/')
    const refresh = await screen.findByTestId('command-menu-refresh')
    expect(refresh).toBeEnabled()
    const before = api.refreshCommands.mock.calls.length
    fireEvent.click(refresh)
    expect(api.refreshCommands).toHaveBeenCalledTimes(before + 1)
    expect(api.refreshCommands).toHaveBeenLastCalledWith('a1', 'p1', { provider: 'codex', issue_id: 'i1' })
  })

  it('pins a first skill comment to the Agent resolved from the project', async () => {
    api.getIssue.mockResolvedValue({ ...issue({ default_agent_id: null }), comments: [], runs: [] })
    api.getIssueSession.mockRejectedValue(new ApiError('session not found', 404))
    realtimeStore.upsertAgent({ ...agent, id: 'project-agent', provider: 'codex', runtime_id: 'rt1' })
    const projectKey = commandCatalogKey(issueUsageKey('i1', 'project-agent'), 'codex', 'rt1', '/repo')
    realtimeStore.setCommandCatalog(projectKey, catalog())
    renderDetail({ default_agent_id: null }, { default_agent_id: 'project-agent' })
    await waitFor(() => expect(api.refreshCommands).toHaveBeenCalledWith('project-agent', 'p1', target))
    const textarea = screen.getByPlaceholderText('发言，agent 会接着推进') as HTMLTextAreaElement
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    typeInto(textarea, '不要重新解析默认值')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(api.createComment).toHaveBeenCalledWith('i1', {
      body: '不要重新解析默认值', agent_id: 'project-agent', codex_skill: codexSkill,
    }))
  })

  it('allows a skill when only another Agent is busy', async () => {
    const other = run({ id: 'busy', agent_id: 'a2', status: 'running', provider: 'codex' })
    api.getIssue.mockResolvedValue({ ...issue(), comments: [], runs: [other] })
    const { textarea } = await renderReady()
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    typeInto(textarea, '并行检查')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(api.createComment).toHaveBeenCalledWith('i1', {
      body: '并行检查', agent_id: 'a1', codex_skill: codexSkill,
    }))
  })

  it('rejects /note and record-only sends without downgrading the selected skill', async () => {
    const { textarea } = await renderReady()
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')

    typeInto(textarea, '/note 只记录')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() => expect(toastWarning).toHaveBeenCalledWith('Codex 技能不能用于仅记录或 /note'))
    expect(api.createComment).not.toHaveBeenCalled()
    expect(textarea.value).toBe('/note 只记录')
    expect(screen.getByTestId('selected-codex-skill')).toBeInTheDocument()

    typeInto(textarea, '正常正文')
    fireEvent.click(screen.getByTestId('issue-notify-only'))
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(toastWarning).toHaveBeenLastCalledWith('Codex 技能不能用于仅记录或 /note'),
    )
    expect(api.createComment).not.toHaveBeenCalled()
    expect(screen.getByTestId('selected-codex-skill')).toBeInTheDocument()
  })

  it('blocks a selected skill while a run is active', async () => {
    const { textarea } = await renderReady()
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')

    const activeRun = run({
      id: 'r-active',
      status: 'running',
      agent_id: 'a1',
      provider: 'codex',
      runtime_id: 'rt1',
      trigger_comment_id: 'c-member',
    })
    api.getIssue.mockResolvedValue({
      ...issue(),
      comments: [comment({ id: 'c-member' })],
      runs: [activeRun],
    })
    act(() => {
      realtimeStore.upsertTask(activeRun)
    })
    await waitFor(() =>
      expect(screen.getByTestId('codex-skill-blocked').textContent).toContain('空闲时发起新轮次'),
    )
    typeInto(textarea, '不要作为插话')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(toastWarning).toHaveBeenCalledWith(
        'Codex 技能仅支持空闲时发起新轮次，请等本轮结束后再发送',
      ),
    )
    expect(api.createComment).not.toHaveBeenCalled()
    expect(textarea.value).toBe('不要作为插话')
    expect(screen.getByTestId('selected-codex-skill')).toBeInTheDocument()
  })

  it('uses the frozen issue cwd for catalog scope even after project root changes', async () => {
    const cwd = '/frozen-repo'
    const { textarea } = await renderReady(cwd)
    // Project root is still /repo; the frozen issue cwd must be the key used.
    realtimeStore.setCommandCatalog(key(cwd), catalog('2026-12-18T10:00:00Z', [skill], cwd))
    await waitFor(() =>
      expect(screen.getByTestId('issue-meta').textContent).toContain(cwd),
    )
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')

    act(() => {
      realtimeStore.upsertProject(project({ root_path: '/moved-repo' }))
    })
    await waitFor(() =>
      expect(screen.getByTestId('issue-meta').textContent).toContain(cwd),
    )
    expect(screen.getByTestId('selected-codex-skill')).toHaveAttribute('data-skill-runtime', 'rt1')
    expect(screen.queryByTestId('codex-skill-blocked')).toBeNull()
    expect(realtimeStore.getCommandCatalog(key(cwd))?.commands).toHaveLength(1)
    expect(realtimeStore.getCommandCatalog(key('/repo'))).toBeNull()
    expect(realtimeStore.getCommandCatalog(key('/moved-repo'))).toBeNull()
  })

  it('invalidates a stale selection after refresh and allows explicit cancel', async () => {
    const { textarea } = await renderReady()
    typeInto(textarea, '/')
    fireEvent.click(await screen.findByTestId('command-item-review'))
    await screen.findByTestId('selected-codex-skill')

    act(() => {
      realtimeStore.setCommandCatalog(key(), catalog('2026-12-18T10:05:00Z', []))
    })
    await waitFor(() =>
      expect(screen.getByTestId('codex-skill-blocked').textContent).toContain('技能目录已变化'),
    )
    typeInto(textarea, '普通评论')
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(toastWarning).toHaveBeenCalledWith('技能目录已变化，请取消选择或刷新后重试'),
    )
    expect(api.createComment).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('clear-codex-skill'))
    fireEvent.click(screen.getByRole('button', { name: '发送' }))
    await waitFor(() =>
      expect(api.createComment).toHaveBeenCalledWith('i1', {
        body: '普通评论',
        agent_id: 'a1',
      }),
    )
  })
})
