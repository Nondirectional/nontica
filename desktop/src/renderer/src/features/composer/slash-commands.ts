// 输入框斜杠命令的纯函数层（12-13-composer-slash-commands）：
// 识别「行首 /片段」→ 过滤 / 排序命令 → 把片段替换成 `/name `。
//
// 为什么全是纯函数：这条交互链（判定 → 列表 → 补全）的边界条件非常多
// （第二行行首、`/Users/x`、光标位置、IME、`skill:` 前缀），在 JSX 里靠
// 手工测试无法覆盖；这里每个函数都能独立跑，菜单组件只负责渲染。
//
// 触发规则（design §7.1 / prd D2）：只有**行首**的 `/` 才算命令，行中的
// `/` 是普通文本（`路径 /Users/x`、`foo /bar`）。

import type { CodexSkill, CommandInfo } from '../../../../shared/protocol'

export type SlashCommandProvider = 'pi' | 'codex'

/** 命令项的种类，决定图标 / 标签 / 排序与是否受 busy 影响。 */
export type SlashCommandKind = 'builtin' | 'prompt' | 'skill' | 'extension'

/** 菜单里的一行。`name` 不含前导 `/`（skill 是 `skill:<name>`，与 pi 一致），
 *  补全时统一拼成 `/name `。 */
/** 内置命令的可用场景：issue 页有 `/note`（服务端语义），对话页没有。 */
export type ComposerScope = 'issue' | 'conversation'

export interface SlashCommand {
  name: string
  description: string
  kind: SlashCommandKind
  /** Codex skills are selected as request metadata, never completed as slash text. */
  provider?: SlashCommandProvider
  codexSkill?: CodexSkill
  /** 来源标签（内置 / 用户 / 项目 / 技能 / 扩展）；用 `commandSourceLabel` 读。 */
  sourceLabel?: string
  /** 内置命令只在列出的场景出现；缺省 = 全场景。pi 命令不受此限。 */
  scopes?: readonly ComposerScope[]
  /** 非空 = 这一项当前不可选（灰字标注，点击不补全）。 */
  disabledReason?: string
}

/**
 * nontica 自己实现、不经过 pi 的内置命令。目前只有 `/note`：服务端把评论
 * body 的前缀剥掉并置 `notify=false`（`internal/handler/comment.go`），所以
 * 它「只记录，不触发 run」。`scopes` 是它唯一生效的场景——对话页没有
 * `/note` 的对应语义，`toSlashCommands` 按这个字段过滤；标签固定是「内置」。
 */
export const BUILTIN_COMMANDS: readonly SlashCommand[] = [
  { name: 'note', description: '只记录，不触发 run', kind: 'builtin', sourceLabel: '内置', scopes: ['issue'] },
]

/** 触发菜单的最小信息：当前片段在文本里的位置 + 已经输入的查询词。 */
export interface SlashCommandSegment {
  /** `/` 之后、光标之前的文本（不含 `/`）。 */
  query: string
  /** `/` 的下标。 */
  start: number
  /** 片段结束（下一个空白或行尾）的下标，不含。 */
  end: number
}

/** 行首允许 `/` 前出现的字符：只有空格和 Tab。 */
function isIndent(ch: string | undefined): boolean {
  return ch === ' ' || ch === '\t'
}

/** 片段终止符：任何空白（含换行）。 */
function isSpace(ch: string | undefined): boolean {
  return ch === undefined || ch === '\n' || ch === '\r' || ch === ' ' || ch === '\t'
}

/**
 * 判定光标是否落在「行首斜杠片段」里。命中时返回片段位置，否则 null。
 *
 * 规则（design §7.1）：
 * - 从光标往前找到本行的行首，行首到 `/` 之间只允许空格 / Tab，
 * - 片段从 `/` 延伸到下一个空白或行尾，
 * - 光标必须**在片段内**：`start < caret <= end`（`/` 刚打出来的那一刻
 *   caret === start + 1，此时 query 为 ''，列表应该全给）。
 *
 * 行中的 `/`（`路径 /Users/x`、`foo /bar`）永远返回 null——这是 D2 的核心：
 * 否则输入路径就会弹出命令菜单。
 */
