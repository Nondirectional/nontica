// Grouping + collapsed-set preference (12-12): pure functions, no rendering.
// The interesting cases are the two fallback buckets (未知项目 / 工作区), the
// group order and the「grouping never re-sorts rows」rule.

import { describe, expect, it } from 'vitest'
import type { Conversation, Project } from '../../../../shared/protocol'
import {
  COLLAPSED_GROUPS_KEY,
  GROUP_TITLE_UNKNOWN,
  GROUP_TITLE_WORKSPACE,
  GROUP_UNKNOWN,
  GROUP_WORKSPACE,
  groupConversations,
  parseCollapsedGroups,
  projectGroupKey,
  serializeCollapsedGroups,
} from './conversation-groups'

const WID = '11111111-1111-4111-8111-111111111111'

function project(id: string, name: string, createdAt: string): Project {
  return {
    id,
    workspace_id: WID,
    name,
    root_path: `/repo/${id}`,
    instruction: '',
    created_at: createdAt,
    updated_at: createdAt,
  }
}

function conversation(id: string, projectId: string | null): Conversation {
  return {
    id,
    workspace_id: WID,
    project_id: projectId,
    agent_id: 'a-1',
    title: `对话 ${id}`,
    archived: false,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
  }
}

// Newest first, the order `useCurrentProjects()` hands over.
const PROJECTS = [project('p-new', '新项目', '2026-12-02T00:00:00Z'), project('p-old', '旧项目', '2026-11-01T00:00:00Z')]

describe('groupConversations', () => {
  it('groups by project in the given project order and keeps row order inside a group', () => {
    const rows = [conversation('c1', 'p-old'), conversation('c2', 'p-new'), conversation('c3', 'p-old')]
    const groups = groupConversations(rows, PROJECTS)
    expect(groups.map((g) => g.title)).toEqual(['新项目', '旧项目'])
    expect(groups[0].key).toBe(projectGroupKey('p-new'))
    // c2 is newest in the whole list but p-new still comes first because the
    // project list decides the group order — not the rows.
    expect(groups[0].rows.map((r) => r.id)).toEqual(['c2'])
    expect(groups[1].rows.map((r) => r.id)).toEqual(['c1', 'c3'])
  })

  it('drops empty groups: a project with no conversation is not a header', () => {
    const groups = groupConversations([conversation('c1', 'p-old')], PROJECTS)
    expect(groups).toHaveLength(1)
    expect(groups[0].title).toBe('旧项目')
  })

  it('collects unknown project ids into one 未知项目 group placed after the projects', () => {
    const rows = [conversation('c1', 'deleted-a'), conversation('c2', 'p-new'), conversation('c3', 'deleted-b')]
    const groups = groupConversations(rows, PROJECTS)
    expect(groups.map((g) => g.title)).toEqual(['新项目', GROUP_TITLE_UNKNOWN])
    expect(groups[1].key).toBe(GROUP_UNKNOWN)
    expect(groups[1].rows.map((r) => r.id)).toEqual(['c1', 'c3'])
  })

  it('keeps workspace-level rows in a 工作区 group last', () => {
    const rows = [conversation('c1', null), conversation('c2', 'p-old')]
    const groups = groupConversations(rows, PROJECTS)
    expect(groups.map((g) => g.title)).toEqual(['旧项目', GROUP_TITLE_WORKSPACE])
    expect(groups[1].key).toBe(GROUP_WORKSPACE)
    expect(groups[1].rows.map((r) => r.id)).toEqual(['c1'])
  })

  it('orders 未知项目 before 工作区, and returns nothing for no rows', () => {
    const groups = groupConversations([conversation('c1', null), conversation('c2', 'gone')], [])
    expect(groups.map((g) => g.key)).toEqual([GROUP_UNKNOWN, GROUP_WORKSPACE])
    expect(groupConversations([], PROJECTS)).toEqual([])
  })
})

describe('collapsed-group preference', () => {
  it('round-trips through serialize / parse', () => {
    const keys = [projectGroupKey('p-new'), GROUP_WORKSPACE]
    expect(parseCollapsedGroups(serializeCollapsedGroups(keys))).toEqual(keys)
  })

  it('falls back to「全部展开」for every malformed value', () => {
    expect(parseCollapsedGroups(null)).toEqual([])
    expect(parseCollapsedGroups('')).toEqual([])
    expect(parseCollapsedGroups('not json')).toEqual([])
    expect(parseCollapsedGroups('{"a":1}')).toEqual([])
    expect(parseCollapsedGroups('"project:p-new"')).toEqual([])
  })

  it('drops non-string / empty entries instead of trusting the array', () => {
    expect(parseCollapsedGroups('["project:p-new", 3, null, "", "workspace"]')).toEqual([
      'project:p-new',
      'workspace',
    ])
  })

  it('uses a dedicated storage key', () => {
    expect(COLLAPSED_GROUPS_KEY).toBe('nontica.conversations.collapsedGroups')
  })
})
