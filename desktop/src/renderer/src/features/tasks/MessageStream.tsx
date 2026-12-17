// Message stream: chat-like transcript. One task's messages are laid out by
// layoutRounds into rounds, each an ORDERED BLOCK LIST (`RoundSegment.blocks`)
// rendered in time order: process stretches (the ActivityRollup 执行过程,
// newest-5 window) and text stretches alternate, and the FINAL text stretch
// is the round's reply. Intermediate text and the final reply share the same
// AssistantBlock container — both Markdown, no visual distinction (D3) — so
// a `final: false` stretch demoted by a later tool keeps its DOM node and
// only loses the cursor. Error rows render below ALL blocks, never inside
// the window. While the task is running the LAST round's non-empty result
// (its final text block) shows a blinking cursor. **A round that is no longer
// in flight (12-13-activity-auto-collapse) is folded at ROUND level**: its
// intermediate prose and every process stretch collapse into one
//「执行过程 · 共 N 条」header, so only the user bubble, the final result and the
// error rows stay visible; expanding the header replays the pre-result blocks
// in time order with every row listed at once (no second window). Auto-scroll
// with bottom-detection pause and a 50-round local window cut on round
// boundaries preserved (11-30-activity-rollup-result-split, 12-09 blocks,
// 12-09-run-load-more-count).

import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { AppDialog, Button, IconAlertTriangle, IconFileText, IconPipeline } from '@non/ui'
import type { Message, TaskContextFileView } from '../../../../shared/protocol'
import { useMessages } from '../../store/hooks'
import { Markdown } from './Markdown'
import { ActivityRollup, ActivityRows } from './ActivityRollup'
import { layoutRounds } from './round-layout'
import type { RoundBlock, RoundSegment, TurnRange } from './round-layout'
import { visibleRoundSlice, roundStarts, WINDOW_STEP_ROUNDS } from './round-window'
import { formatAbsoluteTime } from './relative-time'
import { attachmentName } from './context-attachments'
import { formatBytes } from './usage-summary'
import { loadContextImageOriginal, useContextImageThumbnail } from './useContextImageThumbnail'

interface MessageStreamProps {
  taskId: string
  /** True while the task is running: the last round's result gets a cursor. */
  streaming?: boolean
  /**
   * True while the owning task is running — this is the source of the
   * round's LIVE flag (`running === true && last round`): a live round keeps
   * the per-stretch `ActivityRollup` window, every other round is folded to
   * its result (12-13-activity-auto-collapse). Distinct from `streaming`,
   * which only draws the cursor on a non-empty result.
   */
  running?: boolean
}

