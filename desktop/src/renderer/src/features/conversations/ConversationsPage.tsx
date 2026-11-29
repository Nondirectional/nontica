// Conversations page (chat view): master-detail inside the shell's
// SidebarPanel — left the conversation list (+ new / archive actions), right
// the ConversationView. Conversations are loaded over REST on mount and
// whenever the workspace changes (they are not part of ui:snapshot); later
// changes arrive via the WS ui:conversation push.

import { useEffect, useMemo, useState } from 'react'
import { EmptyState, IconPlus, IconButton } from '@non/ui'
import { useToast } from '@non/ui'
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
  const [newOpen, setNewOpen] = useState(false)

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
  // otherwise the stored selection, otherwise the first row.
  const selected = useMemo(() => conversations.find((c) => c.id === storeSelectedId && !c.archived) ?? null, [conversations, storeSelectedId])
  const effective = selected ?? conversations.find((c) => !c.archived) ?? null

  const sidebar = useSidebarState('nontica.sidebar.conversations')
  const newAction = (
    <IconButton aria-label="新建对话" variant="active" size="md" onClick={() => setNewOpen(true)}>
      <IconPlus />
    </IconButton>
  )

  return (
    <>
      <SidebarPanel state={sidebar} title="对话" actions={newAction}>
        <ConversationList onNewConversation={() => setNewOpen(true)} />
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
