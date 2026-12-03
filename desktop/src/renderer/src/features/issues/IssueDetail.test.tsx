// IssueDetail component tests (rewritten in 12-03-issue-as-thread): the
// comment timeline (member / agent / system rows in order), the dispatch
// receipt, the comment composer payload, the /note hint, transcript
// expansion + the subscribe-on-expand wiring, and status / auto-run / cancel.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider } from '@non/ui'
import { IssueDetail, runDuration, runsUsageTotal } from './IssueDetail'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Comment, Issue, Message, Task } from '../../../../shared/protocol'

const { api, toastError, subscribeSpy } = vi.hoisted(() => ({
  api: {
    getIssue: vi.fn(),
    createComment: vi.fn(),
    updateIssue: vi.fn(),
    cancelTask: vi.fn(),
  },
  toastError: vi.fn(),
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
      success: (): void => {},
      info: (): void => {},
      warning: (): void => {},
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

function renderDetail(partial: Partial<Issue> = {}): void {
  realtimeStore.upsertAgent(agent)
  realtimeStore.upsertProject({
    id: 'p1',
    workspace_id: WID,
    name: '主仓库',
    root_path: '/repo',
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T10:00:00Z',
    updated_at: '2026-11-28T10:00:00Z',
  })
  render(
    <ToastProvider>
      <ConfirmProvider>
        <IssueDetail issue={issue(partial)} />
      </ConfirmProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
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
  it('falls back to the workspace agent name when the issue has no default agent', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-nino', name: 'Nino', system_key: 'nino' })
    renderDetail({ default_agent_id: null })
    await screen.findByTestId('issue-run-r1')
    // Meta row + composer option both show the resolved workspace agent.
    expect(screen.getAllByText('Nino').length).toBeGreaterThanOrEqual(1)
    expect(screen.getAllByText(/继承 issue（Nino）/).length).toBeGreaterThanOrEqual(1)
  })

  it('shows 调度器选择 when neither a default agent nor Nino exists', async () => {
    renderDetail({ default_agent_id: null })
    await screen.findByTestId('issue-run-r1')
    expect(screen.getAllByText('调度器选择').length).toBeGreaterThanOrEqual(1)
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
