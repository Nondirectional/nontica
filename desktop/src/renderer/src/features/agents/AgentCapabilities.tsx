// Agent-level capabilities: extra pi skills and MCP servers. Kept separate
// from AgentDialog so the dialog stays about the identity fields.
//
// Form model: skills are a textarea (one absolute path per line) because
// that is how they are authored and read; MCP servers are structured rows
// because a server has too many fields for free text. Both live in
// FormState as their editable text / draft form and are converted to the
// wire shape only at submit, so diffing compares what the user sees.

import { useId, useState, type ReactNode } from 'react'
import { Badge, Button, Disclosure, FormField, IconX, IconButton, Input, Select, SelectItem, Switch, Textarea } from '@non/ui'
import type { MCPServerConfig } from '../../../../shared/protocol'

// --- skills -------------------------------------------------------------------

/** Split the textarea into skill paths: blank lines dropped, every entry
 * trimmed. Order is preserved (pi loads --skill in order, first wins). */
export function parseSkills(text: string): string[] {
  return text
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l !== '')
}

/** Render stored paths back into the textarea. */
export function skillsText(skills: string[]): string {
  return skills.join('\n')
}

/** Same rule as the server's validateAgentSkills: paths are interpreted on
 * the runtime, so only an absolute path can be meaningful. */
export const SKILL_PATH_ERROR = 'skill 路径必须是 runtime 上的绝对路径'

export function firstSkillError(skills: string[]): string | null {
  for (const s of skills) {
    if (!s.startsWith('/')) return SKILL_PATH_ERROR
  }
  return null
}

export function SkillsField({ value, onChange, error }: SkillsFieldProps) {
  const id = useId()
  return (
    <FormField
      label="Skills"
      htmlFor={id}
      hint="每行一个 SKILL.md 或 skill 目录的绝对路径；留空则只带 pi 自动发现的用户级 / 仓库级 skills"
      error={error ?? undefined}
    >
      <Textarea
        id={id}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        rows={4}
        className="font-mono text-xs"
        placeholder={'/Users/me/.pi/agent/skills/review\n/skills/deploy/SKILL.md'}
        aria-invalid={error !== null}
      />
    </FormField>
  )
}

export interface SkillsFieldProps {
  value: string
  onChange: (text: string) => void
  error: string | null
}

// --- MCP ----------------------------------------------------------------------

export const MCP_NAME_ERROR = '名称只能包含字母、数字、_ 和 -'
const MCP_NAME_RE = /^[A-Za-z0-9_-]+$/

/** One editable server. Every field is a string so the form can hold
 * half-typed values; args is one entry per line, env / headers are
 * `KEY=VALUE` (or `KEY: VALUE`) per line. Conversion to the wire shape is
 * toMCPServer. */
export interface MCPServerDraft {
  name: string
  transport: 'stdio' | 'http'
  command: string
  args: string
  env: string
  cwd: string
  url: string
  headers: string
}

export function emptyMCPServerDraft(): MCPServerDraft {
  return { name: '', transport: 'stdio', command: '', args: '', env: '', cwd: '', url: '', headers: '' }
}

/** Wire shape → draft. */
export function draftFromServer(s: MCPServerConfig): MCPServerDraft {
  return {
    name: s.name,
    transport: s.transport === 'http' || s.transport === 'streamable-http' || s.url !== undefined ? 'http' : 'stdio',
    command: s.command ?? '',
    args: (s.args ?? []).join('\n'),
    env: kvToText(s.env),
    cwd: s.cwd ?? '',
    url: s.url ?? '',
    headers: kvToText(s.headers),
  }
}

/** `KEY=VALUE` lines → map. Accepts `KEY: VALUE` too because that is what
 * people paste from mcp.json. Empty keys and lines without a separator are
 * rejected by toMCPServer's caller via parseKV's error. */
export function parseKV(text: string, what: string): [Record<string, string>, string | null] {
  const out: Record<string, string> = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (line === '') continue
    const eq = line.indexOf('=')
    const colon = line.indexOf(':')
    let key: string
    let value: string
    if (eq >= 0 && (colon < 0 || eq < colon)) {
      key = line.slice(0, eq)
      value = line.slice(eq + 1)
    } else if (colon >= 0) {
      key = line.slice(0, colon)
      value = line.slice(colon + 1)
    } else {
      return [{}, `${what} 每行需要 KEY=VALUE：${line}`]
    }
    key = key.trim()
    if (key === '') return [{}, `${what} 的 key 不能为空：${line}`]
    out[key] = value.trim()
  }
  return [out, null]
}

