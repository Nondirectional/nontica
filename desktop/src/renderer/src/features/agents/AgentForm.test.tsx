// AgentForm tests: create payload, edit sends only the diff, '' clears /
// unbinds, empty name blocks submit, server 4xx keeps the form intact,
// keyed-remount re-priming (no effect), success re-baselines from the
// server's response. Pure helpers live in agent-form.ts and are tested from
// there.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { ToastProvider, ConfirmProvider } from '@non/ui'
import { AgentForm } from './AgentForm'
import { NO_PROJECT, diffAgentForm, emptyForm, parseMaxConcurrent, type FormState } from './agent-form'
import { INHERIT_MODEL } from './model-options'
import type { Agent, Project, Runtime, RuntimeModel } from '../../../../shared/protocol'
import { realtimeStore } from '../../store/realtime'

const { createAgentMock, updateAgentMock, toastError, toastSuccess } = vi.hoisted(() => ({
  createAgentMock: vi.fn(),
  updateAgentMock: vi.fn(),
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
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
  getApi: () => ({
    createAgent: (input: unknown) => createAgentMock(input),
    updateAgent: (id: string, patch: unknown) => updateAgentMock(id, patch),
  }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: toastSuccess,
      info: (): void => {},
      warning: (): void => {},
    }),
  }
})

function rm(id: string, provider: string, over: Partial<RuntimeModel> = {}): RuntimeModel {
  return {
    id,
    name: id.toUpperCase(),
    provider,
    api: 'openai-responses',
    reasoning: true,
    context_window: 400000,
    max_tokens: 128000,
    ...over,
  }
}

const runtimeOnline: Runtime = {
  id: 'rt-1',
  daemon_id: 'd-1',
  provider: 'pi',
  device_name: 'macbook',
  status: 'online',
  max_concurrent_tasks: 2,
  created_at: '2026-11-28T00:00:00Z',
  models: [
    rm('gpt-5', 'openai', { name: 'GPT-5' }),
    rm('o3', 'openai', { context_window: 200000, name: 'o3 (OpenAI)' }),
    rm('claude-sonnet-4-5', 'anthropic', { name: 'Claude Sonnet 4.5' }),
  ],
}
const runtimeOffline: Runtime = { ...runtimeOnline, id: 'rt-2', device_name: 'box', status: 'offline' }
/** Online runtime whose model list does not contain the loaded agent's model. */
const runtimeOther: Runtime = {
  ...runtimeOnline,
  id: 'rt-3',
  device_name: 'mini',
  models: [rm('gemini-3', 'google', { name: 'Gemini 3' })],
}

const loaded: Agent = {
  id: 'ag-1',
  workspace_id: 'ws-1',
  name: 'reviewer',
  provider: 'pi',
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  model: 'openai/gpt-5',
  thinking_level: 'high',
  instruction: 'review carefully',
  runtime_id: 'rt-1',
  max_concurrent_tasks: 1,
  created_at: '2026-11-28T00:00:00Z',
  updated_at: '2026-11-28T00:00:00Z',
}

const WID = '11111111-1111-4111-8111-111111111111'

function project(id: string, name: string): Project {
  return {
    id,
    workspace_id: WID,
    name,
    root_path: `/work/${id}`,
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
  }
}

/** The page mounts AgentForm keyed by agent id (edit) / "new" (create); a
 *  switch remounts and useState re-primes — there is no open/effect to spy
 *  on, so success is observed through onSaved instead of dialog closing. */
function renderForm(agent: Agent | null, runtimes: Runtime[] = [runtimeOnline, runtimeOffline]) {
  const onSaved = vi.fn()
  render(
    <ToastProvider>
      <ConfirmProvider>
        <AgentForm
          mode={agent === null ? 'create' : 'edit'}
          agent={agent}
          runtimes={runtimes}
          onSaved={onSaved}
          onCancel={() => {}}
        />
      </ConfirmProvider>
    </ToastProvider>,
  )
  return { onSaved }
}

/** The model field is a searchable Select: the trigger is role=combobox, the
 * options mount in a popover (role=option) only while open. */
function modelCombobox(): HTMLElement {
  return screen.getByRole('combobox', { name: '模型' })
}

async function pickModel(label: string | RegExp): Promise<void> {
  fireEvent.click(modelCombobox())
  fireEvent.click(await screen.findByRole('option', { name: label }))
}

