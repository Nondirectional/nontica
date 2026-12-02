// Issue detail panel (R5): header, description, metadata, the run timeline
// (each run is a task; expand for the transcript), human status actions and
// the follow-up composer that starts the next run. Data comes from the
// realtime store — issue rows via ui:issue, runs via ui:task — so a new run
// pushed by the server shows up without a refetch. The run list itself is
// NOT in the store snapshot (only issues are), so it is fetched from
// GET /api/issues/:id and kept locally, keyed by issue id.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Badge,
  Button,
  ChatComposer,
  IconButton,
  IconFileText,
  IconX,
  InlineCode,
  Select,
  SelectItem,
  StatusDot,
  Switch,
} from '@non/ui'
import { useConfirm, useToast } from '@non/ui'
import type { ReactNode } from 'react'
import type { Issue, IssueDetail as IssueDetailType, Task } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useProject, useTasksRevision } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { taskStatusView, isCancelRequested } from '../tasks/task-status'
import { failureReasonView } from '../tasks/failure-reason'
import { formatAbsoluteTime, formatRelativeTime } from '../tasks/relative-time'
import { formatTokens, formatBytes, parseUsage, usageTotal } from '../tasks/usage-summary'
import { MessageStream } from '../tasks/MessageStream'
import { Markdown } from '../tasks/Markdown'
import { NO_AGENT, agentIdFromSelect } from '../agent-select'
import { issueActions, issueStatusView } from './issue-status'

interface IssueDetailProps {
  issue: Issue
}

/** Wall-clock duration of a run, '' when it has not started / finished yet. */
export function runDuration(task: Pick<Task, 'started_at' | 'completed_at'>): string {
  if (task.started_at === undefined || task.started_at === null) return ''
  const start = Date.parse(task.started_at)
  const end = task.completed_at ? Date.parse(task.completed_at) : Date.now()
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return ''
  const seconds = Math.round((end - start) / 1000)
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  if (minutes < 60) return rest === 0 ? `${minutes}m` : `${minutes}m${rest}s`
  return `${Math.floor(minutes / 60)}h${minutes % 60}m`
}

/** Sum of token usage across the runs that reported one. */
export function runsUsageTotal(tasks: Pick<Task, 'result'>[]): string {
  let tokens = 0
  for (const task of tasks) {
    const rows = parseUsage(task.result)
    if (rows.length === 0) continue
    tokens += usageTotal(rows).total
  }
  return tokens > 0 ? `${formatTokens(tokens)} tokens` : ''
}

function MetaRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-start gap-3 py-1.5">
      <dt className="w-16 shrink-0 text-xs text-fg-subtle">{label}</dt>
      <dd className="min-w-0 flex-1 break-words text-sm text-fg">{children}</dd>
    </div>
  )
}

/** Human label for the model actually used by a run ('' when it is just the default). */
function runModelLabel(task: Task): string {
  return task.model ?? ''
}

interface RunRowProps {
  index: number
  task: Task
  expanded: boolean
  onToggle: () => void
}