function kvToText(map: Record<string, string> | undefined): string {
  if (!map) return ''
  return Object.entries(map)
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

export type MCPServerResult = { server: MCPServerConfig; error?: undefined } | { server?: undefined; error: string }

/** Draft → wire shape, with the first validation problem found. */
export function toMCPServer(d: MCPServerDraft): MCPServerResult {
  const name = d.name.trim()
  if (!MCP_NAME_RE.test(name)) return { error: MCP_NAME_ERROR }
  const server: MCPServerConfig = { name }
  if (d.transport === 'stdio') {
    const command = d.command.trim()
    if (command === '') return { error: 'stdio 服务器需要 command' }
    server.transport = 'stdio'
    server.command = command
    const args = d.args
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l !== '')
    if (args.length > 0) server.args = args
    const [env, envErr] = parseKV(d.env, 'env')
    if (envErr) return { error: envErr }
    if (Object.keys(env).length > 0) server.env = env
    if (d.cwd.trim() !== '') server.cwd = d.cwd.trim()
    return { server }
  }
  const url = d.url.trim()
  if (url === '') return { error: 'http 服务器需要 url' }
  server.transport = 'http'
  server.url = url
  const [headers, headersErr] = parseKV(d.headers, 'headers')
  if (headersErr) return { error: headersErr }
  if (Object.keys(headers).length > 0) server.headers = headers
  return { server }
}

/** Validate every draft; returns the first error (prefixed with the server
 * name) or the wire list. Blank drafts (nothing typed at all) are dropped
 * so an accidentally added row does not block saving. */
export function toMCPServers(drafts: MCPServerDraft[]): { servers: MCPServerConfig[]; error: string | null } {
  const servers: MCPServerConfig[] = []
  const seen = new Set<string>()
  for (const d of drafts) {
    if (isBlankDraft(d)) continue
    const r = toMCPServer(d)
    if (r.error !== undefined) {
      const label = d.name.trim() === '' ? '新服务器' : `服务器 ${d.name.trim()}`
      return { servers: [], error: `${label}：${r.error}` }
    }
    if (seen.has(r.server.name)) {
      return { servers: [], error: `服务器名称重复：${r.server.name}` }
    }
    seen.add(r.server.name)
    servers.push(r.server)
  }
  return { servers, error: null }
}

export function isBlankDraft(d: MCPServerDraft): boolean {
  return (
    d.name.trim() === '' &&
    d.command.trim() === '' &&
    d.args.trim() === '' &&
    d.env.trim() === '' &&
    d.cwd.trim() === '' &&
    d.url.trim() === '' &&
    d.headers.trim() === ''
  )
}

/** Summary line for a collapsed row: `name` plus command / url when present. */
export function draftSummary(d: MCPServerDraft): { name: string; detail: string } {
  const name = d.name.trim()
  const detail = d.transport === 'http' ? d.url.trim() : [d.command.trim(), ...d.args.split('\n').map((l) => l.trim()).filter((l) => l !== '')].filter((l) => l !== '').join(' ')
  return { name: name === '' ? '（未命名）' : name, detail }
}

// --- editor -------------------------------------------------------------------

export interface MCPServersEditorProps {
  drafts: MCPServerDraft[]
  onChange: (drafts: MCPServerDraft[]) => void
  error: string | null
}