export function parseSlashCommand(value: string, caret: number): SlashCommandSegment | null {
  if (caret < 0 || caret > value.length) return null
  const lineStart = value.lastIndexOf('\n', caret - 1) + 1
  let start = lineStart
  while (start < value.length && isIndent(value[start])) start++
  if (value[start] !== '/') return null
  let end = start
  while (end < value.length && !isSpace(value[end])) end++
  if (caret <= start || caret > end) return null
  return { query: value.slice(start + 1, caret), start, end }
}

/** pi 的 prompt template 的 scope → 菜单标签；未知 scope 原样显示（pi 可能加值）。 */
function promptScopeLabel(scope: string): string {
  if (scope === 'project') return '项目'
  if (scope === 'user') return '用户'
  return scope
}

/** CommandInfo.source → SlashCommand.kind。pi 以后加了新 source 就按扩展命令处理：
 *  仍然列出来（用户需要知道它存在），只是 busy 时置灰的判定按扩展走。 */
function kindOfSource(source: string): SlashCommandKind {
  return source === 'prompt' || source === 'skill' ? source : 'extension'
}

/** 组的排序权重：内置 → prompt → skill → 扩展。 */
const KIND_RANK: Record<SlashCommandKind, number> = { builtin: 0, prompt: 1, skill: 2, extension: 3 }

/** 内置命令在某个场景下是否可用：`scopes` 缺省 = 全场景，否则必须列出该场景。 */
function builtinAppliesIn(cmd: SlashCommand, scope: ComposerScope): boolean {
  return cmd.scopes === undefined || cmd.scopes.includes(scope)
}

export interface SlashCommandBuildOptions {
  provider?: SlashCommandProvider
  runtimeId?: string
}

/** Validate the native Codex catalog row before it can become a selectable
 *  skill. The daemon is authoritative; this guard prevents a malformed or
 *  cross-provider frame from turning into a `codex_skill` request field. */
export function codexSkillFromCommand(info: CommandInfo, runtimeId: string): CodexSkill | null {
  if (info.source !== 'skill' || info.origin !== 'codex') return null
  const name = info.name.trim()
  const path = info.path.trim()
  const runtime = runtimeId.trim()
  if (runtime === '' || name === '' || name !== info.name || path !== info.path) return null
  if (name.startsWith('$') || name.includes('/')) return null
  if (!(path.startsWith('/') || /^[A-Za-z]:[\\/]/.test(path))) return null
  if (!/(?:^|[\\/])SKILL\.md$/.test(path)) return null
  return { name, path, runtime_id: runtime }
}

/**
 * 菜单的完整候选集：内置命令 ∪ daemon 探测到的 pi 命令，去重 + 排序。
 *
 * - **去重**：同名时内置优先（`/note` 有服务端语义「不触发 run」，pi 模板
 *   同名时必须让位，否则用户选中的是语义不同的那一个）。
 * - **排序**：内置 → prompt → skill → 扩展，组内按名字（localeCompare，中文
 *   友好的、与列表一致的比较）。
 * - **busy 置灰**：扩展命令不能进 pi 的 `steer` / `follow_up`（只能 `prompt`），
 *   run 进行中发给它没有意义，所以带 `disabledReason`（design D8）。
 */