interface TaskTranscriptViewProps {
  /** The task's messages, seq ascending (store / replay source). */
  messages: Message[]
  /** True while the owning task is running: the last non-empty result gets a cursor. */
  streaming?: boolean
  /**
   * True while the owning task is running — the trailing round is LIVE
   * (per-stretch window), every other round folds to its result
   * (12-13-activity-auto-collapse). Distinct from `streaming`, which only
   * draws the cursor on a non-empty result.
   */
  running?: boolean
  /** 用户气泡的附件与历史图片的读取来源（12-13-conversation-attachments）。 */
  attachments?: TaskContextFileView[]
  cwd?: string
  taskId?: string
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

function UserBubble({
  content,
  range,
  attachments,
  cwd,
  taskId,
}: {
  content: string
  range: TurnRange
  /** 这一轮消息附带的文件 / 图片（replay DTO 的 context_files）。 */
  attachments?: TaskContextFileView[]
  /** 图片字节的来源目录（turn 的 cwd）；为空时图片退化成文件 chip。 */
  cwd?: string
  /** 落盘子目录名（`<cwd>/.nontica/context/<taskId>/`）。 */
  taskId?: string
}) {
  return (
    <div className="message-item group flex justify-end py-1.5" data-turn="user">
      <div className="flex max-w-[80%] flex-col items-end">
        <div
          data-testid="user-bubble"
          className="rounded-lg bg-accent-soft px-3 py-2 text-sm whitespace-pre-wrap break-words text-fg"
        >
          {content}
        </div>
        <UserAttachments attachments={attachments} cwd={cwd} taskId={taskId} />
        <div className="mt-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
          {hoverStamp(range)}
        </div>
      </div>
    </div>
  )
}

/** 一份附件的文件 chip（普通文件，以及读不到内容时降级的图片）。 */
function UserFileChip({ path, size, fallback }: { path: string; size: number; fallback?: boolean }) {
  return (
    <span
      className="inline-flex items-center gap-1 rounded-md border border-border bg-surface px-2 py-1"
      data-testid="user-attachment"
      data-kind="file"
      data-path={path}
      data-fallback={fallback === true ? 'true' : undefined}
      title={path}
    >
      <IconFileText size={12} className="shrink-0 text-fg-muted" />
      <span className="max-w-[10rem] truncate text-xs text-fg">{attachmentName(path)}</span>
      <span className="shrink-0 text-[10px] text-fg-subtle">{formatBytes(size)}</span>
    </span>
  )
}

/**
 * 一张历史图片：先读本机文件 → canvas 缩成缩略图（useContextImageThumbnail），
 * 点击用 AppDialog 放大。放大时才按需再读一次原图（`loadContextImageOriginal`）
 * ——缩略图只有 256px，放大看细节必然糊；而原图最多 5 MiB，只有用户明确点开的
 * 那一张才配进 DOM。原图还没回来 / 读不到时对话框先显示缩略图。
 * 读不到（文件被删、cwd 换了机器、内容不是图片）退化成带 data-fallback 的文件
 * chip —— 宁可显示一个文件名，也不要留一个破图或让气泡整行消失。
 */
function ContextImageThumb({ path, size, cwd, taskId }: { path: string; size: number; cwd: string; taskId: string }) {
  const thumbnail = useContextImageThumbnail(cwd, taskId, path)
  const [open, setOpen] = useState(false)
  const [original, setOriginal] = useState<string | null>(null)
  const openDialog = (): void => {
    setOpen(true)
    if (original !== null) return
    void loadContextImageOriginal(cwd, taskId, path).then((url) => {
      // 对话框可能已经关了；用函数式更新，不读闭包里的 open。
      if (url !== null) setOriginal(url)
    })
  }
  if (thumbnail === undefined) {
    // 读取中：占位方块，尺寸与缩略图一致，避免气泡高度跳动。
    return (
      <span
        className="size-16 animate-pulse rounded-md border border-border bg-surface-hover"
        data-testid="user-attachment-pending"
        data-path={path}
      />
    )
  }
  if (thumbnail === null) {
    return <UserFileChip path={path} size={size} fallback />
  }
  return (
    <>
      <button
        type="button"
        aria-label={`查看图片 ${path}`}
        onClick={openDialog}
        className="cursor-pointer rounded-md transition-opacity hover:opacity-80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft"
        data-testid="user-attachment"
        data-kind="image"
        data-path={path}
      >
        <img src={thumbnail} alt={attachmentName(path)} className="size-16 rounded-md border border-border object-cover" />
      </button>
      <AppDialog open={open} onOpenChange={setOpen} title={attachmentName(path)} width="xl">
        <img
          src={original ?? thumbnail}
          alt={attachmentName(path)}
          className="mx-auto max-h-[70vh] max-w-full rounded-md object-contain"
        />
      </AppDialog>
    </>
  )
}

/**
 * 用户气泡下方的附件行（12-13-conversation-attachments）：图片缩略图 + 文件 chip，
 * 右对齐。服务端只回显 `{path,size,kind}`，图片内容靠本机 IPC 读回（D10）。
 * `attachments` 为空（绝大多数消息）时不渲染任何东西。
 */
function UserAttachments({
  attachments,
  cwd,
  taskId,
}: {
  attachments?: TaskContextFileView[]
  cwd?: string
  taskId?: string
}) {
  if (attachments === undefined || attachments.length === 0) return null
  const imageCwd = cwd ?? ''
  const imageTaskId = taskId ?? ''
  return (
    <div className="mt-1 flex flex-wrap items-center justify-end gap-1" data-testid="user-attachments">
      {attachments.map((attachment) =>
        attachment.kind === 'image' ? (
          <ContextImageThumb
            key={attachment.path}
            path={attachment.path}
            size={attachment.size}
            cwd={imageCwd}
            taskId={imageTaskId}
          />
        ) : (
          <UserFileChip key={attachment.path} path={attachment.path} size={attachment.size} />
        ),
      )}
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
  /**
   * True while this round is the in-flight trailing round of a running task.
   * Live rounds keep the per-stretch `ActivityRollup` window; finished ones
   * fold their whole process away (12-13-activity-auto-collapse).
   */
  live: boolean
  /** 用户气泡的附件（本轮消息的 context_files）；不传则气泡不变。 */
  attachments?: TaskContextFileView[]
  /** 历史图片缩略图的读取目录 / 子目录（turn 的 cwd 与 task id）。 */
  cwd?: string
  taskId?: string
}

/**
 * One text stretch (an assistant prose block). Intermediate narration and the
 * final reply share this exact container — same message-item shell, hover seq
 * stamp and Markdown rendering (D3: no visual distinction); `streaming` (and
 * thus the cursor) only reaches the round's `final` block.
 */
function AssistantBlock({ content, range, streaming }: { content: string; range: TurnRange; streaming: boolean }) {
  return (
    <div className="message-item group py-1.5" data-turn="assistant">
      <div className="mb-0.5 text-[10px] text-fg-subtle opacity-0 transition-opacity group-hover:opacity-100">
        {hoverStamp(range)}
      </div>
      <Markdown content={content} streaming={streaming} />
    </div>
  )
}

/**
 * One FINISHED round's process, folded to a single header. Collapsed renders
 * only「执行过程 · 共 N 条」+ 展开; expanded replays the pre-result blocks in
 * time order and lists every process row at once (`ActivityRows` — no header,
 * no window, D2). Mounted only when `live` flips to false, so finishing a
 * round mounts it collapsed — that IS the automatic fold — while a user's
 * later expand survives stream re-renders: the component keys off the round's
 * stable user bubble (same parent key), so its `open` state is kept.
 * Errors stay OUTSIDE this component, always visible.
 */
function RoundProcessFold({ blocks, count }: { blocks: RoundBlock[]; count: number }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="message-item py-1" data-activity-fold>
      <div className="flex items-center justify-between py-0.5">
        <span className="flex items-center gap-1.5 text-[11px] font-medium text-fg-subtle">
          <IconPipeline size={14} className="shrink-0" />
          执行过程 · 共 {count} 条
        </span>
        <Button variant="ghost" size="sm" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          {open ? '收起' : '展开'}
        </Button>
      </div>
      {open ? (
        <div className="flex flex-col">
          {blocks.map((block, index) =>
            block.kind === 'activity' ? (
              <ActivityRows key={`a-${block.activities[0]?.id ?? index}`} activities={block.activities} />
            ) : (
              <AssistantBlock key={`t-${block.range.firstSeq}`} content={block.content} range={block.range} streaming={false} />
            ),
          )}
        </div>
      ) : null}
    </div>
  )
}

/**
 * One round: user bubble → blocks in time order (process stretch →
 * ActivityRollup, text stretch → AssistantBlock) → error rows below
 * everything. React keys stay stable across layoutRounds rebuilds (which
 * recreate every object per messages change): an activity block keys on its
 * first activity's id, a text block on `range.firstSeq` — the only way the
 * user's manually expanded rollup rows survive the stream, and a text block
 * demoted by a new tool keeps its DOM node (same key, just `final` flipping).
 *
 * A LIVE round renders its blocks directly; a FINISHED one splits them at the
 * last `final` text block: everything before it is the round's process (folded
 * by `RoundProcessFold`), the final block is the result, always visible. A
 * block AFTER the result is not process — layoutRounds only guarantees that
 * `final` is the last TEXT block, and an interleaved thinking after the reply
 * (no-tool round: text then thinking) really happens in raw data. Those
 * trailing blocks render after the result in time order, as a windowed
 * `ActivityRollup` / plain `AssistantBlock`, so nothing is silently dropped.
 */
const RoundSegmentView = memo(function RoundSegmentView({
  segment,
  streaming,
  live,
  attachments,
  cwd,
  taskId,
}: RoundSegmentViewProps) {
  let resultIndex = -1
  for (let i = segment.blocks.length - 1; i >= 0; i--) {
    const block = segment.blocks[i]
    if (block.kind === 'text' && block.final) {
      resultIndex = i
      break
    }
  }
  const foldable = resultIndex === -1 ? segment.blocks : segment.blocks.slice(0, resultIndex)
  const result = resultIndex === -1 ? null : segment.blocks[resultIndex]
  const trailing = resultIndex === -1 ? [] : segment.blocks.slice(resultIndex + 1)
  // The header counts only what the fold actually holds (groups count as one
  // row), not every activity of the round: a trailing block after the result
  // renders on its own, so counting `segment.activities` here would inflate it.
  let foldableCount = 0
  for (const block of foldable) if (block.kind === 'activity') foldableCount += block.activities.length

  return (
    <div data-round className="flex flex-col gap-1">
      {segment.user !== null ? (
        <UserBubble
          content={segment.user.content}
          range={segment.user.range}
          attachments={attachments}
          cwd={cwd}
          taskId={taskId}
        />
      ) : null}
      {live ? (
        segment.blocks.map((block, index) =>
          block.kind === 'activity' ? (
            <ActivityRollup key={`a-${block.activities[0]?.id ?? index}`} activities={block.activities} />
          ) : (
            <AssistantBlock
              key={`t-${block.range.firstSeq}`}
              content={block.content}
              range={block.range}
              streaming={streaming && block.final}
            />
          ),
        )
      ) : (
        <>
          {foldable.length > 0 ? <RoundProcessFold blocks={foldable} count={foldableCount} /> : null}
          {result !== null && result.kind === 'text' ? (
            <AssistantBlock key={`t-${result.range.firstSeq}`} content={result.content} range={result.range} streaming={streaming} />
          ) : null}
          {trailing.map((block, index) =>
            block.kind === 'activity' ? (
              <ActivityRollup key={`a-${block.activities[0]?.id ?? index}`} activities={block.activities} />
            ) : (
              <AssistantBlock key={`t-${block.range.firstSeq}`} content={block.content} range={block.range} streaming={false} />
            ),
          )}
        </>
      )}
      {segment.errors.map((error) => (
        <ErrorLine key={error.id} content={error.content} range={error.range} />
      ))}
    </div>
  )
})

/**
 * Stable React key for one round. `user.range.firstSeq` is the normal case;
 * a leading round without a user row (legacy E4 data) falls back to its first
 * block's identity — NOT the array index, which shifts when the 50-round
 * window grows and would remount (and re-fold) the round.
 */
function roundKey(segment: RoundSegment, index: number): string | number {
  if (segment.user !== null) return segment.user.range.firstSeq
  const first = segment.blocks[0]
  if (first === undefined) return `round-${index}`
  return first.kind === 'text' ? first.range.firstSeq : (first.activities[0]?.id ?? `round-${index}`)
}

/** Render pre-laid-out rounds directly (ConversationView's queued-turn fallback).
 *  `attachments` / `cwd` / `taskId` 都是可选的：不传时用户气泡与以前逐字一致
 *  （Issue 时间线的 RunBlock、合成轮等调用方不用改）。 */
export function RoundSegmentsView({
  rounds,
  streaming,
  running,
  attachments,
  cwd,
  taskId,
}: {
  rounds: RoundSegment[]
  streaming?: boolean
  running?: boolean
  /** 本轮消息的附件（replay DTO 的 context_files），渲染在用户气泡下方。 */
  attachments?: TaskContextFileView[]
  /** 历史图片缩略图的读取来源：turn 的 cwd + task id。 */
  cwd?: string
  taskId?: string
}) {
  // Files belong to the initial input. Steers add user rows without files.
  const inputIndex = rounds.findIndex((round) => round.user !== null)
  const lastIndex = rounds.length - 1
  return (
    <div className="flex flex-col gap-2">
      {rounds.map((segment, index) => (
        <RoundSegmentView
          key={roundKey(segment, index)}
          segment={segment}
          streaming={streaming === true && index === lastIndex && segment.result !== ''}
          live={running === true && index === lastIndex}
          attachments={index === inputIndex ? attachments : undefined}
          cwd={cwd}
          taskId={taskId}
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
  function TaskTranscriptView({ messages, streaming, running, attachments, cwd, taskId }: TaskTranscriptViewProps) {
    const segments = useMemo(() => layoutRounds(messages, { running }), [messages, running])
    return (
      <RoundSegmentsView
        rounds={segments}
        streaming={streaming}
        running={running}
        attachments={attachments}
        cwd={cwd}
        taskId={taskId}
      />
    )
  },
  (prev, next) =>
    prev.messages === next.messages &&
    prev.streaming === next.streaming &&
    prev.running === next.running &&
    // 附件数组来自 replay DTO 的引用（store 缓存），引用比对就够；漏掉这行会让
    // 「附件晚一轮到达」（replay 重取）永远不重渲染。
    prev.attachments === next.attachments &&
    prev.cwd === next.cwd &&
    prev.taskId === next.taskId,
)

const BOTTOM_THRESHOLD_PX = 80

export function MessageStream({ taskId, streaming, running }: MessageStreamProps) {
  const messages = useMessages(taskId)
  // Window capacity in ROUNDS, not rows (12-09-run-load-more-count): thinking
  // deltas used to land one row each, so a row-count window made the「加载
  // 更早」count a meaningless thousands-scale number. Counting rounds (问→答
  // units) keeps N honest; see round-window.ts for why rounds, not blocks.
  const [visibleRounds, setVisibleRounds] = useState(WINDOW_STEP_ROUNDS)
  const [autoScroll, setAutoScroll] = useState(true)
  const scrollRef = useRef<HTMLDivElement | null>(null)

  // The newest `visibleRounds` rounds, cut on a round boundary so a
  //「问→答」unit is never split in half.
  const visible = useMemo(() => visibleRoundSlice(messages, visibleRounds), [messages, visibleRounds])

  // Hidden count in ROUNDS: derived from bucket counts (not `totalRounds -
  // visibleRounds`) so streaming appends grow it naturally — new rounds
  // enter at the tail while the oldest fall out of the capacity (window
  // capacity semantics, see round-window.ts).
  const hiddenRounds = useMemo(() => roundStarts(messages).length - roundStarts(visible).length, [messages, visible])

  // Reset the window capacity when another task's stream is selected.
  useEffect(() => {
    setVisibleRounds(WINDOW_STEP_ROUNDS)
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

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {hiddenRounds > 0 ? (
        <div className="flex justify-center pb-2">
          <Button variant="ghost" size="sm" onClick={() => setVisibleRounds((c) => c + WINDOW_STEP_ROUNDS)}>
            加载更早的 {hiddenRounds} 轮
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
