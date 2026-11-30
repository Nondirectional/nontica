// HumanApi client tests with a mocked fetch.

import { describe, expect, it, vi, afterEach } from 'vitest'
import { HumanApi, ApiError } from './client'

const WID = '11111111-1111-4111-8111-111111111111'

afterEach(() => {
  vi.unstubAllGlobals()
})

function okFetch(body: unknown, status = 200): ReturnType<typeof vi.fn> {
  return vi.fn().mockResolvedValue({
    ok: status < 400,
    status,
    json: () => Promise.resolve(body),
  })
}

describe('HumanApi', () => {
  it('createTask posts the snake_case body to the workspace-scoped path', async () => {
    const fetchMock = okFetch({ id: 'task-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    const result = await api.createTask({ prompt: 'hi', project_id: 'p1', agent_id: 'a1', thinking_level: 'low' })
    expect(result).toEqual({ task_id: 'task-1' })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/tasks`)
    expect(init.method).toBe('POST')
    const body = JSON.parse(String(init.body)) as Record<string, unknown>
    expect(body).toMatchObject({
      prompt: 'hi',
      project_id: 'p1',
      agent_id: 'a1',
      thinking_level: 'low',
      source: 'api',
      priority: 0,
    })
    // cwd is derived: the payload must never carry it.
    expect(body).not.toHaveProperty('cwd')
  })

  it('workspace CRUD hits the unscoped /api/workspaces endpoints', async () => {
    const fetchMock = okFetch({ id: 'ws-1', name: 'main', created_at: 'x', updated_at: 'y' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.listWorkspaces()
    expect(fetchMock.mock.calls[0]?.[0]).toBe('http://127.0.0.1:8080/api/workspaces')
    void (await api.createWorkspace('main'))
    const [, createInit] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(createInit.method).toBe('POST')
    expect(JSON.parse(String(createInit.body))).toEqual({ name: 'main' })
    await api.deleteWorkspace('ws-9')
    const [delUrl, delInit] = fetchMock.mock.calls[2] as [string, RequestInit]
    expect(delUrl).toBe('http://127.0.0.1:8080/api/workspaces/ws-9')
    expect(delInit.method).toBe('DELETE')
  })

  it('project CRUD hits the workspace-scoped /projects endpoints', async () => {
    const fetchMock = okFetch({ id: 'p-1', workspace_id: WID, name: 'repo', root_path: '/repo', instruction: '' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.listProjects()
    expect(fetchMock.mock.calls[0]?.[0]).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/projects`)
    await api.createProject({ name: 'repo', root_path: '/repo' })
    const [, createInit] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(JSON.parse(String(createInit.body))).toEqual({
      name: 'repo',
      root_path: '/repo',
      default_agent_id: '',
      instruction: '',
    })
    // Diff-only PATCH: absent keys stay off the wire; '' clears the agent.
    await api.updateProject('p-1', { default_agent_id: '' })
    const [, patchInit] = fetchMock.mock.calls[2] as [string, RequestInit]
    expect(fetchMock.mock.calls[2]?.[0]).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/projects/p-1`)
    expect(patchInit.method).toBe('PATCH')
    expect(JSON.parse(String(patchInit.body))).toEqual({ default_agent_id: '' })
    // context_files present = replace; [] clears.
    await api.updateProject('p-1', { context_files: [] })
    expect(JSON.parse(String((fetchMock.mock.calls[3] as [string, RequestInit])[1].body))).toEqual({
      context_files: [],
    })
    await api.deleteProject('p-1')
    expect((fetchMock.mock.calls[4]?.[0] as string)).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/projects/p-1`)
    expect((fetchMock.mock.calls[4] as [string, RequestInit])[1].method).toBe('DELETE')
  })

  it('bootstrapNino targets the workspace agent endpoint', async () => {
    const fetchMock = okFetch({ id: 'a-nino', name: 'Nino', system_key: 'nino', workspace_id: WID, provider: 'pi', max_concurrent_tasks: 1, skills: [], mcp: [], mcp_enabled: false, mcp_inherit_pi: false, extensions_inherit_pi: false, created_at: 'x', updated_at: 'y' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.bootstrapNino()
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/agents/nino`)
    expect(init.method).toBe('POST')
  })

  it('setWorkspaceId repoints every subsequent entity path', async () => {
    const fetchMock = okFetch({ agents: [] })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    api.setWorkspaceId('22222222-2222-4222-8222-222222222222')
    await api.listAgents()
    expect(fetchMock.mock.calls[0]?.[0]).toBe(
      'http://127.0.0.1:8080/api/workspaces/22222222-2222-4222-8222-222222222222/agents',
    )
  })

  it('cancelTask and steerTask hit the workspace-scoped endpoints', async () => {
    const fetchMock = okFetch({})
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.cancelTask('t-1')
    await api.steerTask('t-1', 'focus on tests')
    const [cancelUrl, cancelInit] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(cancelUrl).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/tasks/t-1/cancel`)
    expect(cancelInit.method).toBe('POST')
    const [steerUrl, steerInit] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(steerUrl).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/tasks/t-1/steer`)
    expect(JSON.parse(String(steerInit.body))).toEqual({ message: 'focus on tests' })
  })

  it('createIssueRun sends no cwd / project_id (both inherit the issue)', async () => {
    const fetchMock = okFetch({ id: 't-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.createIssueRun('i-1', { prompt: 'go' })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/issues/i-1/runs`)
    const body = JSON.parse(String(init.body)) as Record<string, unknown>
    expect(body).toEqual({ prompt: 'go', agent_id: '', model: '', thinking_level: '' })
  })

  it('listAgents unwraps the agents array', async () => {
    vi.stubGlobal(
      'fetch',
      okFetch({
        agents: [
          {
            id: 'a1',
            workspace_id: WID,
            name: 'coder',
            provider: 'pi',
            max_concurrent_tasks: 4,
            created_at: 'x',
            updated_at: 'y',
          },
        ],
      }),
    )
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    const agents = await api.listAgents()
    expect(agents).toHaveLength(1)
    expect(agents[0].name).toBe('coder')
  })

  it('raises ApiError with the server message on failure', async () => {
    vi.stubGlobal('fetch', okFetch({ error: 'root_path must be an absolute path' }, 400))
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await expect(api.createProject({ name: 'x', root_path: 'nope' })).rejects.toMatchObject({
      name: 'ApiError',
      status: 400,
      message: 'root_path must be an absolute path',
    })
    expect(new ApiError('m', 500).name).toBe('ApiError')
  })

  it('falls back to HTTP status text when the body is not JSON', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({ ok: false, status: 502, json: () => Promise.reject(new Error('bad json')) }),
    )
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await expect(api.cancelTask('t')).rejects.toMatchObject({ status: 502, message: 'HTTP 502' })
  })

  it('a 2xx with an empty body is an ApiError, never a null the caller dereferences', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({ ok: true, status: 200, json: () => Promise.reject(new Error('empty')) }),
    )
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await expect(api.listWorkspaces()).rejects.toMatchObject({ status: 200, message: 'HTTP 200: 响应为空或不是 JSON' })
  })

  it('204 No Content resolves (DELETE routes return no body)', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({ ok: true, status: 204, json: () => Promise.reject(new Error('no body')) }),
    )
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await expect(api.deleteWorkspace(WID)).resolves.toBeUndefined()
  })

  it('sends Authorization: Bearer when the token provider yields a token', async () => {
    const fetchMock = okFetch({ id: 'task-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://10.147.17.1:8080', () => 'tok-1', WID)
    await api.createTask({ prompt: 'x', project_id: 'p1' })
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect((init.headers as Record<string, string>).Authorization).toBe('Bearer tok-1')
  })

  it('omits Authorization when the token provider yields null or empty', async () => {
    const fetchMock = okFetch({ agents: [] })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(
      () => 'http://127.0.0.1:8080',
      async () => null,
      WID,
    )
    await api.listAgents()
    const firstInit = (fetchMock.mock.calls[0] as [string, RequestInit])[1]
    expect((firstInit.headers as Record<string, string>).Authorization).toBeUndefined()

    const api2 = new HumanApi(() => 'http://127.0.0.1:8080', () => '', WID)
    await api2.listAgents()
    const secondInit = (fetchMock.mock.calls[1] as [string, RequestInit])[1]
    expect((secondInit.headers as Record<string, string>).Authorization).toBeUndefined()
  })

  it('raises ApiError(401) when the server rejects the token', async () => {
    vi.stubGlobal('fetch', okFetch({ error: 'unauthorized' }, 401))
    const api = new HumanApi(() => 'http://127.0.0.1:8080', () => 'bad-token', WID)
    await expect(api.cancelTask('t')).rejects.toMatchObject({ name: 'ApiError', status: 401 })
  })

  it('entity calls without a selected workspace fail fast without a request', async () => {
    const fetchMock = okFetch({ agents: [] })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    await expect(api.listAgents()).rejects.toMatchObject({ name: 'ApiError', message: '未选择 workspace' })
    expect(fetchMock).not.toHaveBeenCalled()
  })
})
