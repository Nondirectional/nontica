// Conversation list (chat view, left pane): every unarchived conversation of
// the current workspace, most recently active first. Rows show the title,
// the live status of the active turn (if any) and the relative time of the
// last activity. Conversations are NOT part of ui:snapshot: ConversationsPage
// loads them over REST once per workspace and then keeps them fresh through
// ui:conversation pushes.

import { useMemo } from 'react'
import { Badge, Button, EmptyState, IconPlus, StatusDot } from '@non/ui'
import type { Conversation } from '../../../../shared/protocol'
import { useActiveConversationTurn, useConversations, useSelectedConversationId } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { formatRelativeTime } from '../tasks/relative-time'
import { taskStatusView } from '../tasks/task-status'

export function ConversationList({ onNewConversation }: { onNewConversation: () => void }) {
  const conversations = useConversations()
  const selectedId = useSelectedConversationId()
  const visible = useMemo(() => conversations.filter((c) => !c.archived), [conversations])

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2 pt-2" data-conversation-selected-id={selectedId ?? undefined}>
        {visible.length === 0 ? (
          <EmptyState
            title="还没有对话"
            description="在一个项目里或工作区层和 Agent 多轮聊天；Agent 可以顺手创建并运行 issue、新建项目"
            action={
              <Button variant="primary" size="sm" onClick={onNewConversation}>
                <IconPlus size={14} />
                新建第一个对话
              </Button>
            }
          />
        ) : (
          <ul className="divide-y divide-border" aria-label="对话列表">
            {visible.map((conversation) => {
              const selected = conversation.id === selectedId
              return (
                <li key={conversation.id} data-conversation-selected={selected || undefined}>
                  <ConversationRow conversation={conversation} selected={selected} onSelect={(id) => realtimeStore.selectConversation(id)} />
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
