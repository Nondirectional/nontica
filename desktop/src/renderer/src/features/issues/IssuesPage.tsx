// Issues page (R5): master-detail like the task view, hosted in the shell's
// SidebarPanel (resizable / foldable, pref key nontica.sidebar.issues).
// Left: issue list with status filter tabs (open / in_review / all / done /
// cancelled), each row showing the derived status badge, title and
// latest-run status; hovering a row reveals its end-of-row action (取消 /
// 重新打开). Right: IssueDetail. Issues live in the realtime store
// (ui:snapshot + ui:issue); the latest-run status is read from the task map
// by issue_id.

import { useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import * as ContextMenu from '@radix-ui/react-context-menu'
import {
  Badge,
  Button,
  EmptyState,
  IconArrowUp,
  IconPlus,
  IconX,
  IconButton,
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
  Tooltip,
  useToast,
} from '@non/ui'
import { SidebarCollapsedBar, SidebarPanel } from '../../components/shell/SidebarPanel'
import { useSidebarState } from '../../components/shell/useSidebarState'
import type { Issue, Task } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import { useIssueDetailClosed, useIssues, useSelectedIssueId, useTasks } from '../../store/hooks'
import { realtimeStore, sortIssues } from '../../store/realtime'
import { taskStatusView } from '../tasks/task-status'
import { ISSUE_FILTER_OPTIONS, filterIssues, issueStatusView } from './issue-status'
import type { IssueFilter } from './issue-status'
import { IssueDetail } from './IssueDetail'
import { NewIssueDialog } from './NewIssueDialog'

interface IssueListProps {
  selectedIssueId: string | null
  onSelect: (issueId: string) => void
  onNewIssue: () => void
}

/** Spinning circular-arrow icon shown when issue.auto_run is true. */
function AutoRunIcon() {
  return (
    <Tooltip label="自动推进已开启">
      <span className="inline-flex text-fg-muted">
        <svg
          width={14}
          height={14}
          viewBox="0 0 16 16"
          fill="none"
          stroke="currentColor"
          strokeWidth={1.4}
          strokeLinecap="round"
          strokeLinejoin="round"
          className="animate-nontica-spin-slow motion-reduce:animate-none"
          aria-hidden
        >
          <path d="M2.5 8a5.5 5.5 0 0 1 9.4-3.9" />
          <path d="M13.5 8a5.5 5.5 0 0 1-9.4 3.9" />
          <path d="M12 1.5v3h-3" />
          <path d="M4 14.5v-3h3" />
        </svg>
      </span>
    </Tooltip>
  )
}

/** Row-level context menu wrapper: right-click to toggle auto_run. */
function ToggleRow({ issue, children }: { issue: Issue; children: ReactNode }) {
  const [toggling, setToggling] = useState(false)
  const toast = useToast()
  const next = !(issue.auto_run ?? false)
  const toggle = (): void => {
    if (toggling) return
    setToggling(true)
    getApi()
      .updateIssue(issue.id, { auto_run: next })
      .then(() => toast.success(next ? '已开启自动推进' : '已关闭自动推进'))
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '切换失败')
      })
      .finally(() => setToggling(false))
  }
  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger asChild>
        <div className="group flex items-center gap-2">{children}</div>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content className="z-50 min-w-32 rounded-md border border-border bg-bg p-1 shadow-lg">
          <ContextMenu.Item
            className="cursor-pointer rounded-sm px-2 py-1.5 text-sm text-fg outline-none data-[highlighted]:bg-surface-hover"
            disabled={toggling}
            onSelect={toggle}
          >
            {issue.auto_run ? '关闭自动推进' : '开启自动推进'}
          </ContextMenu.Item>
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}

/** End-of-row hover action (12-04-row-hover-archive-cancel-button): 取消 for
 *  non-terminal issues, 重新打开 for cancelled ones, nothing for done (its
 *  transitions live in the detail header). No confirm dialog (the actions are
 *  reversible) and no optimistic write — the server's ui:issue frame drives
 *  the row. Debounce pattern mirrors ToggleRow.toggle. */
function RowActionIcon({ issue }: { issue: Issue }) {
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  if (issue.status === 'done') return null
  const cancelled = issue.status === 'cancelled'
  const act = (): void => {
    if (busy) return
    setBusy(true)
    getApi()
      .updateIssue(issue.id, { status: cancelled ? 'open' : 'cancelled' })
      .then(() => toast.success(cancelled ? '已重新打开' : '已取消 issue'))
      .catch((err: unknown) => {
        toast.error(
          err instanceof ApiError ? err.message : err instanceof Error ? err.message : cancelled ? '重新打开失败' : '取消失败',
        )
      })
      .finally(() => setBusy(false))
  }
  return (
    <IconButton
      size="sm"
      title={cancelled ? '重新打开' : '取消 issue'}
      aria-label={cancelled ? '重新打开' : '取消 issue'}
      disabled={busy}
      className="shrink-0 opacity-0 transition-opacity group-hover:opacity-100"
      onClick={act}
    >
      {cancelled ? <IconArrowUp size={14} /> : <IconX size={14} />}
    </IconButton>
  )
}

/** The newest run of an issue from the task map (runs carry issue_id). */
export function latestRunOf(issueId: string, tasks: Task[]): Task | undefined {
  let latest: Task | undefined
  for (const task of tasks) {
    if (task.issue_id !== issueId) continue
    if (latest === undefined || task.created_at > latest.created_at) latest = task
  }
  return latest
}

