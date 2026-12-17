// 模型设置面板（设置页「模型」模块）：按引擎分别配置当前 workspace 的
// 标题工具模型——Pi 保存为 tool_model（provider/id），Codex 保存为
// codex_tool_model（裸 ID）。留空 = 不配置，标题沿用首条消息首行截断。
//
// 值来自 realtime store 的 current workspace；保存只 PATCH 发生变化的引擎
// 字段（"" = 清空），不做乐观写入。表单按 workspace.id 重新挂载，切换工作区
// 会重建草稿与保存态，旧工作区迟到的响应由 useAlive 丢弃。
//
// 本模块依赖 workspace：没有 current workspace 时只渲染说明与禁用动作，
// 不阻塞进入设置页。选项复用 Agents 表单的模型选择器，只取在线且同引擎的
// runtime 模型并集；留空用 INHERIT_MODEL 哨兵（kit Select 忽略 ''）。

import { useMemo, useState } from 'react'
import { Banner, Button, FormField, Select, SelectItem, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type { UpdateWorkspaceInput } from '../../api/client'
import type { Runtime, Workspace } from '../../../../shared/protocol'
import { useCurrentWorkspace, useRuntimes } from '../../store/hooks'
import { useAlive } from '../shared/useAlive'
import {
  INHERIT_MODEL,
  fromModelValue,
  modelOptions,
  toModelValue,
} from '../agents/model-options'
import type { ModelOption } from '../agents/model-options'

type Engine = 'pi' | 'codex'

interface Draft {
  pi: string
  codex: string
}

const ENGINE_COPY: Readonly<
  Record<
    Engine,
    {
      label: string
      id: string
      hint: string
      noModelsHint: string
      missingWarning: string
    }
  >
> = {
  pi: {
    label: 'Pi 工具模型',
    id: 'settings-tool-model-pi',
    hint: 'Pi 使用 provider/id；留空则首条消息首行截断',
    noModelsHint: '当前没有在线 Pi 执行机提供模型列表，稍后刷新再选',
    missingWarning:
      '当前在线的 Pi 执行机都没有提供该模型。实际执行新会话的机器缺少它时，标题会保持首行截断兜底。',
  },
  codex: {
    label: 'Codex 工具模型',
    id: 'settings-tool-model-codex',
    hint: 'Codex 使用裸模型 ID；留空则首条消息首行截断',
    noModelsHint: '当前没有在线 Codex 执行机提供模型列表，稍后刷新再选',
    missingWarning:
      '当前在线的 Codex 执行机都没有提供该模型。实际执行新会话的机器缺少它时，标题会保持首行截断兜底。',
  },
}

function draftFromWorkspace(workspace: Workspace): Draft {
  return {
    pi: workspace.tool_model ?? '',
    codex: workspace.codex_tool_model ?? '',
  }
}

/** 只提交有变化的引擎字段；空串表示清空该引擎的配置。 */
function draftPatch(initial: Draft, draft: Draft): UpdateWorkspaceInput {
  const patch: UpdateWorkspaceInput = {}
  if (draft.pi !== initial.pi) patch.tool_model = draft.pi
  if (draft.codex !== initial.codex) patch.codex_tool_model = draft.codex
  return patch
}

interface EngineModelFieldProps {
  engine: Engine
  value: string
  options: ModelOption[]
  saving: boolean
  onChange: (value: string) => void
}

function EngineModelField({
  engine,
  value,
  options,
  saving,
  onChange,
}: EngineModelFieldProps) {
  const copy = ENGINE_COPY[engine]
  const inOptions = value === '' || options.some((option) => option.value === value)
  const noModels = options.length === 0 && value === ''

  return (
    <>
      <FormField
        label={copy.label}
        htmlFor={copy.id}
        hint={noModels ? copy.noModelsHint : copy.hint}
      >
        <Select
          id={copy.id}
          searchable
          aria-label={copy.label}
          value={fromModelValue(value)}
          onValueChange={(next) => onChange(toModelValue(next))}
          disabled={noModels || saving}
        >
          <SelectItem value={INHERIT_MODEL}>不配置（首行截断兜底）</SelectItem>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
          {value !== '' && !inOptions && (
            <SelectItem value={value}>{`${value}（当前值，不在列表中）`}</SelectItem>
          )}
        </Select>
      </FormField>
      {value !== '' && !inOptions && <Banner tone="warning">{copy.missingWarning}</Banner>}
    </>
  )
}

function ModelPanelForm({ workspace, runtimes }: { workspace: Workspace; runtimes: Runtime[] }) {
  const toast = useToast()
  const alive = useAlive()
  const [initial, setInitial] = useState<Draft>(() => draftFromWorkspace(workspace))
  const [draft, setDraft] = useState<Draft>(initial)
  const [saving, setSaving] = useState(false)

  const piOptions = useMemo(() => modelOptions(runtimes, '', 'pi'), [runtimes])
  const codexOptions = useMemo(() => modelOptions(runtimes, '', 'codex'), [runtimes])
  const patch = draftPatch(initial, draft)
  const dirty = Object.keys(patch).length > 0

  const save = (): void => {
    if (saving || !dirty) return
    setSaving(true)
    getApi()
      .updateWorkspace(workspace.id, patch)
      .then((updated) => {
        if (!alive.current) return
        const saved = draftFromWorkspace(updated)
        setInitial(saved)
        setDraft(saved)
        toast.success('工具模型已保存')
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : '保存失败')
      })
      .finally(() => {
        if (alive.current) setSaving(false)
      })
  }

  return (
    <>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
          <div className="flex flex-col gap-1">
            <h3 className="text-xs font-medium text-fg-muted">会话标题工具模型</h3>
            <p className="text-xs text-fg-subtle">
              为 Pi 和 Codex 会话分别选择自动标题模型。仅用于新会话的首轮标题。后续建议仍沿用
              Agent 的对话模型与「后续建议」开关。
            </p>
            <p className="text-xs text-fg-subtle">
              Codex 自动标题和建议仅支持无需凭据的自定义 Responses 服务。仅使用个人登录时，
              会话保留首行标题，不生成建议。
            </p>
          </div>
          <EngineModelField
            engine="pi"
            value={draft.pi}
            options={piOptions}
            saving={saving}
            onChange={(value) => setDraft((prev) => ({ ...prev, pi: value }))}
          />
          <EngineModelField
            engine="codex"
            value={draft.codex}
            options={codexOptions}
            saving={saving}
            onChange={(value) => setDraft((prev) => ({ ...prev, codex: value }))}
          />
          <p className="text-xs text-fg-subtle">
            作用于当前工作区「{workspace.name}」；保存后开始的新会话生效，不会改写已有会话的标题。
          </p>
        </div>
      </div>
      <div className="flex h-12 shrink-0 items-center justify-end gap-2 border-t border-border px-4">
        <Button
          variant="primary"
          size="sm"
          loading={saving}
          disabled={!dirty}
          onClick={save}
        >
          保存
        </Button>
      </div>
    </>
  )
}

export function ModelPanel() {
  const workspace = useCurrentWorkspace()
  const runtimes = useRuntimes()

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
        <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">模型</h2>
      </div>
      {workspace === null ? (
        <>
          <div className="min-h-0 flex-1 overflow-y-auto">
            <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
              <p className="text-sm text-fg-muted">
                先选择一个工作区，再配置该工作区的标题工具模型。
              </p>
            </div>
          </div>
          <div className="flex h-12 shrink-0 items-center justify-end gap-2 border-t border-border px-4">
            <Button variant="primary" size="sm" disabled>
              保存
            </Button>
          </div>
        </>
      ) : (
        <ModelPanelForm key={workspace.id} workspace={workspace} runtimes={runtimes} />
      )}
    </div>
  )
}