export function toSlashCommands(
  catalog: CommandInfo[] | undefined,
  busy: boolean,
  scope: ComposerScope,
  options: SlashCommandBuildOptions = {},
): SlashCommand[] {
  const provider: SlashCommandProvider = options.provider === 'codex' ? 'codex' : 'pi'
  const byName = new Map<string, SlashCommand>()
  for (const builtin of BUILTIN_COMMANDS) {
    if (!builtinAppliesIn(builtin, scope)) continue
    byName.set(builtin.name, builtin)
  }
  for (const info of catalog ?? []) {
    if (provider === 'codex') {
      const codexSkill = codexSkillFromCommand(info, options.runtimeId ?? '')
      if (codexSkill === null) continue
      if (byName.get(codexSkill.name)?.kind === 'builtin') continue
      byName.set(codexSkill.name, {
        name: codexSkill.name,
        description: info.description ?? '',
        kind: 'skill',
        provider: 'codex',
        codexSkill,
        sourceLabel: 'Codex',
        ...(busy ? { disabledReason: '运行中不可用，请等本轮结束' } : {}),
      })
      continue
    }
    if (info.origin === 'codex') continue
    // 内置同名优先：已经被内置占用的名字不再被 pi 覆盖。
    if (byName.get(info.name)?.kind === 'builtin') continue
    const kind = kindOfSource(info.source)
    const sourceLabel =
      kind === 'prompt' ? promptScopeLabel(info.scope) : kind === 'skill' ? '技能' : kind === 'extension' ? '扩展' : undefined
    byName.set(info.name, {
      name: info.name,
      description: info.description ?? '',
      kind,
      ...(sourceLabel !== undefined ? { sourceLabel } : {}),
      ...(kind === 'extension' && busy ? { disabledReason: '运行中不可用' } : {}),
    })
  }
  return [...byName.values()].sort((a, b) => {
    const rank = KIND_RANK[a.kind] - KIND_RANK[b.kind]
    return rank !== 0 ? rank : a.name.localeCompare(b.name)
  })
}

/** `skill:review` 这类带命名空间的名字：整体与去前缀后的名字都参与前缀匹配，
 *  所以输入 `sk`、`skill:r`、`r` 都能命中。 */
function matchesQuery(name: string, query: string): boolean {
  const lower = name.toLowerCase()
  if (lower.startsWith(query)) return true
  const colon = lower.indexOf(':')
  return colon >= 0 && lower.slice(colon + 1).startsWith(query)
}

/** 按查询词过滤（大小写不敏感的前缀匹配）。空查询 = 全给，顺序保持调用方
 *  已排好的顺序（本函数不排序，排序是 `toSlashCommands` 的职责）。 */
export function filterCommands(commands: readonly SlashCommand[], query: string): SlashCommand[] {
  const q = query.trim().toLowerCase()
  if (q === '') return [...commands]
  return commands.filter((cmd) => matchesQuery(cmd.name, q))
}

/**
 * 把 `[start, end)` 的片段替换成 `/name `（尾部带一个空格，prd D4），返回新
 * 文本与新光标位置（尾空格之后）。补全后用户直接接着打参数即可。
 */
export function applyCompletion(
  value: string,
  start: number,
  end: number,
  name: string,
): { value: string; caret: number } {
  const completed = `/${name} `
  return {
    value: value.slice(0, start) + completed + value.slice(end),
    caret: start + completed.length,
  }
}

/** Selecting a Codex skill removes the `/query` picker segment instead of
 *  inserting `/name `: Codex receives the raw skill object beside a normal
 *  prompt, with no Pi protocol text leaking into the input. */
export function clearSlashSegment(
  value: string,
  start: number,
  end: number,
): { value: string; caret: number } {
  let removeEnd = end
  if (value[removeEnd] === ' ' || value[removeEnd] === '\t') removeEnd += 1
  return {
    value: value.slice(0, start) + value.slice(removeEnd),
    caret: start,
  }
}

/** 菜单一行右侧的来源标签（内置 / 用户 / 项目 / 技能 / 扩展）。 */
export function commandSourceLabel(cmd: SlashCommand): string {
  if (cmd.sourceLabel !== undefined) return cmd.sourceLabel
  switch (cmd.kind) {
    case 'builtin':
      return '内置'
    case 'prompt':
      return '用户'
    case 'skill':
      return '技能'
    case 'extension':
      return '扩展'
  }
}
