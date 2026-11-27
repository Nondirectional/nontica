// HumanApi client tests with a mocked fetch.

import { describe, expect, it, vi, afterEach } from 'vitest'
import { HumanApi, ApiError } from './client'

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
  it('createTask posts the snake_case body and returns the task id', async () => {
    const fetchMock = okFetch({ id: 'task-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    const result = await api.createTask({ prompt: 'hi', cwd: '/tmp', agent_id: 'a1', thinking_level: 'low' })
    expect(result).toEqual({ task_id: 'task-1' })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('http://127.0.0.1:8080/api/tasks')
    expect(init.method).toBe('POST')
    const body = JSON.parse(String(init.body)) as Record<string, unknown>
    expect(body).toMatchObject({
      prompt: 'hi',
      cwd: '/tmp',
      agent_id: 'a1',
      thinking_level: 'low',
      source: 'api',
      priority: 0,
    })
  })

  it('cancelTask and steerTask hit the right endpoints', async () => {
    const fetchMock = okFetch({})
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    await api.cancelTask('t-1')
    await api.steerTask('t-1', 'focus on tests')
    const [cancelUrl, cancelInit] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(cancelUrl).toBe('http://127.0.0.1:8080/api/tasks/t-1/cancel')
    expect(cancelInit.method).toBe('POST')
    const [steerUrl, steerInit] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(steerUrl).toBe('http://127.0.0.1:8080/api/tasks/t-1/steer')
    expect(JSON.parse(String(steerInit.body))).toEqual({ message: 'focus on tests' })
  })

  it('listAgents unwraps the agents array', async () => {
    vi.stubGlobal(
      'fetch',
      okFetch({
        agents: [{ id: 'a1', name: 'coder', provider: 'pi', max_concurrent_tasks: 4, created_at: 'x', updated_at: 'y' }],
      }),
    )
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    const agents = await api.listAgents()
    expect(agents).toHaveLength(1)
    expect(agents[0].name).toBe('coder')
  })

  it('raises ApiError with the server message on failure', async () => {
    vi.stubGlobal('fetch', okFetch({ error: 'cwd must be an existing directory' }, 400))
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    await expect(api.createTask({ prompt: 'x', cwd: 'nope' })).rejects.toMatchObject({
      name: 'ApiError',
      status: 400,
      message: 'cwd must be an existing directory',
    })
    expect(new ApiError('m', 500).name).toBe('ApiError')
  })

  it('falls back to HTTP status text when the body is not JSON', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({ ok: false, status: 502, json: () => Promise.reject(new Error('bad json')) }),
    )
    const api = new HumanApi(() => 'http://127.0.0.1:8080')
    await expect(api.cancelTask('t')).rejects.toMatchObject({ status: 502, message: 'HTTP 502' })
  })

  it('sends Authorization: Bearer when the token provider yields a token', async () => {
    const fetchMock = okFetch({ id: 'task-1' })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(() => 'http://10.147.17.1:8080', () => 'tok-1')
    await api.createTask({ prompt: 'x', cwd: '/tmp' })
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect((init.headers as Record<string, string>).Authorization).toBe('Bearer tok-1')
  })

  it('omits Authorization when the token provider yields null or empty', async () => {
    const fetchMock = okFetch({ agents: [] })
    vi.stubGlobal('fetch', fetchMock)
    const api = new HumanApi(
      () => 'http://127.0.0.1:8080',
      async () => null,
    )
    await api.listAgents()
    const firstInit = (fetchMock.mock.calls[0] as [string, RequestInit])[1]
    expect((firstInit.headers as Record<string, string>).Authorization).toBeUndefined()

    const api2 = new HumanApi(() => 'http://127.0.0.1:8080', () => '')
    await api2.listAgents()
    const secondInit = (fetchMock.mock.calls[1] as [string, RequestInit])[1]
    expect((secondInit.headers as Record<string, string>).Authorization).toBeUndefined()
  })

  it('raises ApiError(401) when the server rejects the token', async () => {
    vi.stubGlobal('fetch', okFetch({ error: 'unauthorized' }, 401))
    const api = new HumanApi(() => 'http://127.0.0.1:8080', () => 'bad-token')
    await expect(api.cancelTask('t')).rejects.toMatchObject({ name: 'ApiError', status: 401 })
  })
})
