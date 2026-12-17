// 输入框的斜杠命令菜单接线（12-13-composer-slash-commands）。
//
// 一个 hook 同时管三层：
// 1. 光标跟踪 + 片段判定（`parseSlashCommand`）→ 菜单开 / 关，
// 2. 目录读取（REST 首屏 `loadCommandCatalog` + 探测 `requestCommands`）与
//    store 订阅（`useCommandCatalog`），
// 3. 键盘截获：**capture 阶段**在同一个 `<textarea>` 上抢 Enter / Tab / ↑↓。
//
// 为什么第 3 点必须是 capture（prd R5.3）：`@non/ui` 的 `ChatComposer` 把
// `textareaProps` 经 `Textarea` 的 `...rest` 原样透传到 `<textarea>`，它自己的
// `handleKeyDown`（Enter → onSubmit）挂在同一个 DOM 元素的 **bubble** 阶段。
// React 合成事件里 capture 先于 bubble，所以在 `onKeyDownCapture` 里
// `preventDefault() + stopPropagation()` 之后 kit 的 `handleKeyDown` 根本不会跑——
// 这是「菜单开着时 Enter 只补全不发送」的唯一机制（wiring test 锁住它）。
// Escape 例外：**不** stopPropagation，也不 preventDefault（component-guidelines
// §FloatingMenu：Radix 的 DismissableLayer 在 document capture 阶段工作，抢了就坏）。

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { KeyboardEvent, SyntheticEvent, TextareaHTMLAttributes } from 'react'
import type { CodexSkill, CommandTarget } from '../../../../shared/protocol'
import { useCommandCatalog, useSnapshotRevision } from '../../store/hooks'
import { commandCatalogKey, type CommandCatalog } from '../../store/realtime'
import { loadCommandCatalog, needsCatalogSnapshotRefresh, requestCommands } from './command-requests'
import {
  applyCompletion,
  clearSlashSegment,
  codexSkillFromCommand,
  filterCommands,
  parseSlashCommand,
  toSlashCommands,
} from './slash-commands'
import type { ComposerScope, SlashCommand, SlashCommandProvider } from './slash-commands'
import type { ComposerCommandMenuProps } from './ComposerCommandMenu'

export interface UseSlashCommandMenuOptions {
  /** 受控文本（composer 的 value）。 */
  value: string
  /** 内置命令的可用范围：issue 页有 `/note`，对话页没有。 */
  scope: ComposerScope
  /** 有 run 在跑：扩展命令置灰（pi 的 steer / follow_up 不接受扩展命令）。 */
  busy: boolean
  /** store 里命令目录的键（`conversationUsageKey` / `issueUsageKey`）。 */
  commandKey: string
  agentId: string
  projectId: string | null
  /** Effective engine/history target; legacy callers default to Pi. */
  provider?: SlashCommandProvider
  /** An unresolved session must not read the unbound runtime view. */
  targetPending: boolean
  runtimeId?: string
  /** Effective directory for the next turn (frozen Issue cwd or the current
   *  project root for a conversation). */
  cwd?: string
  conversationId?: string
  issueId?: string
  /** 调用方的 setDraft / setComposerText。 */
  onChangeText: (text: string) => void
}

export interface SlashCommandMenuApi {
  /** 透传给 `ChatComposer` 的 `textareaProps`（光标跟踪 + capture 键盘截获）。 */
  textareaProps: TextareaHTMLAttributes<HTMLTextAreaElement>
  /** 直接摊给 `<ComposerCommandMenu {...menu} />`。 */
  menu: ComposerCommandMenuProps
  /** 给 `ChatComposer` 的 `onValueChange`：记住光标 + 调用方原逻辑。 */
  onChangeText: (text: string) => void
  /** Candidate Codex skill. Only send when blockedReason is null. */
  selectedSkill: CodexSkill | null
  /** Non-null means the selection is stale or the current turn cannot use it. */
  selectedSkillBlockedReason: string | null
  clearSelectedSkill: () => void
}

