// Issue detail panel (12-04-issue-detail-chat-layout, 方案 B chat-first;
// 12-04-issue-composer-floating-mode-bar moves the composer toolbar into a
// floating mode bar): two columns. The header spans both: row 1 = status dot
// + label + id badge, then the status transition buttons, right-aligned the
// auto-run switch and the close button; row 2 = the title; row 3 = a compact
// meta chip line (agent · project · cwd) ending in a「详情」Disclosure folding
// the description markdown and the context file list. The left column is
// chat-first: the comment timeline sticks to the bottom via useStickToBottom
// and carries a pointer-events-none dock row pinned above its bottom edge
// (absolute inset-x-0 bottom-3) — centered the floating mode bar (Agent chip
// with the upward FloatingMenu, 仅记录 toggle chip, conditional note hint) and
// at its right end the 回到底部 button; the composer below holds only the
// ChatComposer. The dock does not take layout height, so the timeline gets
// pb-14 to keep the last comment unobscured. The right column is the
// unchanged「Runs」sidebar (status, duration, failure reason, cancel).
//
// Data sources: issue rows via ui:issue (store); the comment timeline via
// the store's commentsByIssue (seeded from GET /api/issues/:id's comments +
// live ui:comment frames, merged); runs fetched from GET /api/issues/:id and
// kept locally, keyed by issue id, reloaded when a task frame lands.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { UIEvent } from 'react'
import {
  Badge,
  Button,
  ChatComposer,
  cn,
  Disclosure,
  IconButton,
  IconChevronDown,
  IconFileText,
  IconX,
  InlineCode,
  StatusDot,
  Switch,
  useStickToBottom,
} from '@non/ui'
import { useConfirm, useToast } from '@non/ui'
import type { Issue, IssueDetail as IssueDetailType, Runtime, Task } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useIssueComments, useIssueContextUsage, useProject, useRuntimes, useTasksRevision } from '../../store/hooks'
import { issueUsageKey, realtimeStore } from '../../store/realtime'
import { isCancelRequested, taskStatusView } from '../tasks/task-status'
import { failureReasonView } from '../tasks/failure-reason'
import { formatRelativeTime } from '../tasks/relative-time'
import { formatBytes, formatTokens, parseUsage, usageTotal } from '../tasks/usage-summary'
import { Markdown } from '../tasks/Markdown'
import { jumpScrollToBottom } from '../tasks/scroll-to-bottom'
import { FloatingMenu } from '../../components/FloatingMenu'
import { ContextRing } from '../../components/ContextRing'
import { NO_AGENT, agentIdFromSelect } from '../agent-select'
import { normalizeProvider, providerLabel } from '../agents/model-options'
import { ComposerCommandMenu } from '../composer/ComposerCommandMenu'
import { SelectedCodexSkill } from '../composer/SelectedCodexSkill'
import { useSlashCommandMenu } from '../composer/useSlashCommandMenu'
import { executionTaskMachineLabel } from '../shared/ExecutionSession'
import { ExecutionSessionStatus } from '../shared/ExecutionSessionStatus'
import { useExecutionSession } from '../shared/useExecutionSession'
import { CommentTimeline } from './CommentTimeline'
import { runBlockCancelSummary } from './RunBlock'
import { issueActions, issueStatusView } from './issue-status'

interface IssueDetailProps {
  issue: Issue
}

/** 距底小于该值视为「在底部」，继续跟随新内容；向上滚远即暂停跟随。 */
const BOTTOM_FOLLOW_THRESHOLD_PX = 80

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

function summarize(text: string): string {
  const line = text.split('\n', 1)[0] ?? ''
  return line.length > 80 ? line.slice(0, 80) + '…' : line
}

function isActiveTaskStatus(status: string): boolean {
  return status === 'queued' || status === 'dispatched' || status === 'running'
}

