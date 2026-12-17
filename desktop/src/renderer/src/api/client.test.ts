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
  it('preserves the engine on unrelated edits and restarts only the displayed session generation', async () => {
    const fetchMock = okFetch({ provider: 'codex', generation: 4 })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://local', async () => null, WID)
    await api.createAgent({ name: 'worker', provider: 'codex' })
    await api.updateAgent('nino', { name: 'Nino' })
    await api.updateAgent('nino', { provider: 'pi' })
    const body = (idx: number) => JSON.parse(String((fetchMock.mock.calls[idx][1] as RequestInit).body)) as unknown
    expect(body(0)).toEqual({ name: 'worker', provider: 'codex' })
    expect(body(1)).toEqual({ name: 'Nino' })
    expect(body(2)).toEqual({ provider: 'pi' })
    const conversation = await api.getConversationSession('c')
    await api.restartConversationSession('c', conversation.generation)
    const issue = await api.getIssueSession('i', 'a')
    await api.restartIssueSession('i', 'a', issue.generation)
    const base = `http://local/api/workspaces/${WID}`
    for (const [index, path] of [[3, '/conversations/c/session'], [5, '/issues/i/sessions/a']] as const) {
      expect(fetchMock.mock.calls[index][0]).toBe(base + path)
      expect(fetchMock.mock.calls[index + 1][0]).toBe(base + path + '/restart')
      expect(fetchMock.mock.calls[index + 1][1]).toMatchObject({ method: 'POST' })
      expect(body(index + 1)).toEqual({ generation: 4 })
    }
  })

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

  // 12-13-conversation-attachments AC8: 不带附件的消息，请求体与改动前逐字节一致
  // （老服务器不认识 context_files，也不该因为多一个空数组键而行为不同）。
  it('omits context_files entirely when a conversation message has no attachments', async () => {
    const fetchMock = okFetch({ id: 'task-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.sendMessage('c1', { prompt: 'hi' })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/conversations/c1/messages`)
    expect(init.method).toBe('POST')
    expect(String(init.body)).toBe(JSON.stringify({ prompt: 'hi', model: '', thinking_level: '' }))
    // 空列表同样不传键（「有值才进 body」）。
    await api.sendMessage('c1', { prompt: 'hi', context_files: [] })
    expect(JSON.parse(String((fetchMock.mock.calls[1] as [string, RequestInit])[1].body))).not.toHaveProperty(
      'context_files',
    )
  })

  it('sends context_files (with the image kind) when a message carries attachments', async () => {
    const fetchMock = okFetch({ id: 'task-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.sendMessage('c1', {
      prompt: '看图',
      context_files: [
        { path: 'shot.png', content_base64: 'YWJj', kind: 'image' },
        { path: 'notes.md', content_base64: 'ZGVm' },
      ],
    })
    const body = JSON.parse(String((fetchMock.mock.calls[0] as [string, RequestInit])[1].body)) as Record<string, unknown>
    expect(body).toMatchObject({
      prompt: '看图',
      model: '',
      thinking_level: '',
      context_files: [
        { path: 'shot.png', content_base64: 'YWJj', kind: 'image' },
        { path: 'notes.md', content_base64: 'ZGVm' },
      ],
    })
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

  it('createComment posts the comment body and notify default, without parent_id', async () => {
    const fetchMock = okFetch({
      id: 'c-1',
      issue_id: 'i-1',
      author_type: 'member',
      type: 'comment',
      body: 'go',
      agent_id: null,
      source_task_id: null,
      trigger_task_id: null,
      dispatch: 'queued',
      parent_id: null,
      created_at: '2026-12-03T10:00:00Z',
    })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    const comment = await api.createComment('i-1', { body: 'go' })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/issues/i-1/comments`)
    expect(init.method).toBe('POST')
    const body = JSON.parse(String(init.body)) as Record<string, unknown>
    expect(body).toEqual({ body: 'go', agent_id: '', model: '', thinking_level: '', notify: true })
    expect(comment.id).toBe('c-1')
    expect(comment.dispatch).toBe('queued')
  })

  it('createComment sends notify:false and optional fields when given', async () => {
    const fetchMock = okFetch({
      id: 'c-2',
      issue_id: 'i-1',
      author_type: 'member',
      type: 'comment',
      body: '/note 只记录',
      agent_id: 'a-1',
      source_task_id: null,
      trigger_task_id: null,
      dispatch: 'none',
      parent_id: null,
      created_at: '2026-12-03T10:01:00Z',
    })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.createComment('i-1', { body: '/note 只记录', agent_id: 'a-1', notify: false, parent_id: 'c-1' })
    const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body)) as Record<string, unknown>
    expect(body).toEqual({
      body: '/note 只记录',
      agent_id: 'a-1',
      model: '',
      thinking_level: '',
      notify: false,
      parent_id: 'c-1',
    })
  })

  it('listComments unwraps the comments array and encodes after / limit', async () => {
    const comment = {
      id: 'c-1',
      issue_id: 'i-1',
      author_type: 'member',
      type: 'comment',
      body: 'go',
      agent_id: null,
      source_task_id: null,
      trigger_task_id: null,
      dispatch: 'queued',
      parent_id: null,
      created_at: '2026-12-03T10:00:00Z',
    }
    const fetchMock = okFetch({ comments: [comment] })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    const comments = await api.listComments('i-1')
    const [url] = fetchMock.mock.calls[0] as [string]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/issues/i-1/comments`)
    expect(comments).toHaveLength(1)
    expect(comments[0].id).toBe('c-1')

    await api.listComments('i-1', { limit: 50 })
    const [url2] = fetchMock.mock.calls[1] as [string]
    expect(url2).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/issues/i-1/comments?limit=50`)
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

  it('createAgent posts the body verbatim, including an optional project_id', async () => {
    const fetchMock = okFetch({ id: 'a-1', workspace_id: WID, name: 'coder', provider: 'pi', max_concurrent_tasks: 1, skills: [], mcp: [], mcp_enabled: false, mcp_inherit_pi: false, extensions_inherit_pi: false, created_at: 'x', updated_at: 'y' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await api.createAgent({ name: 'coder', project_id: 'p-1', max_concurrent_tasks: 1 })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/agents`)
    expect(init.method).toBe('POST')
    // createAgent 直传 input（JSON.stringify）:project_id 原样透传。
    const body = JSON.parse(String(init.body)) as Record<string, unknown>
    expect(body.project_id).toBe('p-1')
    expect(body.name).toBe('coder')
    for (const key of ['mcp', 'mcp_enabled', 'mcp_inherit_pi', 'extensions_inherit_pi']) {
      expect(body).not.toHaveProperty(key)
    }
  })

  it('updateAgent passes the diff through, project_id: "" unbinds on the wire', async () => {
    const fetchMock = okFetch({ id: 'a-1', workspace_id: WID, name: 'coder', provider: 'pi', max_concurrent_tasks: 1, skills: [], mcp: [], mcp_enabled: false, mcp_inherit_pi: false, extensions_inherit_pi: false, created_at: 'x', updated_at: 'y' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    // Diff-only PATCH: 键不出现 = 不改；'' = 解绑。客户端原样透传。
    await api.updateAgent('a-1', { project_id: '' })
    const [, patchInit] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(patchInit.method).toBe('PATCH')
    expect(JSON.parse(String(patchInit.body))).toEqual({ project_id: '' })
    await api.updateAgent('a-1', { name: 'renamed' })
    const body2 = JSON.parse(String((fetchMock.mock.calls[1] as [string, RequestInit])[1].body)) as Record<string, unknown>
    expect(body2).toEqual({ name: 'renamed' })
    expect(body2).not.toHaveProperty('project_id')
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

  // 12-13-composer-slash-commands: the catalog reads. `GET /commands` answers a
  // literal JSON null when the pair was never probed — that is data ("nothing
  // cached yet"), not the unparsable-body error every other route raises.
  it('listCommands encodes agent_id / project_id and tolerates a null body', async () => {
    const fetchMock = okFetch(null)
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await expect(api.listCommands('a1', 'p1')).resolves.toBeNull()
    expect(fetchMock.mock.calls[0]?.[0]).toBe(
      `http://127.0.0.1:8080/api/workspaces/${WID}/commands?agent_id=a1&project_id=p1`,
    )
    // 工作区层对话（project_id null）：不带该查询参数。
    await api.listCommands('a1', null)
    expect(fetchMock.mock.calls[1]?.[0]).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/commands?agent_id=a1`)
  })

  it('refreshCommands posts the agent / project pair and drops an empty project_id', async () => {
    const fetchMock = okFetch({ request_id: 'r1', dispatched: 2 })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    await expect(api.refreshCommands('a1', 'p1')).resolves.toEqual({ request_id: 'r1', dispatched: 2 })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`http://127.0.0.1:8080/api/workspaces/${WID}/commands/refresh`)
    expect(init.method).toBe('POST')
    expect(JSON.parse(String(init.body))).toEqual({ agent_id: 'a1', project_id: 'p1' })
    await api.refreshCommands('a1', null)
    expect(JSON.parse(String((fetchMock.mock.calls[1] as [string, RequestInit])[1].body))).toEqual({ agent_id: 'a1' })
  })

  it('sends a scoped Codex catalog request and preserves native skill refs on both inputs', async () => {
    const fetchMock = okFetch({})
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080', async () => null, WID)
    const target = { provider: 'codex' as const, runtime_id: 'r1', conversation_id: 'c1' }
    const skill = { name: 'review', path: '/repo/.agents/skills/review/SKILL.md', runtime_id: 'r1' }
    await api.listCommands('a1', 'p1', target)
    await api.refreshCommands('a1', 'p1', target)
    await api.sendMessage('c1', { prompt: 'check', codex_skill: skill })
    await api.createComment('i1', { body: 'check', codex_skill: skill })
    expect(fetchMock.mock.calls[0]?.[0]).toContain('provider=codex&runtime_id=r1&conversation_id=c1')
    const body = (index: number): unknown =>
      JSON.parse(String((fetchMock.mock.calls[index] as [string, RequestInit])[1].body))
    expect(body(1)).toEqual({ agent_id: 'a1', project_id: 'p1', ...target })
    expect(body(2)).toMatchObject({ prompt: 'check', codex_skill: skill })
    expect(body(3)).toMatchObject({ body: 'check', codex_skill: skill })
  })

  it('entity calls without a selected workspace fail fast without a request', async () => {
    const fetchMock = okFetch({ agents: [] })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    await expect(api.listAgents()).rejects.toMatchObject({ name: 'ApiError', message: '未选择 workspace' })
    expect(fetchMock).not.toHaveBeenCalled()
  })
})
