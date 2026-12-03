// Conversations page (chat view): master-detail inside the shell's
// SidebarPanel — left the conversation list (+ new / multi-select actions),
// right the ConversationView. Conversations are loaded over REST on mount and
// whenever the workspace changes (they are not part of ui:snapshot); later
// changes arrive via the WS ui:conversation push.
//
// Multi-select (12-02-archive-bulk): the header toggle owns only the mode
// flag; the selection set lives in ConversationList (useBulkSelection), and
// the bulk archive/restore loops run there too. The store is never written
// optimistically — the WS layer routes archived ui:conversation frames
// through removeConversationFromList, which clears a matching selection at
// the frame level, and the page's fallback picks the first active row (D8).

import { useCallback, useEffect, useMemo, useState } from 'react'
import { EmptyState, IconCheck, IconPlus, IconButton, useToast } from '@non/ui'
import { SidebarCollapsedBar, SidebarPanel } from '../../components/shell/SidebarPanel'
import { useSidebarState } from '../../components/shell/useSidebarState'
import { ApiError, getApi } from '../../api/client'
import { useConversations, useCurrentProjects, useCurrentWorkspaceId, useSelectedConversationId, useSnapshotRevision } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { ConversationList } from './ConversationList'
import { ConversationView } from './ConversationView'
import { NewConversationDialog } from './NewConversationDialog'

export function ConversationsPage() {
  const toast = useToast()
  const workspaceId = useCurrentWorkspaceId()
  const conversations = useConversations()
  const storeSelectedId = useSelectedConversationId()
  // R3.1 (12-03-issue-as-thread): a conversation is the WORKSPACE-level
  // escape hatch only. When the workspace owns projects, the「新建对话」
  // entries hide and the page points at Issues instead. There is no explicit
  // "selected project" concept in the store, so "inside a project context"
  // is approximated by "the workspace has projects".
  const projects = useCurrentProjects()
  const inProjectContext = projects.length > 0
  const [newOpen, setNewOpen] = useState(false)
  // Multi-select mode: the flag lives here (both header IconButtons render
  // it), the selection set itself lives in ConversationList.
  const [selecting, setSelecting] = useState(false)
  const toggleSelecting = useCallback(() => setSelecting((s) => !s), [])

  // Load the list on workspace change AND after every applied ui:snapshot
  // (initial connect + reconnects): frames broadcast while disconnected were
  // missed, so the HTTP list is the source of truth again. A failure keeps
  // the current rows (the push stream keeps upserting) and toasts once.
  const snapshotRevision = useSnapshotRevision()
  useEffect(() => {
    if (workspaceId === null) return
    let cancelled = false
    getApi()
      .listConversations()
      .then((rows) => {
        if (cancelled || realtimeStore.getCurrentWorkspaceId() !== workspaceId) return
        realtimeStore.setConversations(rows)
      })
      .catch((err: unknown) => {
        if (cancelled) return
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '加载对话列表失败')
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- toast identity is stable
  }, [workspaceId, snapshotRevision])

  // Same fallback rule as the issues page: explicit close → empty pane,
  // otherwise the stored selection, otherwise the first row. An archived
  // row never satisfies the !c.archived guard: the WS layer clears the
  // store selection for archived frames (removeConversationFromList), so
  // the pane falls back (D8).
  const selected = useMemo(() => conversations.find((c) => c.id === storeSelectedId && !c.archived) ?? null, [conversations, storeSelectedId])
  const effective = selected ?? conversations.find((c) => !c.archived) ?? null

  const sidebar = useSidebarState('nontica.sidebar.conversations')
  const newAction = (
    <>
      <IconButton
        aria-label={selecting ? '退出多选' : '多选'}
        aria-pressed={selecting}
        variant={selecting ? 'active' : 'ghost'}
        size="md"
        onClick={toggleSelecting}
      >
        <IconCheck />
      </IconButton>
      {!inProjectContext ? (
        <IconButton aria-label="新建对话" variant="active" size="md" onClick={() => setNewOpen(true)}>
          <IconPlus />
        </IconButton>
      ) : null}
    </>
  )

  return (
    <>
      <SidebarPanel state={sidebar} title="对话" actions={newAction}>
        {inProjectContext ? (
          <p className="border-b border-border px-3 py-2 text-xs text-fg-muted" data-testid="conversations-issue-hint">
            项目内请使用 Issue：在 Issues 页新建 issue 并在时间线发言
          </p>
        ) : null}
        <ConversationList
          onNewConversation={() => setNewOpen(true)}
          selecting={selecting}
          onToggleSelecting={toggleSelecting}
        />
      </SidebarPanel>
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {sidebar.hidden && <SidebarCollapsedBar state={sidebar} title="对话" actions={newAction} />}
        {effective !== null ? (
          <ConversationView key={effective.id} conversation={effective} />
        ) : (
          <div className="flex min-h-0 flex-1 items-center justify-center">
            <EmptyState title="选择一个对话" description="在左侧列表中选择对话，或新建一个" />
          </div>
        )}
      </div>
      <NewConversationDialog open={newOpen} onOpenChange={setNewOpen} />
    </>
  )
}
