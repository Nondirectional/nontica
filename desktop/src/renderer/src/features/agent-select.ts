/** Sentinel for the "不指定" agent option: the `@non/ui` Select never calls
 *  back with '' on the Radix path, so an empty value cannot be (re-)selected
 *  once an agent is picked. Every agent Select maps '' ⇄ NO_AGENT at the
 *  boundary (NewIssueDialog, IssueDetail composer; the removed NewTaskDialog
 *  used it too until 12-03-remove-tasks-view). */
export const NO_AGENT = '__none__'

export const agentIdFromSelect = (value: string): string => (value === NO_AGENT ? '' : value)
export const agentIdToSelect = (agentId: string): string => (agentId === '' ? NO_AGENT : agentId)
