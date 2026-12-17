// Skills 文本与 wire 列表映射的纯函数用例。交互与提交字段由
// AgentForm.test.tsx 覆盖；MCP / 扩展开关已按 PRD 从表单中移除。

import { describe, expect, it } from 'vitest'
import { firstSkillError, parseSkills, skillsText } from './AgentCapabilities'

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
