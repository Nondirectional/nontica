// Store rules for conversations (design §6): ui:conversation upserts replace
// the row, foreign-workspace frames are ignored, a workspace switch clears
// the map and the selection, the list is sorted by last activity, and the
// active-turn selector finds the queued/running turn of a conversation.

import { beforeEach, describe, expect, it } from 'vitest'
import { realtimeStore } from './realtime'
import type { Conversation, Task } from '../../../shared/protocol'

const WID_A = '11111111-1111-4111-8111-111111111111'
const WID_B = '22222222-2222-4222-8222-222222222222'

function conversation(id: string, updatedAt: string, workspaceId = WID_A): Conversation {
  const agentId = 'a1'
  return {
    id,
    workspace_id: workspaceId,
    project_id: 'p1',
    agent_id: agentId,
    title: `conv ${id}`,
    archived: false,
    created_at: updatedAt,
    updated_at: updatedAt,
  }
}

function turn(id: string, conversationId: string, status: Task['status']): Task {
  return {
    id,
    conversation_id: conversationId,
    agent_id: 'a1',
    workspace_id: WID_A,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status,
    priority: 0,
    prompt: 'hi',
    cwd: '/repo',
    attempt: 0,
    max_attempts: 1,
    created_at: '2026-11-30T01:00:00Z',
  }
}

describe('conversation store', () => {
  beforeEach(() => {
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID_A)
  })

  it('upserts rows of the current workspace, replaces on repeat, ignores foreign ones', () => {
    realtimeStore.upsertConversation(conversation('c1', '2026-11-30T01:00:00Z'))
    realtimeStore.upsertConversation(conversation('c2', '2026-11-30T02:00:00Z'))
    expect(realtimeStore.getConversations().map((c) => c.id)).toEqual(['c2', 'c1'])
    // Replace: same id, new title and activity → moves to the top.
    realtimeStore.upsertConversation({ ...conversation('c1', '2026-11-30T03:00:00Z'), title: 'renamed' })
    const list = realtimeStore.getConversations()
    expect(list.map((c) => c.id)).toEqual(['c1', 'c2'])
    expect(list[0]?.title).toBe('renamed')
    // Foreign workspace: dropped.
    realtimeStore.upsertConversation(conversation('c9', '2026-11-30T04:00:00Z', WID_B))
    expect(realtimeStore.getConversations().map((c) => c.id)).toEqual(['c1', 'c2'])
  })

  it('setConversations replaces the loaded list and keeps archived rows for an open chat', () => {
    realtimeStore.upsertConversation(conversation('c1', '2026-11-30T01:00:00Z'))
    realtimeStore.selectConversation('c1')
    realtimeStore.setConversations([conversation('c2', '2026-11-30T02:00:00Z')])
    expect(realtimeStore.getConversations().map((c) => c.id)).toEqual(['c2'])
    // Archiving keeps the row (read-only chat) but flags it.
    realtimeStore.removeConversationFromList('c2')
    const c2 = realtimeStore.getConversation('c2')
    expect(c2?.archived).toBe(true)
  })

  it('clears conversations and the selection on workspace switch', () => {
    realtimeStore.upsertConversation(conversation('c1', '2026-11-30T01:00:00Z'))
    realtimeStore.selectConversation('c1')
    realtimeStore.setCurrentWorkspace(WID_B)
    expect(realtimeStore.getConversations()).toEqual([])
    expect(realtimeStore.getSelectedConversationId()).toBeNull()
  })

  it('finds the active turn of a conversation', () => {
    realtimeStore.upsertTask(turn('t1', 'c1', 'completed'))
    expect(realtimeStore.getActiveConversationTurn('c1')).toBeNull()
    realtimeStore.upsertTask(turn('t2', 'c1', 'running'))
    expect(realtimeStore.getActiveConversationTurn('c1')?.id).toBe('t2')
    expect(realtimeStore.getActiveConversationTurn('c2')).toBeNull()
  })
})
