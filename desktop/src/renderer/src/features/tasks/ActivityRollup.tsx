// Activity rollup (the「执行过程」list) for a LIVE round: ONE activity block's
// agent process — thinking, tool calls, status rows — collapsed to the newest
// ACTIVITY_WINDOW rows with a count header and 展开全部 / 收起
// (11-30-activity-rollup-result-split, R2; window 15 → 5 since
// 12-12-activity-window-5). Since 12-13-activity-auto-collapse this window is
// only what a LIVE (in-flight) round shows: once the round ends, MessageStream
// folds the whole round-level process away and expands it through
// `ActivityRows` — every row at once, no header, no window (D2). Each row is a per-kind icon +
// one-line summary and expands (Disclosure) to its full content: thinking →
// pre-wrap full text, tool → INPUT/OUTPUT detail (JsonView / output
// pre / 已截断 / 无结果 / 无调用 badges, migrated from the old ToolRow).
// Intermediate agent prose is no longer a row here — layoutRounds models it
// as a TextBlock in `RoundSegment.blocks`, rendered as Markdown beside this
// list. Collapsed thinking rows summarize with `thinkingSummary`: the LAST
// non-empty line, truncated to 60 chars, so a streaming think keeps showing
// where it currently is (12-09, R1); status rows keep the old
// whitespace-collapsed single-line rule via `summarizeForList`. Consecutive
// same-tool calls arrive pre-grouped by layoutRounds as ONE `tool_group` row
// (12-02-group-consecutive-tool-calls):「bash ×3  ls -la ·
// rg foo · cat bar.ts」, expanding to the member `ActivityRow`s (each keeps
// its own Disclosure + INPUT/OUTPUT). A group with a member still waiting for
// its result starts expanded (D5). Errors never enter this list (they render
// below the result, outside the window — AC4).

import { memo, useState } from 'react'
import { Badge, Button, Disclosure, IconBrain, IconInfo, IconPipeline, JsonView } from '@non/ui'
import type { Message } from '../../../../shared/protocol'
import { truncate } from './pair-tool-calls'
import type { Activity, ToolActivity } from './round-layout'

/** Collapsed state shows only the newest N activity rows (default window: 5). */
export const ACTIVITY_WINDOW = 5

interface ActivityRollupProps {
  activities: Activity[]
}

/** One-line summary for a collapsed STATUS row: whitespace-collapsed + 60 chars. */
export function summarizeForList(content: string): string {
  const oneLine = content.replace(/\s+/g, ' ').trim()
  return truncate(oneLine, 60)
}

/**
 * One-line summary for a collapsed THINKING row: the LAST non-empty line,
 * truncated to 60 chars. Streaming appends a new line per thought step, so
// the collapsed row keeps following the latest thought instead of freezing
// on the first line (12-09 R1 / D1). A single-line (no \n) long content
// degrades to its first 60 chars — same as the old rule. All-whitespace →
// ''.
 */
export function thinkingSummary(content: string): string {
  const lines = content.split('\n')
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i].trim()
    if (line !== '') return truncate(line, 60)
  }
  return ''
}

const ICONS = {
  thinking: IconBrain,
  tool: IconPipeline,
  tool_group: IconPipeline,
  status: IconInfo,
} as const

/**
 * The rows themselves — no「执行过程 · 共 N 条」header, no window. The
 * round-level fold (MessageStream) expands a FINISHED round with this, so a
 * user who expands the round sees every process row in one step instead of a
 * second「展开全部」layer (12-13-activity-auto-collapse, D2).
 */
export function ActivityRows({ activities }: { activities: Activity[] }) {
  return (
    <ol className="flex flex-col">
      {activities.map((activity) => (
        <ActivityRow key={activity.id} activity={activity} />
      ))}
    </ol>
  )
}

export function ActivityRollup({ activities }: ActivityRollupProps) {
  const [expanded, setExpanded] = useState(false)
  if (activities.length === 0) return null

  const windowed = expanded || activities.length <= ACTIVITY_WINDOW ? activities : activities.slice(-ACTIVITY_WINDOW)

  return (
    <div className="message-item py-1" data-activity-list>
      <div className="flex items-center justify-between py-0.5">
        <span className="flex items-center gap-1.5 text-[11px] font-medium text-fg-subtle">
          <IconPipeline size={14} className="shrink-0" />
          执行过程 · 共 {activities.length} 条
        </span>
        {activities.length > ACTIVITY_WINDOW ? (
          <Button variant="ghost" size="sm" onClick={() => setExpanded((v) => !v)}>
            {expanded ? '收起' : '展开全部'}
          </Button>
        ) : null}
      </div>
      <ActivityRows activities={windowed} />
    </div>
  )
}

interface ActivityRowProps {
  activity: Activity
}

const ActivityRow = memo(function ActivityRow({ activity }: ActivityRowProps) {
  const [open, setOpen] = useState(false)
  const Icon = ICONS[activity.kind]

  if (activity.kind === 'tool_group') {
    return <ToolGroupRow activity={activity} Icon={Icon} />
  }

  let summary: string
  switch (activity.kind) {
    case 'tool':
      summary = activity.summary
      break
    case 'status':
      summary = summarizeForList(activity.content)
      break
    case 'thinking':
      summary = thinkingSummary(activity.content)
      break
    default: {
      const _exhaustive: never = activity
      return _exhaustive
    }
  }

  return (
    <li className="py-0.5" data-activity={activity.kind}>
      <Disclosure
        open={open}
        onOpenChange={setOpen}
        variant="plain"
        summary={
          <span className="flex min-w-0 items-center gap-2">
            <Icon size={14} className="shrink-0 text-fg-subtle" />
            <span className="min-w-0 truncate text-xs text-fg-muted">{summary}</span>
            {activity.kind === 'tool' ? <ToolBadges use={activity.use} result={activity.result} /> : null}
          </span>
        }
      >
        {activity.kind === 'thinking' ? (
          <div className="whitespace-pre-wrap text-xs leading-relaxed text-fg-muted">{activity.content}</div>
        ) : activity.kind === 'status' ? (
          <div className="whitespace-pre-wrap text-xs leading-relaxed text-fg-muted">{activity.content}</div>
        ) : (
          <ToolDetail use={activity.use} result={activity.result} />
        )}
      </Disclosure>
    </li>
  )
})

