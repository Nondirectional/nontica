// Message stream: chat-like transcript. Messages are grouped into turns by
// groupTurns (a render-layer merge of the raw per-chunk rows): user bubbles,
// merged assistant turns (thinking disclosure on top, one markdown body),
// paired tool rows, status/error system lines. While the task is running the
// LAST assistant turn shows a blinking cursor. Auto-scroll with
// bottom-detection pause and a 500-row local window with 加载更多 preserved.

import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Badge, Button, Disclosure, IconAlertTriangle, JsonView } from '@non/ui'
import type { Message } from '../../../../shared/protocol'
import { useMessages } from '../../store/hooks'
import { toolCallSummary } from './pair-tool-calls'
import { groupTurns } from './transcript'
import type { Turn, TurnRange } from './transcript'
import { Markdown } from './Markdown'
import { formatAbsoluteTime } from './relative-time'

const WINDOW_STEP = 500

interface MessageStreamProps {
  taskId: string
  /** True while the task is running: the last assistant turn gets a cursor. */
  streaming?: boolean
}

interface TurnViewProps {
  turn: Turn
  streaming: boolean
}

/** Render one transcript turn; memoized so streaming deltas only re-render the growing turn.
 *  Exported for the conversation view, which stitches several turns' transcripts. */
export const TurnView = memo(
  function TurnView({ turn, streaming }: TurnViewProps) {
    switch (turn.kind) {
      case 'user':
        return <UserBubble turn={turn} />
      case 'assistant':
        return <AssistantTurnBody turn={turn} streaming={streaming} />
      case 'tool':
        return (
          <div data-turn="tool">
            <ToolRow use={turn.item.use} result={turn.item.result} />
          </div>
        )
      case 'system':
        return <SystemLine turn={turn} />
    }
  },
  areTurnsEqual,
)

function areTurnsEqual(prev: TurnViewProps, next: TurnViewProps): boolean {
  const a = prev.turn
  const b = next.turn
  if (a.kind !== b.kind) return false
  if (a.kind === 'tool' && b.kind === 'tool') {
    return a.item.use === b.item.use && a.item.result === b.item.result
  }
  if (a.kind === 'assistant' && b.kind === 'assistant') {
    return (
      a.content === b.content &&
      a.reasoning === b.reasoning &&
      prev.streaming === next.streaming
    )
  }
  if (a.kind === 'user' && b.kind === 'user') return a.content === b.content
  if (a.kind === 'system' && b.kind === 'system') return a.content === b.content
  return false
}

/** `seq 7` for a single message, `seq 7–12` for a merged turn (hover layer). */
function seqLabel(range: TurnRange): string {
  return range.firstSeq === range.lastSeq
    ? `seq ${range.firstSeq}`
    : `seq ${range.firstSeq}–${range.lastSeq}`
}

/** Hover stamp: `YYYY-MM-DD HH:mm · seq A–B`; time part omitted when unknown. */
function hoverStamp(range: TurnRange): string {
  const time = range.lastAt !== undefined ? `${formatAbsoluteTime(range.lastAt)} · ` : ''
  return `${time}${seqLabel(range)}`
}

function UserBubble({ turn }: { turn: Extract<Turn, { kind: 'user' }> }) {
  return (
    <div className="message-item group flex justify-end py-1.5" data-turn="user">
      <div className="flex max-w-[80%] flex-col items-end">
        <div
          data-testid="user-bubble"
          className="rounded-lg bg-accent-soft px-3 py-2 text-sm whitespace-pre-wrap break-words text-fg"
        >
          {turn.content}
        </div>
        <div className="mt-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
          {hoverStamp(turn.range)}
        </div>
      </div>
    </div>
  )
}

function AssistantTurnBody({ turn, streaming }: { turn: Extract<Turn, { kind: 'assistant' }>; streaming: boolean }) {
  return (
    <div className="message-item group py-1.5" data-turn="assistant">
      <div className="mb-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
        {hoverStamp(turn.range)}
      </div>
      {turn.reasoning !== '' ? (
        <Disclosure summary="思考过程" variant="plain">
          <div className="whitespace-pre-wrap text-xs leading-relaxed text-fg-muted">{turn.reasoning}</div>
        </Disclosure>
      ) : null}
      <Markdown content={turn.content} streaming={streaming} />
    </div>
  )
}