/** Floating mode-bar chip shape: h-6 pill, single-line label, kit tokens only. */
const chipBase = 'inline-flex h-6 min-w-0 max-w-64 shrink-0 cursor-pointer items-center gap-1 whitespace-nowrap rounded-md border px-2 text-xs font-medium transition-colors'
/** Inherit / inactive chip: transparent border, muted label, hover + open highlight. */
const chipMuted = 'border-transparent text-fg-muted hover:bg-surface-hover hover:text-fg aria-expanded:bg-surface-hover'
/** Picked / active chip: accent-soft fill with a faint accent border. */
const chipActive = 'border-accent/30 bg-accent-soft text-fg hover:bg-accent-soft'

export function IssueDetail({ issue }: IssueDetailProps) {
  const toast = useToast()
  const { confirm } = useConfirm()
  const agents = useAgents()
  const runtimes = useRuntimes()
  const comments = useIssueComments(issue.id)
  const [runsState, setRunsState] = useState<{ issueId: string; runs: Task[]; loaded: boolean }>({
    issueId: issue.id,
    runs: [],
    loaded: false,
  })
  const runs = runsState.issueId === issue.id ? runsState.runs : []
  const runsLoaded = runsState.issueId === issue.id && runsState.loaded
  const [runsLoading, setRunsLoading] = useState(false)
  const [composerText, setComposerText] = useState('')
  const [composerAgentId, setComposerAgentId] = useState('') // '' = inherit
  const [notifyOnly, setNotifyOnly] = useState(false)
  const [agentMenuOpen, setAgentMenuOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [transitioning, setTransitioning] = useState(false)
  const [autoRunToggling, setAutoRunToggling] = useState(false)
  const [cancelPendingTaskId, setCancelPendingTaskId] = useState<string | null>(null)
  // The run whose RunBlock is expanded in the timeline (run links and the
  // Runs sidebar expand it in place — the run detail lives only here since
  // 12-03-remove-tasks-view). Reset on issue switch below.
  const [expandedRunId, setExpandedRunId] = useState<string | null>(null)

  // Timeline stick-to-bottom, mirroring ConversationView: re-stick on
  // structural changes only (comments / runs / expansion), never per streamed
  // delta — the expanded RunBlock's nested MessageStream follows those with
  // its own autoScroll (spec: scrollTo smooth queues animations under
  // high-frequency deltas). runsStateKey covers run appearance AND status
  // changes in one primitive.
  const runsStateKey = runs.map((t) => t.status).join(',')
  const lastCommentId = comments[comments.length - 1]?.id ?? null
  const stick = useStickToBottom<HTMLDivElement>({
    threshold: BOTTOM_FOLLOW_THRESHOLD_PX,
    deps: [comments.length, lastCommentId, runs.length, runsStateKey, expandedRunId],
  })
  // The hook keeps its stuck state in a ref (no re-render); mirror it here so
  // the「回到底部」button can appear/disappear.
  const [stuck, setStuck] = useState(true)
  const handleScroll = (event: UIEvent<HTMLDivElement>): void => {
    stick.onScroll(event)
    setStuck(stick.isStuck())
  }
  const jumpToBottom = (): void => {
    // 瞬时到底 + 置 hook 的 stuckRef，与 ConversationView 同一手法（见 scroll-to-bottom.ts）。
    jumpScrollToBottom(stick.containerRef.current, stick.stick)
    setStuck(true)
  }

  // Latest-wins: every request gets a sequence number; a response only lands
  // if it is still the newest request AND the user has not moved to another
  // issue meanwhile. The guard keys off the prop (not the store selection)
  // because IssuesPage falls back to the first row when nothing is selected.
  const requestSeq = useRef(0)
  const issueIdRef = useRef(issue.id)
  issueIdRef.current = issue.id
  // Keep toast out of loadIssue's deps so the effect below only re-runs on a
  // real change (issue switch / task revision), never because a context
  // value identity changed.
  const toastRef = useRef(toast)
  toastRef.current = toast
  const loadIssue = useCallback((): void => {
    const id = issue.id
    const seq = ++requestSeq.current
    setRunsLoading(true)
    getApi()
      .getIssue(id)
      .then((detail: IssueDetailType) => {
        if (seq !== requestSeq.current || issueIdRef.current !== id) return
        setRunsState({ issueId: id, runs: detail.runs ?? [], loaded: true })
        // Context-window samples per agent (12-13-context-usage-ring): merged
        // by sampled_at, so a ui:context_usage frame that landed while this
        // request was in flight stays the newer value.
        realtimeStore.setIssueContextUsage(id, detail.context_usage)
        // MERGE into the store, never replace: ui:comment frames that
        // arrived while this request was in flight are the fresher rows and
        // must survive the load (design §6 race note).
        realtimeStore.setIssueComments(id, detail.comments ?? [])
      })
      .catch((err: unknown) => {
        if (seq !== requestSeq.current) return
        if (err instanceof ApiError && err.status === 404) return
        toastRef.current.error(err instanceof Error ? err.message : '加载 issue 详情失败')
      })
      .finally(() => {
        if (seq === requestSeq.current) setRunsLoading(false)
      })
  }, [issue.id])

  // The snapshot only carries issues; runs and comments are fetched per
  // issue. A task frame for a run of this issue means the local copy is
  // stale → reload. Keep the existing runs during a same-issue reload so a
  // history-only agent never briefly falls back to the project default/Nino.
  // runsState is owner-tagged, so switching issues hides the old runs at once.
  const tasksRev = useTasksRevision()
  useEffect(() => {
    loadIssue()
  }, [loadIssue, tasksRev])

  // IssuesPage mounts the detail with key={issue.id}, so this remount-safe
  // reset is a defensive duplicate: it only matters if a caller ever renders
  // IssueDetail without the key.
  useEffect(() => {
    setComposerText('')
    setNotifyOnly(false)
    setAgentMenuOpen(false)
    setExpandedRunId(null)
  }, [issue.id])

  const agentsById = useMemo(() => new Map(agents.map((a) => [a.id, a.name])), [agents])
  const status = issueStatusView(issue.status)
  const actions = issueActions(issue.status)
  const totalUsage = runsUsageTotal(runs)
  // Owning project: supplies the project-default agent fallback.
  const project = useProject(issue.project_id ?? null)
  // The inherited agent for the next run: issue default, then the earliest
  // run's agent (preserves its session), then the project default, then the
  // workspace agent (Nino). Mirrors the server's resolution (with history
  // ahead of the project fallback) so display never disagrees with what runs.
  const ninoId = agents.find((a) => a.system_key === 'nino')?.id
  const inheritedAgentId =
    issue.default_agent_id || runs[0]?.agent_id || project?.default_agent_id || ninoId || ''
  const defaultAgentName =
    inheritedAgentId === '' ? undefined : (agentsById.get(inheritedAgentId) ?? inheritedAgentId)
  // Chip label for the picked agent: the name from the store, or the raw id
  // when the agent row has not landed yet.
  const composerAgentName = composerAgentId ? (agentsById.get(composerAgentId) ?? composerAgentId) : null

  // Agent pinned explicitly on send: composer pick, issue default or the
  // earliest run's agent. When all are empty the POST omits agent_id and the
  // server keeps its original project-default -> Nino inheritance rule; the
  // display-only fallbacks below must not turn inheritance into a pin.
  const sendAgentId = composerAgentId || issue.default_agent_id || runs[0]?.agent_id || ''
  // Effective agent for the session strip, context ring and slash menu.
  const effectiveAgentId = composerAgentId || inheritedAgentId
  const nextAgentRuns =
    effectiveAgentId === '' ? [] : runs.filter((task) => task.agent_id === effectiveAgentId)
  const activeSessionTasks = nextAgentRuns.filter((task) => isActiveTaskStatus(task.status))
  const activeSessionTask =
    activeSessionTasks.find((task) => task.status === 'running') ??
    activeSessionTasks.find((task) => task.status === 'dispatched') ??
    activeSessionTasks.find((task) => task.status === 'queued') ??
    null
  // The hook refreshes its REST projection when active task activity changes.
  // Including the active task identities (and becoming '' when the last one
  // settles) covers appearance, transitions and disappearance without
  // rescanning the whole run history.
  const sessionActivityKey = activeSessionTasks
    .map((task) => [task.id, task.status, task.runtime_id ?? '', task.target_runtime_id ?? ''].join(':'))
    .join('|')
  // Historical runs reflect the session's actual engine even if the agent's
  // current default engine changed later.
  const latestSessionRun = nextAgentRuns[nextAgentRuns.length - 1]
  const sessionAgent = agents.find((agentRow) => agentRow.id === effectiveAgentId)
  const sessionProvider =
    latestSessionRun !== undefined
      ? normalizeProvider(latestSessionRun.provider)
      : sessionAgent?.provider
  const sessionController = useExecutionSession(
    effectiveAgentId === '' ? null : { kind: 'issue', issueId: issue.id, agentId: effectiveAgentId },
    {
      related: issue,
      activityKey: sessionActivityKey,
      targetRuntimeId: activeSessionTask?.target_runtime_id ?? null,
    },
  )
  // An issue's pi session is per (issue, agent), so the gauge follows the agent
  // the composer targets — switching the Agent chip switches the ring.
  const contextUsage = useIssueContextUsage(issue.id, effectiveAgentId || null)
  // /note prefix hint: typing it means record-only regardless of the toggle.
  const noteMode = composerText.startsWith('/note ')
  // 斜杠命令（12-13-composer-slash-commands）。issue 的 pi 会话按 agent 分，所以
  // key 是 (issue, 真正要跑的那个 agent)：显式选择 → issue 默认/历史 →
  // 项目默认 → Nino；都未知时为空串。有活跃 run 时 busy=true，扩展
  // 命令置灰（design D8：pi 的 steer / follow_up 不接受扩展命令）。
  const hasActiveRun = runs.some((t) => t.status === 'queued' || t.status === 'dispatched' || t.status === 'running')
  const sessionSnapshot = sessionController.session
  const commandProvider: 'pi' | 'codex' =
    normalizeProvider(sessionSnapshot?.provider ?? sessionProvider) === 'codex' ? 'codex' : 'pi'
  // A restart clears the actual runtime. A completed run from a previous
  // generation cannot restore it, even if the Agent is now bound elsewhere.
  const currentRun =
    sessionSnapshot === null || activeSessionTask?.session_generation === sessionSnapshot.generation
      ? activeSessionTask
      : null
  const commandRuntimeId =
    (sessionSnapshot?.runtime_id ?? '').trim() ||
    (sessionSnapshot?.bound_runtime_id ?? '').trim() ||
    (currentRun?.runtime_id ?? '').trim() ||
    (currentRun?.target_runtime_id ?? '').trim() ||
    (sessionSnapshot === null
      ? (latestSessionRun?.runtime_id ?? '').trim() ||
        (latestSessionRun?.target_runtime_id ?? '').trim() ||
        (sessionAgent?.runtime_id ?? '').trim()
      : '')
  // Important: Issue cwd is frozen at creation even if the project root_path
  // changes. That frozen path is part of the command cache/selection scope.
  const commandCwd =
    (issue.cwd ?? '').trim() ||
    (latestSessionRun?.cwd ?? '').trim() ||
    (project?.root_path ?? '').trim()
  const slashMenu = useSlashCommandMenu({
    value: composerText,
    scope: 'issue',
    busy: submitting || (commandProvider === 'codex' ? activeSessionTask !== null : hasActiveRun),
    commandKey: issueUsageKey(issue.id, effectiveAgentId),
    agentId: effectiveAgentId,
    projectId: issue.project_id ?? null,
    provider: commandProvider,
    runtimeId: commandRuntimeId,
    targetPending: sessionController.loading || sessionController.refreshing ||
      sessionController.restarting || sessionController.error !== null ||
      (!runsLoaded && !composerAgentId && !issue.default_agent_id),
    cwd: commandCwd,
    issueId: issue.id,
    onChangeText: setComposerText,
  })

  const submit = (text: string): void => {
    const body = text.trim()
    if (body === '' || submitting) return
    if (slashMenu.selectedSkillBlockedReason !== null) {
      toast.warning(slashMenu.selectedSkillBlockedReason)
      return
    }
    const selectedSkill = slashMenu.selectedSkill
    const recordOnly = notifyOnly || noteMode
    if (selectedSkill !== null && recordOnly) {
      toast.warning('Codex 技能不能用于仅记录或 /note')
      return
    }
    // Without issue default or a manual pick, the earliest run owns the next
    // turn. Until this issue's first detail lands, omitting agent_id would let
    // the server fall back to the project default / Nino and misroute history.
    if (composerAgentId === '' && !issue.default_agent_id && !recordOnly && !runsLoaded) {
      toast.warning('Issue 历史尚未就绪，请稍候，或手动选择 Agent / 仅记录')
      return
    }
    // Speaking from a scrolled-up state must still show the user's own
    // bubble: force the follow before the request goes out.
    jumpToBottom()
    // Pin the Agent whose catalog the user saw. Ordinary comments still
    // inherit the project default or Nino at dispatch.
    const agentId = selectedSkill !== null ? effectiveAgentId : sendAgentId
    setSubmitting(true)
    getApi()
      .createComment(issue.id, {
        body,
        ...(agentId !== '' ? { agent_id: agentId } : {}),
        ...(notifyOnly && !noteMode ? { notify: false } : {}),
        ...(selectedSkill !== null ? { codex_skill: selectedSkill } : {}),
      })
      .then((comment) => {
        // Optimistic visibility: the POST's row lands in the timeline right
        // away; the follow-up ui:comment frame is an id-dedupe no-op.
        realtimeStore.upsertComment(issue.id, comment)
        toast.success(comment.dispatch === 'none' ? '已记录' : '已发送')
        setComposerText('')
        slashMenu.clearSelectedSkill()
      })
      .catch((err: unknown) => {
        if (err instanceof ApiError && err.status === 409 && err.message.trim().includes('skill unavailable')) {
          toast.warning('技能目录已变化，正在刷新命令，请稍后重试')
          slashMenu.menu.onRefresh()
          return
        }
        if (err instanceof ApiError && err.status === 409 && err.message.trim() === 'skill requires an idle session') {
          toast.warning('Codex 技能仅支持空闲时发起新轮次，请等本轮结束后再发送')
          return
        }
        if (err instanceof ApiError && err.status === 409 && err.message.trim() === 'session_unrecoverable') {
          toast.warning('会话历史不可恢复，请手动重开会话')
          sessionController.retry()
          return
        }
        toast.error(err instanceof Error ? err.message : '发送失败')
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

  const cancelRun = (task: Task): void => {
    void confirm({
      title: '取消 run？',
      description: runBlockCancelSummary(task),
      confirmText: '取消 run',
      danger: true,
    }).then((ok) => {
      if (!ok) return
      setCancelPendingTaskId(task.id)
      getApi()
        .cancelTask(task.id)
        .then(() => toast.success('已请求取消，等待 run 结束'))
        .catch((err: unknown) => {
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '取消失败')
        })
        .finally(() => setCancelPendingTaskId(null))
    })
  }

  const restartSession = (): void => {
    void sessionController
      .restart()
      .then(() => toast.success('已重新开始会话'))
      .catch((err: unknown) => {
        toast.error(
          err instanceof ApiError ? err.message : err instanceof Error ? err.message : '重新开始会话失败',
        )
      })
  }

  const timeline = (
    <CommentTimeline
      comments={comments}
      runs={runs}
      agentNames={agentsById}
      onCancelRun={cancelRun}
      cancelPendingTaskId={cancelPendingTaskId}
      expandedRunId={expandedRunId}
      onExpandRun={setExpandedRunId}
    />
  )

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="issue-detail">
      {/* Header: status + transition buttons / auto-run + close, title, meta chips + 详情 Disclosure */}
      <div className="border-b border-border px-5 py-3" data-testid="issue-header">
        <div className="flex flex-wrap items-center gap-2 gap-y-1">
          <StatusDot state={status.dot} label={status.label} />
          <span className="text-sm font-medium text-fg">{status.label}</span>
          <Badge variant="neutral">{issue.id.slice(0, 8)}</Badge>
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
          <div className="ml-auto flex items-center gap-3">
            <label className="flex items-center gap-2 text-xs text-fg-muted">
              <Switch
                checked={issue.auto_run ?? false}
                disabled={autoRunToggling}
                aria-label="自动推进"
                onCheckedChange={toggleAutoRun}
              />
              自动推进
            </label>
            <IconButton aria-label="关闭 issue 详情" onClick={() => realtimeStore.selectIssue(null)}>
              <IconX size={14} />
            </IconButton>
          </div>
        </div>
        <h2 className="mt-1 break-words text-base font-semibold text-fg">{issue.title}</h2>
        <div
          className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-muted"
          data-testid="issue-meta"
        >
          <span>{defaultAgentName ?? '调度器选择'}</span>
          <span className="text-fg-subtle">·</span>
          <span>{project?.name ?? issue.project_id}</span>
          <span className="text-fg-subtle">·</span>
          <InlineCode>{issue.cwd}</InlineCode>
          <Disclosure summary="详情" className="ml-auto" defaultOpen={false}>
            {issue.description.trim() !== '' ? (
              <Markdown content={issue.description} />
            ) : (
              <span className="text-fg-subtle">（无）</span>
            )}
            {(issue.context_files?.length ?? 0) > 0 ? (
              <ul className="mt-2 space-y-0.5">
                {issue.context_files?.map((file) => (
                  <li key={file.path} className="flex items-center gap-2 text-xs">
                    <IconFileText size={12} className="shrink-0 text-fg-muted" />
                    <InlineCode className="min-w-0 truncate">{file.path}</InlineCode>
                    <span className="shrink-0 text-fg-subtle">{formatBytes(file.size)}</span>
                  </li>
                ))}
              </ul>
            ) : null}
          </Disclosure>
        </div>
      </div>

      {effectiveAgentId !== '' ? (
        <div className="border-b border-border px-5 py-2" data-testid="issue-session-bar">
          <ExecutionSessionStatus
            key={`${issue.id}:${effectiveAgentId}`}
            session={sessionController.session}
            provider={sessionProvider}
            runtimes={runtimes}
            activeTask={activeSessionTask}
            busy={activeSessionTask !== null}
            loading={sessionController.loading}
            refreshing={sessionController.refreshing}
            error={sessionController.error}
            restarting={sessionController.restarting}
            onRestart={restartSession}
            onRetry={sessionController.retry}
          />
        </div>
      ) : null}

      {/* Two columns: timeline (left) + runs sidebar (right) */}
      <div className="flex min-h-0 flex-1">
        <div className="flex min-h-0 min-w-0 flex-1 flex-col border-r border-border">
          {/* Timeline: sticks to the bottom while the user is near it. The
              dock row pinned over its bottom edge carries the floating mode
              bar and the 回到底部 button; pointer-events-none lets wheel
              events and text selection pass through around them. pb-14 keeps
              the last comment clear of the dock when scrolled to the bottom. */}
          <div className="relative flex min-h-0 flex-1 flex-col">
            <div
              ref={stick.containerRef}
              onScroll={handleScroll}
              className="min-h-0 flex-1 overflow-y-auto px-5 py-4 pb-14"
              data-testid="issue-timeline"
            >
              {comments.length === 0 ? (
                <p className="px-1 text-sm text-fg-subtle" data-testid="issue-timeline-empty">
                  {runsLoading ? '加载中…' : '还没有发言，在下方说点什么，agent 会接着推进'}
                </p>
              ) : (
                timeline
              )}
            </div>
            <div
              className="pointer-events-none absolute inset-x-0 bottom-3 z-20 flex min-h-10 items-center justify-center"
              data-testid="issue-composer-dock"
            >
              <div className="pointer-events-auto flex min-w-0 max-w-[calc(100%-7rem)] justify-center">
                <div
                  role="toolbar"
                  aria-label="发送模式"
                  data-testid="issue-composer-toolbar"
                  className="animate-nontica-fade-up flex min-w-0 items-center gap-1 rounded-lg border border-border bg-surface px-2 py-1.5 shadow-lg motion-reduce:animate-none"
                >
                  <FloatingMenu
                    open={agentMenuOpen}
                    onOpenChange={setAgentMenuOpen}
                    label="选择 Agent"
                    align="start"
                    anchor={
                      <button
                        type="button"
                        role="combobox"
                        aria-label="Agent"
                        aria-haspopup="menu"
                        aria-expanded={agentMenuOpen}
                        data-testid="issue-agent-chip"
                        className={cn(chipBase, composerAgentName ? chipActive : chipMuted)}
                        onClick={() => setAgentMenuOpen((v) => !v)}
                      >
                        {composerAgentName ? (
                          <span className="truncate">{composerAgentName}</span>
                        ) : (
                          <>
                            <span className="truncate">继承 issue <span className="text-fg-subtle">·</span> {defaultAgentName ?? '调度器选择'}</span>
                          </>
                        )}
                        <IconChevronDown size={12} className="shrink-0 text-fg-muted" />
                      </button>
                    }
                    items={[
                      {
                        value: NO_AGENT,
                        label: `继承 issue（${defaultAgentName ?? '调度器选择'}）`,
                        description: '由 issue 的默认 agent / 调度器决定',
                        selected: composerAgentId === '',
                      },
                      ...agents.map((a) => ({ value: a.id, label: a.name, selected: a.id === composerAgentId })),
                    ]}
                    onSelect={(v) => setComposerAgentId(agentIdFromSelect(v))}
                  />
                  <button
                    type="button"
                    aria-pressed={notifyOnly}
                    data-testid="issue-notify-only"
                    onClick={() => setNotifyOnly((v) => !v)}
                    className={cn(chipBase, notifyOnly ? chipActive : chipMuted)}
                  >
                    仅记录
                  </button>
                  {noteMode || notifyOnly ? (
                    <span data-testid="issue-note-hint" className="min-w-0 truncate px-1 text-xs text-fg-muted">
                      {noteMode ? '将以 /note 发送：只记录不触发 run' : '仅记录模式：发送后不触发 run'}
                    </span>
                  ) : null}
                </div>
              </div>
              {!stuck ? (
                <div className="absolute right-3 top-1/2 -translate-y-1/2">
                  <button
                    type="button"
                    onClick={jumpToBottom}
                    className="pointer-events-auto animate-nontica-fade-up motion-reduce:animate-none rounded-full border border-border bg-surface px-3 py-1 text-xs text-fg-muted shadow-md transition-colors hover:bg-surface-hover hover:text-fg"
                  >
                    回到底部
                  </button>
                </div>
              ) : null}
            </div>
          </div>

          {/* Composer: the ChatComposer (+ 斜杠命令菜单) — the mode bar lives in the dock. */}
          <div className="relative shrink-0 border-t border-border px-5 py-3">
            <ComposerCommandMenu {...slashMenu.menu} />
            <ChatComposer
              value={composerText}
              onValueChange={slashMenu.onChangeText}
              onSubmit={submit}
              disabled={submitting}
              placeholder="发言，agent 会接着推进"
              labels={{ send: '发送', stop: '发送中' }}
              hint={
                slashMenu.selectedSkill !== null ? (
                  <SelectedCodexSkill
                    skill={slashMenu.selectedSkill}
                    blockedReason={slashMenu.selectedSkillBlockedReason}
                    onClear={slashMenu.clearSelectedSkill}
                  />
                ) : undefined
              }
              accessory={<ContextRing sample={contextUsage} scopeLabel={composerAgentName ?? '该 agent'} />}
              textareaProps={slashMenu.textareaProps}
            />
          </div>
        </div>

        {/* Runs sidebar */}
        <aside className="hidden w-72 shrink-0 overflow-y-auto px-4 py-4 md:block" data-testid="issue-runs-sidebar" aria-label="Runs">
          <div className="mb-2 flex items-center gap-2">
            <h3 className="text-xs font-medium text-fg-subtle">Runs</h3>
            <Badge variant="neutral">{runs.length}</Badge>
            {totalUsage !== '' ? <span className="text-xs text-fg-subtle">{totalUsage}</span> : null}
            {runsLoading ? <span className="text-xs text-fg-subtle">加载中…</span> : null}
          </div>
          {runs.length === 0 && !runsLoading ? (
            <p className="text-sm text-fg-subtle">还没有 run，发言后自动发起</p>
          ) : (
            <div className="space-y-1">
              {[...runs].reverse().map((task) => (
                <RunRow
                  key={task.id}
                  task={task}
                  runtimes={runtimes}
                  onCancelRun={cancelRun}
                  cancelPending={cancelPendingTaskId === task.id}
                  onExpand={() => setExpandedRunId(expandedRunId === task.id ? null : task.id)}
                  expanded={expandedRunId === task.id}
                />
              ))}
            </div>
          )}
        </aside>
      </div>
    </div>
  )
}

/** Compact row in the Runs sidebar: status, duration, failure reason and a
 * cancel affordance. Clicking the row expands the matching RunBlock in the
 * timeline (the single run-detail entry since 12-03-remove-tasks-view); the
 * cancel affordance swallows the click so it does not expand. */
function RunRow({
  task,
  runtimes,
  onCancelRun,
  cancelPending,
  onExpand,
  expanded,
}: {
  task: Task
  runtimes: readonly Runtime[]
  onCancelRun: (task: Task) => void
  cancelPending: boolean
  onExpand: () => void
  expanded: boolean
}) {
  const status = taskStatusView(task)
  const failure = failureReasonView(task)
  const duration = runDuration(task)
  const engine = normalizeProvider(task.provider)
  const machine = executionTaskMachineLabel(task, runtimes)
  const active =
    (task.status === 'queued' || task.status === 'dispatched' || task.status === 'running') &&
    !isCancelRequested(task) &&
    !cancelPending
  return (
    <div
      className="cursor-pointer border-b border-border py-2 last:border-b-0 hover:bg-accent-soft/40"
      data-testid={`issue-run-${task.id}`}
      role="button"
      tabIndex={0}
      aria-expanded={expanded}
      title={`展开 / 折叠 run ${task.id.slice(0, 8)} 的详情`}
      onClick={onExpand}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          onExpand()
        }
      }}
    >
      <div className="flex items-center gap-2">
        <StatusDot state={status.dot} label={status.label} />
        <Badge variant={status.badge}>{status.label}</Badge>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg-muted" title={task.id}>
          run {task.id.slice(0, 8)}
        </span>
        <span className="shrink-0 text-xs text-fg-muted tabular-nums">{duration !== '' ? duration : formatRelativeTime(task.created_at)}</span>
        {active ? (
          <IconButton
            aria-label={`取消 run ${task.id.slice(0, 8)}`}
            variant="ghost"
            size="md"
            onClick={(e) => {
              // The row itself is the expand toggle; a cancel click must not expand it.
              e.stopPropagation()
              onCancelRun(task)
            }}
          >
            <IconX size={14} />
          </IconButton>
        ) : null}
      </div>
      <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-fg-muted">
        <Badge
          variant={engine === 'codex' ? 'accent' : 'neutral'}
          data-testid={`run-row-engine-${task.id}`}
        >
          {providerLabel(engine)}
        </Badge>
        {machine !== null ? (
          <span data-testid={`run-row-machine-${task.id}`} className="min-w-0 break-words">
            {machine}
          </span>
        ) : null}
      </div>
      {failure !== null ? (
        <div className="mt-1 flex items-start gap-2 text-xs text-fg-muted">
          <Badge variant={failure.tone === 'danger' ? 'danger' : failure.tone === 'warning' ? 'warning' : 'accent'}>
            {failure.label}
          </Badge>
          {task.error ? <span className="min-w-0 flex-1 break-words">{task.error}</span> : <span className="min-w-0 flex-1 break-words">{failure.hint}</span>}
        </div>
      ) : null}
    </div>
  )
}