/** 把光标夹进 `[0, length]`：受控 textarea 换值后旧的 selectionStart 可能越界。 */
function clampCaret(caret: number, length: number): number {
  if (!Number.isFinite(caret)) return length
  return Math.max(0, Math.min(caret, length))
}

function catalogMatchesScope(
  catalog: CommandCatalog | null,
  provider: SlashCommandProvider,
  runtimeId: string,
  cwd: string,
): boolean {
  if (catalog === null) return false
  if ((catalog.provider ?? 'pi') !== provider) return false
  if (runtimeId !== '' && catalog.runtimeId !== runtimeId) return false
  if (cwd !== '') {
    if (provider === 'codex' && catalog.cwd !== cwd) return false
    if (catalog.cwd !== undefined && catalog.cwd !== cwd) return false
  }
  return true
}

export function useSlashCommandMenu(opts: UseSlashCommandMenuOptions): SlashCommandMenuApi {
  const {
    value,
    scope,
    busy,
    commandKey,
    targetPending,
    agentId,
    projectId,
    onChangeText,
  } = opts
  const provider: SlashCommandProvider = opts.provider === 'codex' ? 'codex' : 'pi'
  const runtimeId = (opts.runtimeId ?? '').trim()
  const cwd = (opts.cwd ?? '').trim()
  const conversationId = (opts.conversationId ?? '').trim()
  const issueId = (opts.issueId ?? '').trim()
  const scopedKey = commandCatalogKey(commandKey, provider, runtimeId, cwd)
  // Binding can change on an incoming task frame. Keep the original skill
  // visible and block an incompatible send until it is cleared or reselected.
  const scopeKey = [commandKey, provider, cwd, agentId, projectId ?? '', conversationId, issueId].join('|')
  const snapshotRevision = useSnapshotRevision()
  /** 光标位置。onKeyUp / onClick / onSelect / onMouseDown / onChange 都会刷新它；
   *  input 是受控的，所以这个值只用来判定「光标是否还在斜杠片段里」。 */
  const [caret, setCaret] = useState(0)
  /** Esc 关掉的片段身份（`start:end:query`）：同一片段不再自动弹，片段一变
   *  （继续打字 / 换行重打）立刻恢复。 */
  const [dismissedKey, setDismissedKey] = useState<string | null>(null)
  /** 高亮行 + 它所属的查询词：查询词一变就回到第一行（列表内容也变了）。 */
  const [active, setActive] = useState<{ query: string; index: number }>({ query: '', index: 0 })
  /** 最近一次见到的 textarea：补全后要把光标放回去，而 `ChatComposer` 不转发 ref。 */
  const textareaRef = useRef<HTMLTextAreaElement | null>(null)
  const [selection, setSelection] = useState<{ scopeKey: string; skill: CodexSkill } | null>(null)

  const target = useMemo<CommandTarget>(
    () => ({
      provider,
      ...(runtimeId !== '' ? { runtime_id: runtimeId } : {}),
      ...(conversationId !== '' ? { conversation_id: conversationId } : {}),
      ...(issueId !== '' ? { issue_id: issueId } : {}),
    }),
    [provider, runtimeId, conversationId, issueId],
  )
  const catalog = useCommandCatalog(scopedKey)
  const usableCatalog =
    !targetPending && catalog !== null && (catalog.fetchedAt === '' || catalogMatchesScope(catalog, provider, runtimeId, cwd))
      ? catalog
      : null
  const parsed = parseSlashCommand(value, caret)
  const query = parsed?.query ?? ''
  const segmentKey = parsed !== null ? `${parsed.start}:${parsed.end}:${parsed.query}` : null
  const open = parsed !== null && segmentKey !== dismissedKey

  // 目录：挂载 / 换键时读缓存（REST 首屏）再探测（5 分钟内同键不重复）。
  // agent / 项目 / 引擎 / 原机 / cwd 任一变化都换键；每次 snapshot（含重连
  // 以及重连后才挂载的页面）绕过节流并强制重读 REST / 重新探测，以补回
  // 连接断开期间丢失的 ui:commands 帧。
  // 没有 agent（issue 既无默认 agent、也没有 Nino）时 server 会 400：干脆不问。
  useEffect(() => {
    if (targetPending || agentId === '') return
    const revalidate = needsCatalogSnapshotRefresh(scopedKey, snapshotRevision)
    void loadCommandCatalog(scopedKey, agentId, projectId, target, cwd, { revalidate })
    requestCommands(scopedKey, agentId, projectId, { target, cwd, force: revalidate })
  }, [scopedKey, agentId, projectId, target, cwd, snapshotRevision, targetPending])

  useEffect(() => {
    setSelection((prev) => (prev !== null && prev.scopeKey !== scopeKey ? null : prev))
  }, [scopeKey])

  const selectionCandidate = selection?.scopeKey === scopeKey ? selection.skill : null
  const matchingCommand =
    selectionCandidate !== null &&
    usableCatalog !== null &&
    selectionCandidate.runtime_id === usableCatalog.runtimeId
      ? usableCatalog.commands.find(
          (command) =>
            command.name === selectionCandidate.name && command.path === selectionCandidate.path,
        )
      : undefined
  const validatedSkill =
    matchingCommand !== undefined && usableCatalog !== null
      ? codexSkillFromCommand(matchingCommand, usableCatalog.runtimeId)
      : null
  const selectedSkill =
    selectionCandidate === null
      ? null
      : validatedSkill !== null
        ? validatedSkill
        : selectionCandidate
  let selectedSkillBlockedReason: string | null = null
  if (selectionCandidate !== null) {
    if (validatedSkill === null) {
      selectedSkillBlockedReason = '技能目录已变化，请取消选择或刷新后重试'
    } else if (busy) {
      selectedSkillBlockedReason = 'Codex 技能仅支持空闲时发起新轮次，请等本轮结束后再发送'
    }
  }
  const selectedSkillName = validatedSkill !== null ? (selectionCandidate?.name ?? null) : null

  const commands = useMemo(
    () =>
      filterCommands(
        toSlashCommands(usableCatalog?.commands, busy, scope, {
          provider,
          runtimeId: usableCatalog?.runtimeId ?? runtimeId,
        }),
        query,
      ),
    [usableCatalog, busy, scope, query, provider, runtimeId],
  )
  const activeIndex = active.query === query ? Math.min(active.index, Math.max(0, commands.length - 1)) : 0
  const setActiveIndex = useCallback(
    (index: number) => setActive({ query, index }),
    [query],
  )

  const refresh = useCallback(() => {
    if (targetPending || agentId === '') return
    requestCommands(scopedKey, agentId, projectId, { force: true, target, cwd })
  }, [scopedKey, agentId, projectId, target, cwd, targetPending])

  const pick = useCallback(
    (cmd: SlashCommand) => {
      if (parsed === null) return
      if (cmd.codexSkill !== undefined) {
        if (busy || cmd.disabledReason !== undefined) return
        const already =
          selectionCandidate?.name === cmd.codexSkill.name &&
          selectionCandidate.path === cmd.codexSkill.path &&
          selectionCandidate.runtime_id === cmd.codexSkill.runtime_id
        setSelection(already ? null : { scopeKey, skill: cmd.codexSkill })
      }
      const next =
        cmd.codexSkill !== undefined
          ? clearSlashSegment(value, parsed.start, parsed.end)
          : applyCompletion(value, parsed.start, parsed.end, cmd.name)
      // 先同步光标状态：下一次 render 用新文本 + 新光标判定片段，菜单因此当即关闭
      // （`/name ` 的光标在尾空格之后，已不在片段内）。
      setCaret(clampCaret(next.caret, next.value.length))
      setDismissedKey(null)
      setActive({ query: '', index: 0 })
      onChangeText(next.value)
      // DOM 光标要等 React 把新 value 写进 textarea 之后才能落位。
      const el = textareaRef.current
      if (el === null) return
      setTimeout(() => {
        el.focus()
        el.setSelectionRange(next.caret, next.caret)
      }, 0)
    },
    [parsed, value, onChangeText, busy, selectionCandidate, scopeKey],
  )

  const syncCaret = useCallback((event: SyntheticEvent<HTMLTextAreaElement>) => {
    const el = event.currentTarget
    textareaRef.current = el
    setCaret(clampCaret(el.selectionStart ?? el.value.length, el.value.length))
  }, [])

  const handleValueChange = useCallback(
    (text: string) => {
      // 受控输入没有光标事件时（粘贴 / 拖入），用「原先在末尾」的启发式跟一下：
      // 光标本来在末尾就一定在末尾；否则夹进新长度。
      setCaret((prev) => (prev >= value.length ? text.length : clampCaret(prev, text.length)))
      onChangeText(text)
    },
    [value, onChangeText],
  )

  const handleKeyDownCapture = useCallback(
    (event: KeyboardEvent<HTMLTextAreaElement>) => {
      textareaRef.current = event.currentTarget
      if (!open) return
      const key = event.key
      if (key === 'ArrowDown' || key === 'ArrowUp') {
        if (commands.length === 0) return
        event.preventDefault()
        event.stopPropagation()
        const delta = key === 'ArrowDown' ? 1 : -1
        setActiveIndex((activeIndex + delta + commands.length) % commands.length)
        return
      }
      if (key === 'Tab' || (key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing)) {
        // 菜单开着时 Tab / Enter 永远不落到 kit 的 handleKeyDown：否则 Enter 会把
        // 半截的 `/rev` 当成消息发出去。置灰项上只拦不发（没有可补全的东西）。
        event.preventDefault()
        event.stopPropagation()
        const cmd = commands[activeIndex]
        if (cmd !== undefined && cmd.disabledReason === undefined) pick(cmd)
        return
      }
      if (key === 'Escape') {
        // 只关菜单：不 preventDefault、不 stopPropagation（见文件头注释）。
        setDismissedKey(segmentKey)
      }
    },
    [open, commands, activeIndex, setActiveIndex, pick, segmentKey],
  )

  const textareaProps = useMemo<TextareaHTMLAttributes<HTMLTextAreaElement>>(
    () => ({
      onKeyDownCapture: handleKeyDownCapture,
      onKeyUp: syncCaret,
      onClick: syncCaret,
      onSelect: syncCaret,
      onMouseDown: syncCaret,
    }),
    [handleKeyDownCapture, syncCaret],
  )

  const hasCatalog = usableCatalog !== null && usableCatalog.fetchedAt !== ''
  const menu = useMemo<ComposerCommandMenuProps>(
    () => ({
      open,
      commands,
      activeIndex,
      onActiveIndexChange: setActiveIndex,
      onPick: pick,
      onRefresh: refresh,
      loading: targetPending || (usableCatalog?.loading ?? false),
      hasCatalog,
      fetchedAt: hasCatalog ? (usableCatalog?.fetchedAt ?? null) : null,
      provider,
      selectedSkillName,
    }),
    [
      open,
      commands,
      activeIndex,
      setActiveIndex,
      pick,
      refresh,
      targetPending,
      usableCatalog,
      hasCatalog,
      provider,
      selectionCandidate,
      selectedSkillName,
    ],
  )

  const clearSelectedSkill = useCallback(() => setSelection(null), [])

  return {
    textareaProps,
    menu,
    onChangeText: handleValueChange,
    selectedSkill,
    selectedSkillBlockedReason,
    clearSelectedSkill,
  }
}