beforeEach(() => {
  cleanup()
  createAgentMock.mockReset()
  updateAgentMock.mockReset()
  toastError.mockReset()
  toastSuccess.mockReset()
  // 成功响应必须是完整 Agent（保存成功后 formFromAgent(response) 以它为新
  // 基线）；create 的 name 跟随请求输入，模拟服务端回显。
  createAgentMock.mockImplementation((input: { name?: string }) =>
    Promise.resolve({ ...loaded, id: 'ag-new', name: input.name ?? 'created' }),
  )
  updateAgentMock.mockResolvedValue(loaded)
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('AgentForm helpers (agent-form.ts)', () => {
  it('parseMaxConcurrent accepts positive integers only', () => {
    expect(parseMaxConcurrent('1')).toBe(1)
    expect(parseMaxConcurrent(' 3 ')).toBe(3)
    expect(parseMaxConcurrent('0')).toBeNull()
    expect(parseMaxConcurrent('-1')).toBeNull()
    expect(parseMaxConcurrent('1.5')).toBeNull()
    expect(parseMaxConcurrent('')).toBeNull()
  })

  it('diffAgentForm only reports changed fields and keeps "" as a real clear', () => {
    const initial: FormState = {
      ...emptyForm(),
      name: 'reviewer',
      projectId: 'p-1',
      instruction: 'review carefully',
      model: 'openai/gpt-5',
      thinking: 'high',
      runtimeId: 'rt-1',
      maxConcurrent: '1',
    }
    expect(diffAgentForm(initial, initial)).toEqual({})
    expect(diffAgentForm(initial, { ...initial, model: '' })).toEqual({ model: '' })
    expect(diffAgentForm(initial, { ...initial, runtimeId: '' })).toEqual({ runtime_id: '' })
    // 改绑 / 解绑都在 patch 里按 pointer 语义呈现：非空 = 改绑，'' = 解绑。
    expect(diffAgentForm(initial, { ...initial, projectId: 'p-2' })).toEqual({ project_id: 'p-2' })
    expect(diffAgentForm(initial, { ...initial, projectId: '' })).toEqual({ project_id: '' })
    // A whitespace-only name edit trims back to the same value: not a change.
    expect(diffAgentForm(initial, { ...initial, maxConcurrent: '2', name: ' reviewer ' })).toEqual({
      max_concurrent_tasks: 2,
    })
    expect(diffAgentForm(initial, { ...initial, name: 'reviewer-2' })).toEqual({ name: 'reviewer-2' })
  })
})

describe('AgentForm create', () => {
  it('is disabled while the name is empty', () => {
    renderForm(null)
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
  })

  it('is disabled when max_concurrent is not a positive integer', () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '0' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
  })

  it('posts the form with empty optional fields as empty strings', async () => {
    const { onSaved } = renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: '  bot  ' } })
    fireEvent.change(screen.getByLabelText(/指令/), { target: { value: 'be brief' } })
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith({
      name: 'bot',
      instruction: 'be brief',
      model: '',
      thinking_level: '',
      runtime_id: '',
      max_concurrent_tasks: 2,
      skills: [],
      mcp: [],
      mcp_enabled: false,
      mcp_inherit_pi: false,
      extensions_inherit_pi: false,
      followup_suggestions: false,
      // 未选择项目 → 不绑定，create 请求体带空串（服务端存 NULL）。
      project_id: '',
    })
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'ag-new', name: 'bot' })))
    expect(toastSuccess).toHaveBeenCalledWith('agent 已创建')
  })

  it('sends parsed skills and wire-shaped MCP servers, with the gate', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText(/^Skills/), {
      target: { value: '/skills/a\n\n  /skills/b/SKILL.md  \n' },
    })
    fireEvent.click(screen.getByRole('button', { name: '添加服务器' }))
    fireEvent.change(screen.getByLabelText('服务器名称'), { target: { value: 'fs' } })
    fireEvent.change(screen.getByLabelText(/^命令/), { target: { value: 'npx' } })
    fireEvent.change(screen.getByLabelText(/^参数/), { target: { value: '-y\nserver-fs\n/tmp' } })
    fireEvent.change(screen.getByLabelText(/^环境变量/), { target: { value: 'API_KEY=secret' } })
    fireEvent.click(screen.getByRole('switch', { name: '启用 MCP' }))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(
      expect.objectContaining({
        skills: ['/skills/a', '/skills/b/SKILL.md'],
        mcp: [
          {
            name: 'fs',
            transport: 'stdio',
            command: 'npx',
            args: ['-y', 'server-fs', '/tmp'],
            env: { API_KEY: 'secret' },
          },
        ],
        mcp_enabled: true,
      }),
    )
  })

  it('create: flipping the inherit switch sends mcp_inherit_pi: true', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.click(screen.getByRole('switch', { name: '继承 Pi MCP' }))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(
      expect.objectContaining({ mcp_inherit_pi: true }),
    )
  })

  it('renders the 继承 Pi 扩展 switch in the form', () => {
    renderForm(null)
    expect(screen.getByRole('switch', { name: '继承 Pi 扩展' })).toBeTruthy()
    expect(screen.getByText(/请只对可信 agent 开启/)).toBeTruthy()
  })

  it('create: flipping the extensions switch sends extensions_inherit_pi: true', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.click(screen.getByRole('switch', { name: '继承 Pi 扩展' }))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(
      expect.objectContaining({ extensions_inherit_pi: true }),
    )
  })

  it('edit: flipping the extensions switch sends a diff-only patch with just that field', async () => {
    renderForm(loaded)
    fireEvent.click(screen.getByRole('switch', { name: '继承 Pi 扩展' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { extensions_inherit_pi: true }))
  })

  it('edit: toggling off from a loaded true sends extensions_inherit_pi: false', async () => {
    renderForm({ ...loaded, extensions_inherit_pi: true })
    fireEvent.click(screen.getByRole('switch', { name: '继承 Pi 扩展' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { extensions_inherit_pi: false }))
  })

  it('renders the follow-up suggestions switch, off by default', () => {
    renderForm(null)
    expect(screen.getByRole('switch', { name: '后续提问建议' })).not.toBeChecked()
  })

  it('edit: the follow-up suggestions switch reflects the loaded agent flag', () => {
    renderForm({ ...loaded, followup_suggestions: true })
    expect(screen.getByRole('switch', { name: '后续提问建议' })).toBeChecked()
  })

  it('create: flipping the follow-up suggestions switch sends followup_suggestions: true', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.click(screen.getByRole('switch', { name: '后续提问建议' }))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(
      expect.objectContaining({ extensions_inherit_pi: false, followup_suggestions: true }),
    )
  })

  it('edit: flipping the follow-up suggestions switch sends a diff-only patch with just that field', async () => {
    renderForm(loaded)
    fireEvent.click(screen.getByRole('switch', { name: '后续提问建议' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { followup_suggestions: true }))
  })

  it('edit: toggling off from a loaded true sends followup_suggestions: false', async () => {
    renderForm({ ...loaded, followup_suggestions: true })
    fireEvent.click(screen.getByRole('switch', { name: '后续提问建议' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { followup_suggestions: false }))
  })

  it('edit: an untouched follow-up suggestions switch is not in the PATCH body', async () => {
    renderForm({ ...loaded, followup_suggestions: true })
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    // Only the changed field is sent; the untouched switch (loaded true) is absent.
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { name: 'renamed' }))
  })

  it('edit: flipping the inherit switch sends a diff-only patch', async () => {
    renderForm(loaded)
    fireEvent.click(screen.getByRole('switch', { name: '继承 Pi MCP' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { mcp_inherit_pi: true }))
  })

  it('blocks submit on a relative skill path and an MCP row without a command', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: 'skills/a' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(screen.getByText('skill 路径必须是 runtime 上的绝对路径')).toBeTruthy()
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '/skills/a' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '添加服务器' }))
    fireEvent.change(screen.getByLabelText('服务器名称'), { target: { value: 'fs' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(screen.getByText('服务器 fs：stdio 服务器需要 command')).toBeTruthy()
  })

  it('create: picking a project sends project_id with the project id', async () => {
    realtimeStore.upsertProject(project('p-1', 'shop'))
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.click(screen.getByRole('combobox', { name: '所属项目' }))
    fireEvent.click(await screen.findByRole('option', { name: 'shop' }))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(expect.objectContaining({ project_id: 'p-1' }))
  })
})

