// 斜杠命令补全菜单（12-13-composer-slash-commands）。
//
// 纯展示 + 回调：不碰 store、不碰 api、不自己监听键盘。打开 / 高亮 / 补全
// 全部由 `useSlashCommandMenu` 决定，这样这份 UI 可以脱离数据层单测
// （spec/frontend/component-guidelines.md §Where components live）。
//
// 位置：渲染在 composer 容器的 `relative` 里，`absolute bottom-full` 向上弹
// （与 components/FloatingMenu.tsx 同方向）。不用 Radix、不用 portal：菜单
// 贴着输入框，没有滚动容器跟随问题；Escape 由输入框的 capture 回调处理
// （见 useSlashCommandMenu），所以这里**不**挂任何 document 监听——那会违反
// component-guidelines §FloatingMenu 的「Escape 在 document bubble 阶段」规则。

import { useId } from 'react'
import type { JSX } from 'react'
import { cn } from '@non/ui'
import { formatRelativeTime } from '../tasks/relative-time'
import { commandSourceLabel } from './slash-commands'
import type { SlashCommand, SlashCommandProvider } from './slash-commands'

/** 「上次读取」超过这个时长才显示相对时间（< 1 分钟没什么信息量）。 */
const STALE_HINT_MS = 60_000

export interface ComposerCommandMenuProps {
  open: boolean
  /** 已按查询词过滤并排好序的命令项。 */
  commands: SlashCommand[]
  /** 高亮行（键盘 ↑↓ 移动，到头环绕）。 */
  activeIndex: number
  onActiveIndexChange: (index: number) => void
  onPick: (cmd: SlashCommand) => void
  /** 底部「刷新命令」：绕过 5 分钟节流重新探测。 */
  onRefresh: () => void
  /** 探测在途。 */
  loading: boolean
  /** 是否读到过一份目录（false = 只有内置命令，显示「未能读取 pi 命令」）。 */
  hasCatalog: boolean
  /** 上次读取时间（RFC3339）；null = 从未读到。 */
  fetchedAt: string | null
  /** Current effective engine; affects labels and Codex row presentation. */
  provider?: SlashCommandProvider
  /** Explicitly selected Codex skill (not merely keyboard-highlighted). */
  selectedSkillName?: string | null
}

/** 一行命令的来源标签 + 描述，与 `/name` 单行排布。 */
function CommandRow({
  cmd,
  index,
  active,
  id,
  selectedSkillName,
  onActiveIndexChange,
  onPick,
}: {
  cmd: SlashCommand
  index: number
  active: boolean
  id: string
  selectedSkillName: string | null
  onActiveIndexChange: (index: number) => void
  onPick: (cmd: SlashCommand) => void
}): JSX.Element {
  const disabled = cmd.disabledReason !== undefined
  const selected = cmd.codexSkill?.name === selectedSkillName
  return (
    <button
      type="button"
      role="option"
      id={id}
      aria-selected={active}
      aria-disabled={disabled || undefined}
      aria-label={selected && !disabled ? `${cmd.name}，已选，点击取消` : undefined}
      data-selected={selected ? 'true' : undefined}
      title={selected ? '点击取消选择' : undefined}
      // 不让点击把焦点从 textarea 上抢走：补全后光标还要落回输入框。
      onMouseDown={(event) => event.preventDefault()}
      onMouseEnter={() => onActiveIndexChange(index)}
      onClick={() => {
        // 置灰项（运行中的扩展命令）点击无效，但仍在列表里让用户知道它存在。
        if (!disabled) onPick(cmd)
      }}
      className={cn(
        'flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left transition-colors',
        disabled ? 'cursor-default opacity-60' : 'cursor-pointer',
        active && !disabled
          ? 'bg-accent-soft text-fg'
          : selected
            ? 'bg-accent-soft/60 text-fg'
            : 'text-fg hover:bg-surface-hover',
      )}
      data-testid={`command-item-${cmd.name}`}
    >
      <span className="min-w-0 flex-1">
        <span className="flex items-baseline gap-2">
          <span className={cn('truncate font-mono text-xs', disabled ? 'text-fg-subtle' : 'text-fg')}>
            {cmd.provider === 'codex' ? cmd.name : `/${cmd.name}`}
          </span>
          <span className="shrink-0 text-[10px] text-fg-subtle">{commandSourceLabel(cmd)}</span>
          {selected ? (
            <span
              className="shrink-0 rounded bg-accent/15 px-1 text-[10px] text-accent"
              data-testid={`command-selected-${cmd.name}`}
            >
              已选
            </span>
          ) : null}
          {disabled ? (
            <span className="shrink-0 text-[10px] text-fg-subtle" data-testid={`command-disabled-${cmd.name}`}>
              {cmd.disabledReason}
            </span>
          ) : null}
        </span>
        {cmd.description !== '' ? <span className="mt-0.5 block truncate text-[11px] text-fg-muted">{cmd.description}</span> : null}
      </span>
    </button>
  )
}

