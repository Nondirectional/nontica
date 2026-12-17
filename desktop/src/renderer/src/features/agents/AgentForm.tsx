// 内嵌 agent 表单（12-09-agents-master-detail）：Agents 页右侧详情就是它，
// 不再有弹窗。由 AgentsPage 以 mode 区分创建 / 编辑，父组件用 provider-aware
// key（`agent.id:provider` 或 "new"）重挂载来切换对象或处理服务端引擎变更——
// 刻意**不用** [open, agent] effect 重灌表单：一帧无关的 ui:agent（如同引擎
// 更新）不能冲掉用户草稿，key 重挂载是唯一的重灌时机。
//
// Create 提交全量；edit 只发与载入时不同的字段（diffAgentForm），因为服务端
// PATCH 是指针语义：缺键 = 不改，'' = 清除 / 解绑。Nino 换引擎时剔除旧引擎的
// model / thinking / runtime，只保留共享字段修改与 provider；服务端会恢复目标
// 引擎已保存的配置，响应回来后再重灌表单。若该配置已失效，用户可显式勾选在同一
// PATCH 中清空目标引擎三项配置。保存成功后以**服务端响应**为新基线，失败时 toast
// 服务端原文、表单保持不变。

import { useMemo, useState } from 'react'
import {
  Badge,
  Banner,
  Button,
  Checkbox,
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
  INHERIT_THINKING,
  NO_RUNTIME,
  PROVIDER_OPTIONS,
  fromModelValue,
  fromRuntimeValue,
  fromThinkingValue,
  modelBelongsTo,
  modelOptions,
  normalizeProvider,
  providerLabel,
  runtimeOptions,
  thinkingBelongsTo,
  thinkingLevelOptions,
  toModelValue,
  toRuntimeValue,
  toThinkingValue,
} from './model-options'
import {
  FollowupSuggestionsSwitch,
  SkillsField,
  firstSkillError,
  parseSkills,
} from './AgentCapabilities'
import {
  NO_PROJECT,
  clearEngineSettings,
  diffAgentForm,
  formFromAgent,
  parseMaxConcurrent,
  withoutEngineSettings,
  type FormState,
} from './agent-form'
import {
  CODEX_PERMISSION_NOTICE,
  providerAvailabilityHint,
  runtimeHint,
  runtimeStatusLabel,
} from './runtime-hints'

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
  const [clearTargetOnSwitch, setClearTargetOnSwitch] = useState(false)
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
  const canSwitchProvider = creating || current?.system_key === 'nino'

  const maxConcurrent = parseMaxConcurrent(form.maxConcurrent)
  const skillError = firstSkillError(parseSkills(form.skills))
  // Create 恒有「更改」（全新对象）；edit 只有 diff 非空才可提交——空的
  // PATCH 是 no-op 请求，宁可禁用按钮。
  const patch = creating ? null : diffAgentForm(initial, form)
  const dirty = creating || Object.keys(patch ?? {}).length > 0
  // A Nino engine switch is a server-side exchange: sending only `provider`
  // restores the target engine's saved settings. Keep the old engine fields
  // visible but disabled until that response arrives so their unmodified
  // values cannot leak into the PATCH or be mistaken for target settings.
  const providerSwitchPending =
    !creating &&
    current?.system_key === 'nino' &&
    normalizeProvider(form.provider) !== normalizeProvider(initial.provider)
  const optionProvider = normalizeProvider(providerSwitchPending ? initial.provider : form.provider)
  const selectedProvider = normalizeProvider(form.provider)

  const providerRuntimes = useMemo(
    () => runtimeOptions(runtimes, optionProvider),
    [runtimes, optionProvider],
  )
  const options = useMemo(
    () => modelOptions(runtimes, form.runtimeId, optionProvider),
    [runtimes, form.runtimeId, optionProvider],
  )
  const thinkingOptions = useMemo(
    () => thinkingLevelOptions(runtimes, form.runtimeId, optionProvider, form.model),
    [runtimes, form.runtimeId, optionProvider, form.model],
  )
  const modelInOptions = options.some((o) => o.value === form.model)
  const noModels = options.length === 0 && form.model === ''
  // Distinguish "runtime online but has not reported a list" from "nothing
  // to pick from at all"; the fixes are different (wait vs. start a daemon).
  const hasOnlineProviderRuntime = providerRuntimes.some((rt) => rt.status === 'online')
  const noModelsHint =
    form.runtimeId === '' && !hasOnlineProviderRuntime
      ? `没有在线的 ${providerLabel(optionProvider)} runtime`
      : `${providerLabel(optionProvider)} runtime 未上报模型列表`
  const selectedRuntime =
    form.runtimeId === '' ? undefined : runtimes.find((rt) => rt.id === form.runtimeId)
  const selectedRuntimeListed = providerRuntimes.some((rt) => rt.id === form.runtimeId)
  const selectedRuntimeHint = providerSwitchPending ? null : runtimeHint(selectedRuntime ?? null)
  const unavailableProviderHint =
    providerSwitchPending || form.runtimeId !== ''
      ? null
      : providerAvailabilityHint(optionProvider, runtimes)
  const thinkingUnsupported =
    form.thinking !== '' && !thinkingOptions.includes(form.thinking)
  const routingChanged =
    !creating &&
    (form.model !== initial.model ||
      form.runtimeId !== initial.runtimeId ||
      form.thinking !== initial.thinking)
  const validateSelection = creating || (routingChanged && !providerSwitchPending)
  const staleSelection =
    validateSelection &&
    ((form.model !== '' && !modelInOptions) ||
      (form.thinking !== '' && !thinkingOptions.includes(form.thinking)))
  const canSubmit =
    form.name.trim() !== '' &&
    maxConcurrent !== null &&
    skillError === null &&
    !submitting &&
    dirty &&
    !staleSelection

  const set = <K extends keyof FormState>(key: K, value: FormState[K]): void =>
    setForm((prev) => ({ ...prev, [key]: value }))

  const handleProviderChange = (next: string): void => {
    if (creating) {
      setForm((prev) => {
        if (normalizeProvider(prev.provider) === normalizeProvider(next)) return prev
        // A Pi selector (`vendor/id`) can textually equal a Codex bare model
        // id. An engine switch always starts with no target-engine choices.
        return { ...prev, provider: next, runtimeId: '', model: '', thinking: '' }
      })
      return
    }
    if (current?.system_key === 'nino') {
      setClearTargetOnSwitch(false)
      set('provider', next)
    }
  }

  const handleRuntimeChange = (next: string): void => {
    setForm((prev) => {
      // Model and thinking support must belong to the same engine/runtime.
      const model =
        prev.model !== '' && modelBelongsTo(prev.model, runtimes, next, prev.provider)
          ? prev.model
          : ''
      const thinking =
        prev.thinking !== '' &&
        thinkingBelongsTo(prev.thinking, runtimes, next, prev.provider, model)
          ? prev.thinking
          : ''
      return { ...prev, runtimeId: next, model, thinking }
    })
  }

  const handleModelChange = (next: string): void => {
    setForm((prev) => ({
      ...prev,
      model: next,
      thinking:
        prev.thinking !== '' &&
        thinkingBelongsTo(prev.thinking, runtimes, prev.runtimeId, prev.provider, next)
          ? prev.thinking
          : '',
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
          provider: form.provider,
          model: form.model,
          thinking_level: form.thinking,
          runtime_id: form.runtimeId,
          max_concurrent_tasks: maxConcurrent,
          skills: parseSkills(form.skills),
          followup_suggestions: form.followupSuggestions,
          project_id: form.projectId,
        } satisfies CreateAgentInput)
        : api.updateAgent(
            agent.id,
            providerSwitchPending
              ? clearTargetOnSwitch
                ? clearEngineSettings(diffAgentForm(initial, form))
                : withoutEngineSettings(diffAgentForm(initial, form))
              : diffAgentForm(initial, form),
          )
    request
      .then((responded) => {
        if (!alive.current) return
        // 以服务端响应为新基线：响应可能规范化字段（如 max_concurrent_tasks），
        // 用发表单当基线会让下一次保存把规范化值再发一遍。
        const saved = formFromAgent(responded)
        setClearTargetOnSwitch(false)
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

          <FormField
            label="引擎"
            htmlFor="agent-provider"
            hint={
              creating
                ? '先选择执行引擎；普通 agent 创建后不可更改'
                : current?.system_key === 'nino'
                  ? '工作区 agent 可切换引擎；两套引擎分别保留服务端已保存配置'
                  : '普通 agent 的执行引擎创建后不可更改'
            }
          >
            <Select
              id="agent-provider"
              aria-label="引擎"
              value={form.provider}
              onValueChange={handleProviderChange}
              disabled={!canSwitchProvider || submitting}
            >
              {PROVIDER_OPTIONS.map((provider) => (
                <SelectItem key={provider.value} value={provider.value}>
                  {provider.label}
                </SelectItem>
              ))}
              {!PROVIDER_OPTIONS.some((provider) => provider.value === form.provider) && (
                <SelectItem value={form.provider}>{form.provider}</SelectItem>
              )}
            </Select>
          </FormField>

          {providerSwitchPending && (
            <>
              <Banner tone="info">
                保存后将切换到 {providerLabel(selectedProvider)}；服务端会恢复该引擎已保存的模型、推理强度和执行机，当前引擎未保存的选择不会带入。
              </Banner>
              <div className="flex items-center gap-2 text-sm text-fg">
                <Checkbox
                  id="agent-clear-target-settings"
                  aria-label="清空目标引擎已保存的执行机、模型和推理强度"
                  checked={clearTargetOnSwitch}
                  onCheckedChange={(checked) => setClearTargetOnSwitch(checked === true)}
                  disabled={submitting}
                />
                <label
                  htmlFor="agent-clear-target-settings"
                  className="cursor-pointer select-none text-fg-muted"
                >
                  清空目标引擎已保存的执行机、模型和推理强度
                </label>
              </div>
            </>
          )}

          <div className="grid grid-cols-2 gap-4">
            <FormField
              label="Runtime"
              htmlFor="agent-runtime"
              hint={
                providerSwitchPending
                  ? '保存切换后恢复服务端保存的执行机'
                  : `留空则由任意在线 ${providerLabel(optionProvider)} runtime 领取`
              }
            >
              <Select
                id="agent-runtime"
                aria-label="Runtime"
                value={fromRuntimeValue(form.runtimeId)}
                onValueChange={(v) => handleRuntimeChange(toRuntimeValue(v))}
                disabled={providerSwitchPending}
              >
                <SelectItem value={NO_RUNTIME}>任意在线 runtime</SelectItem>
                {providerRuntimes.map((rt) => (
                  <SelectItem key={rt.id} value={rt.id}>
                    {runtimeStatusLabel(rt)}
                  </SelectItem>
                ))}
                {form.runtimeId !== '' && !selectedRuntimeListed && (
                  <SelectItem value={form.runtimeId}>
                    {`${selectedRuntime === undefined ? form.runtimeId : runtimeStatusLabel(selectedRuntime)}（当前值，不在列表中）`}
                  </SelectItem>
                )}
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

          <div className="grid grid-cols-2 gap-4">
            <FormField
              label="模型"
              htmlFor="agent-model"
              hint={
                providerSwitchPending
                  ? '保存切换后恢复服务端保存的模型'
                  : noModels
                    ? noModelsHint
                    : selectedProvider === 'codex'
                      ? '模型 ID；留空继承 runtime 默认'
                      : 'provider/id；留空继承 runtime 默认'
              }
            >
              <Select
                id="agent-model"
                searchable
                aria-label="模型"
                value={fromModelValue(form.model)}
                onValueChange={(v) => handleModelChange(toModelValue(v))}
                disabled={providerSwitchPending || noModels}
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
            <FormField
              label="Thinking"
              htmlFor="agent-thinking"
              hint={
                providerSwitchPending
                  ? '保存切换后恢复服务端保存的推理强度'
                  : thinkingOptions.length === 0
                    ? '当前模型仅支持留空（继承 runtime 默认）'
                    : '留空继承 runtime 默认；仅列出当前模型支持的档位'
              }
            >
              <Select
                id="agent-thinking"
                aria-label="Thinking level"
                value={fromThinkingValue(form.thinking)}
                onValueChange={(v) => set('thinking', toThinkingValue(v))}
                disabled={
                  providerSwitchPending ||
                  (thinkingOptions.length === 0 && form.thinking === '')
                }
              >
                <SelectItem value={INHERIT_THINKING}>继承 runtime 默认</SelectItem>
                {thinkingOptions.map((level) => (
                  <SelectItem key={level} value={level}>
                    {level}
                  </SelectItem>
                ))}
                {thinkingUnsupported && (
                  <SelectItem value={form.thinking}>
                    {`${form.thinking}（当前值，不受当前模型支持）`}
                  </SelectItem>
                )}
              </Select>
            </FormField>
          </div>

          {staleSelection && (
            <Banner tone="warning">
              {`当前选择的模型或推理强度已不在可用目录中；请重新选择或留空后再${creating ? '创建' : '保存'}。`}
            </Banner>
          )}

          {selectedProvider === 'codex' && (
            <Banner tone="warning">{CODEX_PERMISSION_NOTICE}</Banner>
          )}

          {selectedRuntimeHint !== null && (
            <Banner tone="warning">{selectedRuntimeHint}</Banner>
          )}

          {!providerSwitchPending && form.runtimeId !== '' && selectedRuntime === undefined && (
            <Banner tone="warning">
              所选执行机当前不在列表中；请重新选择执行机或留空等待任意同引擎执行机上线。
            </Banner>
          )}

          {unavailableProviderHint !== null && (
            <Banner tone="warning">{unavailableProviderHint}</Banner>
          )}

          <SkillsField value={form.skills} onChange={(text) => set('skills', text)} error={skillError} />

          <FollowupSuggestionsSwitch
            checked={form.followupSuggestions}
            onChange={(checked) => set('followupSuggestions', checked)}
          />
        </div>
      </div>
    </div>
  )
}