function SystemLine({ turn }: { turn: Extract<Turn, { kind: 'system' }> }) {
  return (
    <div className="message-item group py-1" data-turn="system">
      <div className="mb-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
        {hoverStamp(turn.range)}
      </div>
      {turn.level === 'error' ? (
        <div className="flex items-start gap-2 text-sm text-danger">
          <IconAlertTriangle size={16} className="mt-0.5 shrink-0" />
          <span className="min-w-0 break-words whitespace-pre-wrap">{turn.content}</span>
        </div>
      ) : (
        <div className="text-xs text-fg-subtle">{turn.content}</div>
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

const ToolRow = memo(function ToolRow({ use, result }: { use: Message | null; result: Message | null }) {
  const toolName = use?.tool ?? result?.tool ?? null
  const summary = toolCallSummary(toolName, use?.input)
  const [open, setOpen] = useState(false)

  const head = (
    <span className="flex min-w-0 items-center gap-2">
      <span className="shrink-0 font-mono text-xs text-accent">{toolName ?? '工具'}</span>
      <span className="min-w-0 truncate text-xs text-fg-muted">{summary.replace(/^\S+\s?/, '')}</span>
      {result?.output_truncated === true ? <Badge variant="warning">已截断</Badge> : null}
      {result === null ? <Badge variant="neutral">无结果</Badge> : null}
      {use === null ? <Badge variant="neutral">无调用</Badge> : null}
    </span>
  )

  return (
    <div className="message-item py-1">
      <Disclosure open={open} onOpenChange={setOpen} summary={head} variant="plain">
        <div className="space-y-2">
          {use !== null ? (
            <div>
              <div className="mb-1 text-[10px] font-medium text-fg-subtle">INPUT</div>
              {use.input !== undefined && use.input !== null ? (
                <JsonView value={use.input} maxHeight="16rem" />
              ) : (
                <span className="text-xs text-fg-subtle">—</span>
              )}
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
      </Disclosure>
    </div>
  )
})

const BOTTOM_THRESHOLD_PX = 80

export function MessageStream({ taskId, streaming }: MessageStreamProps) {
  const messages = useMessages(taskId)
  const [visibleCount, setVisibleCount] = useState(WINDOW_STEP)
  const [autoScroll, setAutoScroll] = useState(true)
  const scrollRef = useRef<HTMLDivElement | null>(null)

  const visible = useMemo(() => {
    const start = Math.max(0, messages.length - visibleCount)
    return messages.slice(start)
  }, [messages, visibleCount])

  const turns = useMemo(() => groupTurns(visible), [visible])
  const lastIndex = turns.length - 1

  // Keep the window generous enough when a huge backlog exists but a new
  // stream is selected (reset per task).
  useEffect(() => {
    setVisibleCount(WINDOW_STEP)
    setAutoScroll(true)
  }, [taskId])

  // Stick to bottom when auto-scroll is on: react to content growth, no polling.
  useLayoutEffect(() => {
    const el = scrollRef.current
    if (el === null || !autoScroll) return
    el.scrollTop = el.scrollHeight
  })

  const handleScroll = (): void => {
    const el = scrollRef.current
    if (el === null) return
    const distance = el.scrollHeight - el.scrollTop - el.clientHeight
    if (distance > BOTTOM_THRESHOLD_PX) {
      setAutoScroll(false)
    } else if (!autoScroll && distance <= BOTTOM_THRESHOLD_PX) {
      setAutoScroll(true)
    }
  }

  const scrollToBottom = (): void => {
    const el = scrollRef.current
    if (el === null) return
    el.scrollTop = el.scrollHeight
    setAutoScroll(true)
  }

  const hiddenCount = messages.length - visible.length

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {hiddenCount > 0 ? (
        <div className="flex justify-center pb-2">
          <Button variant="ghost" size="sm" onClick={() => setVisibleCount((c) => c + WINDOW_STEP)}>
            加载更多（前 {hiddenCount} 条）
          </Button>
        </div>
      ) : null}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className="min-h-0 flex-1 space-y-1 overflow-y-auto pr-1"
      >
        {turns.length === 0 ? (
          <div className="py-6 text-center text-xs text-fg-subtle">暂无消息</div>
        ) : (
          turns.map((turn, index) => (
            <TurnView
              key={turn.id !== '' ? turn.id : `turn-${index}`}
              turn={turn}
              streaming={streaming === true && index === lastIndex && turn.kind === 'assistant'}
            />
          ))
        )}
      </div>
      {!autoScroll ? (
        <button
          type="button"
          onClick={scrollToBottom}
          className="absolute bottom-3 left-1/2 -translate-x-1/2 rounded-full border border-border bg-surface px-3 py-1 text-xs text-fg-muted shadow-md transition-colors hover:bg-surface-hover hover:text-fg"
        >
          回到底部
        </button>
      ) : null}
    </div>
  )
}