function RunRow({ index, task, expanded, onToggle }: RunRowProps) {
  const status = taskStatusView(task)
  const failure = failureReasonView(task)
  const duration = runDuration(task)
  const runUsage = runsUsageTotal([task])

  return (
    <div className="border-b border-border py-2 last:border-b-0">
      <button
        type="button"
        className="flex w-full items-center gap-3 px-1 py-1 text-left"
        onClick={onToggle}
        aria-expanded={expanded}
        data-testid={`issue-run-${index}`}
      >
        <span className="w-6 shrink-0 font-mono text-xs text-fg-subtle">#{index + 1}</span>
        <StatusDot state={status.dot} label={status.label} />
        <Badge variant={status.badge}>{status.label}</Badge>
        <span className="min-w-0 flex-1 truncate text-sm text-fg" title={task.prompt}>
          {summarize(task.prompt)}
        </span>
        <span className="shrink-0 text-xs text-fg-muted tabular-nums">
          {duration !== '' ? `${duration} · ` : ''}
          {formatRelativeTime(task.created_at)}
        </span>
        {runUsage !== '' ? <span className="shrink-0 text-xs text-fg-subtle tabular-nums">{runUsage}</span> : null}
      </button>
      {failure !== null && (
        <div className="px-1 pb-1 pl-10 text-xs text-fg-muted">
          <Badge variant={failure.tone === 'danger' ? 'danger' : failure.tone === 'warning' ? 'warning' : 'accent'}>
            {failure.label}
          </Badge>
          <span className="ml-2">{failure.hint}</span>
        </div>
      )}
      {expanded ? (
        <div className="px-1 pb-2 pl-10">
          <dl className="mb-2 divide-y divide-border text-xs">
            <MetaRow label="prompt">
              <span className="text-xs text-fg-muted">{formatAbsoluteTime(task.created_at)}</span>
            </MetaRow>
            <MetaRow label="状态">
              {task.status}
              {isCancelRequested(task) ? '（取消中）' : ''}
            </MetaRow>
            <MetaRow label="agent">
              {task.agent_id.slice(0, 8)}
              {task.model ? <span className="ml-2 text-fg-muted">{runModelLabel(task)}</span> : null}
            </MetaRow>
            <MetaRow label="cwd">
              <InlineCode>{task.cwd}</InlineCode>
            </MetaRow>
            {task.error ? (
              <MetaRow label="error">
                <span className="whitespace-pre-wrap">{task.error}</span>
              </MetaRow>
            ) : null}
          </dl>
          <MessageStream taskId={task.id} streaming={task.status === 'running'} running={task.status === 'running'} />
        </div>
      ) : null}
    </div>
  )
}

function summarize(text: string): string {
  const line = text.split('\n', 1)[0] ?? ''
  return line.length > 80 ? line.slice(0, 80) + '…' : line
}

