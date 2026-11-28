// React bindings for RealtimeStore via useSyncExternalStore.

import { useSyncExternalStore } from 'react'
import { realtimeStore } from './realtime'
import { getLastApiErrorStatus, subscribeApiErrors } from '../api/client'
import type { Agent, Issue, Message, Runtime, Task } from '../../../shared/protocol'
import type { AppView, WsState } from './realtime'

export function useTasks(): Task[] {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getTasks)
}

/** Changes whenever any task is upserted — a cheap staleness signal for
 *  derived data (e.g. an issue's run list) that is fetched over HTTP. */
export function useTasksRevision(): number {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getTasksRevision)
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

/** Main view switch (tasks / agents). */
export function useView(): AppView {
  return useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getView)
}
