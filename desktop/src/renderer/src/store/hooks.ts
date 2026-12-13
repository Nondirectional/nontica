// React bindings for RealtimeStore via useSyncExternalStore.

import { useEffect, useState, useSyncExternalStore } from 'react'
import { realtimeStore } from './realtime'
import { getLastApiErrorStatus, subscribeApiErrors } from '../api/client'
import type { Agent, Comment, ContextUsageSample, Conversation, FollowupSuggestion, Issue, Message, Project, Runtime, Task, Workspace } from '../../../shared/protocol'
import { conversationUsageKey, issueUsageKey } from './realtime'
import type { AppView, CommandCatalog, WsState } from './realtime'

/** Last context-window sample pi reported for this conversation's session, or
 *  null when it was never sampled (render a placeholder). Seeded by the
 *  conversation DTO (REST first paint) and kept live by ui:context_usage. */
export function useConversationContextUsage(conversationId: string | null): ContextUsageSample | null {
  const get = (): ContextUsageSample | null =>
    conversationId === null ? null : realtimeStore.getContextUsage(conversationUsageKey(conversationId))
  return useSyncExternalStore(realtimeStore.subscribe, get)
}

/** Last context-window sample for an (issue, agent) session. An issue's pi
 *  sessions are per agent, so the ring follows the agent the composer targets. */
export function useIssueContextUsage(issueId: string | null, agentId: string | null): ContextUsageSample | null {
  const get = (): ContextUsageSample | null =>
    issueId === null || agentId === null || agentId === ''
      ? null
      : realtimeStore.getContextUsage(issueUsageKey(issueId, agentId))
  return useSyncExternalStore(realtimeStore.subscribe, get)
}

/** 一个 (对话 / issue+agent) 键下的 pi 命令目录（12-13-composer-slash-commands）。
 *  null = 还没写过（连探测占位也没有）；`fetchedAt === ''` = 探测过但没结果。
 *  选择器走 store 的缓存，同一个键在 `commands` revision 不变时返回同一引用。 */
export function useCommandCatalog(key: string): CommandCatalog | null {
  const get = (): CommandCatalog | null => realtimeStore.getCommandCatalog(key)
  return useSyncExternalStore(realtimeStore.subscribe, get)
}

export function useTasks(): Task[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getTasks)
}

/** Changes whenever any task is upserted — a cheap staleness signal for
 *  derived data (e.g. an issue's run list) that is fetched over HTTP. */
export function useTasksRevision(): number {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getTasksRevision)
}

/** Changes whenever a ui:snapshot was applied (connect / reconnect). */
export function useSnapshotRevision(): number {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getSnapshotRevision)
}

/** Changes whenever a conversation row is upserted / removed / the list is
 *  replaced — the refetch signal for REST-backed lists the snapshot does not
 *  cover (e.g. the 已归档 tab). */
export function useConversationsRevision(): number {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getConversationsRevision)
}

export function useMessages(taskId: string | null): Message[] {
  const get = (): Message[] => realtimeStore.getMessages(taskId)
  return useSyncExternalStore(realtimeStore.subscribe, get)
}

export function useRuntimes(): Runtime[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getRuntimes)
}

export function useAgents(): Agent[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getAgents)
}

export function useSelectedAgentId(): string | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getSelectedAgentId)
}

export function useSelectedProjectId(): string | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getSelectedProjectId)
}

export function useIssues(): Issue[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getIssues)
}

export function useIssue(id: string | null): Issue | null {
  return useSyncExternalStore(realtimeStore.subscribe, () => realtimeStore.getIssue(id))
}

export function useSelectedIssueId(): string | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getSelectedIssueId)
}

export function useIssueDetailClosed(): boolean {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getIssueDetailClosed)
}

/** One issue's comment timeline (ascending), fed by ui:comment frames and
 * the getIssue load. Returns the same EMPTY array while empty. */
export function useIssueComments(issueId: string | null): Comment[] {
  const get = (): Comment[] => realtimeStore.getIssueComments(issueId)
  return useSyncExternalStore(realtimeStore.subscribe, get)
}

export function useWsState(): WsState {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getWsState)
}