export function MCPServersEditor({ drafts, onChange, error }: MCPServersEditorProps) {
  const update = (i: number, patch: Partial<MCPServerDraft>): void => {
    onChange(drafts.map((d, idx) => (idx === i ? { ...d, ...patch } : d)))
  }
  const remove = (i: number): void => onChange(drafts.filter((_, idx) => idx !== i))

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <span className="text-sm font-medium">MCP 服务器</span>
        <Button variant="ghost" size="sm" onClick={() => onChange([...drafts, emptyMCPServerDraft()])}>
          添加服务器
        </Button>
      </div>
      <p className="text-xs text-fg-muted">
        任务启动时以 pi 扩展形式注入，只连接这里列出的服务器；服务器配置里的命令会在 runtime 上执行。
      </p>
      {drafts.length === 0 ? (
        <p className="rounded-md border border-dashed border-border px-3 py-2 text-xs text-fg-muted">尚未添加 MCP 服务器</p>
      ) : (
        <ul className="flex flex-col gap-2" aria-label="MCP 服务器列表">
          {drafts.map((d, i) => {
            const { name, detail } = draftSummary(d)
            const invalid = !isBlankDraft(d) && toMCPServer(d).error !== undefined
            return (
              <li key={i}>
                <MCPServerRow
                  name={name}
                  detail={detail}
                  invalid={invalid}
                  startOpen={isBlankDraft(d)}
                  onRemove={() => remove(i)}
                >
                  <MCPServerForm draft={d} onChange={(patch) => update(i, patch)} />
                </MCPServerRow>
              </li>
            )
          })}
        </ul>
      )}
      {error !== null ? <p className="text-xs text-danger">{error}</p> : null}
    </div>
  )
}

/** One server card. Owns its own open state: blank rows open (the user just
 * clicked "add" and needs to see the form), saved rows closed. */
function MCPServerRow({
  name,
  detail,
  invalid,
  startOpen,
  onRemove,
  children,
}: {
  name: string
  detail: string
  invalid: boolean
  startOpen: boolean
  onRemove: () => void
  children: ReactNode
}) {
  const [open, setOpen] = useState(startOpen)
  return (
    <Disclosure
      variant="card"
      open={open}
      onOpenChange={setOpen}
      summary={
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <span className="truncate font-mono text-xs">{name}</span>
          {invalid ? <Badge variant="danger">配置有误</Badge> : null}
          {detail !== '' ? <span className="truncate text-xs text-fg-muted">{detail}</span> : null}
        </span>
      }
      actions={
        <IconButton aria-label={`删除服务器 ${name}`} variant="ghost" size="sm" onClick={onRemove}>
          <IconX size={14} />
        </IconButton>
      }
    >
      {children}
    </Disclosure>
  )
}


function MCPServerForm({ draft, onChange }: { draft: MCPServerDraft; onChange: (patch: Partial<MCPServerDraft>) => void }) {
  const id = useId()
  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-2 gap-3">
        <FormField label="服务器名称" htmlFor={`${id}-name`} hint="工具名前缀 mcp__<名称>__…">
          <Input
            id={`${id}-name`}
            value={draft.name}
            onChange={(e) => onChange({ name: e.target.value })}
            placeholder="filesystem"
            className="font-mono text-xs"
          />
        </FormField>
        <FormField label="传输" htmlFor={`${id}-transport`}>
          <Select
            id={`${id}-transport`}
            aria-label="传输方式"
            value={draft.transport}
            onValueChange={(v) => onChange({ transport: v === 'http' ? 'http' : 'stdio' })}
          >
            <SelectItem value="stdio">stdio（本地命令）</SelectItem>
            <SelectItem value="http">http（远程 URL）</SelectItem>
          </Select>
        </FormField>
      </div>
      {draft.transport === 'stdio' ? (
        <>
          <FormField label="命令" htmlFor={`${id}-command`} required>
            <Input
              id={`${id}-command`}
              value={draft.command}
              onChange={(e) => onChange({ command: e.target.value })}
              placeholder="npx"
              className="font-mono text-xs"
            />
          </FormField>
          <FormField label="参数" htmlFor={`${id}-args`} hint="每行一个">
            <Textarea
              id={`${id}-args`}
              value={draft.args}
              onChange={(e) => onChange({ args: e.target.value })}
              rows={3}
              className="font-mono text-xs"
              placeholder={'-y\n@modelcontextprotocol/server-filesystem\n/tmp'}
            />
          </FormField>
          <div className="grid grid-cols-2 gap-3">
            <FormField label="环境变量" htmlFor={`${id}-env`} hint="每行 KEY=VALUE">
              <Textarea
                id={`${id}-env`}
                value={draft.env}
                onChange={(e) => onChange({ env: e.target.value })}
                rows={3}
                className="font-mono text-xs"
                placeholder="API_KEY=…"
              />
            </FormField>
            <FormField label="工作目录" htmlFor={`${id}-cwd`} hint="留空则继承任务 cwd">
              <Input
                id={`${id}-cwd`}
                value={draft.cwd}
                onChange={(e) => onChange({ cwd: e.target.value })}
                className="font-mono text-xs"
                placeholder="/tmp"
              />
            </FormField>
          </div>
        </>
      ) : (
        <>
          <FormField label="URL" htmlFor={`${id}-url`} required>
            <Input
              id={`${id}-url`}
              value={draft.url}
              onChange={(e) => onChange({ url: e.target.value })}
              placeholder="https://example.com/mcp"
              className="font-mono text-xs"
            />
          </FormField>
          <FormField label="请求头" htmlFor={`${id}-headers`} hint="每行 KEY=VALUE">
            <Textarea
              id={`${id}-headers`}
              value={draft.headers}
              onChange={(e) => onChange({ headers: e.target.value })}
              rows={3}
              className="font-mono text-xs"
              placeholder="Authorization=Bearer …"
            />
          </FormField>
        </>
      )}
    </div>
  )
}

