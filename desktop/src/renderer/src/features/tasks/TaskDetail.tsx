// Task detail panel (3.2): metadata, timeline, message stream, actions
// (cancel / steer). Selection lives in the store; the parent wires
// selectedTaskId → this panel.

import { useEffect, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Badge,
  Banner,
  Button,
  ChatComposer,
  Disclosure,
  IconAlertTriangle,
  IconButton,
  IconX,
  JsonView,
  StatusDot,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@non/ui'
import { useConfirm, useToast } from '@non/ui'
import type { Task } from '../../../../shared/protocol'
import { getApi } from '../../api/client'
import { useAgents, useIssue, useProject } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { agentDisplayName } from './prompt-summary'
import { taskStatusView, isTerminalStatus, isCancelRequested } from './task-status'
import { failureReasonView } from './failure-reason'
import { parseUsage, usageTotal, formatTokens, formatBytes, type UsageRow } from './usage-summary'
import { formatAbsoluteTime } from './relative-time'
import { MessageStream } from './MessageStream'
import { Markdown } from './Markdown'

interface TaskDetailProps {
  task: Task | null
  onClose?: () => void
}

/** One definition list row of the metadata card. */
function MetaRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-start gap-3 py-1.5">
      <dt className="w-24 shrink-0 text-xs text-fg-subtle">{label}</dt>
      <dd className="min-w-0 flex-1 break-words text-sm text-fg">{children}</dd>
    </div>
  )
}

interface TimelineEntry {
  label: string
  at: string | null
}

function timelineEntries(task: Task): TimelineEntry[] {
  return [
    { label: '创建', at: task.created_at },
    { label: '派发', at: task.dispatched_at ?? null },
    { label: '开始', at: task.started_at ?? null },
    { label: '完成 / 失败 / 取消', at: task.completed_at ?? null },
  ]
}

/** Failure banner: tiered explanation of failure_reason, placed under the raw
 * error text. config / quota are the two tiers the user must act on; they
 * never auto-retry, so the copy says so explicitly. */
function FailureBanner({ task }: { task: Task }) {
  const view = failureReasonView(task)
  if (view === null) return null
  return (
    <Banner tone={view.tone}>
      <div className="flex flex-col gap-0.5">
        <span className="flex items-center gap-2 text-sm font-medium">
          <Badge variant={view.tone === 'danger' ? 'danger' : view.tone === 'warning' ? 'warning' : 'neutral'}>
            {view.label}
          </Badge>
          {view.tier === 'retrying' ? '自动重试中' : null}
        </span>
        <span className="text-sm">{view.hint}</span>
      </div>
    </Banner>
  )
}

const USAGE_COLUMNS: { key: keyof Omit<UsageRow, 'model' | 'total'>; label: string }[] = [
  { key: 'input', label: 'input' },
  { key: 'output', label: 'output' },
  { key: 'cacheRead', label: 'cache_read' },
  { key: 'cacheWrite', label: 'cache_write' },
]

/** Per-model usage table + total row; rendered only when result.usage exists. */
function UsageTable({ rows }: { rows: UsageRow[] }) {
  const total = usageTotal(rows)
  return (
    <Table className="text-xs">
      <TableHeader>
        <TableRow>
          <TableHead>model</TableHead>
          {USAGE_COLUMNS.map((c) => (
            <TableHead key={c.key} className="text-right">
              {c.label}
            </TableHead>
          ))}
          <TableHead className="text-right">合计</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((r) => (
          <TableRow key={r.model}>
            <TableCell className="font-mono">{r.model}</TableCell>
            {USAGE_COLUMNS.map((c) => (
              <TableCell key={c.key} className="text-right font-mono">
                {formatTokens(r[c.key])}
              </TableCell>
            ))}
            <TableCell className="text-right font-mono">{formatTokens(r.total)}</TableCell>
          </TableRow>
        ))}
        {rows.length > 1 ? (
          <TableRow>
            <TableCell className="font-medium">全部模型</TableCell>
            {USAGE_COLUMNS.map((c) => (
              <TableCell key={c.key} className="text-right font-mono">
                {formatTokens(total[c.key])}
              </TableCell>
            ))}
            <TableCell className="text-right font-mono">{formatTokens(total.total)}</TableCell>
          </TableRow>
        ) : null}
      </TableBody>
    </Table>
  )
}