export function useWsEverOpened(): boolean {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getWsEverOpened)
}

/** Latest HumanApi HTTP failure status (null = none / last call succeeded). */
export function useLastApiErrorStatus(): number | null {
  return useSyncExternalStore(subscribeApiErrors, getLastApiErrorStatus)
}

export function useOnline(): boolean {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.runtimeOnline)
}

export function useLogOpen(): boolean {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getLogOpen)
}

/** Main view switch (issues / projects / agents / conversations). */
export function useView(): AppView {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getView)
}

/** Every workspace the server has, name-sorted (switcher + onboarding). */
export function useWorkspaces(): Workspace[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getWorkspaces)
}

/** The selected workspace row (null = none yet / not in the list). */
export function useCurrentWorkspace(): Workspace | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getCurrentWorkspace)
}

/** The selected workspace id (persisted; null until the first pick). */
export function useCurrentWorkspaceId(): string | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getCurrentWorkspaceId)
}

/** All projects of all workspaces (global frames); prefer getCurrentProjects. */
export function useProjects(): Project[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getProjects)
}

/** Projects of the current workspace, newest first. */
export function useCurrentProjects(): Project[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getCurrentProjects)
}

export function useProject(id: string | null): Project | null {
  return useSyncExternalStore(realtimeStore.subscribe, () => realtimeStore.getProject(id))
}

// --- conversations -------------------------------------------------------------

/** Conversations of the current workspace, most recently active first. */
export function useConversations(): Conversation[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getConversations)
}

export function useConversation(id: string | null): Conversation | null {
  return useSyncExternalStore(realtimeStore.subscribe, () => realtimeStore.getConversation(id))
}

export function useSelectedConversationId(): string | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getSelectedConversationId)
}

/** The conversation's queued / running turn, if any (drives the busy state
 *  and the live-message subscription). */
export function useActiveConversationTurn(conversationId: string | null): Task | null {
  return useSyncExternalStore(realtimeStore.subscribe, () => realtimeStore.getActiveConversationTurn(conversationId))
}

// --- follow-up suggestions ----------------------------------------------------

/** The pending skeleton is shown while the turn has no suggestions yet and
 * the client's local wait (seeded when the watched turn finished, design §6)
 * has not reached its deadline. Pure: `now` is injected for tests. */
export function isFollowupPending(deadline: number | null, now: number): boolean {
  return deadline !== null && now < deadline
}

/** Suggestions + pending skeleton state of one turn (null → nothing, no
 * subscription). The deadline is absolute and lives in the store, so a
 * remount does not restart the wait; the hook only re-evaluates `pending`
 * when the deadline itself would flip it (one setTimeout, re-armed per
 * store change, exactly at `deadline - Date.now()`). */
export function useFollowupSuggestions(taskId: string | null): { suggestions: FollowupSuggestion[]; pending: boolean } {
  const getDeadline = (): number | null => realtimeStore.getFollowupPending(taskId)
  const deadline = useSyncExternalStore(realtimeStore.subscribe, getDeadline)
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (deadline === null || !isFollowupPending(deadline, Date.now())) return
    const timer = window.setTimeout(() => setNow(Date.now()), Math.max(0, deadline - Date.now()))
    return () => window.clearTimeout(timer)
  }, [deadline])
  const getSuggestions = (): FollowupSuggestion[] => realtimeStore.getFollowupSuggestions(taskId)
  const suggestions = useSyncExternalStore(realtimeStore.subscribe, getSuggestions)
  return { suggestions, pending: isFollowupPending(deadline, now) }
}

// --- wall clock ----------------------------------------------------------------

/** A Date that re-emits every `intervalMs` (default 30s, aligned with the
 *  server's scheduler tick for the auto-run badge). Stable reference between
 *  ticks; the interval lives exactly as long as the component. Ticking
 *  continues while the tab is hidden on purpose (no visibilitychange
 *  special-casing) — a stale badge would lie about the idle window. */
export function useNow(intervalMs = 30_000): Date {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(new Date()), intervalMs)
    return () => window.clearInterval(timer)
  }, [intervalMs])
  return now
}
