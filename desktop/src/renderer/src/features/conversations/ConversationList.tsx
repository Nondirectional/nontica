// Conversation list (chat view, left pane): every unarchived conversation of
// the current workspace, most recently active first. Rows show the title,
// the live status of the active turn (if any) and the relative time of the
// last activity. Conversations are NOT part of ui:snapshot: ConversationsPage
// loads them over REST once per workspace and then keeps them fresh through
// ui:conversation pushes.
//
// Multi-select (12-02-archive-bulk): 活跃 / 已归档 tabs; a header toggle in
// ConversationsPage enters select mode and rows render a leading Checkbox
// inside their <li>. Bulk archive / restore runs Promise.allSettled loops
// against the REST API and never writes the store optimistically — rows
// leave / re-enter via the per-row ui:conversation frames. There is no
// per-row status gate on 活跃: the server 409s a busy conversation and the
// summary toast reports the skips.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Badge, Button, Checkbox, EmptyState, IconPlus, StatusDot, Tabs, TabsList, TabsTrigger, useToast } from '@non/ui'
import type { Conversation } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import {
  useActiveConversationTurn,
  useConversations,
  useCurrentWorkspaceId,
  useSelectedConversationId,
  useSnapshotRevision,
} from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { BulkActionBar, useBulkSelection } from '../shared/bulk-selection'
import { formatRelativeTime } from '../tasks/relative-time'
import { taskStatusView } from '../tasks/task-status'

type ConversationFilter = 'active' | 'archived'

const CONVERSATION_FILTER_OPTIONS: { value: ConversationFilter; label: string }[] = [
  { value: 'active', label: '活跃' },
  { value: 'archived', label: '已归档' },
]

/** 已归档 tab's data source: REST (listConversations archived=1). Refetched
 *  on workspace change + snapshot revisions (the page's active list follows
 *  the same cadence); the cancel guard covers unmount and switches. */