describe('AgentForm edit (capabilities)', () => {
  it('sends skills / mcp only when the parsed list changed; blank rows and trailing newlines are noise', async () => {
    const agent: Agent = {
      ...loaded,
      skills: ['/skills/a'],
      mcp: [{ name: 'fs', transport: 'stdio', command: 'npx', args: ['-y', 'srv'] }],
      mcp_enabled: false,
    }
    renderForm(agent)
    // Same skills with a trailing blank line and whitespace: no patch key.
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '  /skills/a  \n\n' } })
    // Add an empty MCP row: still no change.
    fireEvent.click(screen.getByRole('button', { name: '添加服务器' }))
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '/skills/a\n/skills/b' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { skills: ['/skills/a', '/skills/b'] }))
  })

  it('sends mcp: [] and mcp_enabled when the list is emptied and the gate flipped', async () => {
    const agent: Agent = {
      ...loaded,
      skills: [],
      mcp: [{ name: 'fs', transport: 'stdio', command: 'npx' }],
      mcp_enabled: true,
    }
    renderForm(agent)
    fireEvent.click(screen.getByRole('button', { name: '删除服务器 fs' }))
    fireEvent.click(screen.getByRole('switch', { name: '启用 MCP' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { mcp: [], mcp_enabled: false }),
    )
  })
})

