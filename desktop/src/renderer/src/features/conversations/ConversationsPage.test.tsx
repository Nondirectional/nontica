// ConversationsPage tests (12-03-issue-as-thread R3.1): the「新建对话」
// header entry is a workspace-level escape hatch — hidden while the current
// workspace owns projects (the page then points at Issues), shown when the
// workspace has none. Child views are mocked: only the sidebar chrome and
// the hint row are under test here.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import { act } from '@testing-library/react'
import { ToastProvider } from '@non/ui'
import { ConversationsPage } from './ConversationsPage'
import { realtimeStore } from '../../store/realtime'
import type { Project, Workspace } from '../../../../shared/protocol'

const { api, toastError } = vi.hoisted(() => ({
  api: {
    listConversations: vi.fn(),
    listIssues: vi.fn(),
  },
  toastError: vi.fn(),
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

// Heavy children — out of scope, keep the render to the sidebar chrome.
vi.mock('./ConversationList', () => ({
  ConversationList: (): null => null,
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

describe('ConversationsPage (12-03-issue-as-thread)', () => {
  it('hides 新建对话 and shows the issue hint while the workspace has projects', () => {
    realtimeStore.upsertProject(project({ id: 'p1' }))
    renderPage()
    expect(screen.queryByRole('button', { name: '新建对话' })).toBeNull()
    expect(screen.getByTestId('conversations-issue-hint').textContent).toBe(
      '项目内请使用 Issue：在 Issues 页新建 issue 并在时间线发言',
    )
    // Multi-select stays available in project context.
    expect(screen.getByRole('button', { name: '多选' })).toBeTruthy()
  })

  it('keeps 新建对话 and no hint when the workspace has no projects', () => {
    renderPage()
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    expect(screen.queryByTestId('conversations-issue-hint')).toBeNull()
  })

  it('re-enters project mode live when a project lands via the store', () => {
    renderPage()
    expect(screen.getByRole('button', { name: '新建对话' })).toBeTruthy()
    act(() => {
      realtimeStore.upsertProject(project({ id: 'p2' }))
    })
    expect(screen.queryByRole('button', { name: '新建对话' })).toBeNull()
    expect(screen.getByTestId('conversations-issue-hint')).toBeTruthy()
  })
})