export function ComposerCommandMenu({
  open,
  commands,
  activeIndex,
  onActiveIndexChange,
  onPick,
  onRefresh,
  loading,
  hasCatalog,
  fetchedAt,
  provider = 'pi',
  selectedSkillName = null,
}: ComposerCommandMenuProps): JSX.Element | null {
  const baseId = useId()
  if (!open) return null

  const optionId = (index: number): string => `${baseId}-opt-${index}`
  const active = commands[activeIndex]
  // 三态之一：还在读、且一条都还没有 → 只有一行提示（不显示空列表骨架）。
  const reading = loading && !hasCatalog
  const ageMs = fetchedAt !== null ? Date.now() - Date.parse(fetchedAt) : Number.NaN
  const showStale = fetchedAt !== null && Number.isFinite(ageMs) && ageMs > STALE_HINT_MS

  return (
    <div
      role="listbox"
      aria-label="命令"
      id={`${baseId}-list`}
      aria-activedescendant={active !== undefined ? optionId(activeIndex) : undefined}
      className="absolute inset-x-0 bottom-full z-50 mb-2 max-h-64 overflow-y-auto rounded-md border border-border bg-surface p-1 text-xs shadow-lg"
      data-testid="command-menu"
    >
      {reading ? (
        <div className="px-2 py-1.5 text-fg-muted" data-testid="command-menu-loading">
          {provider === 'codex' ? '正在读取 Codex 技能…' : '正在读取命令…'}
        </div>
      ) : (
        <>
          <div className="px-2 py-1 text-[11px] text-fg-subtle">
            {provider === 'codex' ? 'Codex 技能与命令' : '命令'}
            {showStale ? ` · 上次读取 ${formatRelativeTime(fetchedAt)}` : ''}
          </div>
          {commands.length === 0 ? (
            <div className="px-2 py-1.5 text-fg-subtle" data-testid="command-menu-empty">
              没有匹配的命令
            </div>
          ) : (
            commands.map((cmd, index) => (
              <CommandRow
                key={cmd.name}
                cmd={cmd}
                index={index}
                active={index === activeIndex}
                id={optionId(index)}
                selectedSkillName={selectedSkillName}
                onActiveIndexChange={onActiveIndexChange}
                onPick={onPick}
              />
            ))
          )}
        </>
      )}
      <div className="mt-1 flex items-center gap-2 border-t border-border px-2 pt-1.5 pb-1">
        {!hasCatalog && !reading ? (
          <span className="min-w-0 flex-1 truncate text-fg-subtle" data-testid="command-menu-unavailable">
            {provider === 'codex' ? '未能读取 Codex 技能' : '未能读取 pi 命令'}
          </span>
        ) : (
          <span className="min-w-0 flex-1" />
        )}
        <button
          type="button"
          data-testid="command-menu-refresh"
          onMouseDown={(event) => event.preventDefault()}
          onClick={onRefresh}
          disabled={loading}
          className="shrink-0 cursor-pointer rounded px-1.5 py-0.5 text-[11px] text-fg-muted transition-colors hover:bg-surface-hover hover:text-fg disabled:cursor-default disabled:opacity-50"
        >
          刷新命令
        </button>
      </div>
    </div>
  )
}
