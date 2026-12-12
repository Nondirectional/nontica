// Conversation list (chat view, left pane): every unarchived conversation of
// the current workspace, most recently active first. Rows show the title and
// the live status of the active turn (if any); hovering a row reveals its
// end-of-row action (归档 / 恢复). Conversations are NOT part of ui:snapshot:
// ConversationsPage loads them over REST once per workspace and then keeps
// them fresh through ui:conversation pushes.
//
// Grouping + selected row (12-12-conversation-list-selected-group):
// rows are grouped by project (`groupConversations`, groups ordered like
// `useCurrentProjects` → 未知项目 → 工作区), each group header is a local
// `GroupHeader` `<button aria-expanded>` that folds its rows away; the folded
// set is a localStorage preference (`useCollapsedGroups`, per workspace, shared
// by both tabs). The row that is actually
// rendered in the right pane is passed down as `selectedId` (ConversationsPage
// resolves the fallback), so「高亮的那条」and「右边打开的那条」can never drift
// apart — including the auto-open-first-row path where no explicit selection
// exists. Highlight is owned by the row `<button>` itself (kit NavItem
// colours + `aria-current`), never by an `index.css` `[data-*]` rule.
//
// Multi-select (12-02-archive-bulk): 活跃 / 已归档 tabs; a header toggle in
// ConversationsPage enters select mode and rows render a leading Checkbox
// inside their <li>. Bulk archive / restore runs Promise.allSettled loops
// against the REST API and never writes the store optimistically — rows
// leave / re-enter via the per-row ui:conversation frames, and every such
// frame bumps the conversations revision the 已归档 tab refetches on.
// There is no per-row status gate on 活跃: the server 409s a busy
// conversation and the summary toast reports the skips.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Button,
  Checkbox,
  EmptyState,
  IconChevronDown,
  IconArrowUp,
  IconInbox,
  IconPlus,
  IconButton,
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
  useToast,
} from '@non/ui'
import type { Conversation } from '../../../../shared/protocol'
import { ApiError, getApi } from '../../api/client'
import {
  useActiveConversationTurn,
  useConversations,
  useConversationsRevision,
  useCurrentProjects,
  useCurrentWorkspaceId,
  useSnapshotRevision,
} from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { BulkActionBar, useBulkSelection } from '../shared/bulk-selection'
import { taskStatusView } from '../tasks/task-status'
import { COLLAPSED_GROUPS_KEY, groupConversations } from './conversation-groups'
import { useCollapsedGroups } from './useCollapsedGroups'

type ConversationFilter = 'active' | 'archived'

const CONVERSATION_FILTER_OPTIONS: { value: ConversationFilter; label: string }[] = [
  { value: 'active', label: '活跃' },
  { value: 'archived', label: '已归档' },
]

/** 已归档 tab's data source: REST (listConversations archived=1). Refetched on
 *  mount, workspace change, snapshot revisions and every ui:conversation frame
 *  (archive / restore / rename / turn end all bump the conversations revision,
 *  so the tab is never stale). Rows are keyed to the workspace: switching
 *  workspaces drops the previous workspace's rows at once and shows 正在加载…
 *  again, while a refetch inside the same workspace keeps the current rows on
 *  screen (a failed refetch toasts without clearing them). The cancel guard
 *  covers unmount and superseded requests. */