interface ToolGroupRowProps {
  activity: Extract<Activity, { kind: 'tool_group' }>
  Icon: typeof IconPipeline
}

/**
 * One collapsed run of consecutive same-tool calls. Uncontrolled Disclosure
 * with `defaultOpen` =「a member has no result yet」(D5). The `<li>` is keyed
 * by ActivityRollup on `activity.id` (the first member's id), so across
 * messages changes — layoutRounds rebuilds every activity object — React
 * keeps this DOM node and the user's manual open/closed choice survives the
 * stream; the fresh defaultOpen only applies on a real (re)mount.
 */
const ToolGroupRow = memo(function ToolGroupRow({ activity, Icon }: ToolGroupRowProps) {
  const { tool, tools } = activity
  const name = tool !== null && tool !== '' ? tool : '工具调用'
  // Each member summary is already "tool arg" (toolCallSummary): strip the
  // leading tool name so the line reads「bash ×3  ls -la · rg foo」, not
  //「bash ×3  bash ls · bash rg」. Members without an argument contribute
  // nothing — an all-argless run shows just the name and the ×N badge.
  const parts = tools.map((t) => stripToolName(t.summary, t.tool)).filter((p) => p !== '')
  const summary = truncate(parts.join(' · '), 60)
  const pending = tools.some((t) => t.result === null)

  return (
    <li className="py-0.5" data-activity="tool_group">
      <Disclosure
        defaultOpen={pending}
        variant="plain"
        summary={
          <span className="flex min-w-0 items-center gap-2">
            <Icon size={14} className="shrink-0 text-fg-subtle" />
            <span className="shrink-0 text-xs text-fg-muted">{name}</span>
            <Badge variant="neutral">×{tools.length}</Badge>
            {summary !== '' ? <span className="min-w-0 truncate text-xs text-fg-muted">{summary}</span> : null}
            <GroupBadges tools={tools} />
          </span>
        }
      >
        <ol className="flex flex-col">
          {tools.map((t) => (
            <ActivityRow key={t.id} activity={t} />
          ))}
        </ol>
      </Disclosure>
    </li>
  )
})

/** `bash ls -la` + `bash` → `ls -la`; a summary without the prefix is returned as is. */
function stripToolName(summary: string, tool: string | null): string {
  if (tool === null || tool === '') return summary
  if (summary === tool) return ''
  return summary.startsWith(`${tool} `) ? summary.slice(tool.length + 1) : summary
}

/** Group-level roll-up of the member badges: any truncated output → 已截断, any missing result → 无结果. */
function GroupBadges({ tools }: { tools: ToolActivity[] }) {
  const truncated = tools.some((t) => t.result?.output_truncated === true)
  const pending = tools.some((t) => t.result === null)
  return (
    <span className="flex shrink-0 items-center gap-1">
      {truncated ? <Badge variant="warning">已截断</Badge> : null}
      {pending ? <Badge variant="neutral">无结果</Badge> : null}
    </span>
  )
}

function ToolBadges({ use, result }: { use: Message | null; result: Message | null }) {
  return (
    <span className="flex shrink-0 items-center gap-1">
      {result?.output_truncated === true ? <Badge variant="warning">已截断</Badge> : null}
      {result === null ? <Badge variant="neutral">无结果</Badge> : null}
      {use === null ? <Badge variant="neutral">无调用</Badge> : null}
    </span>
  )
}

function ToolDetail({ use, result }: { use: Message | null; result: Message | null }) {
  return (
    <div className="space-y-2">
      {use !== null ? (
        <div>
          <div className="mb-1 text-[10px] font-medium text-fg-subtle">INPUT</div>
          {use.input !== undefined && use.input !== null ? <JsonView value={use.input} maxHeight="16rem" /> : <span className="text-xs text-fg-subtle">—</span>}
        </div>
      ) : null}
      {result !== null ? (
        <div>
          <div className="mb-1 text-[10px] font-medium text-fg-subtle">OUTPUT</div>
          <ToolOutput message={result} />
        </div>
      ) : (
        <span className="text-xs text-fg-subtle">结果未返回</span>
      )}
    </div>
  )
}

function ToolOutput({ message }: { message: Message | null }) {
  if (message === null) return null
  const truncated = message.output_truncated === true
  if (typeof message.output === 'string' && message.output !== '') {
    return (
      <div className="space-y-1">
        {truncated ? <Badge variant="warning">已截断</Badge> : null}
        <pre className="max-h-64 overflow-auto rounded-md bg-surface-hover p-2 font-mono text-xs leading-relaxed whitespace-pre-wrap break-words text-fg-muted">
          {message.output}
        </pre>
      </div>
    )
  }
  if (message.input !== undefined && message.input !== null) {
    return (
      <div className="space-y-1">
        {truncated ? <Badge variant="warning">已截断</Badge> : null}
        <JsonView value={message.input} maxHeight="16rem" />
      </div>
    )
  }
  return truncated ? <Badge variant="warning">已截断</Badge> : null
}
