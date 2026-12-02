// IssueDetail component tests: run timeline, transcript expansion, the
// follow-up composer payload (agent inheritance from the issue), and the
// status buttons that only exist for in_review / done.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider } from '@non/ui'
import { IssueDetail, runDuration, runsUsageTotal } from './IssueDetail'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Issue, Task } from '../../../../shared/protocol'

const { api, toastError } = vi.hoisted(() => ({
  api: {
    getIssue: vi.fn(),
    createIssueRun: vi.fn(),
    updateIssue: vi.fn(),
  },
  toastError: vi.fn(),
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
  api.getIssue.mockResolvedValue({ ...issue(), runs: [run({ id: 'r1' }), run({ id: 'r2', status: 'failed', failure_reason: 'agent_error' })] })
  api.createIssueRun.mockReset()
  api.createIssueRun.mockResolvedValue(run({ id: 'r3', status: 'queued' }))
  api.updateIssue.mockReset()
  api.updateIssue.mockResolvedValue(issue({ status: 'done' }))
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('IssueDetail', () => {
  it('falls back to the workspace agent name when the issue has no default agent', async () => {
    realtimeStore.upsertAgent({ ...agent, id: 'a-nino', name: 'Nino', system_key: 'nino' })
    renderDetail({ default_agent_id: null })
    await screen.findByTestId('issue-run-0')
    // Meta row + composer option both show the resolved workspace agent.
    expect(screen.getAllByText('Nino').length).toBeGreaterThanOrEqual(1)
    expect(screen.getByText(/继承 issue（Nino）/)).toBeTruthy()
  })

  it('shows 调度器选择 when neither a default agent nor Nino exists', async () => {
    renderDetail({ default_agent_id: null })
    await screen.findByTestId('issue-run-0')
    expect(screen.getByText('调度器选择')).toBeTruthy()
    expect(screen.getByText(/继承 issue（调度器选择）/)).toBeTruthy()
  })

  it('loads the runs from GET /api/issues/:id and renders one timeline row per run', async () => {
    renderDetail()
    expect(api.getIssue).toHaveBeenCalledWith('i1')
    await waitFor(() => {
      expect(screen.getByText('Runs')).toBeTruthy()
    })
    expect(await screen.findByTestId('issue-run-0')).toBeTruthy()
    expect(screen.getByTestId('issue-run-1')).toBeTruthy()
    expect(screen.getByText('修复登录崩溃')).toBeTruthy()
    // duration of r1 = 60s → "1m"
    expect(screen.getByTestId('issue-run-0').textContent).toContain('1m · ')
  })

  it('expands a run to show its transcript (MessageStream) and metadata', async () => {
    renderDetail()
    fireEvent.click(await screen.findByTestId('issue-run-0'))
    // transcript region for r1 is mounted (useMessages('r1') → empty list placeholder)
    expect(screen.getAllByText('first pass').length).toBeGreaterThanOrEqual(2)
  })

  it('sends POST /runs with the prompt and the issue default agent when none is picked', async () => {
    renderDetail()
    await screen.findByTestId('issue-run-0')
    const textarea = screen.getByPlaceholderText(/描述这次 run/)
    fireEvent.change(textarea, { target: { value: '再来一次' } })
    fireEvent.click(screen.getByRole('button', { name: '发起 run' }))
    await waitFor(() => {
      expect(api.createIssueRun).toHaveBeenCalledTimes(1)
    })
    expect(api.createIssueRun).toHaveBeenCalledWith('i1', { prompt: '再来一次', agent_id: 'a1' })
  })

  it('does not send when the composer is empty', async () => {
    renderDetail()
    await screen.findByTestId('issue-run-0')
    fireEvent.click(screen.getByRole('button', { name: '发起 run' }))
    expect(api.createIssueRun).not.toHaveBeenCalled()
  })

  it('in_review shows 验收通过 / 打回; done shows 重新打开; in_progress shows 还回队列; open shows none', async () => {
    render(
      <ToastProvider>
        <ConfirmProvider>
          <IssueDetail issue={issue({ status: 'in_progress' })} />
        </ConfirmProvider>
      </ToastProvider>,
    )
    await screen.findByTestId('issue-run-0')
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
    await screen.findByTestId('issue-run-0')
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
    await screen.findByTestId('issue-run-0')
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
    await screen.findByTestId('issue-run-0')
    expect(screen.queryByRole('button', { name: '验收通过' })).toBeNull()
    expect(screen.queryByRole('button', { name: '打回' })).toBeNull()
    expect(screen.queryByRole('button', { name: '重新打开' })).toBeNull()
  })

  it('验收通过 confirms then PATCHes status=done', async () => {
    renderDetail({ status: 'in_review' })
    await screen.findByTestId('issue-run-0')
    fireEvent.click(screen.getByRole('button', { name: '验收通过' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: '验收通过' }))
    await waitFor(() => {
      expect(api.updateIssue).toHaveBeenCalledWith('i1', { status: 'done' })
    })
  })

  it('the header 自动推进 switch PATCHes {auto_run} and updates only via the store', async () => {
    renderDetail({ auto_run: false })
    await screen.findByTestId('issue-run-0')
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
    await screen.findByTestId('issue-run-0')
    fireEvent.click(screen.getByRole('switch', { name: '自动推进' }))
    await waitFor(() => {
      expect(toastError).toHaveBeenCalledWith('数据库忙')
    })
  })

  it('reloads the run list when a task frame arrives (tasks revision bump)', async () => {
    renderDetail()
    await screen.findByTestId('issue-run-0')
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
