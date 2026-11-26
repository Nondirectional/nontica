// Prompt summary: first line, whitespace-collapsed, truncated with ellipsis.
export function summarizePrompt(prompt: string, max = 80): string {
  const firstLine = prompt.split('\n', 1)[0]?.trim() ?? ''
  const collapsed = firstLine.replace(/\s+/g, ' ')
  if (collapsed.length <= max) return collapsed
  return collapsed.slice(0, max) + '…'
}

/** Agent display name from the agents map; falls back to id prefix. */
export function agentDisplayName(task: { agent_id: string }, agentsById: Map<string, { name: string }>): string {
  const agent = agentsById.get(task.agent_id)
  if (agent) return agent.name
  return task.agent_id ? task.agent_id.slice(0, 8) : '—'
}