export function IssueDetail({ issue }: IssueDetailProps) {
  const toast = useToast()
  const { confirm } = useConfirm()
  const agents = useAgents()
  const [runs, setRuns] = useState<Task[]>([])
  const [runsLoading, setRunsLoading] = useState(false)
  const [expanded, setExpanded] = useState<string | null>(null)
  const [composerText, setComposerText] = useState('')
  const [composerAgentId, setComposerAgentId] = useState('') // '' = inherit
  const [submitting, setSubmitting] = useState(false)
  const [transitioning, setTransitioning] = useState(false)
  const [autoRunToggling, setAutoRunToggling] = useState(false)

  // Latest-wins: every request gets a sequence number; a response only lands
  // if it is still the newest request AND the user has not moved to another
  // issue meanwhile. The guard keys off the prop (not the store selection)
  // because IssuesPage falls back to the first row when nothing is selected.
  const requestSeq = useRef(0)
  const issueIdRef = useRef(issue.id)
  issueIdRef.current = issue.id
  // Keep toast out of loadRuns' deps so the effect below only re-runs on a
  // real change (issue switch / task revision), never because a context
  // value identity changed.
  const toastRef = useRef(toast)
  toastRef.current = toast
  const loadRuns = useCallback((): void => {
    const id = issue.id
    const seq = ++requestSeq.current
    setRunsLoading(true)
    getApi()
      .getIssue(id)
      .then((detail: IssueDetailType) => {
        if (seq !== requestSeq.current || issueIdRef.current !== id) return
        setRuns(detail.runs ?? [])
      })
      .catch((err: unknown) => {
        if (seq !== requestSeq.current) return
        if (err instanceof ApiError && err.status === 404) return
        toastRef.current.error(err instanceof Error ? err.message : '加载 run 列表失败')
      })
      .finally(() => {
        if (seq === requestSeq.current) setRunsLoading(false)
      })
  }, [issue.id])

  // The snapshot only carries issues; runs are fetched per issue. A task
  // frame for a run of this issue means the local copy is stale → reload.
  // Tasks are bumped on every ui:task, so watching the tasks revision is a
  // cheap "something changed" signal (same trick as useTask).
  const tasksRev = useTasksRevision()
  useEffect(() => {
    // Another issue: drop the previous timeline immediately instead of
    // showing the old runs until the new response arrives.
    setRuns([])
    loadRuns()
  }, [loadRuns, tasksRev])

  useEffect(() => {
    setExpanded(null)
    setComposerText('')
  }, [issue.id])

  const agentsById = useMemo(() => new Map(agents.map((a) => [a.id, { name: a.name }])), [agents])
  const status = issueStatusView(issue.status)
  const actions = issueActions(issue.status)
  const totalUsage = runsUsageTotal(runs)
  // An issue without a default agent resolves its runs to the workspace agent
  // (server-side resolveAgent); show its name when the store knows it.
  const ninoId = agents.find((a) => a.system_key === 'nino')?.id
  const defaultAgentName = issue.default_agent_id
    ? agentsById.get(issue.default_agent_id)?.name
    : ninoId !== undefined
      ? agentsById.get(ninoId)?.name
      : undefined
  // Owning project: the name from the store, falling back to the raw id.
  const project = useProject(issue.project_id ?? null)

  // Default agent for the next run: the issue's default, else the agent of
  // the latest run, else '' (scheduler picks).
  const nextAgentId = composerAgentId || issue.default_agent_id || runs[0]?.agent_id || ''

  const submit = (text: string): void => {
    const prompt = text.trim()
    if (prompt === '' || submitting) return
    const agentId = nextAgentId
    setSubmitting(true)
    getApi()
      .createIssueRun(issue.id, { prompt, ...(agentId !== '' ? { agent_id: agentId } : {}) })
      .then(() => {
        toast.success('已发起 run')
        setComposerText('')
      })
      .catch((err: unknown) => {
        toast.error(err instanceof Error ? err.message : '发起 run 失败')
      })
      .finally(() => setSubmitting(false))
  }

  const transition = (next: Issue['status'], label: string): void => {
    void confirm({
      title: `${label}？`,
      description: summarize(issue.title),
      confirmText: label,
    }).then((ok) => {
      if (!ok) return
      setTransitioning(true)
      getApi()
        .updateIssue(issue.id, { status: next })
        .then(() => toast.success(`已${label}`))
        .catch((err: unknown) => {
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : `${label}失败`)
        })
        .finally(() => setTransitioning(false))
    })
  }

  const toggleAutoRun = (next: boolean): void => {
    if (autoRunToggling) return
    setAutoRunToggling(true)
    getApi()
      .updateIssue(issue.id, { auto_run: next })
      .then(() => toast.success(next ? '已开启自动推进' : '已关闭自动推进'))
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '切换失败')
      })
      .finally(() => setAutoRunToggling(false))
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="issue-detail">
      {/* Header */}
      <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <StatusDot state={status.dot} label={status.label} />
            <span className="text-sm font-medium text-fg">{status.label}</span>
            <Badge variant="neutral">{issue.id.slice(0, 8)}</Badge>
          </div>
          <h2 className="mt-1 break-words text-base font-semibold text-fg">{issue.title}</h2>
          <label className="mt-2 flex items-center gap-2 text-xs text-fg-muted">
            <Switch
              checked={issue.auto_run ?? false}
              disabled={autoRunToggling}
              aria-label="自动推进"
              onCheckedChange={toggleAutoRun}
            />
            自动推进
          </label>
        </div>
        <IconButton aria-label="关闭 issue 详情" onClick={() => realtimeStore.selectIssue(null)}>
          <IconX size={14} />
        </IconButton>
      </div>

      {/* Scrollable body */}
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
        {issue.description.trim() !== '' ? (
          <section className="mb-4">
            <Markdown content={issue.description} />
          </section>
        ) : null}

        <dl className="divide-y divide-border">
          <MetaRow label="Agent">
            {defaultAgentName ?? '调度器选择'}
            <span className="ml-2 font-mono text-xs text-fg-subtle">{issue.default_agent_id ?? ''}</span>
          </MetaRow>
          <MetaRow label="项目">
            <span className="font-mono text-xs">{project?.name ?? issue.project_id}</span>
          </MetaRow>
          <MetaRow label="cwd">
            <InlineCode>{issue.cwd}</InlineCode>
          </MetaRow>
          {(issue.context_files?.length ?? 0) > 0 ? (
            <MetaRow label="上下文">
              <ul className="space-y-0.5">
                {issue.context_files?.map((file) => (
                  <li key={file.path} className="flex items-center gap-2 text-xs">
                    <IconFileText size={12} className="shrink-0 text-fg-muted" />
                    <InlineCode className="min-w-0 truncate">{file.path}</InlineCode>
                    <span className="shrink-0 text-fg-subtle">{formatBytes(file.size)}</span>
                  </li>
                ))}
              </ul>
            </MetaRow>
          ) : null}
          <MetaRow label="创建">
            <span className="text-xs text-fg-muted">{formatAbsoluteTime(issue.created_at)}</span>
          </MetaRow>
          <MetaRow label="更新">
            <span className="text-xs text-fg-muted">{formatAbsoluteTime(issue.updated_at)}</span>
          </MetaRow>
        </dl>

        {/* Run timeline */}
        <section className="mt-5">
          <div className="mb-2 flex items-center gap-2">
            <h3 className="text-xs font-medium text-fg-subtle">Runs</h3>
            <Badge variant="neutral">{runs.length}</Badge>
            {totalUsage !== '' ? <span className="text-xs text-fg-subtle">{totalUsage}</span> : null}
            {runsLoading ? <span className="text-xs text-fg-subtle">加载中…</span> : null}
          </div>
          {runs.length === 0 && !runsLoading ? (
            <p className="px-1 text-sm text-fg-subtle">还没有 run，在下方发起第一次 run</p>
          ) : (
            <div className="space-y-1">
              {runs.map((task, index) => (
                <RunRow
                  key={task.id}
                  index={index}
                  task={task}
                  expanded={expanded === task.id}
                  onToggle={() => setExpanded(expanded === task.id ? null : task.id)}
                />
              ))}
            </div>
          )}
        </section>
      </div>

      {/* Action bar */}
      <div className="border-t border-border px-5 py-3">
        {actions.length > 0 ? (
          <div className="mb-3 flex items-center gap-2">
            {actions.map((action) => (
              <Button
                key={action.next}
                variant={action.variant}
                size="sm"
                loading={transitioning}
                disabled={transitioning}
                onClick={() => transition(action.next, action.label)}
              >
                {action.label}
              </Button>
            ))}
          </div>
        ) : null}
        <div className="flex items-start gap-2">
          <div className="w-44 shrink-0">
            <Select
              id="issue-run-agent"
              aria-label="Agent"
              value={composerAgentId === '' ? NO_AGENT : composerAgentId}
              onValueChange={(v) => setComposerAgentId(agentIdFromSelect(v))}
              placeholder="不指定"
            >
              <SelectItem value={NO_AGENT}>继承 issue（{defaultAgentName ?? '调度器选择'}）</SelectItem>
              {agents.map((agent) => (
                <SelectItem key={agent.id} value={agent.id}>
                  {agent.name}
                </SelectItem>
              ))}
            </Select>
          </div>
          <div className="min-w-0 flex-1">
            <ChatComposer
              value={composerText}
              onValueChange={setComposerText}
              onSubmit={submit}
              disabled={submitting}
              placeholder="描述这次 run 要做什么，Enter 发起"
              labels={{ send: '发起 run', stop: '发起中' }}
            />
          </div>
        </div>
      </div>
    </div>
  )
}