describe('AgentForm edit (project binding)', () => {
  it('edit: rebinding to another project sends project_id with the new id', async () => {
    realtimeStore.upsertProject(project('p-1', 'shop'))
    realtimeStore.upsertProject(project('p-2', 'blog'))
    renderForm({ ...loaded, project_id: 'p-1' })
    expect(screen.getByRole('combobox', { name: '所属项目' })).toHaveTextContent('shop')
    fireEvent.click(screen.getByRole('combobox', { name: '所属项目' }))
    fireEvent.click(await screen.findByRole('option', { name: 'blog' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { project_id: 'p-2' }))
  })

  it('edit: unbinding via 不绑定 sends project_id: ""', async () => {
    realtimeStore.upsertProject(project('p-1', 'shop'))
    renderForm({ ...loaded, project_id: 'p-1' })
    fireEvent.click(screen.getByRole('combobox', { name: '所属项目' }))
    fireEvent.click(await screen.findByRole('option', { name: '不绑定（整个工作区可用）' }))
    expect(screen.getByRole('combobox', { name: '所属项目' })).toHaveTextContent('不绑定（整个工作区可用）')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    // '' 是真实的解绑语义：patch 必须带上空串，而不是省略键。
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { project_id: '' }))
  })

  it('edit: an untouched project select is not in the PATCH body', async () => {
    realtimeStore.upsertProject(project('p-1', 'shop'))
    renderForm({ ...loaded, project_id: 'p-1' })
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    // 只改名称：patch 不含 project_id 键（否则会误解绑）。
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { name: 'renamed' }))
    expect(updateAgentMock.mock.calls[0][1]).not.toHaveProperty('project_id')
  })

  it('disables the project select for a workspace agent with the hint', () => {
    realtimeStore.upsertProject(project('p-1', 'shop'))
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    renderForm(nino)
    expect(screen.getByRole('combobox', { name: '所属项目' })).toBeDisabled()
    expect(screen.getByText('工作区 agent 不绑定项目')).toBeTruthy()
  })

  it('keeps the select enabled for a normal agent and defaults to 不绑定', () => {
    renderForm(loaded)
    expect(screen.getByRole('combobox', { name: '所属项目' })).toBeEnabled()
    expect(screen.getByRole('combobox', { name: '所属项目' })).toHaveTextContent('不绑定（整个工作区可用）')
  })

  it('the sentinel NO_PROJECT is never a real project id', () => {
    // The select value for an unbound agent maps to the sentinel; onValueChange
    // maps it back to ''. A project whose id equals the sentinel would break
    // the round trip — the constant is a fixed string so this can never happen
    // with server-issued UUIDs, but the test pins the shape.
    expect(NO_PROJECT).toBe('__none__')
    expect(NO_PROJECT).not.toBe('')
  })
})

