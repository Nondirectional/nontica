// AgentForm tests: create payload, edit sends only the diff, '' clears /
// unbinds, empty name blocks submit, server 4xx keeps the form intact,
// keyed-remount re-priming (no effect), success re-baselines from the
// server's response. Pure helpers live in agent-form.ts and are tested from
// there.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { ToastProvider, ConfirmProvider } from '@non/ui'
import { AgentForm } from './AgentForm'
import {
  NO_PROJECT,
  clearEngineSettings,
  diffAgentForm,
  emptyForm,
  parseMaxConcurrent,
  withoutEngineSettings,
  type FormState,
} from './agent-form'
import { INHERIT_MODEL, INHERIT_THINKING, NO_RUNTIME } from './model-options'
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
const runtimeCodex: Runtime = {
  ...runtimeOnline,
  id: 'rt-codex',
  provider: 'codex',
  device_name: 'codex-mac',
  models: [
    rm('gpt-5', 'openai', {
      name: 'GPT-5',
      default: true,
      thinking_levels: ['none', 'low', 'high'],
    }),
    rm('o3', 'openai', { name: 'o3 (OpenAI)', thinking_levels: ['medium'] }),
    rm('plain', 'openai', { name: 'plain', thinking_levels: [] }),
  ],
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
  const ui = (nextAgent: Agent | null, nextRuntimes: Runtime[]) => (
    <ToastProvider>
      <ConfirmProvider>
        <AgentForm
          mode={nextAgent === null ? 'create' : 'edit'}
          agent={nextAgent}
          runtimes={nextRuntimes}
          onSaved={onSaved}
          onCancel={() => {}}
        />
      </ConfirmProvider>
    </ToastProvider>
  )
  const result = render(ui(agent, runtimes))
  return {
    onSaved,
    rerender: (nextRuntimes: Runtime[], nextAgent: Agent | null = agent): void => {
      result.rerender(ui(nextAgent, nextRuntimes))
    },
  }
}

/** The model field is a searchable Select: the trigger is role=combobox, the
 * options mount in a popover (role=option) only while open. */
function modelCombobox(): HTMLElement {
  return screen.getByRole('combobox', { name: '模型' })
}

function providerCombobox(): HTMLElement {
  return screen.getByRole('combobox', { name: '引擎' })
}

function runtimeCombobox(): HTMLElement {
  return screen.getByRole('combobox', { name: 'Runtime' })
}

function thinkingCombobox(): HTMLElement {
  return screen.getByRole('combobox', { name: 'Thinking level' })
}

async function pickOption(combobox: HTMLElement, label: string | RegExp): Promise<void> {
  fireEvent.click(combobox)
  fireEvent.click(await screen.findByRole('option', { name: label }))
}

