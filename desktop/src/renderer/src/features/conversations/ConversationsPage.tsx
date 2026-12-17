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
import { useConversations, useCurrentWorkspaceId, useSelectedConversationId, useSnapshotRevision } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { ConversationList } from './ConversationList'
import { ConversationView } from './ConversationView'
import { NewConversationDialog } from './NewConversationDialog'

export function ConversationsPage() {
  const toast = useToast()
  const workspaceId = useCurrentWorkspaceId()
  const conversations = useConversations()
  const storeSelectedId = useSelectedConversationId()
  // 「新建对话」entry (12-03-restore-new-conversation-entry): the create
  // IconButton is ALWAYS rendered — in both SidebarPanel.actions and
  // SidebarCollapsedBar.actions — regardless of how many projects the
  // workspace has (this reverts the R3.1 gate of 12-03-issue-as-thread; the
  // user's workflow is a project-bound conversation first, then
  // nontica_create_issue from inside it). NewConversationDialog defaults to
  // projects[0] when the workspace has projects, else the workspace level.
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
    const beforeLoad = new Map(realtimeStore.getConversations().map((row) => [row.id, row]))
    getApi()
      .listConversations()
      .then((rows) => {
        if (cancelled || realtimeStore.getCurrentWorkspaceId() !== workspaceId) return
        realtimeStore.setConversations(rows, beforeLoad)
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

  // Keep the store's selection aligned with the conversation actually shown,
  // including the default-first and archive-fallback paths: the WS client
  // watches `selectedConversationId` to subscribe to the active turn. Do not
  // overwrite an explicit selection that has not arrived in the list yet (the
  // REST load / WS frames can race).
  useEffect(() => {
    if (effective === null) return
    const current = realtimeStore.getSelectedConversationId()
    if (current === effective.id) return
    if (current !== null) {
      const currentRow = conversations.find((c) => c.id === current)
      if (currentRow === undefined || !currentRow.archived) return
    }
    realtimeStore.selectConversation(effective.id)
  }, [conversations, effective, storeSelectedId])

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
      <IconButton aria-label="新建对话" variant="active" size="md" onClick={() => setNewOpen(true)}>
        <IconPlus />
      </IconButton>
    </>
  )

  return (
    <>
      <SidebarPanel state={sidebar} title="对话" actions={newAction}>
        <ConversationList
          onNewConversation={() => setNewOpen(true)}
          selecting={selecting}
          onToggleSelecting={toggleSelecting}
          selectedId={effective?.id ?? null}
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
