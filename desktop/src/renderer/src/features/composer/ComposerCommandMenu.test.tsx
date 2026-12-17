// ComposerCommandMenu 的组件契约测试（12-13-composer-slash-commands）：
// 三态渲染（读取中 / 读不到 / 有目录）、aria-activedescendant 跟随高亮、
// 点击补全、置灰项不补全、刷新回调。
//
// 这个组件是纯展示 + 回调（不碰 store / api），所以这里不需要任何 mock。

import { describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach } from 'vitest'
import { ComposerCommandMenu } from './ComposerCommandMenu'
import type { ComposerCommandMenuProps } from './ComposerCommandMenu'
import type { SlashCommand } from './slash-commands'

const commands: SlashCommand[] = [
  { name: 'note', description: '只记录，不触发 run', kind: 'builtin', scopes: ['issue'], sourceLabel: '内置' },
  { name: 'review', description: '审查代码', kind: 'prompt', sourceLabel: '用户' },
  { name: 'zzz', description: '扩展命令', kind: 'extension', sourceLabel: '扩展', disabledReason: '运行中不可用' },
]

function renderMenu(overrides: Partial<ComposerCommandMenuProps> = {}): ReturnType<typeof render> {
  const props: ComposerCommandMenuProps = {
    open: true,
    commands,
    activeIndex: 0,
    onActiveIndexChange: vi.fn(),
    onPick: vi.fn(),
    onRefresh: vi.fn(),
    loading: false,
    hasCatalog: true,
    fetchedAt: null,
    ...overrides,
  }
  return render(<ComposerCommandMenu {...props} />)
}

afterEach(cleanup)

describe('ComposerCommandMenu', () => {
  it('renders nothing while closed', () => {
    renderMenu({ open: false })
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('shows the reading state while a first probe is in flight', () => {
    renderMenu({ loading: true, hasCatalog: false, commands: [] })
    expect(screen.getByRole('listbox', { name: '命令' })).toBeInTheDocument()
    expect(screen.getByTestId('command-menu-loading')).toBeInTheDocument()
    // 还没有目录：不摆空列表骨架。
    expect(screen.queryByTestId('command-menu-unavailable')).toBeNull()
  })

  it('lists the builtins plus a “could not read” row when there is no catalog', () => {
    renderMenu({ hasCatalog: false })
    expect(screen.getByTestId('command-menu-unavailable').textContent).toContain('未能读取 pi 命令')
    // 内置命令照常可选。
    expect(screen.getByTestId('command-item-note')).toBeInTheDocument()
    expect(screen.getByTestId('command-menu-refresh')).toBeInTheDocument()
  })

  it('renders the source label, the description and a disabled row', () => {
    renderMenu()
    expect(screen.getByTestId('command-item-review').textContent).toContain('/review')
    expect(screen.getByTestId('command-item-review').textContent).toContain('用户')
    expect(screen.getByTestId('command-item-review').textContent).toContain('审查代码')
    const disabled = screen.getByTestId('command-item-zzz')
    expect(disabled).toHaveAttribute('aria-disabled', 'true')
    expect(disabled.textContent).toContain('运行中不可用')
  })

  it('tracks the highlight through aria-activedescendant and aria-selected', () => {
    const { rerender } = renderMenu({ activeIndex: 1 })
    const listbox = screen.getByRole('listbox', { name: '命令' })
    const active = screen.getByTestId('command-item-review')
    expect(listbox).toHaveAttribute('aria-activedescendant', active.id)
    expect(active).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('command-item-note')).toHaveAttribute('aria-selected', 'false')

    rerender(
      <ComposerCommandMenu
        open
        commands={commands}
        activeIndex={0}
        onActiveIndexChange={vi.fn()}
        onPick={vi.fn()}
        onRefresh={vi.fn()}
        loading={false}
        hasCatalog
        fetchedAt={null}
      />,
    )
    expect(screen.getByRole('listbox', { name: '命令' })).toHaveAttribute(
      'aria-activedescendant',
      screen.getByTestId('command-item-note').id,
    )
  })

  it('picks on click but not on a disabled row', () => {
    const onPick = vi.fn()
    renderMenu({ onPick })
    fireEvent.click(screen.getByTestId('command-item-review'))
    expect(onPick).toHaveBeenCalledWith(commands[1])
    fireEvent.click(screen.getByTestId('command-item-zzz'))
    expect(onPick).toHaveBeenCalledTimes(1)
  })

  it('calls onRefresh from the footer button', () => {
    const onRefresh = vi.fn()
    renderMenu({ onRefresh })
    fireEvent.click(screen.getByTestId('command-menu-refresh'))
    expect(onRefresh).toHaveBeenCalledTimes(1)
  })

  it('shows the relative “last read” stamp only after a minute', () => {
    const twoMinutesAgo = new Date(Date.now() - 2 * 60_000).toISOString()
    renderMenu({ fetchedAt: twoMinutesAgo })
    expect(screen.getByRole('listbox', { name: '命令' }).textContent).toContain('上次读取 2 分钟前')
    cleanup()
    const justNow = new Date(Date.now() - 5_000).toISOString()
    renderMenu({ fetchedAt: justNow })
    expect(screen.getByRole('listbox', { name: '命令' }).textContent).not.toContain('上次读取')
  })

  it('shows Codex skills by raw name with an explicit selected state', () => {
    const onPick = vi.fn()
    const codexCommands: SlashCommand[] = [
      {
        name: 'review',
        description: '审查代码',
        kind: 'skill',
        provider: 'codex',
        codexSkill: {
          name: 'review',
          path: '/home/u/.codex/skills/review/SKILL.md',
          runtime_id: 'rt1',
        },
        sourceLabel: 'Codex',
      },
    ]
    renderMenu({
      commands: codexCommands,
      provider: 'codex',
      selectedSkillName: 'review',
      onPick,
    })
    const row = screen.getByTestId('command-item-review')
    expect(row.textContent).toContain('review')
    expect(row.textContent).not.toContain('/review')
    expect(row).toHaveAttribute('data-selected', 'true')
    expect(screen.getByTestId('command-selected-review').textContent).toBe('已选')
    expect(screen.getByRole('listbox', { name: '命令' }).textContent).toContain('Codex 技能与命令')
    fireEvent.click(row)
    expect(onPick).toHaveBeenCalledWith(codexCommands[0])
  })
})
