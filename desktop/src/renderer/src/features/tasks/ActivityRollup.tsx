// Activity rollup (the「执行过程」list): one round's agent process — thinking,
// tool calls, intermediate text, status rows — collapsed to the newest
// ACTIVITY_WINDOW rows with a count header and 展开全部 / 收起
// (11-30-activity-rollup-result-split, R2). Each row is a per-kind icon +
// one-line summary and expands (Disclosure) to its full content: thinking /
// text → pre-wrap full text, tool → INPUT/OUTPUT detail (JsonView / output
// pre / 已截断 / 无结果 / 无调用 badges, migrated from the old ToolRow).
// Errors never enter this list (they render below the result, outside the
// window — AC4).

import { memo, useState } from 'react'
import { Badge, Button, Disclosure, IconBrain, IconChat, IconInfo, IconPipeline, JsonView } from '@non/ui'
import type { Message } from '../../../../shared/protocol'
import { truncate } from './pair-tool-calls'
import type { Activity } from './round-layout'

/** Collapsed state shows only the newest N activity rows. */
export const ACTIVITY_WINDOW = 15

interface ActivityRollupProps {
  activities: Activity[]
}

/** One-line summary for a collapsed row: whitespace-collapsed + 60 chars. */
export function summarizeForList(content: string): string {
  const oneLine = content.replace(/\s+/g, ' ').trim()
  return truncate(oneLine, 60)
}

const ICONS = {
  thinking: IconBrain,
  tool: IconPipeline,
  text: IconChat,
  status: IconInfo,
} as const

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
      <ol className="flex flex-col">
        {windowed.map((activity) => (
          <ActivityRow key={activity.id} activity={activity} />
        ))}
      </ol>
    </div>
  )
}

interface ActivityRowProps {
  activity: Activity
}

const ActivityRow = memo(function ActivityRow({ activity }: ActivityRowProps) {
  const [open, setOpen] = useState(false)
  const Icon = ICONS[activity.kind]

  let summary: string
  switch (activity.kind) {
    case 'tool':
      summary = activity.summary
      break
    case 'status':
      summary = summarizeForList(activity.content)
      break
    default:
      summary = summarizeForList(activity.content)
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
        {activity.kind === 'thinking' || activity.kind === 'text' ? (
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