function useArchivedConversations(
  workspaceId: string | null,
  snapshotRevision: number,
  conversationsRevision: number,
): {
  rows: Conversation[]
  loading: boolean
} {
  const toast = useToast()
  // `loaded` is scoped to the workspace the rows belong to: `rows`/`loaded`
  // keep their last value across a workspace switch so the request in flight
  // for the new workspace never shows the old workspace's rows.
  const [state, setState] = useState<{ workspaceId: string | null; rows: Conversation[]; loaded: boolean }>({
    workspaceId,
    rows: [],
    loaded: false,
  })
  const current = state.workspaceId === workspaceId
  useEffect(() => {
    if (workspaceId === null) return
    let cancelled = false
    // Only the very first load (per workspace) shows 正在加载…; every later
    // refetch (a ui:conversation frame, a snapshot) swaps the rows in silently
    // so the list never flashes to a spinner or an empty state. The same holds
    // for a failed refetch: whatever the user is looking at stays on screen and
    // only the toast reports the error. A failed first load has nothing to
    // keep and falls back to the empty state.
    const isFirstLoad = !state.loaded || state.workspaceId !== workspaceId
    getApi()
      .listConversations(undefined, { archived: true, limit: 200 })
      .then((loadedRows) => {
        if (cancelled) return
        setState({ workspaceId, rows: loadedRows, loaded: true })
      })
      .catch((err: unknown) => {
        if (cancelled) return
        setState((prev) => ({
          workspaceId,
          rows: isFirstLoad ? [] : prev.rows,
          loaded: true,
        }))
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '加载已归档对话失败')
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- toast identity is stable
  }, [workspaceId, snapshotRevision, conversationsRevision])
  return { rows: current ? state.rows : EMPTY_ROWS, loading: !current || !state.loaded }
}

const EMPTY_ROWS: Conversation[] = []

interface ConversationListProps {
  onNewConversation: () => void
  /** Multi-select mode is owned above (ConversationsPage's header IconButton). */
  selecting: boolean
  onToggleSelecting: () => void
  /** The conversation actually rendered in the right pane (fallback resolved
   *  by ConversationsPage) — the single source of the row highlight. */
  selectedId: string | null
}

export function ConversationList({ onNewConversation, selecting, onToggleSelecting, selectedId }: ConversationListProps) {
  const [filter, setFilter] = useState<ConversationFilter>('active')
  const toast = useToast()
  const workspaceId = useCurrentWorkspaceId()
  const projects = useCurrentProjects()
  const snapshotRevision = useSnapshotRevision()
  const conversationsRevision = useConversationsRevision()
  const conversations = useConversations()
  // The fold set is scoped to the workspace: the 工作区 / 未知项目 group keys
  // carry no workspace id, so a shared key would fold workspace B's 工作区
  // group just because it was folded in A.
  const collapsedGroups = useCollapsedGroups(
    workspaceId === null ? COLLAPSED_GROUPS_KEY : `${COLLAPSED_GROUPS_KEY}.${workspaceId}`,
  )
  const archived = useArchivedConversations(workspaceId, snapshotRevision, conversationsRevision)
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
  // Groups are derived from the visible (tab-filtered) rows.
  const groups = useMemo(() => groupConversations(visible, projects), [visible, projects])
  // The right pane keeps rendering the open conversation even when its group is
  // folded (folding is a left-pane preference, never a selection reset), so a
  // new selection must unfold the group holding it — otherwise a page load or
  // the post-archive fallback leaves「右边开着一条，左边一条都没高亮」, the exact
  // symptom this task fixes. Keyed on the selection alone: re-running on every
  // group/fold change would fight the user, who may fold the group of the open
  // conversation afterwards.
  const latest = useRef({ groups, collapsedGroups })
  latest.current = { groups, collapsedGroups }
  useEffect(() => {
    if (selectedId === null) return
    const current = latest.current
    const group = current.groups.find((candidate) => candidate.rows.some((row) => row.id === selectedId))
    if (group !== undefined && current.collapsedGroups.isCollapsed(group.key)) current.collapsedGroups.toggle(group.key)
  }, [selectedId])

  // Bulk actions reach the rows the user can actually SEE (12-12): 全选 / 共 N 项 /
  // 归档 all key on the unfolded rows, so a batch archive can never touch a row
  // hidden inside a folded group — archiving is not undoable, and「全选」meaning
  // 「all of it, including what you cannot see」is the wrong trade here. A row
  // stays checked across a fold (the Set is untouched); it simply stops counting
  // and stops being acted on until its group is unfolded again.
  const selectableRows = useMemo(
    () => groups.filter((group) => !collapsedGroups.isCollapsed(group.key)).flatMap((group) => group.rows),
    [groups, collapsedGroups],
  )
  // Bulk actions must operate on the CHECKED rows only — the full visible set
  // would archive conversations the user never ticked (review blocker).
  const checkedRows = useMemo(
    () => selectableRows.filter((c) => bulk.isSelected(c.id)),
    [selectableRows, bulk],
  )
  const selectedCount = checkedRows.length
  const allSelected = selectableRows.length > 0 && selectedCount === selectableRows.length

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
            total={selectableRows.length}
            allSelected={allSelected}
            onToggleSelectAll={() => (allSelected ? bulk.clear() : bulk.selectAll(selectableRows.map((c) => c.id)))}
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
          groups.map((group) => {
            const collapsed = collapsedGroups.isCollapsed(group.key)
            return (
              <div key={group.key} data-conversation-group={group.key} className="pt-1">
                <GroupHeader
                  groupKey={group.key}
                  title={group.title}
                  count={group.rows.length}
                  collapsed={collapsed}
                  onToggle={() => collapsedGroups.toggle(group.key)}
                />
                {collapsed ? null : (
                  <ul id={groupListId(group.key)} className="divide-y divide-border" aria-label={`${group.title} 的对话`}>
                    {group.rows.map((conversation) => {
                      const selected = conversation.id === selectedId
                      return (
                        <li
                          key={conversation.id}
                          data-conversation-selected={selected || undefined}
                          className={'group flex items-center ' + (selecting ? 'gap-2 py-1.5' : 'gap-1')}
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
                          {selecting ? null : <RowActionIcon filter={filter} conversation={conversation} />}
                        </li>
                      )
                    })}
                  </ul>
                )}
              </div>
            )
          })
        )}
      </div>
    </div>
  )
}

