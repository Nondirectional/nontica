// Issues page (R5): master-detail like the task view. Left: issue list with
// status filter tabs (open / in_review / all / done), each row showing the
// derived status badge, title, latest-run status and relative time. Right:
// IssueDetail. Issues live in the realtime store (ui:snapshot + ui:issue);
// the latest-run status is read from the task map by issue_id.

import { useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Badge,
  Button,
  EmptyState,
  IconPlus,
  SplitPane,
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@non/ui'
import type { Issue, Task } from '../../../../shared/protocol'
import { useIssueDetailClosed, useIssues, useSelectedIssueId, useTasks } from '../../store/hooks'
import { realtimeStore, sortIssues } from '../../store/realtime'
import { formatAbsoluteTime, formatRelativeTime } from '../tasks/relative-time'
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
  children,
}: {
  issue: Issue
  selected: boolean
  onSelect: (issueId: string) => void
  children: ReactNode
}) {
  return (
    <button
      type="button"
      data-task-selected={selected || undefined}
      className="-my-1 flex w-full items-center gap-2 px-1 py-1 text-left"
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
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <Tabs value={filter} onValueChange={(v) => setFilter(v as IssueFilter)}>
        <TabsList>
          {ISSUE_FILTER_OPTIONS.map((option) => (
            <TabsTrigger key={option.value} value={option.value}>
              {option.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <div className="min-h-0 flex-1 overflow-y-auto" data-issue-selected-id={selectedIssueId ?? undefined}>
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
                  <SelectCell issue={issue} selected={issue.id === selectedIssueId} onSelect={onSelect}>
                    <Badge variant={status.badge} dot>
                      {status.label}
                    </Badge>
                    <span className="min-w-0 flex-1 truncate text-sm text-fg" title={issue.title}>
                      {issue.title}
                    </span>
                    {runStatus !== null ? (
                      <span className="flex shrink-0 items-center gap-1 text-xs text-fg-muted">
                        <StatusDot state={runStatus.dot} label={runStatus.label} />
                        {runStatus.label}
                      </span>
                    ) : (
                      <span className="shrink-0 text-xs text-fg-subtle">尚无 run</span>
                    )}
                    <span
                      className="shrink-0 text-xs text-fg-muted tabular-nums"
                      title={formatAbsoluteTime(issue.updated_at)}
                    >
                      {formatRelativeTime(issue.updated_at)}
                    </span>
                  </SelectCell>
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

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <div className="flex items-center justify-between">
        <div>
          <h2 className="text-base font-semibold">Issues</h2>
          <p className="text-sm text-fg-muted">人写的需求单；每次 run 是 issue 下的一次执行</p>
        </div>
        <Button variant="primary" size="sm" onClick={() => setNewIssueOpen(true)}>
          <IconPlus size={14} />
          新建 issue
        </Button>
      </div>
      <SplitPane
        left={
          <IssueList
            selectedIssueId={selectedIssueId}
            onSelect={(id) => realtimeStore.selectIssue(id)}
            onNewIssue={() => setNewIssueOpen(true)}
          />
        }
        right={
          selected !== null ? (
            <IssueDetail key={selected.id} issue={selected} />
          ) : (
            <div className="flex min-h-0 flex-1 items-center justify-center">
              <EmptyState title="选择一个 issue 查看详情" description="在左侧列表中选择 issue，或新建一个" />
            </div>
          )
        }
        defaultRatio={0.38}
        minRatio={0.25}
        maxRatio={0.6}
      />
      <NewIssueDialog open={newIssueOpen} onOpenChange={setNewIssueOpen} />
    </div>
  )
}

