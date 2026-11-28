// Pure-function coverage for the capability editors' text ↔ wire mapping.
// The dialog tests cover the interaction; these pin the edge cases of the
// parsers (KV separators, blank drafts, duplicate names, http vs stdio).

import { describe, expect, it } from 'vitest'
import {
  draftFromServer,
  draftSummary,
  emptyMCPServerDraft,
  firstSkillError,
  isBlankDraft,
  parseKV,
  parseSkills,
  skillsText,
  toMCPServers,
} from './AgentCapabilities'

describe('skills text mapping', () => {
  it('parseSkills trims and drops blank lines, preserving order', () => {
    expect(parseSkills(' /a \n\n  /b/SKILL.md\n\n')).toEqual(['/a', '/b/SKILL.md'])
    expect(parseSkills('')).toEqual([])
  })

  it('skillsText round-trips through parseSkills', () => {
    const skills = ['/a', '/b/c']
    expect(parseSkills(skillsText(skills))).toEqual(skills)
  })

  it('firstSkillError rejects relative paths', () => {
    expect(firstSkillError(['/a', '/b'])).toBeNull()
    expect(firstSkillError(['/a', 'b/c'])).toBe('skill 路径必须是 runtime 上的绝对路径')
  })
})

describe('MCP draft mapping', () => {
  it('parseKV accepts KEY=VALUE and KEY: VALUE, rejects lines without a separator and empty keys', () => {
    expect(parseKV('A=1\nB: 2\n\n  C = 3 ', 'env')).toEqual([{ A: '1', B: '2', C: '3' }, null])
    expect(parseKV('justaword', 'headers')[1]).toBe('headers 每行需要 KEY=VALUE：justaword')
    expect(parseKV('=1', 'env')[1]).toBe('env 的 key 不能为空：=1')
    // A URL value with a colon must not be split on the colon when = comes first.
    expect(parseKV('endpoint=https://h:1/p', 'env')).toEqual([{ endpoint: 'https://h:1/p' }, null])
  })

  it('toMCPServers: stdio with args/env/cwd', () => {
    const d = { ...emptyMCPServerDraft(), name: 'fs', command: 'npx', args: '-y\nsrv\n\n/tmp', env: 'K=V', cwd: '/w' }
    expect(toMCPServers([d])).toEqual({
      servers: [{ name: 'fs', transport: 'stdio', command: 'npx', args: ['-y', 'srv', '/tmp'], env: { K: 'V' }, cwd: '/w' }],
      error: null,
    })
  })

  it('toMCPServers: http with headers', () => {
    const d = { ...emptyMCPServerDraft(), name: 'remote', transport: 'http' as const, url: 'https://e/mcp', headers: 'Authorization=Bearer t' }
    expect(toMCPServers([d])).toEqual({
      servers: [{ name: 'remote', transport: 'http', url: 'https://e/mcp', headers: { Authorization: 'Bearer t' } }],
      error: null,
    })
  })

  it('toMCPServers: validation errors carry the server name', () => {
    expect(toMCPServers([{ ...emptyMCPServerDraft(), name: 'bad name', command: 'x' }]).error).toBe(
      '服务器 bad name：名称只能包含字母、数字、_ 和 -',
    )
    expect(toMCPServers([{ ...emptyMCPServerDraft(), name: 'fs' }]).error).toBe('服务器 fs：stdio 服务器需要 command')
    expect(toMCPServers([{ ...emptyMCPServerDraft(), name: 'r', transport: 'http' }]).error).toBe('服务器 r：http 服务器需要 url')
    expect(toMCPServers([{ ...emptyMCPServerDraft(), name: 'r', transport: 'http', url: 'u', headers: 'oops' }]).error).toBe(
      '服务器 r：headers 每行需要 KEY=VALUE：oops',
    )
    const dup = { ...emptyMCPServerDraft(), name: 'fs', command: 'x' }
    expect(toMCPServers([dup, dup]).error).toBe('服务器名称重复：fs')
  })

  it('toMCPServers drops blank drafts so an accidentally added row does not block saving', () => {
    const real = { ...emptyMCPServerDraft(), name: 'fs', command: 'x' }
    expect(toMCPServers([emptyMCPServerDraft(), real, emptyMCPServerDraft()])).toEqual({
      servers: [{ name: 'fs', transport: 'stdio', command: 'x' }],
      error: null,
    })
    expect(isBlankDraft(emptyMCPServerDraft())).toBe(true)
    expect(isBlankDraft({ ...emptyMCPServerDraft(), env: ' ' })).toBe(true)
    expect(isBlankDraft({ ...emptyMCPServerDraft(), name: 'a' })).toBe(false)
  })

  it('draftFromServer maps both transports and round-trips', () => {
    const stdio = { name: 'fs', transport: 'stdio', command: 'npx', args: ['-y', 'srv'], env: { K: 'V' }, cwd: '/w' }
    expect(toMCPServers([draftFromServer(stdio)]).servers).toEqual([stdio])
    const http = { name: 'r', transport: 'streamable-http', url: 'https://e/mcp', headers: { A: 'b' } }
    const back = toMCPServers([draftFromServer(http)]).servers[0]
    expect(back).toEqual({ name: 'r', transport: 'http', url: 'https://e/mcp', headers: { A: 'b' } })
    // transport inferred from url when the wire value is missing
    expect(draftFromServer({ name: 'r', url: 'u' }).transport).toBe('http')
  })

  it('draftSummary names the row and shows command / url detail', () => {
    expect(draftSummary({ ...emptyMCPServerDraft(), name: '', command: '' })).toEqual({ name: '（未命名）', detail: '' })
    expect(draftSummary({ ...emptyMCPServerDraft(), name: 'fs', command: 'npx', args: '-y\nsrv' })).toEqual({
      name: 'fs',
      detail: 'npx -y srv',
    })
    expect(draftSummary({ ...emptyMCPServerDraft(), name: 'r', transport: 'http', url: 'https://e' })).toEqual({
      name: 'r',
      detail: 'https://e',
    })
  })
})
