// 斜杠命令纯函数测试（12-13-composer-slash-commands，prd R6.2）：行首判定
// （首行 / 第二行 / 行中 `/` 两种 / 光标在片段外）、中文、`caret` 边界、过滤的
// 三种写法、去重、排序、busy 置灰、scope 过滤、补全后的文本与光标位置。

import { describe, expect, it } from 'vitest'
import {
  BUILTIN_COMMANDS,
  applyCompletion,
  clearSlashSegment,
  commandSourceLabel,
  codexSkillFromCommand,
  filterCommands,
  parseSlashCommand,
  toSlashCommands,
} from './slash-commands'
import type { SlashCommand } from './slash-commands'
import type { CommandInfo } from '../../../../shared/protocol'

function info(partial: Partial<CommandInfo> & { name: string }): CommandInfo {
  return {
    description: '',
    source: 'prompt',
    path: `/home/u/.pi/agent/prompts/${partial.name}.md`,
    scope: 'user',
    origin: 'top-level',
    ...partial,
  }
}

describe('parseSlashCommand', () => {
  it('matches a first-line leading slash and reports the segment bounds', () => {
    // 光标在 `/rev` 末尾。
    expect(parseSlashCommand('/rev', 4)).toEqual({ query: 'rev', start: 0, end: 4 })
    // 光标紧跟 `/`（query 为空）：刚打出来的那一刻，列表应该全给。
    expect(parseSlashCommand('/', 1)).toEqual({ query: '', start: 0, end: 1 })
    // 光标在片段中间：query 只取光标之前的文本。
    expect(parseSlashCommand('/review', 3)).toEqual({ query: 're', start: 0, end: 7 })
  })

  it('allows leading indentation on the line', () => {
    expect(parseSlashCommand('  /rev', 6)).toEqual({ query: 'rev', start: 2, end: 6 })
  })

  it('matches a second-line leading slash and points start at that line’s slash', () => {
    expect(parseSlashCommand('第一行\n/rev', 8)).toEqual({ query: 'rev', start: 4, end: 8 })
    // 第二行的缩进也算行首。
    expect(parseSlashCommand('第一行\n  /rev', 10)).toEqual({ query: 'rev', start: 6, end: 10 })
  })

  it('does not match a slash in the middle of a line', () => {
    // prd AC4：路径里的 `/` 不是命令。
    expect(parseSlashCommand('路径 /Users/x', 11)).toBeNull()
    expect(parseSlashCommand('foo /bar', 8)).toBeNull()
    // 行首有非空白前缀文字时也不算。
    expect(parseSlashCommand('x /rev', 6)).toBeNull()
  })

  it('does not match when the caret is outside the segment', () => {
    // 光标在片段之后（用户在 `/note ` 后面继续打字）。
    expect(parseSlashCommand('/note ', 6)).toBeNull()
    expect(parseSlashCommand('/review 参数', 10)).toBeNull()
    // 光标在 `/` 之前。
    expect(parseSlashCommand('/rev', 0)).toBeNull()
  })

  it('handles a Chinese segment right after the slash', () => {
    expect(parseSlashCommand('/记录', 3)).toEqual({ query: '记录', start: 0, end: 3 })
  })

  it('returns null for an unanchored slash with no line start at all', () => {
    expect(parseSlashCommand('', 0)).toBeNull()
    expect(parseSlashCommand('abc', 3)).toBeNull()
  })
})

describe('toSlashCommands', () => {
  const catalog: CommandInfo[] = [
    info({ name: 'review', source: 'prompt', scope: 'user', description: '审查代码' }),
    info({ name: 'ship', source: 'prompt', scope: 'project' }),
    info({ name: 'skill:review', source: 'skill' }),
    info({ name: 'zzz', source: 'extension' }),
  ]

  it('shows /note on the issue page only', () => {
    expect(BUILTIN_COMMANDS.map((c) => c.name)).toEqual(['note'])
    expect(toSlashCommands([], false, 'issue').map((c) => c.name)).toContain('note')
    expect(toSlashCommands([], false, 'conversation').map((c) => c.name)).not.toContain('note')
  })

  it('sorts builtin → prompt → skill → extension, name inside a group', () => {
    const names = toSlashCommands(catalog, false, 'conversation').map((c) => c.name)
    expect(names).toEqual(['review', 'ship', 'skill:review', 'zzz'])
  })

  it('dedupes against a same-named pi template, builtin wins', () => {
    const clash = [info({ name: 'note', source: 'prompt', description: 'pi 的同名模板' })]
    const commands = toSlashCommands(clash, false, 'issue')
    expect(commands.filter((c) => c.name === 'note')).toEqual([BUILTIN_COMMANDS[0]])
  })

  it('greys out extension commands while a run is busy', () => {
    const idle = toSlashCommands(catalog, false, 'issue')
    expect(idle.find((c) => c.name === 'zzz')?.disabledReason).toBeUndefined()
    const busy = toSlashCommands(catalog, true, 'issue')
    expect(busy.find((c) => c.name === 'zzz')?.disabledReason).toBe('运行中不可用')
    // prompt / skill 在 busy 时仍然可用。
    expect(busy.find((c) => c.name === 'review')?.disabledReason).toBeUndefined()
  })

  it('labels prompt commands by scope and keeps an unknown scope verbatim', () => {
    const commands = toSlashCommands(
      [info({ name: 'a', scope: 'project' }), info({ name: 'b', scope: 'user' }), info({ name: 'c', scope: 'workspace' })],
      false,
      'issue',
    )
    expect(commandSourceLabel(commands.find((c) => c.name === 'a') as SlashCommand)).toBe('项目')
    expect(commandSourceLabel(commands.find((c) => c.name === 'b') as SlashCommand)).toBe('用户')
    expect(commandSourceLabel(commands.find((c) => c.name === 'c') as SlashCommand)).toBe('workspace')
    expect(commandSourceLabel(commands.find((c) => c.name === 'note') as SlashCommand)).toBe('内置')
  })
})

