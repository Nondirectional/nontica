import { describe, expect, it } from 'vitest'
import { summarizePrompt, agentDisplayName } from './prompt-summary'

describe('summarizePrompt', () => {
  it('takes the first line only', () => {
    expect(summarizePrompt('first\nsecond\nthird')).toBe('first')
  })

  it('collapses internal whitespace', () => {
    expect(summarizePrompt('a   b\tc')).toBe('a b c')
  })

  it('truncates long lines with an ellipsis', () => {
    const long = 'x'.repeat(200)
    expect(summarizePrompt(long)).toBe('x'.repeat(80) + '…')
  })

  it('returns empty string for empty prompt', () => {
    expect(summarizePrompt('')).toBe('')
  })
})

describe('agentDisplayName', () => {
  const agents = new Map([['agent-uuid-full', { name: 'Planner' }]])

  it('returns the agent name when found', () => {
    expect(agentDisplayName({ agent_id: 'agent-uuid-full' }, agents)).toBe('Planner')
  })

  it('falls back to the first 8 chars of the id', () => {
    expect(agentDisplayName({ agent_id: '0123456789abc' }, agents)).toBe('01234567')
  })

  it('renders — for empty id', () => {
    expect(agentDisplayName({ agent_id: '' }, agents)).toBe('—')
  })
})