describe('AgentForm edit', () => {
  it('locks the name of a workspace (system_key) agent but allows editing a normal one', () => {
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    renderForm(nino)
    expect(screen.getByLabelText(/^名称/)).toBeDisabled()
    expect(screen.getByText('工作区 agent 不可改名')).toBeTruthy()
    cleanup()
    renderForm(loaded)
    expect(screen.getByLabelText(/^名称/)).toBeEnabled()
  })

  it('sends only the changed field', async () => {
    renderForm(loaded)
    await pickModel('claude-sonnet-4-5 · Claude Sonnet 4.5 · 400K')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledTimes(1))
    expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { model: 'anthropic/claude-sonnet-4-5' })
  })

  it('sends "" when the model is set back to "继承 runtime 默认"', async () => {
    renderForm(loaded)
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    await pickModel('继承 runtime 默认')
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { model: '' }))
  })

  it('an untouched form disables both save and revert and sends no PATCH', async () => {
    renderForm(loaded)
    // Untouched: dirty=false → 保存（空 PATCH 是 no-op 请求）与「放弃更改」都禁用。
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await new Promise((r) => setTimeout(r, 20))
    expect(updateAgentMock).not.toHaveBeenCalled()
  })

  it('re-baselines from the server response: after a save, reverting to the response values disables save again', async () => {
    // 服务端可能规范化字段（这里 max 1 → 2）；成功后基线必须是响应，不是发表单。
    updateAgentMock.mockResolvedValueOnce({ ...loaded, max_concurrent_tasks: 2 })
    const { onSaved } = renderForm(loaded)
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalledTimes(1))
    // 成功文案被锁住：编辑「已保存」/ 新建「已创建」。
    expect(toastSuccess).toHaveBeenCalledWith('agent 已保存')
    // 基线 = 响应（max 2），表单显示的也是 2 → diff 为空 → 保存 / 放弃禁用。
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
    // 改回载入时的旧值 1：与响应基线的 diff 非空 → 保存可用。
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '1' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
  })

  it('放弃更改 restores the loaded values and disables itself', () => {
    renderForm(loaded)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '放弃更改' }))
    expect(screen.getByLabelText(/^名称/)).toHaveValue('reviewer')
    expect(screen.getByLabelText('并发上限')).toHaveValue(1)
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
  })

  it('the header title follows form.name live and falls back to （未命名） when blank', () => {
    renderForm(loaded)
    expect(screen.getByRole('heading', { name: 'reviewer' })).toBeTruthy()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    expect(screen.getByRole('heading', { name: 'renamed' })).toBeTruthy()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: '   ' } })
    expect(screen.getByRole('heading', { name: '（未命名）' })).toBeTruthy()
    cleanup()
    renderForm(null)
    // create 态标题固定为「新建 agent」。
    expect(screen.getByRole('heading', { name: '新建 agent' })).toBeTruthy()
  })

  it('keeps the form intact and toasts the server message on a 4xx', async () => {
    updateAgentMock.mockRejectedValueOnce(
      new (class extends Error {
        status = 400
      })('runtime not found'),
    )
    const { onSaved } = renderForm(loaded)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('runtime not found'))
    // 表单仍在、值未动、onSaved 未被调用（没有「成功」副作用）。
    expect(onSaved).not.toHaveBeenCalled()
    expect(screen.getByLabelText(/^名称/)).toHaveValue('renamed')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
  })
})

