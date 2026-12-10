// Create / edit project dialog. Create posts the full form; edit sends only
// the fields that differ from the loaded project — the server's PATCH
// semantics are pointer-based (absent = unchanged, '' = clear the default
// agent, a present context_files key = replace the list). Same discipline as
// AgentForm (the agent settings form); context files reuse the task dialog's attachment hook.
//
// The picker starts empty on edit (the API echoes {path, size}, not content,
// so saved files cannot be re-sent). Therefore `context_files` is sent **only
// when the user touched the picker** (add / remove / drop): an untouched edit
// must never send `[]`, which would wipe the saved list. A touched picker
// replaces the whole list with what it shows — remove-all sends `[]`.
//
// The picker starts empty on edit (the API echoes {path, size}, not content,
// so saved files cannot be re-sent). Therefore `context_files` is sent **only
// when the user touched the picker** (add / remove / drop): an untouched edit
// must never send `[]`, which would wipe the saved list. A touched picker
// replaces the whole list with what it shows — remove-all sends `[]`.

import { useEffect, useState } from 'react'
import { AppDialog, Button, FormField, Input, Select, SelectItem, Textarea, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type { CreateProjectInput, UpdateProjectInput } from '../../api/client'
import type { Project } from '../../../../shared/protocol'
import { useAgents } from '../../store/hooks'
import { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'
import { contextFilesPayload, useContextAttachments } from '../tasks/useContextAttachments'

interface ProjectDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** null = create, non-null = edit this project. */
  project: Project | null
}

interface ProjectForm {
  name: string
  rootPath: string
  defaultAgentId: string
  instruction: string
}

export function emptyProjectForm(): ProjectForm {
  return { name: '', rootPath: '', defaultAgentId: '', instruction: '' }
}

function formFromProject(project: Project | null): ProjectForm {
  if (project === null) return emptyProjectForm()
  return {
    name: project.name,
    rootPath: project.root_path,
    defaultAgentId: project.default_agent_id ?? '',
    instruction: project.instruction ?? '',
  }
}

/** Fields whose value differs from the loaded project; '' clears the default
 * agent (UnsetDefaultAgent) when it was set before. context_files is not
 * diffed here — see the `filesTouched` rule in the component. */
export function diffProjectForm(initial: ProjectForm, current: ProjectForm): UpdateProjectInput {
  const patch: UpdateProjectInput = {}
  if (current.name.trim() !== initial.name) patch.name = current.name.trim()
  if (current.rootPath.trim() !== initial.rootPath) patch.root_path = current.rootPath.trim()
  if (current.defaultAgentId !== initial.defaultAgentId) patch.default_agent_id = current.defaultAgentId
  if (current.instruction !== initial.instruction) patch.instruction = current.instruction
  return patch
}

export function ProjectDialog({ open, onOpenChange, project }: ProjectDialogProps) {
  const toast = useToast()
  const agents = useAgents()
  const [initial, setInitial] = useState<ProjectForm>(() => formFromProject(project))
  const [form, setForm] = useState<ProjectForm>(initial)
  const [submitting, setSubmitting] = useState(false)
  const files = useContextAttachments(form.rootPath)
  // Saved files (path + size echo) — shown as a hint only; never re-sent.
  const [savedFiles, setSavedFiles] = useState<ReadonlyArray<{ path: string; size: number }>>([])
  // Set by the user's own picker actions (add / remove / drop) while the
  // dialog is open; reset on open. The only trigger for sending context_files.
  const [filesTouched, setFilesTouched] = useState(false)

  // Re-prime the form whenever the dialog opens for a (possibly different)
  // project. The context file picker starts empty on both create and edit:
  // existing server-side files stay untouched unless the user sends a list.
  useEffect(() => {
    if (!open) return
    const next = formFromProject(project)
    setInitial(next)
    setForm(next)
    setSavedFiles(project?.context_files ?? [])
    setFilesTouched(false)
    files.reset()
    // files.reset is stable per mount; excluding it keeps the effect honest.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, project])

  const set = <K extends keyof ProjectForm>(key: K, value: ProjectForm[K]): void =>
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

  const nameError =
    form.name.trim() === '' ? '名称必填' : null
  const rootPathError =
    form.rootPath.trim() === ''
      ? 'root_path 必填'
      : !/^(\/|\\|[A-Za-z]:[\\/])/.test(form.rootPath.trim())
        ? 'root_path 必须是绝对路径'
        : null
  const patch = project === null ? null : diffProjectForm(initial, form)
  const patchHasFields = patch !== null && Object.keys(patch).length > 0
  // Edit with an untouched form has nothing to send: keep the button off
  // rather than firing an empty PATCH. filesTouched covers "picked then
  // removed everything" (an intentional clear → context_files: []).
  const canSubmit =
    nameError === null &&
    rootPathError === null &&
    !submitting &&
    (project === null || patchHasFields || filesTouched)

  const handleSubmit = (): void => {
    if (!canSubmit) return
    setSubmitting(true)
    const api = getApi()
    const contextFiles = contextFilesPayload(files.attachments, files.attachmentBodies)
    const request =
      project === null
        ? api.createProject({
            name: form.name.trim(),
            root_path: form.rootPath.trim(),
            default_agent_id: form.defaultAgentId,
            instruction: form.instruction,
            ...(contextFiles !== undefined && contextFiles.length > 0 ? { context_files: contextFiles } : {}),
          } satisfies CreateProjectInput)
        : api.updateProject(project.id, {
            ...(patch ?? {}),
            // Replace semantics: only a user-touched picker sends the list
            // (what it shows now; [] when everything was removed). An
            // untouched edit sends no key, so saved files survive.
            ...(filesTouched ? { context_files: contextFiles } : {}),
          })
    request
      .then(() => {
        toast.success(project === null ? '项目已创建' : '项目已保存')
        onOpenChange(false)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '保存失败')
      })
      .finally(() => setSubmitting(false))
  }

  const editing = project !== null

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title={editing ? `编辑项目：${project.name}` : '新建项目'}
      width="lg"
      footer={
        <div className="flex items-center justify-between">
          <span className="text-xs text-fg-subtle">任务与 issue 的 cwd 来自项目根目录</span>
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)} disabled={submitting}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={submitting} disabled={!canSubmit} onClick={handleSubmit}>
              {editing ? '保存' : '创建'}
            </Button>
          </div>
        </div>
      }
    >
      <div className="space-y-4">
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
          hint="必须是绝对路径；目录可以尚不存在，任务运行时才校验"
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
            rows={5}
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
              const before = files.attachments.length
              files.handleDrop(event)
              // handleDrop merges synchronously through setState; a drop that
              // added nothing (all duplicates) is still an explicit action.
              void before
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
                  <Button
                    variant="ghost"
                    size="sm"
                    aria-label={`移除 ${a.path}`}
                    onClick={() => removeFile(a.path)}
                  >
                    移除
                  </Button>
                </li>
              ))}
            </ul>
          )}
          {editing && !filesTouched && savedFiles.length > 0 && (
            <p className="mt-1 text-xs text-fg-subtle">
              已保存 {savedFiles.length} 个文件（{savedFiles.map((f) => f.path).join('、')}），本次不改动则保持不变；
              添加或移除后将以当前列表整体替换
            </p>
          )}
        </FormField>
      </div>
    </AppDialog>
  )
}
