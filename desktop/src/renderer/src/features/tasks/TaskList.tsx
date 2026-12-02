// Task list panel (3.1): filter tabs + a single-column light list. Each row
// is a full-width <button> — a StatusDot first, then the prompt summary
// (single line, truncated). The dropped DataTable columns (status text /
// agent / created time / #attempt) live in the row's title attribute; the
// selected row carries its own aria-current + highlight classes (no
// DataTable, no index.css :has() hack). The page title / "new task" action
// live in the shell's PanelHeader (components/shell); this component is only
// the panel body.
//
// Multi-select (12-02-archive-bulk): a header toggle enters select mode;
// rows then render a leading Checkbox inside their <li>. Bulk archive /
// restore runs Promise.allSettled loops against the REST API and never
// writes the store optimistically — rows leave / re-enter via the per-row
// ui:task frames. The 已归档 tab has its own REST data source (listTasks
// archived=1), refetched on workspace change + snapshot revisions.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Button,
  Checkbox,
  EmptyState,
  IconPlus,
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
  useToast,
} from '@non/ui'
import type { Task } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentWorkspaceId, useSnapshotRevision, useTasks } from '../../store/hooks'
import { BulkActionBar, useBulkSelection } from '../shared/bulk-selection'
import { agentDisplayName, summarizePrompt } from './prompt-summary'
import { TASK_FILTER_OPTIONS, filterTasks, isTaskSelectable, taskStatusView } from './task-status'
import type { TaskFilter } from './task-status'
import { formatAbsoluteTime } from './relative-time'

interface TaskListProps {
  selectedTaskId: string | null
  onSelect: (taskId: string) => void
  onNewTask: () => void
  /** Multi-select mode is owned above (App's header IconButton). */
  selecting: boolean
  onToggleSelecting: () => void
}

/** Hover title: the columns the light list dropped (status / agent /
 *  #attempt / created time) stay reachable here. */
function rowTitle(task: Task, agentsById: Map<string, { name: string }>): string {
  const parts: string[] = [taskStatusView(task).label, agentDisplayName(task, agentsById)]
  if (task.attempt > 1) parts.push(`#${task.attempt}`)
  parts.push(formatAbsoluteTime(task.created_at))
  return parts.join(' · ')
}

/** One light row: status dot, then the prompt summary. The selected row
 *  highlights itself (aria-current + accent classes) — no row-level CSS.
 *  In select mode the <li> leads with a Checkbox; the button stays as-is so
 *  the row keeps its keyboard / aria behaviour and existing tests pass. */
function TaskRow({
  task,
  selected,
  onSelect,
  agentsById,
  selecting,
  selectable,
  checked,
  onToggle,
}: {
  task: Task
  selected: boolean
  onSelect: (taskId: string) => void
  agentsById: Map<string, { name: string }>
  selecting: boolean
  selectable: boolean
  checked: boolean
  onToggle: (taskId: string) => void
}) {
  const status = taskStatusView(task)
  return (
    <>
      {selecting ? (
        <Checkbox
          checked={checked}
          disabled={!selectable}
          aria-label={`选择任务 ${summarizePrompt(task.prompt)}`}
          onCheckedChange={() => onToggle(task.id)}
        />
      ) : null}
      <button
        type="button"
        aria-current={selected ? 'true' : undefined}
        data-task-selected={selected || undefined}
        title={rowTitle(task, agentsById)}
        onClick={() => onSelect(task.id)}
        className={
          'flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft ' +
          (selected ? 'bg-accent-soft text-accent' : 'text-fg-muted hover:bg-surface-hover hover:text-fg')
        }
      >
        <StatusDot state={status.dot} label={status.label} />
        <span className="min-w-0 flex-1 truncate">{summarizePrompt(task.prompt)}</span>
      </button>
    </>
  )
}

/** Empty-state action: opens the new-task dialog (same handler as the header button). */
function EmptyNewTaskButton({ onNewTask }: { onNewTask: () => void }) {
  return (
    <Button variant="secondary" size="sm" onClick={onNewTask}>
      <IconPlus size={14} />
      新建任务
    </Button>
  )
}

/** 已归档 tab's data source: REST (listTasks archived=1), not the active
 *  store map. Refetched on workspace change + snapshot revisions
 *  (reconnect convergence); the cancel guard covers unmount and switches. */
