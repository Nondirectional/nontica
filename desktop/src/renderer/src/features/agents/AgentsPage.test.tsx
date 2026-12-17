// AgentsPage tests (master-detail): list row shape (two lines, workspace
// badge, project label, runtime dot), ordering, selection / creating states,
// empty states, create → auto-select, edit save (diff, success toast, 409
// verbatim), revert, delete confirm + 409, ui:agent_deleted fallback, folded
// sidebar bar.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within, waitFor, act } from '@testing-library/react'
import { ToastProvider, ConfirmProvider, TooltipProvider } from '@non/ui'
import { AgentsPage } from './AgentsPage'
import { ApiError } from '../../api/client'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Project, Runtime, RuntimeModel } from '../../../../shared/protocol'

const { createAgentMock, updateAgentMock, deleteAgentMock, toastError, toastSuccess, confirmMock } = vi.hoisted(() => ({
  createAgentMock: vi.fn(),
  updateAgentMock: vi.fn(),
  deleteAgentMock: vi.fn(),
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
  confirmMock: vi.fn(),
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
    deleteAgent: (id: string) => deleteAgentMock(id),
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
    useConfirm: () => ({ confirm: confirmMock }),
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

function agent(over: Partial<Agent> = {}): Agent {
  return {
    id: 'a-1',
    workspace_id: WID,
    name: 'reviewer',
    provider: 'pi',
    max_concurrent_tasks: 1,
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    extensions_inherit_pi: false,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
    ...over,
  }
}

function rt(over: Partial<Runtime> = {}): Runtime {
  return {
    id: 'rt-1',
    daemon_id: 'd-1',
    provider: 'pi',
    device_name: 'macbook',
    status: 'online',
    max_concurrent_tasks: 2,
    created_at: '2026-11-28T00:00:00Z',
    ...over,
  }
}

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

/** A full Agent row (create / update success responses need the whole shape:
 *  the page upserts the response into the store immediately). */
const savedAgent: Agent = agent({ id: 'ag-new', name: 'created' })

function renderPage() {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <TooltipProvider>
          <AgentsPage />
        </TooltipProvider>
      </ConfirmProvider>
    </ToastProvider>,
  )
}

/** 行 accessible name 是两行文本的拼接（无分隔符）；用正则匹配，不写全名。
 *  必须限定在列表内：右侧表单头部的「删除 agent <名称>」按钮也含行名。 */
function row(name: string | RegExp): HTMLElement {
  return within(screen.getByRole('list', { name: 'agent 列表' })).getByRole('button', { name })
}

function listButtons(): HTMLElement[] {
  return within(screen.getByRole('list', { name: 'agent 列表' })).getAllByRole('button')
}

async function pickOption(combobox: HTMLElement, label: string | RegExp): Promise<void> {
  fireEvent.click(combobox)
  fireEvent.click(await screen.findByRole('option', { name: label }))
}

beforeEach(() => {
  cleanup()
  window.localStorage.removeItem('nontica.sidebar.agents')
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  createAgentMock.mockReset()
  updateAgentMock.mockReset()
  deleteAgentMock.mockReset()
  createAgentMock.mockResolvedValue(savedAgent)
  updateAgentMock.mockResolvedValue(savedAgent)
  deleteAgentMock.mockResolvedValue(undefined)
  toastError.mockReset()
  toastSuccess.mockReset()
  confirmMock.mockReset()
  confirmMock.mockResolvedValue(true)
})

afterEach(() => {
  cleanup()
  window.localStorage.removeItem('nontica.sidebar.agents')
  realtimeStore.reset()
})

describe('AgentsPage', () => {
  it('shows empty states on both sides when no agents exist', () => {
    renderPage()
    // 侧栏空态 + 右侧空态（同一文案出现两次）。
    expect(screen.getAllByText('还没有 agent')).toHaveLength(2)
    expect(screen.queryByRole('table')).toBeNull()
    // 头部 IconButton + 右侧空态按钮，两个「新建 agent」入口。
    expect(screen.getAllByRole('button', { name: '新建 agent' })).toHaveLength(2)
  })

  it('renders a two-line row with the engine and inherit placeholders when unbound', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    const r = row(/reviewer/)
    expect(r.textContent).toContain('工作区级 · Pi · 继承 runtime')
    // 选中回落首行：首行渲染的是 agent 表单（名称字段有值）。
    expect(screen.getByLabelText(/^名称/)).toHaveValue('reviewer')
    // 未绑定的普通 agent 没有「工作区」徽章。
    expect(screen.queryByText('工作区')).toBeNull()
  })

  it('shows the bound project name and model in the second line', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      projects: [project('p-1', 'shop')],
      agents: [
        agent({ id: 'a-1', project_id: 'p-1', model: 'openai/gpt-5' }),
        agent({ id: 'a-2', name: 'free' }),
      ],
    })
    renderPage()
    expect(row(/reviewer/).textContent).toContain('shop · Pi · openai/gpt-5')
    expect(row(/free/).textContent).toContain('工作区级 · Pi · 继承 runtime')
  })

  it('falls back to — in the second line when the bound project is no longer in the store', () => {
    // 删项目后 ui:agent 重播应已清掉绑定；重播未到的窗口期里项目名查不到，
    // 显示 — 是可接受的退化。
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      projects: [],
      agents: [agent({ id: 'a-1', project_id: 'p-gone' })],
    })
    renderPage()
    expect(row(/reviewer/).textContent).toContain('— · ')
  })

  it('marks the workspace agent with a badge and lists runtime details in the row title', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [rt()],
      agents: [
        agent({
          id: 'a-nino',
          name: 'Nino',
          system_key: 'nino',
          runtime_id: 'rt-1',
          model: 'openai/gpt-5',
          thinking_level: 'high',
          max_concurrent_tasks: 3,
        }),
      ],
    })
    renderPage()
    // 列表行徽章 + 表单头徽章（右侧表单对 system_key agent 也带「工作区」徽章）。
    expect(screen.getAllByText('工作区').length).toBeGreaterThanOrEqual(2)
    expect(within(row(/Nino/)).getAllByText('工作区')).toHaveLength(1)
    const title = row(/Nino/).getAttribute('title') ?? ''
    expect(title).toContain('项目：工作区级')
    expect(title).toContain('引擎：Pi')
    expect(title).toContain('模型：openai/gpt-5')
    expect(title).toContain('Thinking：high')
    expect(title).toContain('Runtime：macbook · Pi')
    expect(title).toContain('并发：3')
    expect(title).toContain('更新于 ')
    // 选中态由行自身设置（回落首行）。
    expect(row(/Nino/)).toHaveAttribute('aria-current', 'true')
    expect(row(/Nino/)).toHaveAttribute('data-agent-selected')
  })

  it('does not render capability badges in list rows (they live in the form)', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [
        agent({
          id: 'a-1',
          skills: ['/s/a', '/s/b'],
          mcp: [{ name: 'fs', transport: 'stdio', command: 'npx' }],
          mcp_enabled: false,
          mcp_inherit_pi: true,
          extensions_inherit_pi: true,
          followup_suggestions: true,
        }),
      ],
    })
    renderPage()
    const r = row(/reviewer/)
    // 徽章不再进列表行（窄栏放不下）；这些配置的全量视图在右侧表单里。
    expect(r.textContent).not.toContain('skills 2')
    expect(r.textContent).not.toContain('MCP 1')
    expect(within(r).queryByText('继承 Pi MCP')).toBeNull()
    expect(within(r).queryByText('继承 Pi 扩展')).toBeNull()
    expect(within(r).queryByText('后续提问建议')).toBeNull()
  })

  it('flags an offline bound runtime in the StatusDot label and the row title', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [rt({ status: 'offline' })],
      agents: [agent({ id: 'a-1', runtime_id: 'rt-1' })],
    })
    renderPage()
    // StatusDot 的语义由 sr-only 文案承载（在线 / 离线 / 任意在线）。
    expect(within(row(/reviewer/)).getByText('macbook · Pi（离线）')).toBeTruthy()
    expect(row(/reviewer/).getAttribute('title') ?? '').toContain('Runtime：macbook · Pi（离线）')
  })

  it('shows Codex and a blocked reason in the list row and title', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [rt({ provider: 'codex', blocked_reason: 'credentials_required' })],
      agents: [
        agent({
          id: 'a-codex',
          name: 'codex-reviewer',
          provider: 'codex',
          runtime_id: 'rt-1',
          model: 'gpt-5',
        }),
      ],
    })
    renderPage()
    const r = row(/codex-reviewer/)
    expect(r.textContent).toContain('工作区级 · Codex · gpt-5')
    expect(within(r).getByText('macbook · Codex（服务端令牌未分离）')).toBeTruthy()
    const title = r.getAttribute('title') ?? ''
    expect(title).toContain('引擎：Codex')
    expect(title).toContain('权限：人工 YOLO；闲时自动任务尚未开放（后续仅工作区可写）')
    expect(title).toContain('Runtime：macbook · Codex（服务端令牌未分离）')
  })

  it('orders rows: workspace agent first, then alphabetical', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [
        agent({ id: 'a-z', name: 'zzz' }),
        agent({ id: 'a-nino', name: 'Nino', system_key: 'nino' }),
        agent({ id: 'a-a', name: 'aaa' }),
      ],
    })
    renderPage()
    const names = listButtons().map((b) => b.textContent ?? '')
    // 工作区 agent 置顶，其余按名称序：Nino → aaa → zzz。
    expect(names.map((n) => (n.match(/^(Nino|aaa|zzz)/) ?? [''])[0])).toEqual(['Nino', 'aaa', 'zzz'])
  })

  it('selects the first row by fallback, switches on click, and the form follows', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [agent({ id: 'a-1', name: 'reviewer' }), agent({ id: 'a-2', name: 'zzz' })],
    })
    renderPage()
    // 无 store 选择 → 回落第一行。
    expect(row(/reviewer/)).toHaveAttribute('aria-current', 'true')
    expect(row(/zzz/)).not.toHaveAttribute('aria-current')
    expect(screen.getByLabelText(/^名称/)).toHaveValue('reviewer')
    fireEvent.click(row(/zzz/))
    expect(row(/zzz/)).toHaveAttribute('aria-current', 'true')
    expect(row(/reviewer/)).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('heading', { name: 'zzz' })).toBeTruthy()
  })

  it('create: the header button shows a blank form and dims the list selection', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    expect(row(/reviewer/)).toHaveAttribute('aria-current', 'true')
    fireEvent.click(screen.getAllByRole('button', { name: '新建 agent' })[0])
    // 右侧是空白创建表单；列表不高亮任何行。
    expect(screen.getByRole('heading', { name: '新建 agent' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
    expect(row(/reviewer/)).not.toHaveAttribute('aria-current')
  })

  it('create: cancel returns to the previously selected row', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    fireEvent.click(screen.getAllByRole('button', { name: '新建 agent' })[0])
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    expect(row(/reviewer/)).toHaveAttribute('aria-current', 'true')
    expect(screen.getByLabelText(/^名称/)).toHaveValue('reviewer')
  })

  it('create: submitting calls createAgent, upserts + selects the response row', async () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.click(screen.getAllByRole('button', { name: '新建 agent' })[0])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'created' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(createAgentMock).toHaveBeenCalledTimes(1))
    // 帧未到也先选中：handleSaved 先 upsertAgent(response) 再 selectAgent。
    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'created' })).toBeTruthy()
      expect(row(/created/)).toHaveAttribute('aria-current', 'true')
    })
    // 创建按钮消失（已退出新建态）。
    expect(screen.queryByRole('button', { name: '创建' })).toBeNull()
  })

  it('edit: a change enables 保存 / 放弃更改, the save sends only the diff, success re-baselines', async () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('a-1', { max_concurrent_tasks: 2 }))
    // 成功后以响应为新基线：保存再次禁用。
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeDisabled())
  })

  it('edit: a save response that lands after the user switched to 新建 is dropped (typed input survives)', async () => {
    // 回归：保存请求在途时用户点「新建」开始填写——响应回来后不能把表单
    // 拽回旧行，也不能卸载正在填的新建表单（AgentForm 卸载后丢弃结果）。
    let resolveSave: (agent: Agent) => void = () => {}
    updateAgentMock.mockReturnValueOnce(
      new Promise<Agent>((resolve) => {
        resolveSave = resolve
      }),
    )
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(updateAgentMock).toHaveBeenCalledTimes(1)
    // 请求在途 → 切到新建并输入。
    fireEvent.click(screen.getAllByRole('button', { name: '新建 agent' })[0])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'half-typed' } })
    // 响应落地。
    await act(async () => {
      resolveSave({ ...agent({ id: 'a-1', name: 'renamed' }) })
      await Promise.resolve()
    })
    // 仍在新建态：标题是「新建 agent」，输入还在，列表无高亮。
    expect(screen.getByRole('heading', { name: '新建 agent' })).toBeTruthy()
    expect(screen.getByLabelText(/^名称/)).toHaveValue('half-typed')
    expect(row(/reviewer|renamed/)).not.toHaveAttribute('aria-current')
  })

  it('edit: a 4xx that lands after the user left the row still toasts (global feedback survives the unmount)', async () => {
    // 存活守卫只挡本地副作用（setForm / onSaved），toast 是全局的：切走后也该知道没存上。
    updateAgentMock.mockReturnValueOnce(new Promise<Agent>((_, reject) => setTimeout(() => reject(new ApiError('runtime not found', 400)), 0)))
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' }), agent({ id: 'a-2', name: 'zzz' })] })
    renderPage()
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'renamed' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    fireEvent.click(row(/zzz/))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('runtime not found'))
    // 切到的行不受影响。
    expect(screen.getByRole('heading', { name: 'zzz' })).toBeTruthy()
  })

  it('edit: revert restores the loaded values and disables both buttons', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: '放弃更改' }))
    expect(screen.getByLabelText('并发上限')).toHaveValue(1)
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '放弃更改' })).toBeDisabled()
  })

  it('edit: a 4xx toasts the server message verbatim and keeps the form value', async () => {
    updateAgentMock.mockRejectedValueOnce(new ApiError('runtime not found', 400))
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    fireEvent.change(screen.getByLabelText('并发上限'), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('runtime not found'))
    // 表单值保留，保存仍可用（可以修正后重试）。
    expect(screen.getByLabelText('并发上限')).toHaveValue(2)
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()
  })

  it('WS provider change for the selected agent discards the old-engine draft and rebaselines the form', async () => {
    const initial = agent({
      id: 'a-1',
      provider: 'pi',
      instruction: 'initial pi instruction',
      model: 'openai/gpt-5',
      thinking_level: 'high',
      runtime_id: 'rt-1',
    })
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [rt(), rt({ id: 'rt-codex', provider: 'codex', device_name: 'codex-mac' })],
      agents: [initial],
    })
    renderPage()
    fireEvent.change(screen.getByLabelText(/^指令/), { target: { value: 'stale pi draft' } })
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    const external = {
      ...initial,
      provider: 'codex',
      instruction: 'server codex instruction',
      model: 'gpt-5',
      thinking_level: 'low',
      runtime_id: 'rt-codex',
    }
    act(() => realtimeStore.upsertAgent(external))

    expect(screen.getByRole('combobox', { name: '引擎' })).toHaveTextContent('Codex')
    expect(screen.getByLabelText(/^指令/)).toHaveValue('server codex instruction')
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    updateAgentMock.mockResolvedValueOnce({ ...external, name: 'after-codex' })
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'after-codex' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('a-1', { name: 'after-codex' }))
  })

  it('WS updates for the same agent and provider keep the in-progress draft', async () => {
    const initial = agent({ id: 'a-1', provider: 'pi', instruction: 'initial' })
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [initial],
    })
    renderPage()
    fireEvent.change(screen.getByLabelText(/^指令/), { target: { value: 'local draft' } })

    const unchangedProvider = { ...initial, max_concurrent_tasks: 4 }
    act(() => realtimeStore.upsertAgent(unchangedProvider))
    expect(screen.getByLabelText(/^指令/)).toHaveValue('local draft')
    expect(screen.getByRole('button', { name: '保存' })).toBeEnabled()

    updateAgentMock.mockResolvedValueOnce({ ...unchangedProvider, instruction: 'local draft' })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('a-1', { instruction: 'local draft' }))
  })

  it('a successful Nino engine switch resets the form to the server-restored target config', async () => {
    const piRuntime = rt({
      id: 'rt-1',
      provider: 'pi',
      models: [rm('gpt-5', 'openai', { name: 'GPT-5', thinking_levels: ['high'] })],
    })
    const codexRuntime = rt({
      id: 'rt-codex',
      provider: 'codex',
      device_name: 'codex-mac',
      models: [rm('gpt-5', 'openai', { name: 'GPT-5', thinking_levels: ['low', 'high'] })],
    })
    const nino = agent({
      id: 'a-nino',
      name: 'Nino',
      system_key: 'nino',
      provider: 'pi',
      instruction: 'workspace instruction',
      model: 'openai/gpt-5',
      thinking_level: 'high',
      runtime_id: 'rt-1',
    })
    const restored = {
      ...nino,
      provider: 'codex',
      model: 'gpt-5',
      thinking_level: 'low',
      runtime_id: 'rt-codex',
    }
    updateAgentMock.mockResolvedValueOnce(restored)
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [piRuntime, codexRuntime],
      agents: [nino],
    })
    renderPage()

    await pickOption(screen.getByRole('combobox', { name: '引擎' }), 'Codex')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateAgentMock).toHaveBeenCalledWith('a-nino', { provider: 'codex' }))
    await waitFor(() => expect(screen.getByRole('combobox', { name: '引擎' })).toHaveTextContent('Codex'))
    expect(screen.getByRole('combobox', { name: 'Runtime' })).toHaveTextContent('codex-mac · Codex')
    expect(screen.getByRole('combobox', { name: '模型' })).toHaveTextContent('gpt-5 · 400K')
    expect(screen.getByRole('combobox', { name: 'Thinking level' })).toHaveTextContent('low')
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
  })

  it('delete: confirms, calls deleteAgent and the row stays until the frame', async () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    expect(confirmMock).toHaveBeenCalledTimes(1)
    const opts = confirmMock.mock.calls[0][0] as { title: string; danger: boolean }
    expect(opts.title).toContain('reviewer')
    expect(opts.danger).toBe(true)
    await waitFor(() => expect(deleteAgentMock).toHaveBeenCalledWith('a-1'))
    // 行仍在：删除由 ui:agent_deleted 帧落地，不是本地写。
    expect(row(/reviewer/)).toBeTruthy()
  })

  it('delete: a dismissed confirmation does nothing', async () => {
    confirmMock.mockResolvedValue(false)
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(deleteAgentMock).not.toHaveBeenCalled()
    // 取消确认后按钮立即可用（Promise 已落定）。
    await waitFor(() => expect(screen.getByRole('button', { name: '删除 agent reviewer' })).toBeEnabled())
  })

  it('delete: the in-flight disable is local to the row — switching rows keeps the other delete button enabled', async () => {
    // 回归：deleting 曾是页面级单例，删 A 在途时切到 B 会把 B 的删除按钮也禁掉。
    let resolveDelete: () => void = () => {}
    deleteAgentMock.mockReturnValueOnce(
      new Promise<void>((resolve) => {
        resolveDelete = resolve
      }),
    )
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [agent({ id: 'a-1', name: 'reviewer' }), agent({ id: 'a-2', name: 'zzz' })],
    })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    await waitFor(() => expect(deleteAgentMock).toHaveBeenCalledWith('a-1'))
    expect(screen.getByRole('button', { name: '删除 agent reviewer' })).toBeDisabled()
    // 切到 B：B 的删除按钮可用。
    fireEvent.click(row(/zzz/))
    expect(screen.getByRole('button', { name: '删除 agent zzz' })).toBeEnabled()
    await act(async () => {
      resolveDelete()
      await Promise.resolve()
    })
    // A 的帧未到，行仍在；切回 A 时按钮已复位。
    fireEvent.click(row(/reviewer/))
    expect(screen.getByRole('button', { name: '删除 agent reviewer' })).toBeEnabled()
  })

  it('delete: a 409 toasts the server message verbatim and keeps the row', async () => {
    deleteAgentMock.mockRejectedValue(new ApiError('agent has 1 active task(s); cancel or wait for them first', 409))
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    await waitFor(() => expect(toastError).toHaveBeenCalled())
    expect(toastError.mock.calls[0][0]).toContain('1 active task')
    expect(row(/reviewer/)).toBeTruthy()
  })

  it('delete: the ui:agent_deleted frame removes the row and falls back to the first (or empty state)', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [agent({ id: 'a-1', name: 'reviewer' }), agent({ id: 'a-2', name: 'zzz' })],
    })
    renderPage()
    // 选中第二行再删它：回落到排序后的第一行，右侧表单跟着切。
    fireEvent.click(row(/zzz/))
    expect(row(/zzz/)).toHaveAttribute('aria-current', 'true')
    act(() => realtimeStore.removeAgent('a-2'))
    expect(screen.queryByRole('button', { name: /zzz/ })).toBeNull()
    expect(row(/reviewer/)).toHaveAttribute('aria-current', 'true')
    expect(screen.getByLabelText(/^名称/)).toHaveValue('reviewer')
    // 删到空：两侧空态。
    act(() => realtimeStore.removeAgent('a-1'))
    expect(screen.queryByRole('list', { name: 'agent 列表' })).toBeNull()
    expect(screen.getAllByText('还没有 agent')).toHaveLength(2)
  })

  it('hides the delete button for the workspace agent and disables name / project', () => {
    realtimeStore.upsertProject(project('p-1', 'shop'))
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      projects: [project('p-1', 'shop')],
      agents: [agent({ id: 'a-nino', name: 'Nino', system_key: 'nino' })],
    })
    renderPage()
    expect(within(row(/Nino/)).queryByRole('button', { name: /删除 agent/ })).toBeNull()
    // 表单头部同样不渲染删除（页面不会注入 onDelete）。
    expect(screen.queryByRole('button', { name: /删除 agent/ })).toBeNull()
    expect(within(row(/Nino/)).getAllByText('工作区')).toHaveLength(1)
    expect(screen.getByLabelText(/^名称/)).toBeDisabled()
    expect(screen.getByText('工作区 agent 不可改名')).toBeTruthy()
    expect(screen.getByRole('combobox', { name: '所属项目' })).toBeDisabled()
    expect(screen.getByText('工作区 agent 不绑定项目')).toBeTruthy()
  })

  it('shows the collapsed bar with the create action when the sidebar is folded', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    // useSidebarState 初次读取 readPref：预置折叠偏好。
    window.localStorage.setItem('nontica.sidebar.agents', JSON.stringify({ width: 280, collapsed: true }))
    renderPage()
    expect(screen.getByRole('button', { name: '展开列表' })).toBeTruthy()
    // 折叠条上也有新建入口（创建规则：始终渲染）。
    const bar = screen.getByRole('button', { name: '展开列表' }).closest('div')
    expect(bar).not.toBeNull()
    expect(within(bar as HTMLElement).getByRole('button', { name: '新建 agent' })).toBeTruthy()
    // 展开后侧栏回来。
    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')
    expect(row(/reviewer/)).toBeTruthy()
  })
})