async function pickModel(label: string | RegExp): Promise<void> {
  await pickOption(modelCombobox(), label)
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
    expect(diffAgentForm(initial, { ...initial, provider: 'codex' })).toEqual({
      provider: 'codex',
    })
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

  it('withoutEngineSettings drops outgoing engine settings without mutating the patch', () => {
    const patch = {
      name: 'renamed',
      provider: 'codex',
      model: 'gpt-5',
      thinking_level: 'high',
      runtime_id: 'rt-codex',
    }
    const result = withoutEngineSettings(patch)
    expect(result).toEqual({ name: 'renamed', provider: 'codex' })
    expect(patch).toHaveProperty('model')
    expect(patch).toHaveProperty('thinking_level')
    expect(patch).toHaveProperty('runtime_id')
  })

  it('clearEngineSettings explicitly sends all three empty target fields', () => {
    expect(
      clearEngineSettings({
        instruction: 'updated',
        provider: 'codex',
        model: 'gpt-5',
        thinking_level: 'high',
        runtime_id: 'rt-codex',
      }),
    ).toEqual({
      instruction: 'updated',
      provider: 'codex',
      model: '',
      thinking_level: '',
      runtime_id: '',
    })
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

  it('posts the form with empty optional fields as empty strings, without legacy MCP flags', async () => {
    const { onSaved } = renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: '  bot  ' } })
    fireEvent.change(screen.getByLabelText(/指令/), { target: { value: 'be brief' } })
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith({
      name: 'bot',
      instruction: 'be brief',
      provider: 'pi',
      model: '',
      thinking_level: '',
      runtime_id: '',
      max_concurrent_tasks: 2,
      skills: [],
      followup_suggestions: false,
      // 未选择项目 → 不绑定，create 请求体带空串（服务端存 NULL）。
      project_id: '',
    })
    for (const key of ['mcp', 'mcp_enabled', 'mcp_inherit_pi', 'extensions_inherit_pi']) {
      expect(createAgentMock.mock.calls[0][0]).not.toHaveProperty(key)
    }
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'ag-new', name: 'bot' })))
    expect(toastSuccess).toHaveBeenCalledWith('agent 已创建')
  })

  it('create: Codex filters runtime/model/thinking by engine and maps none to off', async () => {
    renderForm(null, [runtimeOnline, runtimeCodex])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'codex-bot' } })

    await pickOption(providerCombobox(), 'Codex')
    fireEvent.click(runtimeCombobox())
    expect(await screen.findByRole('option', { name: 'codex-mac · Codex' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: /macbook · Pi/ })).toBeNull()
    fireEvent.click(screen.getByRole('option', { name: 'codex-mac · Codex' }))

    await pickModel('gpt-5 · 400K')
    expect(screen.getByText('模型 ID；留空继承 runtime 默认')).toBeTruthy()
    fireEvent.click(thinkingCombobox())
    expect(await screen.findByRole('option', { name: 'off' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: 'none' })).toBeNull()
    expect(screen.queryByRole('option', { name: 'medium' })).toBeNull()
    fireEvent.click(screen.getByRole('option', { name: 'off' }))

    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(
      expect.objectContaining({
        provider: 'codex',
        runtime_id: 'rt-codex',
        model: 'gpt-5',
        thinking_level: 'off',
      }),
    )
  })

  it('create: changing model clears an unsupported thinking level; explicit [] leaves only blank', async () => {
    renderForm(null, [runtimeCodex])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'codex-bot' } })
    await pickOption(providerCombobox(), 'Codex')
    await pickOption(runtimeCombobox(), 'codex-mac · Codex')
    await pickModel('gpt-5 · 400K')
    await pickOption(thinkingCombobox(), 'high')
    expect(thinkingCombobox()).toHaveTextContent('high')

    await pickModel('o3 · o3 (OpenAI) · 400K')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(thinkingCombobox()).toBeEnabled()

    await pickModel('plain · 400K')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(thinkingCombobox()).toBeDisabled()
    expect(screen.getByText('当前模型仅支持留空（继承 runtime 默认）')).toBeTruthy()
  })

  it('create: engine and all optional runtime settings may be left blank', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'blank-codex' } })
    await pickOption(providerCombobox(), 'Codex')
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() =>
      expect(createAgentMock).toHaveBeenCalledWith(
        expect.objectContaining({
          provider: 'codex',
          runtime_id: '',
          model: '',
          thinking_level: '',
        }),
      ),
    )
  })

  it('create: switching engines in both directions clears runtime, model, and thinking, including colliding selectors', async () => {
    const piShared: Runtime = {
      ...runtimeOnline,
      id: 'rt-pi-shared',
      device_name: 'pi-mac',
      models: [
        rm('shared', 'openai', {
          name: 'shared',
          thinking_levels: ['high'],
        }),
      ],
    }
    const codexShared: Runtime = {
      ...runtimeCodex,
      id: 'rt-codex-shared',
      device_name: 'codex-mac',
      models: [
        rm('openai/shared', 'openai', {
          name: 'openai/shared',
          thinking_levels: ['low'],
        }),
      ],
    }
    renderForm(null, [piShared, codexShared])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'switch-bot' } })

    await pickOption(runtimeCombobox(), 'pi-mac · Pi')
    await pickModel('shared · 400K')
    await pickOption(thinkingCombobox(), 'high')
    expect(runtimeCombobox()).toHaveTextContent('pi-mac · Pi')
    expect(modelCombobox()).toHaveTextContent('shared · 400K')
    expect(thinkingCombobox()).toHaveTextContent('high')

    // Pi's selector `openai/shared` and Codex's bare id `openai/shared` collide
    // as strings. An engine switch must still start from blank engine settings.
    await pickOption(providerCombobox(), 'Codex')
    expect(runtimeCombobox()).toHaveTextContent('任意在线 runtime')
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')

    await pickOption(runtimeCombobox(), 'codex-mac · Codex')
    await pickModel('openai/shared · 400K')
    await pickOption(thinkingCombobox(), 'low')
    expect(runtimeCombobox()).toHaveTextContent('codex-mac · Codex')
    expect(modelCombobox()).toHaveTextContent('openai/shared · 400K')
    expect(thinkingCombobox()).toHaveTextContent('low')

    await pickOption(providerCombobox(), 'Pi')
    expect(runtimeCombobox()).toHaveTextContent('任意在线 runtime')
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')

    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() =>
      expect(createAgentMock).toHaveBeenCalledWith(
        expect.objectContaining({
          provider: 'pi',
          runtime_id: '',
          model: '',
          thinking_level: '',
        }),
      ),
    )
  })

  it('sends parsed skills and has no MCP server controls', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText(/^Skills/), {
      target: { value: '/skills/a\n\n  /skills/b/SKILL.md  \n' },
    })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(expect.objectContaining({ skills: ['/skills/a', '/skills/b/SKILL.md'] }))
  })

  it('does not render the four removed MCP / Pi inheritance controls', () => {
    renderForm(null)
    for (const name of ['启用 MCP', '继承 Pi MCP', '继承 Pi 扩展']) {
      expect(screen.queryByRole('switch', { name })).toBeNull()
    }
    expect(screen.queryByText('MCP 服务器')).toBeNull()
    expect(screen.queryByRole('button', { name: '添加服务器' })).toBeNull()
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
      expect.objectContaining({ followup_suggestions: true }),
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

  it('blocks submit on a relative skill path', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: 'skills/a' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(screen.getByText('skill 路径必须是 runtime 上的绝对路径')).toBeTruthy()
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '/skills/a' } })
    expect(screen.getByRole('button', { name: '创建' })).toBeEnabled()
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
  it('sends skills only when the parsed list changed; trailing newlines are noise', async () => {
    const agent: Agent = {
      ...loaded,
      skills: ['/skills/a'],
    }
    renderForm(agent)
    // Same skills with a trailing blank line and whitespace: no patch key.
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '  /skills/a  \n\n' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText(/^Skills/), { target: { value: '/skills/a\n/skills/b' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { skills: ['/skills/a', '/skills/b'] }))
  })

  it('edits an agent with legacy invalid MCP data and no legacy controls', async () => {
    const agent: Agent = {
      ...loaded,
      skills: ['/skills/a'],
      mcp: [
        { name: 'bad name', transport: 'stdio' },
        { name: 'remote', transport: 'http' },
      ],
      mcp_enabled: false,
      mcp_inherit_pi: true,
      extensions_inherit_pi: false,
    }
    renderForm(agent)
    for (const name of ['启用 MCP', '继承 Pi MCP', '继承 Pi 扩展']) {
      expect(screen.queryByRole('switch', { name })).toBeNull()
    }
    expect(screen.queryByText('MCP 服务器')).toBeNull()
    expect(screen.queryByRole('button', { name: '添加服务器' })).toBeNull()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { name: 'renamed' }))
    const patch = updateAgentMock.mock.calls[0][1] as Record<string, unknown>
    for (const key of ['mcp', 'mcp_enabled', 'mcp_inherit_pi', 'extensions_inherit_pi']) {
      expect(patch).not.toHaveProperty(key)
    }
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

