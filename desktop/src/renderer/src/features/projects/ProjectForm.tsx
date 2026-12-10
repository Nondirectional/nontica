// 内嵌项目表单（12-10-projects-master-detail）：项目页右侧详情就是它，
// 不再有弹窗。由 ProjectsPage 以 mode 区分创建 / 编辑，父组件用 key
// （project.id 或 "new"）重挂载来切换对象——刻意**不用** [open, project]
// effect 重灌表单（与 AgentForm 同一约定，见 spec §Settings form）：一帧
// 无关的 ui:project（如别的客户端改了同一项目）会在用户打字时冲掉输入，
// key 重挂载是唯一的重灌时机。
//
// Create 提交全量；edit 只发与载入时不同的字段（diffProjectForm），因为
// 服务端 PATCH 是指针语义：缺键 = 不改，'' = 清除默认 agent。保存成功后以
// **服务端响应**为新基线（服务端可能规范化字段），失败时 toast 服务端
// 原文、表单保持不变。
//
// 上下文文件的数据契约（弹窗时代即如此，必须原样保留）：API 只回
// {path, size} 不回内容，所以编辑时选择器从空开始，`context_files` **只在
// 用户动过选择器时**（filesTouched）才发，且是整体替换——未动的编辑发
// `[]` 会把已保存的文件全部抹掉（data-loss 回归，见 ProjectForm.test）。

