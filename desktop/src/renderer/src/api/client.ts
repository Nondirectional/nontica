// Human API client: write operations only — reads come from the WS snapshot
// and incremental frames (D2: zero HTTP polling).

import type { Agent } from '../../../shared/protocol'

export interface CreateTaskInput {
  prompt: string
  cwd: string
  agent_id?: string
  model?: string
  thinking_level?: string
  priority?: number
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

export class HumanApi {
  constructor(private readonly baseUrl: () => string | Promise<string>) {}

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const base = await this.baseUrl()
    const res = await fetch(`${base}${path}`, {
      ...init,
      headers: { 'content-type': 'application/json', ...(init?.headers ?? {}) },
    })
    const body = (await res.json().catch(() => null)) as ({ error?: string } & Record<string, unknown>) | null
    if (!res.ok) {
      throw new ApiError(body?.error ?? `HTTP ${res.status}`, res.status)
    }
    return body as T
  }

  async createTask(input: CreateTaskInput): Promise<{ task_id: string }> {
    const body = await this.request<{ id: string }>('/api/tasks', {
      method: 'POST',
      body: JSON.stringify({
        prompt: input.prompt,
        cwd: input.cwd,
        agent_id: input.agent_id ?? '',
        model: input.model ?? '',
        thinking_level: input.thinking_level ?? '',
        priority: input.priority ?? 0,
        source: 'api',
      }),
    })
    return { task_id: body.id }
  }

  async cancelTask(taskId: string): Promise<void> {
    await this.request(`/api/tasks/${taskId}/cancel`, { method: 'POST', body: '{}' })
  }

  async steerTask(taskId: string, message: string): Promise<void> {
    await this.request(`/api/tasks/${taskId}/steer`, {
      method: 'POST',
      body: JSON.stringify({ message }),
    })
  }

  async listAgents(): Promise<Agent[]> {
    const body = await this.request<{ agents: Agent[] }>('/api/agents')
    return body.agents
  }
}

/** Singleton bound to the supervisor-provided port. */
let api: HumanApi | null = null

export function getApi(): HumanApi {
  if (!api) {
    api = new HumanApi(async () => {
      const status = await window.nontica.getStatus()
      return status.httpUrl
    })
  }
  return api
}