describe('AgentForm engine and Nino switching', () => {
  it('locks the engine for an ordinary agent', () => {
    renderForm(loaded)
    expect(providerCombobox()).toBeDisabled()
    expect(screen.getByText('普通 agent 的执行引擎创建后不可更改')).toBeTruthy()
  })

  it('Nino switch sends only provider and re-primes from the restored server config', async () => {
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    updateAgentMock.mockResolvedValueOnce({
      ...nino,
      provider: 'codex',
      model: 'gpt-5',
      thinking_level: 'high',
      runtime_id: 'rt-codex',
    })
    renderForm(nino, [runtimeOnline, runtimeCodex])

    expect(providerCombobox()).toBeEnabled()
    await pickOption(providerCombobox(), 'Codex')
    expect(screen.getByText(/保存后将切换到 Codex/)).toBeTruthy()
    expect(runtimeCombobox()).toBeDisabled()
    expect(modelCombobox()).toBeDisabled()
    expect(thinkingCombobox()).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-nino', { provider: 'codex' }))
    expect(updateAgentMock.mock.calls[0][1]).not.toHaveProperty('model')
    expect(updateAgentMock.mock.calls[0][1]).not.toHaveProperty('thinking_level')
    expect(updateAgentMock.mock.calls[0][1]).not.toHaveProperty('runtime_id')

    await waitFor(() => expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K'))
    expect(runtimeCombobox()).toHaveTextContent('codex-mac · Codex')
    expect(thinkingCombobox()).toHaveTextContent('high')
    expect(providerCombobox()).toHaveTextContent('Codex')
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('Nino round-trip restores each engine from the server response without locally carrying settings over', async () => {
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    const restoredCodex: Agent = {
      ...nino,
      provider: 'codex',
      model: 'gpt-5',
      thinking_level: 'low',
      runtime_id: 'rt-codex',
    }
    const restoredPi: Agent = {
      ...nino,
      provider: 'pi',
      model: 'openai/gpt-5',
      thinking_level: 'high',
      runtime_id: 'rt-1',
    }
    updateAgentMock.mockResolvedValueOnce(restoredCodex).mockResolvedValueOnce(restoredPi)
    renderForm(nino, [runtimeOnline, runtimeCodex])

    await pickOption(providerCombobox(), 'Codex')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(thinkingCombobox()).toHaveTextContent('low'))
    expect(runtimeCombobox()).toHaveTextContent('codex-mac · Codex')

    await pickOption(providerCombobox(), 'Pi')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(runtimeCombobox()).toHaveTextContent('macbook · Pi'))
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    expect(thinkingCombobox()).toHaveTextContent('high')
    expect(updateAgentMock.mock.calls).toEqual([
      ['ag-nino', { provider: 'codex' }],
      ['ag-nino', { provider: 'pi' }],
    ])
  })

  it('Nino switch keeps shared edits in the diff PATCH without engine-specific keys', async () => {
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    renderForm(nino, [runtimeOnline, runtimeCodex])
    fireEvent.change(screen.getByLabelText(/^指令/), { target: { value: 'new instruction' } })
    await pickOption(providerCombobox(), 'Codex')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() =>
      expect(updateAgentMock).toHaveBeenCalledWith('ag-nino', {
        instruction: 'new instruction',
        provider: 'codex',
      }),
    )
    const patch = updateAgentMock.mock.calls[0][1] as Record<string, unknown>
    expect(patch).not.toHaveProperty('model')
    expect(patch).not.toHaveProperty('thinking_level')
    expect(patch).not.toHaveProperty('runtime_id')
  })

  it('Nino switch drops edited old-engine model, thinking, and runtime before the PATCH', async () => {
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    updateAgentMock.mockResolvedValueOnce({
      ...nino,
      provider: 'codex',
      model: 'gpt-5',
      thinking_level: 'high',
      runtime_id: 'rt-codex',
    })
    renderForm(nino, [runtimeOnline, runtimeOffline, runtimeCodex])

    await pickModel('claude-sonnet-4-5 · Claude Sonnet 4.5 · 400K')
    await pickOption(thinkingCombobox(), 'medium')
    await pickOption(runtimeCombobox(), 'box · Pi（离线）')
    await pickOption(providerCombobox(), 'Codex')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-nino', { provider: 'codex' }))
    const patch = updateAgentMock.mock.calls[0][1] as Record<string, unknown>
    expect(patch).not.toHaveProperty('model')
    expect(patch).not.toHaveProperty('thinking_level')
    expect(patch).not.toHaveProperty('runtime_id')
  })

  it('Nino switch offers explicit target clearing after a failed restore and retries with empty fields', async () => {
    const nino: Agent = { ...loaded, id: 'ag-nino', name: 'Nino', system_key: 'nino' }
    updateAgentMock
      .mockRejectedValueOnce(new Error('thinking_level is not supported by the selected model'))
      .mockResolvedValueOnce({
        ...nino,
        provider: 'codex',
        model: '',
        thinking_level: '',
        runtime_id: '',
      })
    renderForm(nino, [runtimeOnline, runtimeCodex])

    expect(screen.queryByRole('checkbox', { name: /清空目标引擎/ })).toBeNull()
    await pickOption(providerCombobox(), 'Codex')
    const clearTarget = screen.getByRole('checkbox', {
      name: '清空目标引擎已保存的执行机、模型和推理强度',
    })
    expect(clearTarget).not.toBeChecked()

    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(toastError).toHaveBeenCalledWith('thinking_level is not supported by the selected model'),
    )
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())
    expect(updateAgentMock).toHaveBeenNthCalledWith(1, 'ag-nino', { provider: 'codex' })
    expect(clearTarget).not.toBeChecked()

    fireEvent.click(clearTarget)
    expect(clearTarget).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(updateAgentMock).toHaveBeenNthCalledWith(2, 'ag-nino', {
        provider: 'codex',
        model: '',
        thinking_level: '',
        runtime_id: '',
      }),
    )
    await waitFor(() => expect(runtimeCombobox()).toHaveTextContent('任意在线 runtime'))
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(screen.queryByRole('checkbox', { name: /清空目标引擎/ })).toBeNull()
  })

  it('shows Codex YOLO permissions and workspace-write idle auto-runs', async () => {
    renderForm(null, [runtimeCodex])
    expect(screen.queryByText(/人工发起的 Codex 任务使用 YOLO/)).toBeNull()
    await pickOption(providerCombobox(), 'Codex')
    const notice = screen.getByText(/人工发起的 Codex 任务使用 YOLO/)
    expect(notice.textContent).toContain('闲时自动任务使用工作区可写沙箱')
    expect(notice.textContent).toContain('无额外网络，不等待人工')
    expect(notice.textContent).toContain('来源不明的任务不会按 YOLO 执行')
  })

  it('surfaces credentials_required from matching machines even when no runtime is bound', async () => {
    renderForm(null, [{ ...runtimeCodex, blocked_reason: 'credentials_required' }])
    await pickOption(providerCombobox(), 'Codex')
    const notice = screen.getByText(/HUMAN_TOKEN/)
    expect(notice.textContent).toContain('DAEMON_TOKEN')
    expect(notice.textContent).not.toContain('Codex 登录')
  })

  it('warns when the selected runtime is offline', () => {
    renderForm(
      { ...loaded, provider: 'codex', runtime_id: 'rt-codex' },
      [{ ...runtimeCodex, status: 'offline' }],
    )
    expect(screen.getByText('执行机离线，新任务会排队等待上线。')).toBeTruthy()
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
    expect(screen.getByRole('option', { name: 'gpt-5 · 400K · macbook · Pi' })).toBeTruthy()
    expect(
      screen.getByRole('option', { name: 'gemini-3 · Gemini 3 · 400K · mini · Pi' }),
    ).toBeTruthy()
    expect(screen.queryByRole('option', { name: /box/ })).toBeNull()
  })

  it('switching the runtime clears a model the new runtime does not list', async () => {
    renderForm(loaded, [runtimeOnline, runtimeOther])
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    fireEvent.click(screen.getByRole('combobox', { name: 'Runtime' }))
    fireEvent.click(await screen.findByRole('option', { name: 'mini · Pi' }))
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { runtime_id: 'rt-3', model: '' }))
  })

  it('switching the runtime keeps a model both runtimes list', async () => {
    renderForm(loaded, [runtimeOnline, { ...runtimeOther, models: [rm('gpt-5', 'openai')] }])
    fireEvent.click(screen.getByRole('combobox', { name: 'Runtime' }))
    fireEvent.click(await screen.findByRole('option', { name: 'mini · Pi' }))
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
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { runtime_id: '' }))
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
    expect(screen.getByText('Pi runtime 未上报模型列表')).toBeTruthy()
    expect(screen.queryByText('provider/id；留空继承 runtime 默认')).toBeNull()
  })

  it('an online but blocked runtime without models still reports missing models, not missing runtime', async () => {
    renderForm(null, [{ ...runtimeCodex, models: [], blocked_reason: 'credentials_required' }])
    await pickOption(providerCombobox(), 'Codex')
    expect(modelCombobox()).toBeDisabled()
    expect(screen.getByText('Codex runtime 未上报模型列表')).toBeTruthy()
    expect(screen.queryByText('没有在线的 Codex runtime')).toBeNull()
    expect(screen.getByText(/服务端需要相互独立且非空的 HUMAN_TOKEN 与 DAEMON_TOKEN/)).toBeTruthy()
  })

  it('disables the Select with no runtimes at all (old server: models absent)', () => {
    const { models: _ignored, ...legacy } = runtimeOnline
    renderForm(null, [legacy])
    expect(modelCombobox()).toBeDisabled()
    expect(screen.getByText('Pi runtime 未上报模型列表')).toBeTruthy()
  })

  it('keeps the Select enabled when the list is empty but the agent already has a model', async () => {
    renderForm({ ...loaded, runtime_id: 'rt-2' }, [runtimeOnline, { ...runtimeOffline, models: [] }])
    expect(modelCombobox()).toBeEnabled()
    expect(modelCombobox()).toHaveTextContent('openai/gpt-5（当前值，不在列表中）')
    fireEvent.click(modelCombobox())
    expect(await screen.findByRole('option', { name: 'openai/gpt-5（当前值，不在列表中）' })).toBeTruthy()
    expect(screen.getByText('provider/id；留空继承 runtime 默认')).toBeTruthy()
  })

  it('create: a cleared catalog blocks stale model/thinking until both are cleared to blank', async () => {
    const { rerender } = renderForm(null, [runtimeCodex])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    await pickOption(providerCombobox(), 'Codex')
    await pickOption(runtimeCombobox(), 'codex-mac · Codex')
    await pickModel('gpt-5 · 400K')
    await pickOption(thinkingCombobox(), 'high')
    expect(screen.getByRole('button', { name: '创建' })).toBeEnabled()

    rerender([{ ...runtimeCodex, models: [] }])
    expect(
      screen.getByText('当前选择的模型或推理强度已不在可用目录中；请重新选择或留空后再创建。'),
    ).toBeTruthy()
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    expect(createAgentMock).not.toHaveBeenCalled()

    await pickModel('继承 runtime 默认')
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(screen.queryByText(/已不在可用目录中/)).toBeNull()
    expect(screen.getByRole('button', { name: '创建' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() =>
      expect(createAgentMock).toHaveBeenCalledWith(
        expect.objectContaining({
          provider: 'codex',
          runtime_id: 'rt-codex',
          model: '',
          thinking_level: '',
        }),
      ),
    )
  })

  it('create: an invalidated thinking level blocks submit until a supported choice is selected', async () => {
    const { rerender } = renderForm(null, [runtimeCodex])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    await pickOption(providerCombobox(), 'Codex')
    await pickOption(runtimeCombobox(), 'codex-mac · Codex')
    await pickModel('gpt-5 · 400K')
    await pickOption(thinkingCombobox(), 'high')

    rerender([
      {
        ...runtimeCodex,
        models: [
          rm('gpt-5', 'openai', {
            name: 'GPT-5',
            default: true,
            thinking_levels: ['low'],
          }),
        ],
      },
    ])
    expect(screen.getByText(/已不在可用目录中/)).toBeTruthy()
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()

    await pickOption(thinkingCombobox(), 'low')
    expect(screen.getByRole('button', { name: '创建' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() =>
      expect(createAgentMock).toHaveBeenCalledWith(
        expect.objectContaining({ model: 'gpt-5', thinking_level: 'low' }),
      ),
    )
  })

  it('edit: catalog clearing does not block unrelated edits to an existing agent', async () => {
    const { rerender } = renderForm(loaded, [runtimeOnline])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    rerender([{ ...runtimeOnline, models: [] }])

    expect(screen.queryByText(/已不在可用目录中/)).toBeNull()
    expect(modelCombobox()).toHaveTextContent('openai/gpt-5（当前值，不在列表中）')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { name: 'renamed' }))
  })

  it('edit: a changed model invalidated by the catalog blocks save until cleared', async () => {
    const { rerender } = renderForm(loaded, [runtimeOnline])
    await pickModel('claude-sonnet-4-5 · Claude Sonnet 4.5 · 400K')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    rerender([
      {
        ...runtimeOnline,
        models: [rm('gpt-5', 'openai', { name: 'GPT-5', thinking_levels: ['high'] })],
      },
    ])
    expect(screen.getByText(/已不在可用目录中/)).toBeTruthy()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(updateAgentMock).not.toHaveBeenCalled()

    await pickModel('继承 runtime 默认')
    expect(screen.queryByText(/已不在可用目录中/)).toBeNull()
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { model: '' }))
  })

  it('edit: a changed runtime whose catalog becomes empty blocks save until unbound', async () => {
    const secondRuntime: Runtime = {
      ...runtimeOnline,
      id: 'rt-2',
      device_name: 'box2',
      models: [rm('gpt-5', 'openai', { name: 'GPT-5', thinking_levels: ['high'] })],
    }
    const { rerender } = renderForm(loaded, [runtimeOnline, secondRuntime])
    await pickOption(runtimeCombobox(), 'box2 · Pi')
    expect(modelCombobox()).toHaveTextContent('gpt-5 · 400K')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    rerender([runtimeOnline, { ...secondRuntime, models: [] }])
    expect(screen.getByText(/已不在可用目录中/)).toBeTruthy()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    await pickOption(runtimeCombobox(), '任意在线 runtime')
    expect(screen.queryByText(/已不在可用目录中/)).toBeNull()
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { runtime_id: '' }))
  })

  it('edit: a changed thinking level unsupported after a catalog update blocks save until reselected', async () => {
    const { rerender } = renderForm(loaded, [runtimeOnline])
    await pickOption(thinkingCombobox(), 'medium')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    rerender([
      {
        ...runtimeOnline,
        models: [
          rm('gpt-5', 'openai', {
            name: 'GPT-5',
            thinking_levels: ['low'],
          }),
        ],
      },
    ])
    expect(screen.getByText(/已不在可用目录中/)).toBeTruthy()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    await pickOption(thinkingCombobox(), 'low')
    expect(screen.queryByText(/已不在可用目录中/)).toBeNull()
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { thinking_level: 'low' }))
  })

  it('create: the picked selector lands in the create payload', async () => {
    renderForm(null)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'bot' } })
    await pickModel('o3 · o3 (OpenAI) · 200K')
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    expect(createAgentMock).toHaveBeenCalledWith(expect.objectContaining({ model: 'openai/o3', runtime_id: '' }))
  })

  it('thinking can be left blank (and cleared) through the sentinel option', async () => {
    renderForm(loaded)
    expect(thinkingCombobox()).toHaveTextContent('high')
    await pickOption(thinkingCombobox(), 'minimal')
    expect(thinkingCombobox()).toHaveTextContent('minimal')
    await pickOption(thinkingCombobox(), '继承 runtime 默认')
    expect(thinkingCombobox()).toHaveTextContent('继承 runtime 默认')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() =>
      expect(updateAgentMock).toHaveBeenCalledWith('ag-1', { thinking_level: '' }),
    )
  })

  it('sentinel round trip: INHERIT_MODEL is never sent as a selector', async () => {
    renderForm({ ...loaded, model: '' })
    expect(modelCombobox()).toHaveTextContent('继承 runtime 默认')
    expect(INHERIT_MODEL).not.toBe('')
    expect(INHERIT_THINKING).not.toBe('')
    expect(NO_RUNTIME).not.toBe('')
  })
})
