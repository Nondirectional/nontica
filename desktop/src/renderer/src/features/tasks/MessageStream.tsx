// Message stream (3.3): paired tool rows, markdown text, thinking
// disclosures, status/error lines; auto-scroll with bottom-detection pause
// and a 500-row local window with 加载更多.

import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Badge, Button, Disclosure, IconAlertTriangle, JsonView } from '@non/ui'
import type { Message } from '../../../../shared/protocol'
import { useMessages } from '../../store/hooks'
import { pairToolCalls, toolCallSummary } from './pair-tool-calls'
import type { StreamItem } from './pair-tool-calls'
import { Markdown } from './Markdown'
import { formatAbsoluteTime } from './relative-time'

const WINDOW_STEP = 500

interface MessageStreamProps {
  taskId: string
}

/** Render one paired/standalone item, memoized by identity of its messages. */
const StreamItemView = memo(
  function StreamItemView({ item }: { item: StreamItem }) {
    switch (item.kind) {
      case 'text':
        return (
          <MessageRow message={item.message}>
            <Markdown content={item.message.content ?? ''} />
          </MessageRow>
        )
      case 'thinking':
        return (
          <MessageRow message={item.message}>
            <Disclosure summary="思考过程" variant="plain">
              <div className="whitespace-pre-wrap text-xs leading-relaxed text-fg-muted">
                {item.message.content ?? ''}
              </div>
            </Disclosure>
          </MessageRow>
        )
      case 'tool':
        return <ToolRow use={item.use} result={item.result} />
      case 'error':
        return (
          <div className="flex items-start gap-2 text-sm text-danger">
            <IconAlertTriangle size={16} className="mt-0.5 shrink-0" />
            <span className="min-w-0 break-words whitespace-pre-wrap">{item.message.content ?? ''}</span>
          </div>
        )
      case 'status':
        return <div className="text-xs text-fg-subtle">{item.message.content ?? ''}</div>
    }
  },
  areItemsEqual,
)

function areItemsEqual(prev: { item: StreamItem }, next: { item: StreamItem }): boolean {
  if (prev.item.kind !== next.item.kind) return false
  if (prev.item.kind === 'tool' && next.item.kind === 'tool') {
    return prev.item.use === next.item.use && prev.item.result === next.item.result
  }
  if (prev.item.kind === 'tool' || next.item.kind === 'tool') return false
  return prev.item.message === next.item.message
}

interface MessageRowProps {
  message: Message
  children: React.ReactNode
}

/** Shared row chrome: right-aligned timestamp, consistent vertical rhythm. */
function MessageRow({ message, children }: MessageRowProps) {
  return (
    <div className="message-item group py-1.5">
      <div className="mb-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
        {formatAbsoluteTime(message.created_at)} · seq {message.seq}
      </div>
      {children}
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

export function MessageStream({ taskId }: MessageStreamProps) {
  const messages = useMessages(taskId)
  const [visibleCount, setVisibleCount] = useState(WINDOW_STEP)
  const [autoScroll, setAutoScroll] = useState(true)
  const scrollRef = useRef<HTMLDivElement | null>(null)

  const visible = useMemo(() => {
    const start = Math.max(0, messages.length - visibleCount)
    return messages.slice(start)
  }, [messages, visibleCount])

  const items = useMemo(() => pairToolCalls(visible), [visible])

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
        {items.length === 0 ? (
          <div className="py-6 text-center text-xs text-fg-subtle">暂无消息</div>
        ) : (
          items.map((item, index) => (
            <StreamItemView key={itemKey(item, index)} item={item} />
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

/** Stable React key: message ids for plain rows, call_id for tool pairs. */
function itemKey(item: StreamItem, index: number): string {
  if (item.kind === 'tool') {
    const id = item.use?.id ?? item.result?.id ?? `tool-${index}`
    return `tool:${id}`
  }
  return item.message.id
}
