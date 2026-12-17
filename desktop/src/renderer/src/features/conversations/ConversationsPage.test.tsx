// ConversationsPage tests (12-03-restore-new-conversation-entry): the
// 「新建对话」 header entry is ALWAYS rendered (in both SidebarPanel.actions
// and SidebarCollapsedBar.actions) no matter whether the current workspace
// owns projects, and no issue hint is shown — this reverts the R3.1 gate of
// 12-03-issue-as-thread. Child views are mocked: only the sidebar chrome is
// under test here.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { act } from '@testing-library/react'
import { ToastProvider } from '@non/ui'
import { ConversationsPage } from './ConversationsPage'
import { realtimeStore } from '../../store/realtime'
import type { Conversation, Project, Workspace } from '../../../../shared/protocol'

const { api, toastError, listProps } = vi.hoisted(() => ({
  api: {
    listConversations: vi.fn(),
    listIssues: vi.fn(),
  },
  toastError: vi.fn(),
  // The page owns the effective selection; the list only renders it. Capturing
  // the prop is what proves the two cannot drift apart (12-12).
  listProps: { selectedId: 'unset' as string | null | 'unset' },
}))

vi.mock('../../api/client', () => ({
  ApiError: class ApiError extends Error {
    constructor(
      message: string,
      readonly status: number,
    ) {
      super(message)
      this.name = 'ApiError'
    }
  },
  getApi: () => api,
}))

// Heavy children — out of scope, keep the render to the sidebar chrome, except
// for the one prop this task is about.
vi.mock('./ConversationList', () => ({
  ConversationList: (props: { selectedId: string | null }): null => {
    listProps.selectedId = props.selectedId
    return null
  },
}))
vi.mock('./ConversationView', () => ({
  ConversationView: (): null => null,
}))
vi.mock('./NewConversationDialog', () => ({
  NewConversationDialog: (): null => null,
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: (): void => {},
      info: (): void => {},
      warning: (): void => {},
    }),
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

const workspace: Workspace = {
  id: WID,
  name: '主空间',
  created_at: '2026-11-28T10:00:00Z',
  updated_at: '2026-11-28T10:00:00Z',
}

function project(partial: Partial<Project> & { id: string }): Project {
  return {
    workspace_id: WID,
    name: '主仓库',
    root_path: '/repo',
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T10:00:00Z',
    updated_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

function conversation(id: string): Conversation {
  return {
    id,
    workspace_id: WID,
    project_id: null,
    agent_id: 'a-1',
    title: `对话 ${id}`,
    archived: false,
    created_at: '2026-11-30T00:00:00Z',
    updated_at: '2026-11-30T00:00:00Z',
  }
}

function renderPage(): void {
  render(
    <ToastProvider>
      <ConversationsPage />
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  localStorage.clear()
  // jsdom default is 1024px wide → not narrow (> 900), sidebar expanded.
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
  realtimeStore.upsertWorkspace(workspace)
  realtimeStore.setCurrentWorkspace(WID)
  api.listConversations.mockReset()
  api.listConversations.mockResolvedValue([])
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('ConversationsPage (12-03-restore-new-conversation-entry)', () => {
  it('keeps 新建对话 and renders no issue hint while the workspace has projects', () => {
    realtimeStore.upsertProject(project({ id: 'p1' }))
    renderPage()
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    expect(screen.queryByTestId('conversations-issue-hint')).toBeNull()
    // Multi-select stays available beside the create entry.
    expect(screen.getByRole('button', { name: '多选' })).toBeTruthy()
  })

  it('keeps 新建对话 when the workspace has no projects', () => {
    renderPage()
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    expect(screen.queryByTestId('conversations-issue-hint')).toBeNull()
  })

  it('a project landing via the store does not hide 新建对话', () => {
    renderPage()
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    act(() => {
      realtimeStore.upsertProject(project({ id: 'p2' }))
    })
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    expect(screen.queryByTestId('conversations-issue-hint')).toBeNull()
  })

  // 12-12: the highlight follows the conversation the page actually renders.
  // The pre-12-12 list read `selectedConversationId` itself, so the fallback
  // ("no explicit selection → open the first active row") highlighted nothing.
  it('passes the effective conversation down as selectedId, fallback included', async () => {
    api.listConversations.mockResolvedValue([conversation('c1'), conversation('c2')])
    renderPage()
    await waitFor(() => expect(listProps.selectedId).toBe('c1'))
    act(() => realtimeStore.selectConversation('c2'))
    expect(listProps.selectedId).toBe('c2')
  })

  it('syncs the default and archived-fallback conversation into the store', async () => {
    api.listConversations.mockResolvedValue([conversation('c1'), conversation('c2')])
    renderPage()
    await waitFor(() => expect(realtimeStore.getSelectedConversationId()).toBe('c1'))
    expect(listProps.selectedId).toBe('c1')

    act(() => realtimeStore.removeConversationFromList('c1'))
    await waitFor(() => expect(realtimeStore.getSelectedConversationId()).toBe('c2'))
    expect(listProps.selectedId).toBe('c2')
  })

  it('subscribes to the fallback after a missed archive while disconnected', async () => {
    realtimeStore.upsertConversation(conversation('gone'))
    realtimeStore.selectConversation('gone')
    api.listConversations.mockResolvedValue([conversation('remaining')])
    renderPage()
    await waitFor(() => expect(listProps.selectedId).toBe('remaining'))
    expect(realtimeStore.getSelectedConversationId()).toBe('remaining')
  })

  it('keeps a newly selected live row when an older REST list arrives late', async () => {
    let resolveList!: (rows: Conversation[]) => void
    api.listConversations.mockReturnValue(new Promise<Conversation[]>((resolve) => { resolveList = resolve }))
    renderPage()
    act(() => {
      realtimeStore.upsertConversation(conversation('new'))
      realtimeStore.selectConversation('new')
    })
    await act(async () => resolveList([conversation('old')]))
    expect(listProps.selectedId).toBe('new')
    expect(realtimeStore.getSelectedConversationId()).toBe('new')
  })

  it('does not overwrite an explicit selection while the list is still arriving', async () => {
    let resolveList!: (rows: Conversation[]) => void
    api.listConversations.mockReturnValue(
      new Promise<Conversation[]>((resolve) => {
        resolveList = resolve
      }),
    )
    realtimeStore.selectConversation('c2')
    renderPage()

    await act(async () => resolveList([conversation('c1')]))
    await waitFor(() => expect(listProps.selectedId).toBe('c1'))
    expect(realtimeStore.getSelectedConversationId()).toBe('c2')

    act(() => realtimeStore.upsertConversation(conversation('c2')))
    await waitFor(() => expect(listProps.selectedId).toBe('c2'))
    expect(realtimeStore.getSelectedConversationId()).toBe('c2')
  })

  // Folding hides the panel (<aside aria-hidden inert>), so the button that
  // remains reachable is the SidebarCollapsedBar copy of the same actions.
  it('keeps 新建对话 on the collapsed bar after folding with projects present', () => {
    realtimeStore.upsertProject(project({ id: 'p1' }))
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '折叠列表' }))
    expect(screen.getByRole('button', { name: '展开列表' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '多选' })).toBeTruthy()
    expect(screen.queryByTestId('conversations-issue-hint')).toBeNull()
  })
})