function SelectCell({
  issue,
  selected,
  onSelect,
  className,
  children,
}: {
  issue: Issue
  selected: boolean
  onSelect: (issueId: string) => void
  className?: string
  children: ReactNode
}) {
  return (
    <button
      type="button"
      data-task-selected={selected || undefined}
      // The row owns its highlight (kit NavItem colours, aria-current) — same
      // shape as the conversation rows since 12-12; the `data-*` attribute is
      // only a test anchor (no index.css `[data-*]` rule exists).
      aria-current={selected ? 'true' : undefined}
      className={
        '-my-1 flex items-center gap-2 rounded-md px-2 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft ' +
        // Same selected treatment as the conversation rows: accent tint + a 2px
        // accent bar as an inset shadow (no width/height shift between states).
        (selected
          ? 'bg-accent-soft text-accent shadow-[inset_2px_0_0_var(--accent)]'
          : 'text-fg-muted hover:bg-surface-hover hover:text-fg') +
        ' ' +
        (className ?? 'w-full')
      }
      onClick={() => onSelect(issue.id)}
    >
      {children}
    </button>
  )
}

function IssueList({ selectedIssueId, onSelect, onNewIssue }: IssueListProps) {
  const [filter, setFilter] = useState<IssueFilter>('open')
  const issues = useIssues()
  const tasks = useTasks()
  const visible = useMemo(() => filterIssues(issues, filter), [issues, filter])

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Tabs value={filter} onValueChange={(v) => setFilter(v as IssueFilter)}>
        <TabsList className="mx-4 mt-3 self-start bg-transparent">
          {ISSUE_FILTER_OPTIONS.map((option) => (
            <TabsTrigger key={option.value} value={option.value}>
              {option.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2" data-issue-selected-id={selectedIssueId ?? undefined}>
        {visible.length === 0 ? (
          <EmptyState
            title="没有符合条件的 issue"
            description="新建一个 issue，再发起第一次 run"
            action={
              <Button variant="primary" size="sm" onClick={onNewIssue}>
                <IconPlus size={14} />
                新建第一个 issue
              </Button>
            }
          />
        ) : (
          <ul className="divide-y divide-border" aria-label="issue 列表">
            {visible.map((issue) => {
              const status = issueStatusView(issue.status)
              const run = latestRunOf(issue.id, tasks)
              const runStatus = run !== undefined ? taskStatusView(run) : null
              return (
                <li key={issue.id} data-issue-selected={issue.id === selectedIssueId || undefined}>
                  <ToggleRow issue={issue}>
                    <SelectCell issue={issue} selected={issue.id === selectedIssueId} onSelect={onSelect} className="min-w-0 flex-1">
                      <Badge variant={status.badge} dot>
                        {status.label}
                      </Badge>
                      <span className="min-w-0 flex-1 truncate text-sm" title={issue.title}>
                        {issue.title}
                      </span>
                      {runStatus !== null ? (
                        <span className="flex shrink-0 items-center gap-1 text-xs">
                          <StatusDot state={runStatus.dot} label={runStatus.label} />
                          {runStatus.label}
                        </span>
                      ) : (
                        <span className="shrink-0 text-xs text-fg-subtle">尚无 run</span>
                      )}
                    </SelectCell>
                    <RowActionIcon issue={issue} />
                    {issue.auto_run && <AutoRunIcon />}
                  </ToggleRow>
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </div>
  )
}

export function IssuesPage() {
  const issues = useIssues()
  const storeSelectedId = useSelectedIssueId()
  const detailClosed = useIssueDetailClosed()
  const [newIssueOpen, setNewIssueOpen] = useState(false)
  // Explicit close → show the empty pane. Otherwise use the stored selection;
  // when it is missing or points at a row that was deleted, fall back to the
  // first issue so the right pane is never blank after a delete.
  const fallbackId = useMemo(() => sortIssues(issues)[0]?.id ?? null, [issues])
  const selectedIssueId = detailClosed
    ? null
    : storeSelectedId !== null && issues.some((i) => i.id === storeSelectedId)
      ? storeSelectedId
      : fallbackId
  const selected = useMemo(
    () => issues.find((i) => i.id === selectedIssueId) ?? null,
    [issues, selectedIssueId],
  )

  const sidebar = useSidebarState('nontica.sidebar.issues')
  const newIssueAction = (
    <IconButton aria-label="新建 issue" variant="active" size="md" onClick={() => setNewIssueOpen(true)}>
      <IconPlus />
    </IconButton>
  )

  return (
    <>
      <SidebarPanel state={sidebar} title="Issues" actions={newIssueAction}>
        <IssueList
          selectedIssueId={selectedIssueId}
          onSelect={(id) => realtimeStore.selectIssue(id)}
          onNewIssue={() => setNewIssueOpen(true)}
        />
      </SidebarPanel>
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {sidebar.hidden && <SidebarCollapsedBar state={sidebar} title="Issues" actions={newIssueAction} />}
        {selected !== null ? (
          <IssueDetail key={selected.id} issue={selected} />
        ) : (
          <div className="flex min-h-0 flex-1 items-center justify-center">
            <EmptyState title="选择一个 issue 查看详情" description="在左侧列表中选择 issue，或新建一个" />
          </div>
        )}
      </div>
      <NewIssueDialog open={newIssueOpen} onOpenChange={setNewIssueOpen} />
    </>
  )
}

