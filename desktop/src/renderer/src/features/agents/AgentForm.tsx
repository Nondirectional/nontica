// 内嵌 agent 表单（12-09-agents-master-detail）：Agents 页右侧详情就是它，
// 不再有弹窗。由 AgentsPage 以 mode 区分创建 / 编辑，父组件用 key（agent.id
// 或 "new"）重挂载来切换对象——刻意**不用** [open, agent] effect 重灌表单：
// 一帧无关的 ui:agent（如 runtime 状态变化触发的重播）会在用户打字时冲掉
// 输入，key 重挂载是唯一的重灌时机。
//
// Create 提交全量；edit 只发与载入时不同的字段（diffAgentForm），因为服务端
// PATCH 是指针语义：缺键 = 不改，'' = 清除 / 解绑。保存成功后以**服务端响应**
// 为新基线（服务端可能规范化字段），失败时 toast 服务端原文、表单保持不变。

import { useMemo, useState } from 'react'
import {
  Badge,
  Button,
  FormField,
  IconButton,
  IconX,
  Input,
  Select,
  SelectItem,
  Textarea,
  useToast,
} from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type { CreateAgentInput } from '../../api/client'
import type { Agent, Runtime } from '../../../../shared/protocol'
import { useCurrentProjects } from '../../store/hooks'
import { useAlive } from '../shared/useAlive'
import {
  INHERIT_MODEL,
  fromModelValue,
  modelBelongsTo,
  modelOptions,
  runtimeLabel,
  toModelValue,
} from './model-options'
import {
  MCPServersEditor,
  MCPSwitch,
  MCPInheritSwitch,
  ExtensionsInheritSwitch,
  FollowupSuggestionsSwitch,
  SkillsField,
  firstSkillError,
  parseSkills,
  toMCPServers,
} from './AgentCapabilities'
import {
  AGENT_THINKING_LEVELS,
  NO_PROJECT,
  diffAgentForm,
  formFromAgent,
  parseMaxConcurrent,
  type FormState,
} from './agent-form'

export interface AgentFormProps {
  /** 'create' = 空白表单（agent 为 null）；'edit' = 编辑该 agent。 */
  mode: 'create' | 'edit'
  /** edit 时非空（create 传 null）。 */
  agent: Agent | null
  runtimes: Runtime[]
  /** create 成功：拿到服务端返回的 Agent；edit 成功：拿到更新后的 Agent。
   *  选中 / 新建态退出等页面级副作用都由父组件在这里接手。 */
  onSaved: (agent: Agent) => void
  /** create 态的「取消」。edit 态没有取消——「放弃更改」是表单内部行为。 */
  onCancel?: () => void
  /** edit 态头部的删除按钮回调；确认弹窗 / toast / 409 处理都归页面，
   *  AgentForm 只负责按钮与请求期间的禁用态（随 key 重挂载隔离，不会
   *  串到别的行）。Promise 落定即解除禁用，无论成败。工作区 agent 不
   *  渲染删除，所以不传也安全。 */
  onDelete?: (agent: Agent) => Promise<void>
}