function useArchivedConversations(workspaceId: string | null, snapshotRevision: number): {
  rows: Conversation[]
  loading: boolean
} {
  const toast = useToast()
  const [rows, setRows] = useState<Conversation[] | null>(null)
  useEffect(() => {
    if (workspaceId === null) return
    let cancelled = false
    setRows(null)
    getApi()
      .listConversations(undefined, { archived: true, limit: 200 })
      .then((loaded) => {
        if (!cancelled) setRows(loaded)
      })
      .catch((err: unknown) => {
        if (cancelled) return
        setRows([])
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '加载已归档对话失败')
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- toast identity is stable
  }, [workspaceId, snapshotRevision])
  return { rows: rows ?? [], loading: rows === null }
}

interface ConversationListProps {
  onNewConversation: () => void
  /** Multi-select mode is owned above (ConversationsPage's header IconButton). */
  selecting: boolean
  onToggleSelecting: () => void
}

export function ConversationList({ onNewConversation, selecting, onToggleSelecting }: ConversationListProps) {
  const [filter, setFilter] = useState<ConversationFilter>('active')
  const toast = useToast()
  const workspaceId = useCurrentWorkspaceId()
  const snapshotRevision = useSnapshotRevision()
  const conversations = useConversations()
  const selectedId = useSelectedConversationId()
  const archived = useArchivedConversations(workspaceId, snapshotRevision)
  const bulk = useBulkSelection<string>()
  const [busy, setBusy] = useState(false)
  // Radix fires onValueChange twice for one pointer activation (focus
  // activation fires synchronously inside the mousedown handler before the
  // mousedown activation itself) — dedupe so the guarded mode-flag toggle
  // below flips exactly once.
  const lastFilterRef = useRef<ConversationFilter>(filter)
  const visible = useMemo(
    () => (filter === 'active' ? conversations.filter((c) => !c.archived) : archived.rows),
    [conversations, archived.rows, filter],
  )

  // Bulk actions must operate on the CHECKED rows only — the full visible set
  // would archive conversations the user never ticked (review blocker).
  const checkedRows = useMemo(() => visible.filter((c) => bulk.isSelected(c.id)), [visible, bulk])
  const selectedCount = checkedRows.length
  const allSelected = visible.length > 0 && selectedCount === visible.length

  const runBulk = useCallback(
    async (
      rows: readonly Conversation[],
      action: (id: string) => Promise<unknown>,
      verb: string,
      doneLabel: string,
    ) => {
      if (rows.length === 0) return
      setBusy(true)
      try {
        const results = await Promise.allSettled(rows.map((c) => action(c.id)))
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
    if (filter === 'archived') {
      void runBulk(checkedRows, (id) => getApi().restoreConversation(id), '恢复', '已恢复')
    } else {
      void runBulk(checkedRows, (id) => getApi().archiveConversation(id), '归档', '已归档')
    }
  }, [filter, checkedRows, runBulk])

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Tabs
        value={filter}
        onValueChange={(v) => {
          const next = v as ConversationFilter
          if (next === lastFilterRef.current) return
          lastFilterRef.current = next
          // Switching tabs leaves multi-select: drop the selection and
          // release the parent-owned mode flag without re-entering it.
          bulk.exit()
          if (selecting) onToggleSelecting()
          setFilter(next)
        }}
      >
        <TabsList className="mx-2 mt-3 self-start border-border bg-transparent">
          {CONVERSATION_FILTER_OPTIONS.map((option) => (
            <TabsTrigger key={option.value} value={option.value}>
              {option.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      {selecting ? (
        <div className="px-2 pt-2">
          <BulkActionBar
            count={selectedCount}
            total={visible.length}
            allSelected={allSelected}
            onToggleSelectAll={() => (allSelected ? bulk.clear() : bulk.selectAll(visible.map((c) => c.id)))}
            actionLabel={filter === 'archived' ? `恢复 (${selectedCount})` : `归档 (${selectedCount})`}
            onAction={onBulkAction}
            onCancel={onToggleSelecting}
            busy={busy}
          />
        </div>
      ) : null}
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2 pt-2">
        {filter === 'archived' && archived.loading ? (
          <p className="px-2 py-4 text-xs text-fg-muted">正在加载…</p>
        ) : visible.length === 0 ? (
          filter === 'archived' ? (
            <EmptyState title="没有已归档的对话" description="归档的对话会出现在这里" />
          ) : (
            <EmptyState
              title="还没有对话"
              description="在一个项目里或工作区层和 Agent 多轮聊天；聊清楚了可以直接让 Agent 建 issue、新建项目"
              action={
                <Button variant="primary" size="sm" onClick={onNewConversation}>
                  <IconPlus size={14} />
                  新建第一个对话
                </Button>
              }
            />
          )
        ) : (
          <ul className="divide-y divide-border" aria-label="对话列表">
            {visible.map((conversation) => {
              const selected = conversation.id === selectedId
              return (
                <li
                  key={conversation.id}
                  data-conversation-selected={selected || undefined}
                  className={selecting ? 'flex items-center gap-2 py-1.5' : undefined}
                >
                  {selecting ? (
                    <Checkbox
                      checked={bulk.isSelected(conversation.id)}
                      aria-label={`选择对话 ${conversation.title === '' ? '新对话' : conversation.title}`}
                      onCheckedChange={() => bulk.toggle(conversation.id)}
                    />
                  ) : null}
                  <ConversationRow
                    conversation={conversation}
                    selected={selected}
                    onSelect={(id) => realtimeStore.selectConversation(id)}
                  />
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </div>
  )
}

function ConversationRow({
  conversation,
  selected,
  onSelect,
}: {
  conversation: Conversation
  selected: boolean
  onSelect: (conversationId: string) => void
}) {
  const turn = useActiveConversationTurn(conversation.id)
  const status = turn === null ? null : taskStatusView(turn)
  return (
    <button
      type="button"
      data-task-selected={selected || undefined}
      className="-my-1 flex w-full items-center gap-2 px-1 py-1 text-left"
      onClick={() => onSelect(conversation.id)}
    >
      <Badge variant="neutral" dot>
        {conversation.project_id === null ? '工作区' : '对话'}
      </Badge>
      {status !== null ? (
        <span className="flex shrink-0 items-center gap-1 text-xs text-fg-muted">
          <StatusDot state={status.dot} label={status.label} />
          {status.label}
        </span>
      ) : null}
      <span className="min-w-0 flex-1 truncate text-sm text-fg" title={conversation.title}>
        {conversation.title === '' ? '新对话' : conversation.title}
      </span>
      <span className="shrink-0 text-xs text-fg-muted tabular-nums" title={conversation.updated_at}>
        {formatRelativeTime(conversation.updated_at)}
      </span>
    </button>
  )
}
