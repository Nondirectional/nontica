// Message stream: chat-like transcript. One task's messages are laid out by
// layoutRounds into rounds (user prompt → agent process → result), rendered
// through TaskTranscriptView: user bubbles, the ActivityRollup (执行过程,
// newest-15 window), the result as ONE markdown body, error rows below the
// result (never inside the window). While the task is running the LAST
// round's non-empty result shows a blinking cursor. Auto-scroll with
// bottom-detection pause and a 500-row local window with 加载更多 preserved
// (11-30-activity-rollup-result-split).

import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Button, IconAlertTriangle } from '@non/ui'
import type { Message } from '../../../../shared/protocol'
import { useMessages } from '../../store/hooks'
import { Markdown } from './Markdown'
import { ActivityRollup } from './ActivityRollup'
import { layoutRounds } from './round-layout'
import type { RoundSegment, TurnRange } from './round-layout'
import { formatAbsoluteTime } from './relative-time'

const WINDOW_STEP = 500

interface MessageStreamProps {
  taskId: string
  /** True while the task is running: the last round's result gets a cursor. */
  streaming?: boolean
  /**
   * True while the owning task is running — hides a status-only trailing
   * round's rollup. Distinct from `streaming`, which only draws the cursor
   * on a non-empty result.
   */
  running?: boolean
}

interface TaskTranscriptViewProps {
  /** The task's messages, seq ascending (store / replay source). */
  messages: Message[]
  /** True while the owning task is running: the last non-empty result gets a cursor. */
  streaming?: boolean
  /**
   * True while the owning task is running — hides a status-only trailing
   * round's rollup. Distinct from `streaming`, which only draws the cursor
   * on a non-empty result.
   */
  running?: boolean
}

/** `seq 7` for a single message, `seq 7–12` for a merged block (hover layer). */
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

function UserBubble({ content, range }: { content: string; range: TurnRange }) {
  return (
    <div className="message-item group flex justify-end py-1.5" data-turn="user">
      <div className="flex max-w-[80%] flex-col items-end">
        <div
          data-testid="user-bubble"
          className="rounded-lg bg-accent-soft px-3 py-2 text-sm whitespace-pre-wrap break-words text-fg"
        >
          {content}
        </div>
        <div className="mt-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
          {hoverStamp(range)}
        </div>
      </div>
    </div>
  )
}

function ErrorLine({ content, range }: { content: string; range: TurnRange }) {
  return (
    <div className="message-item group py-1" data-activity="error">
      <div className="mb-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
        {hoverStamp(range)}
      </div>
      <div className="flex items-start gap-2 text-sm text-danger">
        <IconAlertTriangle size={16} className="mt-0.5 shrink-0" />
        <span className="min-w-0 break-words whitespace-pre-wrap">{content}</span>
      </div>
    </div>
  )
}

interface RoundSegmentViewProps {
  segment: RoundSegment
  streaming: boolean
}

/** One round: user bubble → activity rollup → result markdown → error rows. */
const RoundSegmentView = memo(function RoundSegmentView({ segment, streaming }: RoundSegmentViewProps) {
  return (
    <div data-round className="flex flex-col gap-1">
      {segment.user !== null ? <UserBubble content={segment.user.content} range={segment.user.range} /> : null}
      <ActivityRollup activities={segment.activities} />
      {segment.result !== '' ? (
        <div className="message-item group py-1.5" data-turn="assistant">
          <div className="mb-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
            {segment.resultRange !== null ? hoverStamp(segment.resultRange) : ''}
          </div>
          <Markdown content={segment.result} streaming={streaming} />
        </div>
      ) : null}
      {segment.errors.map((error) => (
        <ErrorLine key={error.id} content={error.content} range={error.range} />
      ))}
    </div>
  )
})

/** Render pre-laid-out rounds directly (ConversationView's queued-turn fallback). */
export function RoundSegmentsView({ rounds, streaming }: { rounds: RoundSegment[]; streaming?: boolean }) {
  const lastIndex = rounds.length - 1
  return (
    <div className="flex flex-col gap-2">
      {rounds.map((segment, index) => (
        <RoundSegmentView
          key={segment.user?.range.firstSeq ?? `round-${index}`}
          segment={segment}
          streaming={streaming === true && index === lastIndex && segment.result !== ''}
        />
      ))}
    </div>
  )
}

/**
 * Render a task's transcript: one RoundSegmentView per round. The layout is
 * memoized on the messages reference (the store caches it), and the whole
 * view is memoized the same way — every streaming delta produces a new
 * messages array, everything else skips the re-render.
 */
export const TaskTranscriptView = memo(
  function TaskTranscriptView({ messages, streaming, running }: TaskTranscriptViewProps) {
    const segments = useMemo(() => layoutRounds(messages, { running }), [messages, running])
    return <RoundSegmentsView rounds={segments} streaming={streaming} />
  },
  (prev, next) => prev.messages === next.messages && prev.streaming === next.streaming && prev.running === next.running,
)

const BOTTOM_THRESHOLD_PX = 80

export function MessageStream({ taskId, streaming, running }: MessageStreamProps) {
  const messages = useMessages(taskId)
  const [visibleCount, setVisibleCount] = useState(WINDOW_STEP)
  const [autoScroll, setAutoScroll] = useState(true)
  const scrollRef = useRef<HTMLDivElement | null>(null)

  const visible = useMemo(() => {
    const start = Math.max(0, messages.length - visibleCount)
    return messages.slice(start)
  }, [messages, visibleCount])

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
        {messages.length === 0 ? (
          <div className="py-6 text-center text-xs text-fg-subtle">暂无消息</div>
        ) : (
          <TaskTranscriptView messages={visible} streaming={streaming} running={running} />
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