import { useState } from 'react'
import { Button, FormField, IconButton, IconX, Input, Select, SelectItem, Textarea, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type { CreateProjectInput } from '../../api/client'
import type { Project } from '../../../../shared/protocol'
import { useAgents } from '../../store/hooks'
import { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'
import { useAlive } from '../shared/useAlive'
import { contextFilesPayload, useContextAttachments } from '../tasks/useContextAttachments'
import { diffProjectForm, formFromProject, type ProjectFormState } from './project-form'

export interface ProjectFormProps {
  /** 'create' = 空白表单（project 为 null）；'edit' = 编辑该 project。 */
  mode: 'create' | 'edit'
  /** edit 时非空（create 传 null）。 */
  project: Project | null
  /** create 成功：拿到服务端返回的 Project；edit 成功：拿到更新后的
   *  Project。选中 / 新建态退出等页面级副作用都由父组件在这里接手。 */
  onSaved: (project: Project) => void
  /** create 态的「取消」。edit 态没有取消——「放弃更改」是表单内部行为。 */
  onCancel?: () => void
  /** edit 态头部的删除按钮回调；确认弹窗 / toast / 409 处理都归页面，
   *  ProjectForm 只负责按钮与请求期间的禁用态（随 key 重挂载隔离）。 */
  onDelete?: (project: Project) => Promise<void>
}

export function ProjectForm({ mode, project, onSaved, onCancel, onDelete }: ProjectFormProps) {
  const toast = useToast()
  const agents = useAgents()
  // 初值只在挂载那一次读 prop（keyed remount 是唯一重灌时机）。
  const [initial, setInitial] = useState(() => formFromProject(project))
  const [form, setForm] = useState(initial)
  const [submitting, setSubmitting] = useState(false)
  // 删除进行中（局部于本表单：切到别的行会重挂载，别的行的按钮不受影响）。
  const [deleting, setDeleting] = useState(false)
  const files = useContextAttachments(form.rootPath)
  // 已保存文件（path + size 回显）——只作提示，永不重发。挂载时从 prop 读；
  // 保存成功后换成服务端响应里的列表。
  const [savedFiles, setSavedFiles] = useState<ReadonlyArray<{ path: string; size: number }>>(
    () => project?.context_files ?? [],
  )
  // 用户自己的选择器动作（添加 / 移除 / 拖放）置位——发送 context_files 的
  // 唯一触发。保存成功后复位，否则下一次保存会把本次已提交的列表再发一遍。
  const [filesTouched, setFilesTouched] = useState(false)
  // 卸载后到达的请求结果一律丢弃（toast 例外）——与 AgentForm 同形。
  const alive = useAlive()

  const creating = mode === 'create'
  const current = creating ? null : project
  // edit 合同上 project 非空；用布尔收窄供头部 JSX 使用（类型上 current
  // 仍可能为 null——没有对象就没有可删的东西）。不传 onDelete 也不渲染
  // 删除（页面没接删除流程时按钮不该出现——与 AgentForm 同一约定）。
  const showDelete = current !== null && onDelete !== undefined

  const set = <K extends keyof ProjectFormState>(key: K, value: ProjectFormState[K]): void =>
    setForm((prev) => ({ ...prev, [key]: value }))

  const pickDirectory = (): void => {
    void window.nontica.selectDirectory(form.rootPath === '' ? undefined : form.rootPath).then((dir: string | null) => {
      if (dir !== null) set('rootPath', dir)
    })
  }

  const pickFiles = (): void => {
    void window.nontica
      .selectFiles(form.rootPath === '' ? undefined : form.rootPath)
      .then((paths: string[]) => {
        files.addAttachments(paths)
        setFilesTouched(true)
      })
  }

  const removeFile = (path: string): void => {
    files.removeAttachment(path)
    setFilesTouched(true)
  }

  const nameError = form.name.trim() === '' ? '名称必填' : null
  const rootPathError =
    form.rootPath.trim() === ''
      ? 'root_path 必填'
      : !/^(\/|\\|[A-Za-z]:[\\/])/.test(form.rootPath.trim())
        ? 'root_path 必须是绝对路径'
        : null
  const patch = current === null ? null : diffProjectForm(initial, form)
  const patchHasFields = patch !== null && Object.keys(patch).length > 0
  // 未动的编辑没有可发的：保持按钮关闭而不是发空 PATCH。filesTouched 覆盖
  // 「选了又全删」（有意的清空 → context_files: []）。
  const canSubmit =
    nameError === null &&
    rootPathError === null &&
    !submitting &&
    (current === null || patchHasFields || filesTouched)
  const dirty = current === null || patchHasFields || filesTouched

  const handleSubmit = (): void => {
    if (!canSubmit) return
    setSubmitting(true)
    const api = getApi()
    const contextFiles = contextFilesPayload(files.attachments, files.attachmentBodies)
    const request =
      current === null
        ? api.createProject({
            name: form.name.trim(),
            root_path: form.rootPath.trim(),
            default_agent_id: form.defaultAgentId,
            instruction: form.instruction,
            ...(contextFiles.length > 0 ? { context_files: contextFiles } : {}),
          } satisfies CreateProjectInput)
        : api.updateProject(current.id, {
            ...(patch ?? {}),
            // 整体替换语义：只有动过的选择器才发列表（当前显示的；全删
            // 则为 []）。未动的编辑不带这个键，已保存文件得以保留。
            ...(filesTouched ? { context_files: contextFiles } : {}),
          })
    request
      .then((responded) => {
        if (!alive.current) return
        // 以服务端响应为新基线：响应可能规范化字段；用发表单当基线会让
        // 下一次保存把规范化值再发一遍。
        const saved = formFromProject(responded)
        setInitial(saved)
        setForm(saved)
        // 上下文文件同样换基线：已保存列表来自响应，选择器清空、
        // touched 复位——否则下一次保存会把本次已提交的列表再发一遍，
        // 「已保存 N 个文件」提示也会停在旧值。
        setSavedFiles(responded.context_files ?? [])
        setFilesTouched(false)
        files.reset()
        toast.success(current === null ? '项目已创建' : '项目已保存')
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

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* 头部动作条（高度 / 内边距与 PanelHeader 一致，折叠时与折叠条对齐）。
          不用 sticky：滚动容器是下面的字段区，头部作为 flex 列的 shrink-0
          项天然固定。 */}
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
        <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">
          {creating ? '新建项目' : form.name.trim() || '（未命名）'}
        </h2>
        <div className="ml-auto flex items-center gap-1">
          {creating ? (
            <Button variant="ghost" size="sm" disabled={submitting} onClick={onCancel}>
              取消
            </Button>
          ) : (
            <>
              {/* 删除放离「保存」最远的一端并加竖分隔，避免误点。 */}
              {showDelete && (
                <>
                  <IconButton
                    variant="danger"
                    size="md"
                    aria-label={`删除项目 ${current.name}`}
                    disabled={deleting}
                    onClick={handleDelete}
                  >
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
          <div className="grid grid-cols-2 gap-4">
            <FormField label="名称" htmlFor="project-name" required error={nameError ?? undefined}>
              <Input
                id="project-name"
                value={form.name}
                onChange={(e) => set('name', e.target.value)}
                placeholder="例如 主仓库"
              />
            </FormField>
            <FormField label="默认 Agent" htmlFor="project-agent" hint="留空则交给工作区 agent（Nino）">
              <Select
                id="project-agent"
                aria-label="默认 Agent"
                value={agentIdToSelect(form.defaultAgentId)}
                onValueChange={(v) => set('defaultAgentId', agentIdFromSelect(v))}
                placeholder="不指定"
              >
                <SelectItem value={NO_AGENT}>不指定</SelectItem>
                {agents.map((agent) => (
                  <SelectItem key={agent.id} value={agent.id}>
                    {agent.name}
                  </SelectItem>
                ))}
              </Select>
            </FormField>
          </div>

          <FormField
            label="根目录 (root_path)"
            htmlFor="project-root-path"
            required
            error={rootPathError ?? undefined}
            hint="必须是绝对路径；任务与 issue 的 cwd 来自项目根目录；目录可以尚不存在，任务运行时才校验"
          >
            <div className="flex items-center gap-2">
              <Input
                id="project-root-path"
                className="min-w-0 flex-1"
                value={form.rootPath}
                onChange={(e) => set('rootPath', e.target.value)}
                placeholder="选择或输入绝对路径"
              />
              <Button variant="secondary" size="sm" onClick={pickDirectory}>
                选择目录…
              </Button>
            </div>
          </FormField>

          <FormField
            label="指令 (instruction)"
            htmlFor="project-instruction"
            hint="每次任务都以 --append-system-prompt 注入，位于 agent 指令之后（优先级更高）"
          >
            <Textarea
              id="project-instruction"
              value={form.instruction}
              onChange={(e) => set('instruction', e.target.value)}
              rows={10}
              className="font-mono text-xs"
              placeholder="本项目的约定、构建命令、注意事项…"
            />
          </FormField>

          <FormField
            label="上下文文件"
            htmlFor="project-context-files"
            hint="每次任务写入 <cwd>/.nontica/context/，任务级同名文件会覆盖；单个 ≤ 1 MiB，最多 20 个"
          >
            <div
              data-testid="project-dropzone"
              className={
                'flex items-center gap-3 rounded-md border border-dashed px-3 py-2 ' +
                (files.dragOver ? 'border-accent bg-accent/10' : 'border-border')
              }
              onDragOver={files.handleDragOver}
              onDragLeave={files.handleDragLeave}
              onDrop={(event) => {
                files.handleDrop(event)
                // 一次什么都没加的拖放（全是重复）仍是显式动作。
                setFilesTouched(true)
              }}
            >
              <span className="flex-1 text-sm text-fg-muted">拖放文件到这里，或</span>
              <Button variant="secondary" size="sm" onClick={pickFiles} disabled={submitting}>
                添加文件
              </Button>
            </div>
            {files.attachments.length > 0 && (
              <ul className="mt-2 space-y-1" aria-label="已添加的上下文文件">
                {files.attachments.map((a) => (
                  <li key={a.path} className="flex items-center gap-2 text-sm">
                    <span className="min-w-0 flex-1 truncate font-mono text-xs">{a.path}</span>
                    <span className="shrink-0 text-xs text-fg-muted">{a.size} B</span>
                    <Button variant="ghost" size="sm" aria-label={`移除 ${a.path}`} onClick={() => removeFile(a.path)}>
                      移除
                    </Button>
                  </li>
                ))}
              </ul>
            )}
            {!creating && !filesTouched && savedFiles.length > 0 && (
              <p className="mt-1 text-xs text-fg-subtle">
                已保存 {savedFiles.length} 个文件（{savedFiles.map((f) => f.path).join('、')}），本次不改动则保持不变；
                添加或移除后将以当前列表整体替换
              </p>
            )}
          </FormField>
        </div>
      </div>
    </div>
  )
}
