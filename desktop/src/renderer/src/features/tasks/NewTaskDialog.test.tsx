// NewTaskDialog component tests: empty prompt blocks submit; success path
// asserts the createTask payload (including the thinking default); context
// file attachments are read through the preload bridge and sent as base64.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within } from '@testing-library/react'
import { NewTaskDialog } from './NewTaskDialog'
import { ToastProvider, ConfirmProvider } from '@non/ui'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Runtime, RuntimeModel } from '../../../../shared/protocol'

// Hoisted: vi.mock factories run before module imports.
const { createTaskMock, bridge, toastError, toastWarning } = vi.hoisted(() => {
  const b64 = (text: string): string => Buffer.from(text, 'utf8').toString('base64')
  return {
    createTaskMock: vi.fn(),
    toastError: vi.fn(),
    toastWarning: vi.fn(),
    bridge: {
      selectDirectory: vi.fn(async () => null),
      selectFiles: vi.fn(async (): Promise<string[]> => []),
      readFileBase64: vi.fn(async (path: string): Promise<{ path: string; size: number; contentBase64: string }> => {
        if (path.endsWith('huge.bin')) throw new Error(`${path} 超过 1 MiB`)
        const text = path.endsWith('b.md') ? '# beta' : 'alpha'
        return { path, size: text.length, contentBase64: b64(text) }
      }),
      pathForDroppedFile: vi.fn((file: File) => `/abs/${file.name}`),
    },
  }
})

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
    createTask: (input: unknown) => createTaskMock(input),
  }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: (): void => {},
      info: (): void => {},
      warning: toastWarning,
    }),
  }
})

function renderDialog(): void {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <NewTaskDialog open={true} onOpenChange={() => {}} />
      </ConfirmProvider>
    </ToastProvider>,
  )
}

const gpt5: RuntimeModel = {
  id: 'gpt-5',
  name: 'GPT-5',
  provider: 'openai',
  api: 'openai-responses',
  reasoning: true,
  context_window: 400000,
  max_tokens: 128000,
}
const auto: RuntimeModel = {
  id: 'auto',
  name: 'Magpie Auto',
  provider: 'magpie',
  api: 'openai-completions',
  reasoning: false,
  context_window: 128000,
  max_tokens: 16000,
}
const runtimeWithModels: Runtime = {
  id: 'rt-1',
  daemon_id: 'd-1',
  provider: 'pi',
  device_name: 'macbook',
  status: 'online',
  max_concurrent_tasks: 2,
  created_at: '2026-11-29T00:00:00Z',
  models: [gpt5, auto],
}
/** A second online runtime sharing openai/gpt-5 → labels get a source suffix. */
const runtimeBox: Runtime = {
  ...runtimeWithModels,
  id: 'rt-2',
  device_name: 'box',
  models: [gpt5, { ...auto, id: 'flash', name: 'Gemini Flash', context_window: 1_000_000 }],
}
const boundAgent: Agent = {
  id: 'ag-1',
  workspace_id: '11111111-1111-4111-8111-111111111111',
  name: 'coder',
  provider: 'pi',
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  runtime_id: 'rt-1',
  max_concurrent_tasks: 1,
  created_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
}

const ninoAgent: Agent = {
  ...boundAgent,
  id: 'ag-nino',
  name: 'Nino',
  system_key: 'nino',
  runtime_id: undefined,
}

const WID = '11111111-1111-4111-8111-111111111111'

const project = (id = 'p1', name = '主仓库', rootPath = '/work/repo') => ({
  id,
  workspace_id: WID,
  name,
  root_path: rootPath,
  default_agent_id: null,
  instruction: '',
  created_at: '2026-11-29T01:00:00Z',
  updated_at: '2026-11-29T01:00:00Z',
})

function emptySnapshot(): void {
  realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [], issues: [] })
}

/** Snapshot helpers that keep the seeded project (the form requires one). */
function snapshotWith(agents: Agent[], runtimes: Runtime[] = []): void {
  realtimeStore.applySnapshot({
    workspace_id: WID,
    tasks: [],
    runtimes,
    agents,
    issues: [],
    projects: [project()],
  })
}

/** Every dialog test needs a workspace + at least one project: the form is
 *  required to pick one before submit. */
function seedProject(...projects: ReturnType<typeof project>[]): void {
  realtimeStore.setCurrentWorkspace(WID)
  for (const p of projects.length > 0 ? projects : [project()]) realtimeStore.upsertProject(p)
}

/** The model field is a searchable Select (role=combobox); options mount in a
 * popover only while it is open. */