/** DOM id of a group's list, so the header can point at it with aria-controls.
 *  Group keys are `project:<uuid>` / `unknown` / `workspace` — safe in an id. */
function groupListId(key: string): string {
  return `conversation-group-${key}`
}

/** Foldable group header (12-12): a plain `<button aria-expanded>` instead of
 *  the kit `Disclosure`, because a folded group must actually stop rendering
 *  its rows — a closed `<details>` keeps them in the DOM (invisible to a
 *  browser, still queryable everywhere else). The chevron is the fold cue and
 *  the count stays visible while folded, so the user can see what is hidden. */
function GroupHeader({
  groupKey,
  title,
  count,
  collapsed,
  onToggle,
}: {
  groupKey: string
  title: string
  count: number
  collapsed: boolean
  onToggle: () => void
}) {
  return (
    <button
      type="button"
      aria-expanded={!collapsed}
      aria-controls={collapsed ? undefined : groupListId(groupKey)}
      className="flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs font-medium text-fg-muted transition-colors hover:bg-surface-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft"
      onClick={onToggle}
    >
      <IconChevronDown
        size={12}
        className={'shrink-0 text-fg-subtle transition-transform ' + (collapsed ? '-rotate-90' : '')}
      />
      <span className="min-w-0 flex-1 truncate">{title}</span>
      <span className="shrink-0 text-fg-subtle">{count}</span>
    </button>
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
  // The project badge is gone (12-12): the group header carries the project
  // name now, so a per-row 「工作区 / 对话」 badge would be noise. The row is
  // classed like the kit's NavItem and owns its own highlight (aria-current),
  // per §Styling rules → 「Light sidebar lists」.
  return (
    <button
      type="button"
      data-task-selected={selected || undefined}
      aria-current={selected ? 'true' : undefined}
      className={
        '-my-1 flex min-w-0 flex-1 items-center gap-2 rounded-md px-2 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft ' +
        // Selected: accent tint + a 2px accent bar drawn as an inset shadow (an
        // inset box-shadow rather than a border/pseudo element so the row never
        // shifts width or height between states).
        (selected
          ? 'bg-accent-soft text-accent shadow-[inset_2px_0_0_var(--accent)]'
          : 'text-fg-muted hover:bg-surface-hover hover:text-fg')
      }
      onClick={() => onSelect(conversation.id)}
    >
      {status !== null ? (
        <span className="flex shrink-0 items-center gap-1 text-xs">
          <StatusDot state={status.dot} label={status.label} />
          {status.label}
        </span>
      ) : null}
      <span className="min-w-0 flex-1 truncate text-sm" title={conversation.title}>
        {conversation.title === '' ? '新对话' : conversation.title}
      </span>
    </button>
  )
}

/** End-of-row hover action (12-04-row-hover-archive-cancel-button): 归档 on
 *  the 活跃 tab, 恢复 on 已归档; never rendered in multi-select mode (the
 *  Checkbox would sit right next to it). No confirm dialog and no optimistic
 *  write — archive and restore both land as a ui:conversation frame, which
 *  bumps the conversations revision and makes the 已归档 tab refetch at once
 *  (the same path the bulk loop uses). */
function RowActionIcon({ filter, conversation }: { filter: ConversationFilter; conversation: Conversation }) {
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const archiving = filter === 'active'
  const act = (): void => {
    if (busy) return
    setBusy(true)
    const call = archiving
      ? getApi().archiveConversation(conversation.id)
      : getApi().restoreConversation(conversation.id)
    call
      .then(() => toast.success(archiving ? '已归档' : '已恢复'))
      .catch((err: unknown) => {
        toast.error(
          err instanceof ApiError ? err.message : err instanceof Error ? err.message : archiving ? '归档失败' : '恢复失败',
        )
      })
      .finally(() => setBusy(false))
  }
  return (
    <IconButton
      size="sm"
      title={archiving ? '归档对话' : '恢复对话'}
      aria-label={archiving ? '归档对话' : '恢复对话'}
      disabled={busy}
      className="shrink-0 opacity-0 transition-opacity group-hover:opacity-100"
      onClick={act}
    >
      {archiving ? <IconInbox size={14} /> : <IconArrowUp size={14} />}
    </IconButton>
  )
}