describe('AgentForm model selector', () => {
  it('is a searchable combobox listing the bound runtime models, filterable by keyword', async () => {
    renderForm(loaded)
    const combobox = modelCombobox()
    expect(combobox).toHaveAttribute('aria-haspopup', 'listbox')
    fireEvent.click(combobox)
    expect(await screen.findByRole('option', { name: '继承 runtime 默认' })).toBeTruthy()
    // Only rt-1's models (the agent is bound to it); rt-2 (offline) and rt-3 are not offered.
    // "GPT-5" only differs from the id by case → name omitted from the label.
    expect(screen.getByRole('option', { name: 'gpt-5 · 400K' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'claude-sonnet-4-5 · Claude Sonnet 4.5 · 400K' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: /gemini/ })).toBeNull()
    fireEvent.change(screen.getByLabelText('搜索'), { target: { value: 'claude' } })
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual([
      'claude-sonnet-4-5 · Claude Sonnet 4.5 · 400K',
    ])
  })

  it('unbound agent: offers the union of online runtimes with a source suffix', async () => {
    renderForm(null, [runtimeOnline, runtimeOffline, runtimeOther])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.click(modelCombobox())
    await screen.findByRole('option', { name: '继承 runtime 默认' })
    expect(screen.getByRole('option', { name: 'gpt-5 · 400K · macbook' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'gemini-3 · Gemini 3 · 400K · mini' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: /box/ })).toBeNull()
  })

  it('switching the runtime clears a model the new runtime does not list', async () => {
    renderForm(loaded, [runtimeOnline, runtimeOther])
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    fireEvent.click(screen.getByRole('combobox', { name: 'Runtime' }))
    fireEvent.click(await screen.findByRole('option', { name: 'mini' }))
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { runtime_id: 'rt-3', model: '' }))
  })

  it('switching the runtime keeps a model both runtimes list', async () => {
    renderForm(loaded, [runtimeOnline, { ...runtimeOther, models: [rm('gpt-5', 'openai')] }])
    fireEvent.click(screen.getByRole('combobox', { name: 'Runtime' }))
    fireEvent.click(await screen.findByRole('option', { name: 'mini' }))
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { runtime_id: 'rt-3' }))
  })

  it('unbinds to "任意在线 runtime" → models of every online runtime, current model kept when listed', async () => {
    renderForm(loaded, [runtimeOnline, runtimeOffline])
    fireEvent.click(screen.getByRole('combobox', { name: 'Runtime' }))
    fireEvent.click(await screen.findByRole('option', { name: '任意在线 runtime' }))
    // openai/gpt-5 is still offered by the online runtime → kept.
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    expect(screen.getByText('provider/id；留空继承 runtime 默认')).toBeTruthy()
  })

  it('an agent model missing from the list is kept verbatim as "（当前值，不在列表中）" and not patched', async () => {
    renderForm({ ...loaded, model: 'openai/gpt-4o' })
    expect(modelCombobox()).toHaveTextContent('openai/gpt-4o（当前值，不在列表中）')
    fireEvent.click(modelCombobox())
    const stray = await screen.findByRole('option', { name: 'openai/gpt-4o（当前值，不在列表中）' })
    expect(stray).toHaveAttribute('aria-selected', 'true')
    // Untouched: the save button is disabled (empty diff), so no request at all.
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await new Promise((r) => setTimeout(r, 20))
    expect(updateAgentMock).not.toHaveBeenCalled()
    // Touching another field sends only that field — the model is not in the patch.
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { name: 'renamed' }))
  })

  it('disables the model Select and shows the hint when no runtime reports models', () => {
    const bare: Runtime = { ...runtimeOnline, models: [] }
    renderForm(null, [bare])
    expect(modelCombobox()).toBeDisabled()
    expect(screen.getByText('runtime 未上报模型列表')).toBeTruthy()
    expect(screen.queryByText('provider/id；留空继承 runtime 默认')).toBeNull()
  })

  it('disables the Select with no runtimes at all (old server: models absent)', () => {
    const { models: _ignored, ...legacy } = runtimeOnline
    renderForm(null, [legacy])
    expect(modelCombobox()).toBeDisabled()
    expect(screen.getByText('runtime 未上报模型列表')).toBeTruthy()
  })

  it('keeps the Select enabled when the list is empty but the agent already has a model', async () => {
    renderForm({ ...loaded, runtime_id: 'rt-2' }, [runtimeOnline, { ...runtimeOffline, models: [] }])
    expect(modelCombobox()).toBeEnabled()
    expect(modelCombobox()).toHaveTextContent('openai/gpt-5（当前值，不在列表中）')
    fireEvent.click(modelCombobox())
    expect(await screen.findByRole('option', { name: 'openai/gpt-5（当前值，不在列表中）' })).toBeTruthy()
    expect(screen.getByText('provider/id；留空继承 runtime 默认')).toBeTruthy()
  })

  it('create: the picked selector lands in the create payload', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    await pickModel('o3 · o3 (OpenAI) · 200K')
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(expect.objectContaining({ model: 'openai/o3', runtime_id: '' }))
  })

  it('sentinel round trip: INHERIT_MODEL is never sent as a selector', async () => {
    renderForm({ ...loaded, model: '' })
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(INHERIT_MODEL).not.toBe('')
  })
})