function modelCombobox(): HTMLElement {
  return screen.getByRole('combobox', { name: '模型' })
}

async function pickModel(label: string | RegExp): Promise<void> {
  fireEvent.click(modelCombobox())
  fireEvent.click(await screen.findByRole('option', { name: label }))
}

beforeEach(() => {
  cleanup()
  emptySnapshot()
  seedProject()
  createTaskMock.mockReset()
  createTaskMock.mockResolvedValue({ task_id: 't-new' })
  toastError.mockReset()
  toastWarning.mockReset()
  bridge.selectDirectory.mockReset()
  bridge.selectDirectory.mockResolvedValue(null)
  bridge.selectFiles.mockReset()
  bridge.selectFiles.mockResolvedValue([])
  bridge.pathForDroppedFile.mockClear()
  window.nontica = bridge as unknown as typeof window.nontica
  window.localStorage.clear()
})

afterEach(() => {
  cleanup()
  emptySnapshot()
  window.localStorage.clear()
})

describe('NewTaskDialog', () => {
  it('does not call createTask when prompt is empty', () => {
    renderDialog()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    expect(createTaskMock).not.toHaveBeenCalled()
  })

  it('does not submit on Ctrl+Enter with empty prompt', () => {
    renderDialog()
    const textarea = screen.getByLabelText(/任务描述/)
    fireEvent.keyDown(textarea, { key: 'Enter', ctrlKey: true })
    expect(createTaskMock).not.toHaveBeenCalled()
  })

  it('submits via Ctrl+Enter with the payload (thinking defaults to medium)', async () => {
    renderDialog()
    const textarea = screen.getByLabelText(/任务描述/)
    fireEvent.change(textarea, { target: { value: '跑一遍测试' } })
    fireEvent.keyDown(textarea, { key: 'Enter', metaKey: true })
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock).toHaveBeenCalledWith({
      prompt: '跑一遍测试',
      project_id: 'p1',
      agent_id: '',
      model: '',
      thinking_level: 'medium',
    })
  })

  it('defaults the agent to Nino when the store has the workspace agent', async () => {
    snapshotWith([ninoAgent, boundAgent])
    renderDialog()
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: '交给 Nino' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ agent_id: 'ag-nino' })
  })

  it('keeps 不指定 when the store has no workspace agent', () => {
    snapshotWith([boundAgent])
    renderDialog()
    // Only the generic agents appear in the list; no auto-selection happens
    // (the trigger shows the placeholder, not a picked agent).
    expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).not.toContain('coder')
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    expect(screen.getByRole('option', { name: '不指定' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'coder' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: 'Nino' })).toBeNull()
  })

  it('auto-selects Nino when its snapshot frame lands after the dialog opened', async () => {
    renderDialog()
    expect(screen.queryByRole('option', { name: 'Nino' })).toBeNull()
    // The ui:agent frame (bootstrap answer) arrives late.
    realtimeStore.upsertAgent(ninoAgent)
    await vi.waitFor(() => {
      expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).toContain('Nino')
    })
  })

  it('does not override a user-picked agent with the auto-selection', async () => {
    snapshotWith([ninoAgent, boundAgent])
    renderDialog()
    // Nino is auto-selected; the user switches to coder.
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(screen.getByRole('option', { name: 'coder' }))
    await vi.waitFor(() => {
      expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).toContain('coder')
    })
    // A later store bump (e.g. another ui:agent) must not yank the pick back.
    realtimeStore.upsertAgent({ ...ninoAgent, updated_at: '2026-11-30T00:00:00Z' })
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'go' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ agent_id: 'ag-1' })
  })

  it('lets the user switch back from Nino to 不指定 and submits agent_id \'\'', async () => {
    snapshotWith([ninoAgent, boundAgent])
    renderDialog()
    // Nino is auto-selected; the user explicitly picks 不指定 (NO_AGENT sentinel:
    // a bare '' SelectItem is unreachable on the Radix path).
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(screen.getByRole('option', { name: '不指定' }))
    await vi.waitFor(() => {
      expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).not.toContain('Nino')
    })
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'no agent' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ agent_id: '' })
  })

  it('carries the model field through submit (picked from the runtime list)', async () => {
    snapshotWith([], [runtimeWithModels])
    renderDialog()
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'do it' } })
    await pickModel('auto · Magpie Auto · 128K')
    expect(modelCombobox()).toHaveTextContent('auto · Magpie Auto · 128K')
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ prompt: 'do it', model: 'magpie/auto' })
  })

  it('model Select: "跟随 agent" is the default and sends model: ""', () => {
    snapshotWith([], [runtimeWithModels])
    renderDialog()
    expect(modelCombobox()).toHaveTextContent('跟随 agent')
    expect(screen.getByText('provider/id')).toBeTruthy()
    fireEvent.click(modelCombobox())
    expect(screen.getByRole('option', { name: '跟随 agent' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('option', { name: 'gpt-5 · 400K' })).toBeTruthy()
    // A single online runtime → no source suffix.
    expect(screen.queryByRole('option', { name: /macbook/ })).toBeNull()
  })

  it('model options follow the selected agent runtime', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [runtimeWithModels, runtimeBox],
      agents: [boundAgent],
      issues: [],
      projects: [project()],
    })
    renderDialog()
    // No agent: union of online runtimes, labelled with the source runtime.
    fireEvent.click(modelCombobox())
    await screen.findByRole('option', { name: '跟随 agent' })
    expect(screen.getByRole('option', { name: 'gpt-5 · 400K · macbook' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'flash · Gemini Flash · 1.0M · box' })).toBeTruthy()
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
    // Pick the agent bound to rt-1 → only rt-1's models, no suffix.
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(await screen.findByRole('option', { name: 'coder' }))
    fireEvent.click(modelCombobox())
    await screen.findByRole('option', { name: '跟随 agent' })
    expect(screen.getByRole('option', { name: 'gpt-5 · 400K' })).toBeTruthy()
    expect(screen.getByRole('option', { name: 'auto · Magpie Auto · 128K' })).toBeTruthy()
    expect(screen.queryByRole('option', { name: /flash|box/ })).toBeNull()
  })

  it('switching to an agent whose runtime lacks the picked model resets to "跟随 agent"', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [runtimeWithModels, runtimeBox],
      agents: [boundAgent, { ...boundAgent, id: 'ag-2', name: 'boxer', runtime_id: 'rt-2' }],
      issues: [],
      projects: [project()],
    })
    renderDialog()
    // Pick a model only rt-1 lists while no agent is selected (union list).
    await pickModel('auto · Magpie Auto · 128K · macbook')
    expect(modelCombobox()).toHaveTextContent('auto · Magpie Auto · 128K · macbook')
    // Switch to the agent bound to rt-2, whose list has no magpie/auto.
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(await screen.findByRole('option', { name: 'boxer' }))
    expect(modelCombobox()).toHaveTextContent('跟随 agent')
    fireEvent.click(screen.getByLabelText(/任务描述/))
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'go' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => expect(createTaskMock).toHaveBeenCalledTimes(1))
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ agent_id: 'ag-2', model: '' })
  })

  it('keeps the picked model when the new agent runtime also lists it', async () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [runtimeWithModels, runtimeBox],
      agents: [boundAgent, { ...boundAgent, id: 'ag-2', name: 'boxer', runtime_id: 'rt-2' }],
      issues: [],
      projects: [project()],
    })
    renderDialog()
    // openai/gpt-5 is on both runtimes.
    await pickModel(/gpt-5/)
    fireEvent.click(screen.getByRole('combobox', { name: 'Agent' }))
    fireEvent.click(await screen.findByRole('option', { name: 'boxer' }))
    expect(modelCombobox()).not.toHaveTextContent('跟随 agent')
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'go' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => expect(createTaskMock).toHaveBeenCalledTimes(1))
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ agent_id: 'ag-2', model: 'openai/gpt-5' })
  })

  it('disables the model Select when no runtime reports models', () => {
    renderDialog()
    expect(modelCombobox()).toBeDisabled()
    expect(screen.getByText('暂无 runtime 上报模型列表')).toBeTruthy()
    expect(screen.queryByText('provider/id')).toBeNull()
  })

  it('requires a project: blocks submit with a warning when the workspace has none', async () => {
    // Overwrite the beforeEach seed with an empty project list.
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [], issues: [], projects: [] })
    renderDialog()
    expect(screen.getByRole('combobox', { name: '项目' }).textContent).toContain('暂无项目')
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(toastWarning).toHaveBeenCalledWith('请选择项目')
    })
    expect(createTaskMock).not.toHaveBeenCalled()
  })

  it('defaults to the first project and sends its id (no cwd in the payload)', async () => {
    seedProject(project('p-a', 'Alpha'), project('p-b', 'Beta'))
    renderDialog()
    expect(screen.getByRole('combobox', { name: '项目' }).textContent).toContain('Alpha')
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ project_id: 'p-a' })
    expect(createTaskMock.mock.calls[0][0]).not.toHaveProperty('cwd')
  })

  it('lets the user pick another project', async () => {
    seedProject(project('p-a', 'Alpha'), project('p-b', 'Beta'))
    renderDialog()
    fireEvent.click(screen.getByRole('combobox', { name: '项目' }))
    fireEvent.click(screen.getByRole('option', { name: 'Beta' }))
    fireEvent.change(screen.getByLabelText(/任务描述/), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({ project_id: 'p-b' })
  })
})