function TaskDetailView({ task, onClose }: { task: Task; onClose?: () => void }) {
  const toast = useToast()
  const { confirm } = useConfirm()
  const agents = useAgents()
  const status = taskStatusView(task)
  const cancelPending = isCancelRequested(task)
  const terminal = isTerminalStatus(task.status)
  // Archived tasks are terminal, so the action bar below never renders for
  // them — the cancel button's archived guard is belt-and-braces (the daemon
  // already refuses a non-terminal archive with 409), not the primary
  // defence. The row only appears here while the archive push is in flight —
  // the store drops it right after and the pane falls back to the empty
  // state (D8).

  const [steerText, setSteerText] = useState('')
  const [cancelling, setCancelling] = useState(false)
  const [sending, setSending] = useState(false)

  // Reset steer input when switching tasks.
  useEffect(() => {
    setSteerText('')
  }, [task.id])

  const agentsById = new Map(agents.map((a) => [a.id, { name: a.name }]))
  // Owning issue, if this task is a run of one (issue_id is null for plain tasks).
  const issue = useIssue(task.issue_id ?? null)
  // Owning project: the name from the store (global frames carry all
  // workspaces' rows), falling back to the raw id when the row is unknown.
  const project = useProject(task.project_id ?? null)

  const handleCancel = (): void => {
    void confirm({
      title: '取消任务？',
      description: summarize(task.prompt),
      confirmText: '取消任务',
      danger: true,
    }).then((ok: boolean) => {
      if (!ok) return
      setCancelling(true)
      getApi()
        .cancelTask(task.id)
        .then(() => {
          // No optimistic update — wait for the WS push of cancel_requested_at / terminal state.
        })
        .catch((err: unknown) => {
          toast.error(err instanceof Error ? err.message : '取消失败')
        })
        .finally(() => setCancelling(false))
    })
  }

  // ChatComposer hands over the trimmed text; re-trim and re-guard against a
  // double submit — ChatComposer's busy state swaps the button but does NOT
  // block Enter, so rapid Enter presses could otherwise fire steerTask twice.
  const handleSteer = (text: string): void => {
    const trimmed = text.trim()
    if (trimmed === '' || sending) return
    setSending(true)
    getApi()
      .steerTask(task.id, trimmed)
      .then(() => {
        toast.success('已发送')
        setSteerText('')
      })
      .catch((err: unknown) => {
        toast.error(err instanceof Error ? err.message : '发送失败')
      })
      .finally(() => setSending(false))
  }

  const resultValue = task.result
  const usageRows = parseUsage(resultValue)

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Header */}
      <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <StatusDot state={status.dot} label={status.label} />
            <span className="text-sm font-medium text-fg">{status.label}</span>
            <Badge variant={status.badge}>{task.id.slice(0, 8)}</Badge>
            {cancelPending ? <Badge variant="warning">取消中</Badge> : null}
          </div>
          <p className="mt-1 truncate text-xs text-fg-subtle" title={task.prompt}>
            {summarize(task.prompt)}
          </p>
        </div>
        {onClose ? (
          <IconButton aria-label="关闭详情" onClick={onClose}>
            <IconX size={14} />
          </IconButton>
        ) : null}
      </div>

      {/* Scrollable body */}
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
        {task.error ? (
          <Banner tone="danger">
            <span className="flex items-start gap-2">
              <IconAlertTriangle size={16} className="mt-0.5 shrink-0" />
              <span className="break-words whitespace-pre-wrap">{task.error}</span>
            </span>
          </Banner>
        ) : null}
        {task.archived ? (
          <Banner tone="info" data-testid="task-archived-banner">
            该任务已归档
          </Banner>
        ) : null}
        {task.status === 'failed' ? <FailureBanner task={task} /> : null}

        <dl className="divide-y divide-border">
          <MetaRow label="Prompt">
            <Markdown content={task.prompt} />
          </MetaRow>
          {issue !== null || task.issue_id ? (
            <MetaRow label="Issue">
              <button
                type="button"
                className="text-left text-accent underline-offset-2 hover:underline"
                onClick={() => task.issue_id && realtimeStore.openIssue(task.issue_id)}
              >
                {issue !== null ? issue.title : `issue ${(task.issue_id ?? '').slice(0, 8)}`}
              </button>
            </MetaRow>
          ) : null}
          <MetaRow label="项目">
            <span className="font-mono text-xs">{project?.name ?? task.project_id}</span>
          </MetaRow>
          <MetaRow label="Agent">
            {agentDisplayName(task, agentsById)}
            <span className="ml-2 font-mono text-xs text-fg-subtle">{task.agent_id}</span>
          </MetaRow>
          <MetaRow label="模型">
            {task.model ? (
              <span className="font-mono text-xs">{task.model}</span>
            ) : (
              <span className="text-fg-muted">agent 默认</span>
            )}
            {task.thinking_level ? (
              <span className="ml-2 font-mono text-xs text-fg-muted">thinking: {task.thinking_level}</span>
            ) : null}
          </MetaRow>
          <MetaRow label="cwd">
            <span className="font-mono text-xs">{task.cwd}</span>
          </MetaRow>
          <MetaRow label="执行目录">
            {task.work_dir ? <span className="font-mono text-xs">{task.work_dir}</span> : <span className="text-fg-muted">—</span>}
          </MetaRow>
          <MetaRow label="尝试">
            {task.attempt} / {task.max_attempts}
          </MetaRow>
          {task.context_files && task.context_files.length > 0 ? (
            <MetaRow label="上下文文件">
              <ul className="flex flex-col gap-1">
                {task.context_files.map((f) => (
                  <li key={f.path} className="font-mono text-xs">
                    {f.path}
                    <span className="ml-2 text-fg-subtle">{formatBytes(f.size)}</span>
                  </li>
                ))}
              </ul>
              <span className="text-xs text-fg-subtle">任务开始前写入 {task.cwd}/.nontica/context/，agent 按需读取。</span>
            </MetaRow>
          ) : null}
          {usageRows.length > 0 ? (
            <MetaRow label="用量">
              <div className="flex flex-col gap-2">
                <UsageTable rows={usageRows} />
                <span className="text-xs text-fg-subtle">
                  cache_read / cache_write 是提示缓存命中与写入的 token，多数 provider 按更低价格计费。
                </span>
              </div>
            </MetaRow>
          ) : null}
          {resultValue !== null && resultValue !== undefined ? (
            <MetaRow label="结果">
              <Disclosure summary="查看结果 JSON" variant="plain">
                <JsonView value={resultValue} maxHeight="16rem" />
              </Disclosure>
            </MetaRow>
          ) : null}
        </dl>

        {/* Timeline */}
        <div className="mt-4">
          <h3 className="mb-2 text-xs font-medium text-fg-subtle">时间线</h3>
          <div className="space-y-1.5 border-l border-border pl-4">
            {timelineEntries(task).map((entry) => (
              <div key={entry.label} className="relative flex items-baseline gap-3 text-xs">
                <span className="absolute -left-[21px] top-1 h-1.5 w-1.5 rounded-full bg-border-strong" />
                <span className="w-28 shrink-0 text-fg-subtle">{entry.label}</span>
                {entry.at ? (
                  <span className="font-mono text-fg-muted">{formatAbsoluteTime(entry.at)}</span>
                ) : (
                  <span className="text-fg-subtle">—</span>
                )}
              </div>
            ))}
          </div>
        </div>

        {/* Message stream */}
        <div className="mt-6">
          <h3 className="mb-2 text-xs font-medium text-fg-subtle">消息流</h3>
          <MessageStream taskId={task.id} streaming={task.status === 'running'} running={task.status === 'running'} />
        </div>
      </div>

      {/* Action bar */}
      {!terminal ? (
        <div className="flex items-start gap-2 border-t border-border px-5 py-3">
          <Button
            variant="danger-text"
            size="sm"
            loading={cancelling || cancelPending}
            disabled={cancelPending || task.archived}
            onClick={handleCancel}
          >
            {cancelPending ? '取消中…' : '取消任务'}
          </Button>
          {task.status === 'running' ? (
            <div className="ml-auto flex min-w-0 flex-1 items-start">
              <ChatComposer
                value={steerText}
                onValueChange={setSteerText}
                onSubmit={handleSteer}
                busy={sending}
                placeholder="补充指示，Enter 发送"
                hint="Enter 发送 · Shift+Enter 换行"
                labels={{ send: '发送', stop: '发送中' }}
              />
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

function summarize(text: string): string {
  const line = text.split('\n', 1)[0] ?? ''
  return line.length > 60 ? line.slice(0, 60) + '…' : line
}

export function TaskDetail({ task, onClose }: TaskDetailProps) {
  if (task === null) {
    return (
      <div className="flex min-h-0 flex-1 items-center justify-center p-6">
        <span className="text-sm text-fg-subtle">选择一个任务查看详情</span>
      </div>
    )
  }
  return <TaskDetailView task={task} onClose={onClose} />
}