export function AgentForm({ mode, agent, runtimes, onSaved, onCancel, onDelete }: AgentFormProps) {
  const toast = useToast()
  const projects = useCurrentProjects()
  const [initial, setInitial] = useState<FormState>(() => formFromAgent(agent))
  const [form, setForm] = useState<FormState>(initial)
  const [submitting, setSubmitting] = useState(false)
  // 删除进行中（局部于本表单：切到别的行会重挂载，别的行的按钮不受影响）。
  const [deleting, setDeleting] = useState(false)
  // 卸载后到达的请求结果一律丢弃：用户可能已经切到别的行或进了新建态
  // （父组件按 key 重挂载），此时再 setForm / onSaved 会把 UI 拽回旧行，
  // 新建表单里已输入的内容也会被丢掉。与「key 重挂载是唯一重灌时机」
  // 同构——卸载即失效。失败 toast 例外：它是全局反馈，不受存活守卫。
  // 这里的守卫有真失败的集成用例（AgentsPage.test「a save response that
  // lands after the user switched to 新建 is dropped」）：onSaved 会改动仍然
  // 存活的父组件状态，所以卸载后的调用在 jsdom 下可观察。
  const alive = useAlive()

  const creating = mode === 'create'
  // edit 合同上 agent 非空；类型收窄用（create 态恒 null）。
  const current = creating ? null : agent
  // 工作区 agent 的身份是服务端 system_key；名称只是展示且锁定（改名会被
  // 服务端 400）。绑定关系同理：工作区 agent 永不绑定项目，字段直接禁用。
  const isWorkspaceAgent = !!current?.system_key

  const maxConcurrent = parseMaxConcurrent(form.maxConcurrent)
  const skillError = firstSkillError(parseSkills(form.skills))
  const { servers: mcpServers, error: mcpError } = toMCPServers(form.mcpDrafts)
  // Create 恒有「更改」（全新对象）；edit 只有 diff 非空才可提交——空的
  // PATCH 是 no-op 请求，宁可禁用按钮。
  const patch = creating ? null : diffAgentForm(initial, form)
  const dirty = creating || Object.keys(patch ?? {}).length > 0
  const canSubmit =
    form.name.trim() !== '' &&
    maxConcurrent !== null &&
    skillError === null &&
    mcpError === null &&
    !submitting &&
    dirty

  // Model options follow the selected runtime (any online runtime when
  // unbound). A current value the list does not know is kept as its own
  // option so an old / hand-written selector is never silently rewritten.
  const options = useMemo(() => modelOptions(runtimes, form.runtimeId), [runtimes, form.runtimeId])
  const modelInOptions = options.some((o) => o.value === form.model)
  const noModels = options.length === 0 && form.model === ''
  // Distinguish "runtime online but has not reported a list" from "nothing
  // to pick from at all"; the fixes are different (wait vs. start a daemon).
  const noModelsHint =
    form.runtimeId === '' && !runtimes.some((rt) => rt.status === 'online')
      ? '没有在线 runtime'
      : 'runtime 未上报模型列表'

  const set = <K extends keyof FormState>(key: K, value: FormState[K]): void =>
    setForm((prev) => ({ ...prev, [key]: value }))

  const handleRuntimeChange = (next: string): void => {
    setForm((prev) => ({
      ...prev,
      runtimeId: next,
      // The model must belong to the runtime it runs on; drop it when the new
      // runtime (or, unbound, the online set) does not list it.
      model: prev.model !== '' && !modelBelongsTo(prev.model, runtimes, next) ? '' : prev.model,
    }))
  }

  const handleSubmit = (): void => {
    if (!canSubmit) return
    // edit 的 agent 合同上非空；防御式收窄（不可达分支）。
    if (agent === null && !creating) return
    setSubmitting(true)
    const api = getApi()
    const request =
      agent === null
        ? api.createAgent({
          name: form.name.trim(),
          instruction: form.instruction,
          model: form.model,
          thinking_level: form.thinking,
          runtime_id: form.runtimeId,
          max_concurrent_tasks: maxConcurrent,
          skills: parseSkills(form.skills),
          mcp: mcpServers,
          mcp_enabled: form.mcpEnabled,
          mcp_inherit_pi: form.mcpInheritPi,
          extensions_inherit_pi: form.extensionsInheritPi,
          followup_suggestions: form.followupSuggestions,
          project_id: form.projectId,
        } satisfies CreateAgentInput)
        : api.updateAgent(agent.id, diffAgentForm(initial, form))
    request
      .then((responded) => {
        if (!alive.current) return
        // 以服务端响应为新基线：响应可能规范化字段（如 max_concurrent_tasks），
        // 用发表单当基线会让下一次保存把规范化值再发一遍。
        const saved = formFromAgent(responded)
        setInitial(saved)
        setForm(saved)
        toast.success(agent === null ? 'agent 已创建' : 'agent 已保存')
        onSaved(responded)
      })
      .catch((err: unknown) => {
        // toast 是全局的，不依赖表单存活：用户已切走也该知道保存失败了。
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '保存失败')
      })
      .finally(() => {
        if (alive.current) setSubmitting(false)
      })
  }

  const handleDelete = (): void => {
    if (current === null || onDelete === undefined || deleting) return
    setDeleting(true)
    // 页面负责确认 / toast / 409；这里只保证请求期间按钮禁用、落定后复位。
    onDelete(current).finally(() => {
      if (alive.current) setDeleting(false)
    })
  }
  const showDelete = onDelete !== undefined && !isWorkspaceAgent && current !== null

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* 头部动作条（高度 / 内边距与 PanelHeader 一致，折叠时与折叠条对齐）。
          不用 sticky：滚动容器是下面的字段区，头部作为 flex 列的 shrink-0
          项天然固定。 */}
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
        <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">
          {creating ? '新建 agent' : form.name.trim() || '（未命名）'}
        </h2>
        {isWorkspaceAgent && <Badge variant="accent">工作区</Badge>}
        <div className="ml-auto flex items-center gap-1">
          {creating ? (
            <Button variant="ghost" size="sm" disabled={submitting} onClick={onCancel}>
              取消
            </Button>
          ) : (
            <>
              {/* 删除放离「保存」最远的一端并加竖分隔，避免误点。确认 /
                  toast / 409 归页面；这里只管按钮与请求期间的禁用态。 */}
              {showDelete && (
                <>
                  <IconButton variant="danger" size="md" aria-label={`删除 agent ${current.name}`} disabled={deleting} onClick={handleDelete}>
                    <IconX />
                  </IconButton>
                  <span className="mx-1 h-5 w-px bg-border" aria-hidden />
                </>
              )}
              <Button variant="ghost" size="sm" disabled={!dirty || submitting} onClick={() => setForm(initial)}>
                放弃更改
              </Button>
            </>
          )}
          <Button variant="primary" size="sm" loading={submitting} disabled={!canSubmit} onClick={handleSubmit}>
            {creating ? '创建' : '保存'}
          </Button>
        </div>
      </div>

      {/* 字段区是独立的滚动容器（头部不随字段滚动）；max-w-3xl 避免超宽屏
          一行拉太长。 */}
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
          <FormField
            label="名称"
            htmlFor="agent-name"
            required
            hint={isWorkspaceAgent ? '工作区 agent 不可改名' : undefined}
          >
            <Input
              id="agent-name"
              value={form.name}
              onChange={(e) => set('name', e.target.value)}
              placeholder="例如 reviewer"
              disabled={isWorkspaceAgent}
            />
          </FormField>

          <FormField
            label="所属项目"
            htmlFor="agent-project"
            hint={
              isWorkspaceAgent
                ? '工作区 agent 不绑定项目'
                : '不绑定（整个工作区可用）则新建对话时不会自动带出项目'
            }
          >
            <Select
              id="agent-project"
              aria-label="所属项目"
              value={form.projectId === '' ? NO_PROJECT : form.projectId}
              onValueChange={(v) => set('projectId', v === NO_PROJECT ? '' : v)}
              disabled={isWorkspaceAgent}
            >
              <SelectItem value={NO_PROJECT}>不绑定（整个工作区可用）</SelectItem>
              {projects.map((p) => (
                <SelectItem key={p.id} value={p.id}>
                  {p.name}
                </SelectItem>
              ))}
            </Select>
          </FormField>

          <FormField
            label="指令 (instruction)"
            htmlFor="agent-instruction"
            hint="每次任务都以 --append-system-prompt 注入；留空则只带系统默认指令"
          >
            <Textarea
              id="agent-instruction"
              value={form.instruction}
              onChange={(e) => set('instruction', e.target.value)}
              rows={10}
              className="font-mono text-xs"
              placeholder="你是一个代码审查助手…"
            />
          </FormField>

          <div className="grid grid-cols-2 gap-4">
            <FormField
              label="模型"
              htmlFor="agent-model"
              hint={noModels ? noModelsHint : 'provider/id；留空继承 runtime 默认'}
            >
              <Select
                id="agent-model"
                searchable
                aria-label="模型"
                value={fromModelValue(form.model)}
                onValueChange={(v) => set('model', toModelValue(v))}
                disabled={noModels}
              >
                <SelectItem value={INHERIT_MODEL}>继承 runtime 默认</SelectItem>
                {options.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    {o.label}
                  </SelectItem>
                ))}
                {form.model !== '' && !modelInOptions && (
                  <SelectItem value={form.model}>{`${form.model}（当前值，不在列表中）`}</SelectItem>
                )}
              </Select>
            </FormField>
            <FormField label="Thinking" htmlFor="agent-thinking">
              <Select
                id="agent-thinking"
                aria-label="Thinking level"
                value={form.thinking}
                onValueChange={(v) => set('thinking', v)}
              >
                <SelectItem value="">继承 runtime 默认</SelectItem>
                {AGENT_THINKING_LEVELS.map((level) => (
                  <SelectItem key={level} value={level}>
                    {level}
                  </SelectItem>
                ))}
              </Select>
            </FormField>
          </div>

          <div className="grid grid-cols-2 gap-4">
            <FormField label="Runtime" htmlFor="agent-runtime" hint="留空则由任意在线 runtime 领取">
              <Select
                id="agent-runtime"
                aria-label="Runtime"
                value={form.runtimeId}
                onValueChange={handleRuntimeChange}
              >
                <SelectItem value="">任意在线 runtime</SelectItem>
                {runtimes.map((rt) => (
                  <SelectItem key={rt.id} value={rt.id}>
                    {runtimeLabel(rt)}
                    {rt.status !== 'online' ? '（离线）' : ''}
                  </SelectItem>
                ))}
              </Select>
            </FormField>
            <FormField label="并发上限" htmlFor="agent-max-concurrent" hint="同时执行的任务数">
              <Input
                id="agent-max-concurrent"
                type="number"
                min={1}
                value={form.maxConcurrent}
                onChange={(e) => set('maxConcurrent', e.target.value)}
              />
            </FormField>
          </div>

          <SkillsField value={form.skills} onChange={(text) => set('skills', text)} error={skillError} />

          <MCPServersEditor drafts={form.mcpDrafts} onChange={(drafts) => set('mcpDrafts', drafts)} error={mcpError} />
          <MCPSwitch checked={form.mcpEnabled} onChange={(checked) => set('mcpEnabled', checked)} />
          <MCPInheritSwitch checked={form.mcpInheritPi} onChange={(checked) => set('mcpInheritPi', checked)} />
          <ExtensionsInheritSwitch
            checked={form.extensionsInheritPi}
            onChange={(checked) => set('extensionsInheritPi', checked)}
          />
          <FollowupSuggestionsSwitch
            checked={form.followupSuggestions}
            onChange={(checked) => set('followupSuggestions', checked)}
          />
        </div>
      </div>
    </div>
  )
}