describe('NewTaskDialog context files', () => {
  function fillPrompt(rootPath = '/work/repo'): HTMLElement {
    seedProject(project('p1', '主仓库', rootPath))
    const textarea = screen.getByLabelText(/任务描述/)
    fireEvent.change(textarea, { target: { value: '用这些文件' } })
    return textarea
  }

  it('lists picked files by target path + size and sends them as base64', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/docs/a.txt', '/elsewhere/b.md'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('docs/a.txt')).toBeTruthy()
    expect(within(list).getByText('b.md')).toBeTruthy()
    // 5 bytes "alpha" → "5 B"; 6 bytes "# beta" → "6 B"
    expect(within(list).getByText('5 B')).toBeTruthy()
    expect(within(list).getByText('6 B')).toBeTruthy()
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/work/repo/docs/a.txt')
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/elsewhere/b.md')

    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).toMatchObject({
      context_files: [
        { path: 'docs/a.txt', content_base64: Buffer.from('alpha').toString('base64') },
        { path: 'b.md', content_base64: Buffer.from('# beta').toString('base64') },
      ],
    })
  })

  it('removes an entry and drops it from the payload', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/keep.md', '/work/repo/gone.md'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    await within(list).findByText('gone.md')
    fireEvent.click(within(list).getByRole('button', { name: '移除 gone.md' }))
    expect(within(list).queryByText('gone.md')).toBeNull()
    expect(within(list).getByText('keep.md')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    const payload = createTaskMock.mock.calls[0][0] as { context_files: Array<{ path: string }> }
    expect(payload.context_files.map((f) => f.path)).toEqual(['keep.md'])
  })

  it('does not include a context_files key when nothing is attached', async () => {
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    expect(createTaskMock.mock.calls[0][0]).not.toHaveProperty('context_files')
    expect(screen.queryByRole('list', { name: '已添加的上下文文件' })).toBeNull()
  })

  it('toasts a failed read with the file name and keeps the other files', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/ok.md', '/work/repo/huge.bin'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('ok.md')).toBeTruthy()
    expect(within(list).queryByText('huge.bin')).toBeNull()
    await vi.waitFor(() => {
      expect(toastError).toHaveBeenCalledTimes(1)
    })
    expect(String(toastError.mock.calls[0][0])).toContain('/work/repo/huge.bin')
    expect(String(toastError.mock.calls[0][0])).toContain('超过 1 MiB')
  })

  it('accepts dropped files through the preload path helper', async () => {
    renderDialog()
    fillPrompt('/work/repo')
    const zone = screen.getByTestId('new-task-dropzone')
    const file = new File(['x'], 'dropped.txt')
    fireEvent.drop(zone, { dataTransfer: { files: [file] } })
    expect(bridge.pathForDroppedFile).toHaveBeenCalledWith(file)
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    expect(await within(list).findByText('dropped.txt')).toBeTruthy()
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/abs/dropped.txt')
  })

  it('warns when more than 20 files are added at once', async () => {
    const many = Array.from({ length: 23 }, (_, i) => `/work/repo/f${i}.txt`)
    bridge.selectFiles.mockResolvedValue(many)
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    const list = await screen.findByRole('list', { name: '已添加的上下文文件' })
    await vi.waitFor(() => {
      expect(within(list).getAllByRole('listitem')).toHaveLength(20)
    })
    expect(toastWarning).toHaveBeenCalledWith('最多 20 个文件，已忽略 3 个')
  })

  it('clears attachments after a successful submit', async () => {
    bridge.selectFiles.mockResolvedValue(['/work/repo/one.md'])
    renderDialog()
    fillPrompt()
    fireEvent.click(screen.getByRole('button', { name: '添加文件' }))
    await screen.findByRole('list', { name: '已添加的上下文文件' })
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await vi.waitFor(() => {
      expect(createTaskMock).toHaveBeenCalledTimes(1)
    })
    await vi.waitFor(() => {
      expect(screen.queryByRole('list', { name: '已添加的上下文文件' })).toBeNull()
    })
  })
})
