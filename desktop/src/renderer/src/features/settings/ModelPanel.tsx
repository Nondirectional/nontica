// 模型设置面板（设置页「模型」模块，12-11-conversation-title-tool-model）：
// 配置当前 workspace 的工具模型——daemon 用它为对话**首轮**自动生成标题。
// 留空 = 不配置，标题沿用服务端的「首条消息首行截断」兜底（现有行为）。
//
// 数据流：值来自 realtime store 的 current workspace（服务端的
// ui:workspace 帧在 PATCH 之后回流）；保存走
// PATCH /api/workspaces/{id} {tool_model}（"" = 清空），不做乐观写入。
//
// 与「通用」「连接」不同，本模块**依赖 workspace**：设置页「不依赖
// workspace」的自救约束在这里局部降级——没有 current workspace 时只渲染
// 说明与禁用控件，不阻塞进入设置页（12-11 PRD D1）。选项复用 Agents 表单
// 的模型选择器（features/agents/model-options.ts）：在线 runtime 的并集，
// 留空用 INHERIT_MODEL 哨兵（kit Select 忽略 ''）。

import { useEffect, useMemo, useState } from 'react'
import { Banner, Button, FormField, Select, SelectItem, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useCurrentWorkspace, useRuntimes } from '../../store/hooks'
import { useAlive } from '../shared/useAlive'
import {
  INHERIT_MODEL,
  fromModelValue,
  modelOptions,
  toModelValue,
} from '../agents/model-options'

export function ModelPanel() {
  const toast = useToast()
  // toast 是全局反馈，先于存活守卫；局部状态（saving / 表单）才受守卫保护。
  const alive = useAlive()
  const workspace = useCurrentWorkspace()
  const runtimes = useRuntimes()

  const workspaceId = workspace?.id ?? ''
  const savedModel = workspace?.tool_model ?? ''
  const [toolModel, setToolModel] = useState(savedModel)
  // baseline 是「已保存的值」：保存成功后用它把表单标成未改动；外部帧不该
  // 覆盖用户正在编辑的内容，所以只有 workspace 切换才重铺表单。
  const [baseline, setBaseline] = useState(savedModel)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    // 只随 workspace 切换重铺（依赖故意不含 savedModel：同一 workspace 的
    // 新值只可能来自本面板自己的保存，下面的 baseline 更新已经处理）。
    setToolModel(savedModel)
    setBaseline(savedModel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workspaceId])

  const options = useMemo(() => modelOptions(runtimes, ''), [runtimes])
  const inOptions = toolModel === '' || options.some((option) => option.value === toolModel)
  const noModels = options.length === 0 && toolModel === ''
  const dirty = toolModel !== baseline

  const save = (): void => {
    if (workspace === null || saving || !dirty) return
    setSaving(true)
    getApi()
      .updateWorkspace(workspace.id, { tool_model: toolModel })
      .then((updated: { tool_model?: string }) => {
        toast.success('工具模型已保存')
        if (!alive.current) return
        const next = updated.tool_model ?? ''
        setBaseline(next)
        setToolModel(next)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : '保存失败')
      })
      .finally(() => {
        if (alive.current) setSaving(false)
      })
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* 标题行与 ConnectionPanel / GeneralPanel / 折叠条同高（h-12）。 */}
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
        <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">模型</h2>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
          <h3 className="text-xs font-medium text-fg-muted">对话</h3>
          {workspace === null ? (
            <p className="text-sm text-fg-muted">
              先选择一个工作区，再配置该工作区使用的工具模型。
            </p>
          ) : (
            <>
              <FormField
                label="工具模型"
                htmlFor="settings-tool-model"
                hint={
                  noModels
                    ? '当前没有在线 runtime 的模型列表，稍后刷新再选'
                    : '用于自动生成新会话的标题；留空则用首条消息首行截断'
                }
              >
                <Select
                  id="settings-tool-model"
                  searchable
                  aria-label="工具模型"
                  value={fromModelValue(toolModel)}
                  onValueChange={(value) => setToolModel(toModelValue(value))}
                  disabled={noModels || saving}
                >
                  <SelectItem value={INHERIT_MODEL}>不配置（首行截断兜底）</SelectItem>
                  {options.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                  {toolModel !== '' && !inOptions && (
                    <SelectItem value={toolModel}>{`${toolModel}（当前值，不在列表中）`}</SelectItem>
                  )}
                </Select>
              </FormField>
              {toolModel !== '' && !inOptions && (
                <Banner tone="warning">
                  当前在线的 runtime 都没有提供该模型。执行新会话的那台机器缺少它时，标题会保持首行截断兜底。
                </Banner>
              )}
              <p className="text-xs text-fg-subtle">
                作用于当前工作区「{workspace.name}」；保存后开始的新会话生效，不会改写已有会话的标题。
              </p>
            </>
          )}
        </div>
      </div>
      {/* 底部动作条：这里确实有一个需要提交的动作（保存），与 ConnectionPanel 三段式一致。 */}
      <div className="flex h-12 shrink-0 items-center justify-end gap-2 border-t border-border px-4">
        <Button
          variant="primary"
          size="sm"
          loading={saving}
          disabled={workspace === null || !dirty}
          onClick={save}
        >
          保存
        </Button>
      </div>
    </div>
  )
}