export interface MCPSwitchProps {
  checked: boolean
  onChange: (checked: boolean) => void
  disabled?: boolean
}

/** The gate row. Even with servers configured the daemon connects nothing
 * until this is on; the hint says so. */
export function MCPSwitch({ checked, onChange, disabled }: MCPSwitchProps) {
  return (
    <label className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
      <span className="flex flex-col">
        <span className="text-sm">启用 MCP</span>
        <span className="text-xs text-fg-muted">关闭时即使配置了服务器也不会连接；开启后任务启动时会在 runtime 上执行服务器命令</span>
      </span>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label="启用 MCP" />
    </label>
  )
}

/** The inherit row: when on, the daemon starts pi without `--no-mcp` so pi
 * loads the runtime user's own MCP config; independent of MCPSwitch. */
export function MCPInheritSwitch({ checked, onChange, disabled }: MCPSwitchProps) {
  return (
    <label className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
      <span className="flex flex-col">
        <span className="text-sm">继承 Pi MCP</span>
        <span className="text-xs text-fg-muted">
          开启后 pi 自动加载 runtime 用户的 ~/.pi/agent/mcp.json 与任务目录 .pi/mcp.json；工具按 pi 配置的 exposure
          暴露（默认 codemode）
        </span>
      </span>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label="继承 Pi MCP" />
    </label>
  )
}

/** The extensions inherit row: when on, the daemon starts pi without
 * `--no-extensions`, so pi loads the runtime user's extensions, hooks
 * (extension callbacks), settings packages and pi's builtin extensions.
 * Independent of MCPInheritSwitch. Extension code executes as the runtime
 * user — the hint says so. */
export function ExtensionsInheritSwitch({ checked, onChange, disabled }: MCPSwitchProps) {
  return (
    <label className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
      <span className="flex flex-col">
        <span className="text-sm">继承 Pi 扩展</span>
        <span className="text-xs text-fg-muted">
          开启后 pi 不再带 --no-extensions 启动，会加载 runtime 用户的 ~/.pi/agent/extensions、任务目录
          .pi/extensions、settings 中的 packages 与内置扩展；扩展代码（含 hooks）在 runtime
          用户身份下执行，请只对可信 agent 开启
        </span>
      </span>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label="继承 Pi 扩展" />
    </label>
  )
}

/** The follow-up suggestions row (12-01-chat-followup-suggestions): when on,
 * the daemon runs one extra model call after each finished turn and the
 * server stores up to three clickable follow-up questions under the reply.
 * Off by default because of the extra call. */
export function FollowupSuggestionsSwitch({ checked, onChange, disabled }: MCPSwitchProps) {
  return (
    <label className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
      <span className="flex flex-col">
        <span className="text-sm">后续提问建议</span>
        <span className="text-xs text-fg-muted">
          开启后，每轮回复完成后会额外调用一次模型，在回复下方生成最多 3 个可点击的后续问题（默认关闭）
        </span>
      </span>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label="后续提问建议" />
    </label>
  )
}
