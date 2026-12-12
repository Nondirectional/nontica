// Conversation list grouping + collapsed-group preference (12-12).
// Pure functions only — the React wiring lives in `useCollapsedGroups.ts`
// (same split as `components/shell/sidebar-prefs.ts` vs `useSidebarState.ts`).
//
// The list is grouped by project: groups follow `useCurrentProjects()` order
// (newest first), then a single 未知项目 bucket for rows whose project is gone
// from the workspace, then 工作区 last (workspace-level rows have no project).
// Rows keep the order the server gave us inside their group — grouping never
// re-sorts. Empty groups are dropped by the caller because they never exist
// here (a group is created from rows).

import type { Conversation, Project } from '../../../../shared/protocol'

/** Group key for workspace-level rows (`project_id === null`). */
export const GROUP_WORKSPACE = 'workspace'
/** Group key for rows whose `project_id` is not in the current project list. */
export const GROUP_UNKNOWN = 'unknown'
export const GROUP_TITLE_WORKSPACE = '工作区'
export const GROUP_TITLE_UNKNOWN = '未知项目'

/** Per-project group key; project ids are globally unique, so no workspace bucket. */
export function projectGroupKey(projectId: string): string {
  return `project:${projectId}`
}

export interface ConversationGroup {
  /** Stable React key AND the identifier persisted in the collapsed set. */
  key: string
  title: string
  rows: Conversation[]
}

/**
 * Group `rows` (already filtered to the visible tab, in server order) by
 * project. Order: projects as given by `projects` (newest first) → 未知项目 →
 * 工作区. Groups with no rows never appear.
 */
export function groupConversations(rows: readonly Conversation[], projects: readonly Project[]): ConversationGroup[] {
  const byProject = new Map<string, Conversation[]>()
  const unknown: Conversation[] = []
  const workspace: Conversation[] = []
  const known = new Set(projects.map((p) => p.id))
  for (const row of rows) {
    if (row.project_id === null) {
      workspace.push(row)
      continue
    }
    if (!known.has(row.project_id)) {
      unknown.push(row)
      continue
    }
    const bucket = byProject.get(row.project_id)
    if (bucket === undefined) byProject.set(row.project_id, [row])
    else bucket.push(row)
  }
  const groups: ConversationGroup[] = []
  for (const project of projects) {
    const bucket = byProject.get(project.id)
    if (bucket !== undefined) groups.push({ key: projectGroupKey(project.id), title: project.name, rows: bucket })
  }
  if (unknown.length > 0) groups.push({ key: GROUP_UNKNOWN, title: GROUP_TITLE_UNKNOWN, rows: unknown })
  if (workspace.length > 0) groups.push({ key: GROUP_WORKSPACE, title: GROUP_TITLE_WORKSPACE, rows: workspace })
  return groups
}

/**
 * localStorage key of the collapsed group set. Device-level UI preference,
 * same layer as `nontica.sidebar.<view>` / the theme key: it never enters the
 * store or the WS data flow. The 活跃 and 已归档 tabs share it on purpose —
 * the user folds a *project*, not "a project in one tab".
 */
export const COLLAPSED_GROUPS_KEY = 'nontica.conversations.collapsedGroups'

/** Parse the stored value; anything malformed falls back to「全部展开」(`[]`). */
export function parseCollapsedGroups(raw: string | null): string[] {
  if (raw === null || raw === '') return []
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return []
  }
  if (!Array.isArray(parsed)) return []
  return parsed.filter((value): value is string => typeof value === 'string' && value !== '')
}

export function serializeCollapsedGroups(keys: readonly string[]): string {
  return JSON.stringify(keys)
}
