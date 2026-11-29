// React bindings for RealtimeStore via useSyncExternalStore.

import { useSyncExternalStore } from 'react'
import { realtimeStore } from './realtime'
import { getLastApiErrorStatus, subscribeApiErrors } from '../api/client'
import type { Agent, Conversation, Issue, Message, Project, Runtime, Task, Workspace } from '../../../shared/protocol'
import type { AppView, WsState } from './realtime'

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

export function useTask(id: string | null): Task | null {
  const get = (): Task | null => realtimeStore.getTask(id)
  return useSyncExternalStore(realtimeStore.subscribe, get)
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

/** Currently selected task id (null = detail pane shows the empty state). */
export function useSelectedTaskId(): string | null {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getSelectedTaskId)
}

/** Main view switch (tasks / issues / projects / agents). */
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