describe('filterCommands', () => {
  const commands: SlashCommand[] = [
    { name: 'note', description: '', kind: 'builtin', scopes: ['issue'], sourceLabel: '内置' },
    { name: 'review', description: '', kind: 'prompt' },
    { name: 'skill:review', description: '', kind: 'skill' },
    { name: 'ship', description: '', kind: 'prompt' },
  ]

  it('returns everything for an empty query', () => {
    expect(filterCommands(commands, '')).toEqual(commands)
    expect(filterCommands(commands, '   ')).toEqual(commands)
  })

  it('prefix-matches case-insensitively', () => {
    // `skill:review` 去前缀后也是 `review`，所以同样命中。
    expect(filterCommands(commands, 'RE').map((c) => c.name)).toEqual(['review', 'skill:review'])
    expect(filterCommands(commands, 'NOT').map((c) => c.name)).toEqual(['note'])
  })

  it('matches a namespaced name whole, by prefix and by bare suffix', () => {
    // 输入 `sk` / `skill:r` / `r` 都能命中 `skill:review`。
    expect(filterCommands(commands, 'sk').map((c) => c.name)).toEqual(['skill:review'])
    expect(filterCommands(commands, 'skill:r').map((c) => c.name)).toEqual(['skill:review'])
    expect(filterCommands(commands, 'r').map((c) => c.name)).toEqual(['review', 'skill:review'])
  })
})

describe('applyCompletion', () => {
  it('replaces the segment with /name + a trailing space and moves the caret after it', () => {
    expect(applyCompletion('/rev', 0, 4, 'review')).toEqual({ value: '/review ', caret: 8 })
    // 第二行行首：只替换该行的片段，前面的文本原样保留。
    expect(applyCompletion('第一行\n/rev', 4, 8, 'review')).toEqual({ value: '第一行\n/review ', caret: 12 })
    // 片段后面还有文字时保留它们。
    expect(applyCompletion('/re 后面', 0, 3, 'review')).toEqual({ value: '/review  后面', caret: 8 })
  })
})

describe('Codex native skills', () => {
  const codexCatalog: CommandInfo[] = [
    info({
      name: 'review',
      description: '审查代码',
      source: 'skill',
      path: '/home/u/.codex/skills/review/SKILL.md',
      origin: 'codex',
    }),
    info({
      name: '$ship',
      source: 'skill',
      path: '/home/u/.codex/skills/ship/SKILL.md',
      origin: 'codex',
    }),
    info({
      name: 'template',
      source: 'prompt',
      path: '/home/u/.codex/prompts/template.md',
      origin: 'top-level',
    }),
  ]

  it('keeps raw Codex skill names and never turns them into Pi completion text', () => {
    const commands = toSlashCommands(codexCatalog, false, 'conversation', {
      provider: 'codex',
      runtimeId: 'rt1',
    })
    expect(commands.map((command) => command.name)).toEqual(['review'])
    expect(commands[0]).toMatchObject({
      name: 'review',
      kind: 'skill',
      provider: 'codex',
      sourceLabel: 'Codex',
      codexSkill: {
        name: 'review',
        path: '/home/u/.codex/skills/review/SKILL.md',
        runtime_id: 'rt1',
      },
    })
    expect(commandSourceLabel(commands[0])).toBe('Codex')
  })

  it('disables Codex skills while busy and rejects malformed catalog rows', () => {
    const commands = toSlashCommands(
      [
        ...codexCatalog,
        info({
          name: 'relative',
          source: 'skill',
          path: 'skills/relative/SKILL.md',
          origin: 'codex',
        }),
      ],
      true,
      'issue',
      { provider: 'codex', runtimeId: 'rt1' },
    )
    expect(commands.map((command) => command.name)).toEqual(['note', 'review'])
    expect(commands.find((command) => command.name === 'review')?.disabledReason).toBe(
      '运行中不可用，请等本轮结束',
    )
    expect(codexSkillFromCommand(codexCatalog[1], 'rt1')).toBeNull()
    expect(codexSkillFromCommand(codexCatalog[0], '')).toBeNull()
  })

  it('removes the picker segment without inserting /name into the prompt', () => {
    expect(clearSlashSegment('/rev 检查这段代码', 0, 4)).toEqual({
      value: '检查这段代码',
      caret: 0,
    })
    expect(clearSlashSegment('第一行\n/rev', 4, 8)).toEqual({
      value: '第一行\n',
      caret: 4,
    })
  })
})