function useArchivedTasks(): { rows: Task[]; loading: boolean } {
  const toast = useToast()
  const workspaceId = useCurrentWorkspaceId()
  const snapshotRevision = useSnapshotRevision()
  const [rows, setRows] = useState<Task[] | null>(null)
  useEffect(() => {
    if (workspaceId === null) return
    let cancelled = false
    setRows(null)
    getApi()
      .listTasks({ archived: true, limit: 200 })
      .then((loaded) => {
        if (!cancelled) setRows(loaded)
      })
      .catch((err: unknown) => {
        if (cancelled) return
        setRows([])
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '加载已归档任务失败')
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- toast identity is stable
  }, [workspaceId, snapshotRevision])
  return { rows: rows ?? [], loading: rows === null }
}

export function TaskList({ selectedTaskId, onSelect, onNewTask, selecting, onToggleSelecting }: TaskListProps) {
  const [filter, setFilter] = useState<TaskFilter>('all')
  const toast = useToast()
  const agents = useAgents()
  const allTasks = useTasks()
  const archived = useArchivedTasks()
  const bulk = useBulkSelection<string>()
  const [busy, setBusy] = useState(false)
  const agentsById = useMemo(
    () => new Map(agents.map((a) => [a.id, { name: a.name }])) as Map<string, { name: string }>,
    [agents],
  )
  // Conversation turns belong to the chat view; the server already hides them
  // from the snapshot and the list, this is the defensive twin.
  const tasks = useMemo(
    () => filterTasks(allTasks.filter((t) => t.conversation_id == null), filter),
    [allTasks, filter],
  )
  // Radix fires onValueChange twice for one pointer activation (focus
  // activation fires synchronously inside the mousedown handler before the
  // mousedown activation itself) — dedupe so the guarded mode-flag toggle
  // below flips exactly once.
  const lastFilterRef = useRef<TaskFilter>(filter)
  const onArchivedTab = filter === 'archived'
  const visibleRows = onArchivedTab ? archived.rows : tasks

  const selectableRows = useMemo(
    () => visibleRows.filter((t) => isTaskSelectable(t, filter)),
    [visibleRows, filter],
  )
  // Bulk actions must operate on the CHECKED rows only — the full selectable
  // set would archive rows the user never ticked (review blocker).
  const checkedRows = useMemo(
    () => selectableRows.filter((t) => bulk.isSelected(t.id)),
    [selectableRows, bulk],
  )
  const selectedCount = checkedRows.length
  const allSelected = selectableRows.length > 0 && selectedCount === selectableRows.length

  const runBulk = useCallback(
    async (
      rows: readonly Task[],
      action: (id: string) => Promise<unknown>,
      verb: string,
      doneLabel: string,
    ) => {
      if (rows.length === 0) return
      setBusy(true)
      try {
        const results = await Promise.allSettled(rows.map((t) => action(t.id)))
        const ok = results.filter((r) => r.status === 'fulfilled').length
        const fail = results.length - ok
        if (fail > 0) toast.warning(`${verb} ${ok} 条，跳过 ${fail} 条`)
        else toast.success(`${doneLabel} ${ok} 条`)
        bulk.exit()
        onToggleSelecting()
      } finally {
        setBusy(false)
      }
    },
    [toast, onToggleSelecting],
  )

  const onBulkAction = useCallback(() => {
    if (onArchivedTab) {
      void runBulk(checkedRows, (id) => getApi().restoreTask(id), '恢复', '已恢复')
    } else {
      void runBulk(checkedRows, (id) => getApi().archiveTask(id), '归档', '已归档')
    }
  }, [onArchivedTab, checkedRows, runBulk])

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Tabs
        value={filter}
        onValueChange={(v) => {
          const next = v as TaskFilter
          if (next === lastFilterRef.current) return
          lastFilterRef.current = next
          // Switching tabs leaves multi-select: drop the selection and
          // release the parent-owned mode flag (guarded — the toggle above
          // is a bare flip and must not ENTER select mode on a plain tab
          // switch).
          bulk.exit()
          if (selecting) onToggleSelecting()
          setFilter(next)
        }}
      >
        <TabsList className="mx-4 mt-3 self-start border-border bg-transparent">
          {TASK_FILTER_OPTIONS.map((option) => (
            <TabsTrigger key={option.value} value={option.value}>
              {option.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      {selecting ? (
        <div className="px-4 pt-2">
          <BulkActionBar
            count={selectedCount}
            total={selectableRows.length}
            allSelected={allSelected}
            onToggleSelectAll={() =>
              allSelected ? bulk.clear() : bulk.selectAll(selectableRows.map((t) => t.id))
            }
            actionLabel={onArchivedTab ? `恢复 (${selectedCount})` : `归档 (${selectedCount})`}
            onAction={onBulkAction}
            onCancel={onToggleSelecting}
            busy={busy}
          />
        </div>
      ) : null}
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        {onArchivedTab && archived.loading ? (
          <p className="px-2 py-4 text-xs text-fg-muted">正在加载…</p>
        ) : visibleRows.length === 0 ? (
          onArchivedTab ? (
            <EmptyState title="没有已归档的任务" description="归档的任务会出现在这里" />
          ) : (
            <EmptyState
              title="还没有任务"
              description="创建一个任务，交给 agent 执行"
              action={<EmptyNewTaskButton onNewTask={onNewTask} />}
            />
          )
        ) : (
          <ul className="flex flex-col gap-0.5" aria-label="任务列表">
            {visibleRows.map((task) => (
              <li key={task.id} className={selecting ? 'flex items-center gap-2 px-1' : undefined}>
                <TaskRow
                  task={task}
                  selected={task.id === selectedTaskId}
                  onSelect={onSelect}
                  agentsById={agentsById}
                  selecting={selecting}
                  selectable={isTaskSelectable(task, filter)}
                  checked={bulk.isSelected(task.id)}
                  onToggle={bulk.toggle}
                />
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}
