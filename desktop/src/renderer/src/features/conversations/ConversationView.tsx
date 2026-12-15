// Conversation view (chat pane): the stitched transcript of every turn of one
// conversation, oldest first, plus a composer. Replay comes from
// GET /conversations/{id}/messages (REST, row-capped): the server answers
// with the LATEST window first; when it reports truncated the view offers
//「加载更早消息」at the top and pages strictly older-wards with after=next_after
// (11-30-fix-conversation-replay-truncation). The active turn's live chunks
// arrive through the ordinary ui:messages push, because turns are tasks and
// the socket already broadcasts them workspace-wide. One active turn per
// conversation (server rule D7), so the composer shows a busy state while a
// turn runs; the server answers 409 "conversation is busy" anyway.
// Each turn renders through the shared TaskTranscriptView (round layout:
// user bubble → 执行过程 activity rollup → result markdown, 11-30-activity-
// rollup-result-split) so the conversation pane and the task detail look
// identical.

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ClipboardEvent, DragEvent, UIEvent } from 'react'
import { Badge, Button, ChatComposer, StatusDot, useStickToBottom, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type {
  Conversation,
  ConversationMessagesResponse,
  ConversationTurnMessages,
  TaskContextFileView,
} from '../../../../shared/protocol'
import {
  useActiveConversationTurn,
  useAgents,
  useConversationContextUsage,
  useMessages,
  useProject,
  useRuntimes,
} from '../../store/hooks'
import { ContextRing } from '../../components/ContextRing'
import { conversationUsageKey, realtimeStore } from '../../store/realtime'
import { formatRelativeTime } from '../tasks/relative-time'
import { taskStatusView } from '../tasks/task-status'
import { RoundSegmentsView, TaskTranscriptView } from '../tasks/MessageStream'
import { jumpScrollToBottom } from '../tasks/scroll-to-bottom'
import { layoutRounds, promptOnlySegment } from '../tasks/round-layout'
import type { RoundSegment } from '../tasks/round-layout'
import { pathsFromDrop } from '../tasks/context-attachments'
import { FOLLOWUP_PENDING_MS, FollowupSuggestionsStrip } from './FollowupSuggestionsStrip'
import { mergeTasks } from './replay-pages'
import { ComposerCommandMenu } from '../composer/ComposerCommandMenu'
import { useSlashCommandMenu } from '../composer/useSlashCommandMenu'
import { ComposerAttachButton } from './ComposerAttachButton'
import { ComposerAttachments } from './ComposerAttachments'
import { contextFilesFromAttachments, modelSupportsImage } from './composer-attachments'
import { useComposerAttachments } from './useComposerAttachments'

interface ConversationViewProps {
  conversation: Conversation
}

/** One rendered turn: a task's transcript laid out into rounds. */
interface StitchedTurn {
  taskId: string
  status: string
  createdAt: string
  /** Live-layout identity for the stick-to-bottom dep (structure boundary). */
  nodeKey: string
  messages: ConversationTurnMessages['messages']
  /** Queued-turn fallback: synthesized rounds when no message row exists yet. */
  synthesized: RoundSegment[] | null
  streaming: boolean
  /** True while the owning task is running: a status-only trailing round hides its rollup (12-02-streaming-status-flash). */
  running: boolean
  /** How a row-less failed/cancelled turn ended (replay carries them since
   * 12-01); shown next to the failure note because there is no transcript
   * row that could carry the reason. */
  error?: string | null
  failureReason?: string | null
  /** 这一轮消息的附件（replay DTO 的 context_files）：气泡下方的缩略图 / 文件 chip。
   *  为什么只能来自 replay：对话的 turn 是 task，但历史 task 不在 WS snapshot 里
   *  （12-13-conversation-attachments，design §2.5）。 */
  attachments?: TaskContextFileView[]
  /** 这一轮的工作目录与任务 id：历史图片从 `<cwd>/.nontica/context/<taskId>/` 读。 */
  cwd?: string
}

function errorMessage(err: unknown, fallback: string): string {
  if (err instanceof ApiError) return err.message
  if (err instanceof Error) return err.message
  return fallback
}

/** 距底小于该值视为「在底部」，继续跟随新消息；向上滚远即暂停跟随。 */
const BOTTOM_FOLLOW_THRESHOLD_PX = 80

export function ConversationView({ conversation }: ConversationViewProps) {
  const toast = useToast()
  const active = useActiveConversationTurn(conversation.id)
  // Context-window gauge (12-13-context-usage-ring): pi's own get_session_stats
  // value, stored server-side, seeded by the conversation DTO and kept live by
  // ui:context_usage. null → the ring draws its empty track.
  const contextUsage = useConversationContextUsage(conversation.id)
  const agents = useAgents()
  const project = useProject(conversation.project_id)
  const runtimes = useRuntimes()
  // 附件（12-13-conversation-attachments）。composer 的 cwd 与任务的 cwd 同源
  // ——项目根目录；工作区级对话（project_id 为 null）在 desktop 侧拿不到工作区
  // 目录，退回 ''（attachmentTargetPath 于是只保留 basename，服务端照样把文件
  // 落到任务自己的子目录）。
  const composerCwd = project?.root_path ?? ''
  // 当前 agent 的模型是否吃图：未知一律允许（prd §4.3），只有 runtime 明确
  // 上报 input 不含 image 时才降级成文件。
  const supportsImage = modelSupportsImage(agents.find((a) => a.id === conversation.agent_id) ?? null, runtimes)
  const files = useComposerAttachments(composerCwd, supportsImage)
  const [replay, setReplay] = useState<ConversationMessagesResponse | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [draft, setDraft] = useState('')
  const [sending, setSending] = useState(false)
  // Older-history pagination: non-null cursor = more older turns exist (the
  // last page said truncated); null = fully loaded. The merged raw turns are
  // kept here too (not only in `replay`) so a refetch — which replaces
  // `replay` with the server's own capped window — cannot drop older pages
  // that were already loaded.
  const [olderCursor, setOlderCursor] = useState<string | null>(null)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const [loadedTasks, setLoadedTasks] = useState<ConversationTurnMessages[]>([])
  const activeId = active?.id ?? null
  const activeIdRef = useRef(activeId)
  activeIdRef.current = activeId
  // Hooks must be called unconditionally; the value is only used when active.
  const liveMessages = useMessages(activeId)

  // Initial replay. The component is keyed by conversation.id upstream, so
  // state resets on switch; this re-runs when the active turn changes (a turn
  // started or finished) so the finished turn's full transcript — including
  // rows that never hit the push stream — is read back as a whole. The
  // response merges into (not replaces) the loaded turns: the server's capped
  // window refreshes the newest turns while already-paged older history and
  // its cursor survive untouched.
  useEffect(() => {
    let cancelled = false
    getApi()
      .conversationMessages(conversation.id)
      .then((res) => {
        if (cancelled) return
        setReplay(res)
        setLoadedTasks((prev) => mergeTasks(prev, res.tasks, activeIdRef.current))
        realtimeStore.seedFollowupSuggestions(res.tasks)
        setOlderCursor((prev) => (res.truncated ? (res.next_after ?? null) : prev === null ? null : prev))
        setLoadError(null)
      })
      .catch((err: unknown) => {
        if (!cancelled) setLoadError(errorMessage(err, '加载失败'))
      })
    return () => {
      cancelled = true
    }
  }, [conversation.id, activeId])

  const busy = active !== null
  // 斜杠命令（12-13-composer-slash-commands）：对话的 pi 会话 = 一个对话，
  // 所以 key 复用 context usage 的 conversationUsageKey。对话页没有 /note
  // （scope: 'conversation' 只给 skills / templates / 扩展命令）。
  const slashMenu = useSlashCommandMenu({
    value: draft,
    scope: 'conversation',
    busy,
    commandKey: conversationUsageKey(conversation.id),
    agentId: conversation.agent_id,
    projectId: conversation.project_id,
    onChangeText: setDraft,
  })

  // Local pending seed (design §6): the turn this view was watching (the
  // previous render's active turn) is no longer active and finished as
  // 'completed' — and the conversation's agent has the switch on — → show
  // the skeleton under it until the suggestions frame lands or the deadline
  // passes. The frame may already have arrived (fast run): then the store
  // holds the suggestions and the deadline is ignored by the hook.
  const watchedRef = useRef<{ id: string; status: string } | null>(null)
  const agentId = conversation.agent_id
  useEffect(() => {
    const watched = watchedRef.current
    if (activeId !== null) {
      watchedRef.current = { id: activeId, status: active?.status ?? 'running' }
      return
    }
    watchedRef.current = null
    if (watched === null || realtimeStore.getTask(watched.id)?.status !== 'completed') return
    if (!agents.some((a) => a.id === agentId && a.followup_suggestions === true)) return
    realtimeStore.markFollowupPending(watched.id, Date.now() + FOLLOWUP_PENDING_MS)
  }, [activeId, active?.status, agentId, agents])

  // Merged transcript: the server's latest window refreshes the newest turns
  // (replay), already-paged older turns come from loadedTasks (kept by the
  // merge), and the live turn renders from the store.
  const mergedTasks = useMemo(
    () => mergeTasks(replay?.tasks ?? [], loadedTasks, activeId),
    [replay, loadedTasks, activeId],
  )

  // Stitch: merged replay turns in order; the active turn is rendered from
  // the store's live messages (subscribe backfill + ui:messages deltas) and
  // is always the last one (one active turn per conversation). Each turn is
  // a TaskTranscriptView: user bubble → activity rollup → result markdown.
  const turns = useMemo<StitchedTurn[]>(() => {
    const out: StitchedTurn[] = []
    for (const turn of mergedTasks) {
      if (turn.task_id === activeId) continue
      if (turn.messages.length === 0) {
        // A turn with no transcript rows is only worth a row when it ended
        // badly: the daemon fails a task whose project root_path is missing
        // BEFORE pi starts, so neither a user nor an assistant row exists.
        // Dropping it made the send vanish and the view fall back to「发一条
        // 消息开始对话」(12-01). Show the prompt bubble plus the failure note;
        // a completed turn without rows has nothing to say.
        if (turn.status !== 'failed' && turn.status !== 'cancelled') continue
        const prompt = turn.prompt?.trim() ?? ''
        out.push({
          taskId: turn.task_id,
          status: turn.status,
          createdAt: '',
          nodeKey: '',
          messages: [],
          synthesized: prompt !== '' ? promptOnlySegment(prompt) : null,
          streaming: false,
          running: false,
          error: turn.error ?? null,
          failureReason: turn.failure_reason ?? null,
          attachments: turn.context_files,
          cwd: turn.cwd,
        })
        continue
      }
      // Finished turn: laid out WITHOUT the running option on purpose — a
      // status-only round of a finished turn keeps its block (AC2). The
      // rounds here only decide emptiness; TaskTranscriptView re-lays out
      // for rendering with the turn's own `running` flag.
      const rounds = layoutRounds(turn.messages)
      if (rounds.length === 0) continue
      out.push({
        taskId: turn.task_id,
        status: turn.status,
        createdAt: turn.messages[0]?.created_at ?? '',
        nodeKey: '',
        messages: turn.messages,
        synthesized: null,
        streaming: false,
        running: false,
        attachments: turn.context_files,
        cwd: turn.cwd,
      })
    }
    // The active turn is always shown, even before the daemon reports the
    // first `user` row: otherwise "send" gives no feedback while queued.
    if (activeId !== null) {
      const liveRounds = layoutRounds(liveMessages, { running: active?.status === 'running' })
      // Queued-turn fallback: synthesize a user-only round from the prompt.
      // Rendered through the same RoundSegmentViews so the bubble is
      // identical; dropped once the real user row arrives (liveRounds then
      // non-empty).
      const synthesized = liveRounds.length === 0 && active !== null && active.prompt.trim() !== '' ? promptOnlySegment(active.prompt) : null
      if (liveRounds.length > 0 || synthesized !== null) {
        const rounds = liveRounds.length > 0 ? liveRounds : (synthesized as RoundSegment[])
        const last = rounds[rounds.length - 1]
        if (last !== undefined) {
          out.push({
            taskId: activeId,
            status: active?.status ?? 'running',
            createdAt: active?.created_at ?? '',
            // Structure identity of the live turn: rounds + last round's
            // block count + result non-emptiness. It changes on every
            // structure boundary (new round / new block: a process or text
            // stretch), which is exactly when the stick-to-bottom should
            // re-fire.
            nodeKey: `${rounds.length}:${last.blocks.length}:${last.result !== '' ? 1 : 0}`,
            messages: liveMessages,
            synthesized,
            streaming: liveMessages.length > 0 && liveRounds.length > 0 && last.result !== '' && active?.status === 'running',
            running: active?.status === 'running',
            // The live turn is not in the replay, so its attachments come from
            // the store's Task row (sendMessage returns it with context_files;
            // ui:task frames keep it current). Without this the chips would
            // only appear once the turn ended and the replay refetched.
            attachments: active?.context_files,
            cwd: active?.cwd,
          })
        }
      }
    }
    return out
  }, [mergedTasks, activeId, liveMessages, active?.status, active?.created_at, active?.prompt, active])

  //「加载更早消息」: fetch the strictly-older page at the cursor and merge it in
  // front of the loaded turns. The cursor only ever moves older-wards: the
  // server answers with rows older than it (and says truncated=false once the
  // top is reached). A failed page keeps everything as it was (toast, retry
  // with the same cursor) — pages never overlap, so a retry cannot duplicate.
  const loadOlder = useCallback(async () => {
    if (olderCursor === null || loadingOlder) return
    setLoadingOlder(true)
    try {
      const res = await getApi().conversationMessages(conversation.id, olderCursor)
      setLoadedTasks((prev) => mergeTasks(prev, res.tasks, activeIdRef.current))
      realtimeStore.seedFollowupSuggestions(res.tasks)
      setOlderCursor(res.truncated ? (res.next_after ?? null) : null)
    } catch (err: unknown) {
      toast.error(errorMessage(err, '加载更早消息失败'))
    } finally {
      setLoadingOlder(false)
    }
  }, [conversation.id, olderCursor, loadingOlder, toast])

  // Identity of the last content: `${lastTaskId}:${nodeKey}`. nodeKey is the
  // live turn's structure identity (rounds / activities / result presence) —
  // it changes on every structure boundary, which is exactly when the
  // re-stick should fire; turns.length alone would miss growth inside the
  // last turn, and replay turns carry '' (their content is immutable).
  const last = turns.length > 0 ? turns[turns.length - 1] : null
  const lastNodeKey = last !== null ? `${last.taskId}:${last.nodeKey}` : ''

  // Follow-the-bottom only while the user is near it (the hook's default
  // 24px window): scrolling up to re-read older turns must not be yanked
  // back down on every streamed chunk. The deps change when the last turn
  // grows (a new message row) or when a different turn becomes last; the
  // hook then re-sticks only if the user is still at the bottom.
  const stick = useStickToBottom<HTMLDivElement>({ threshold: BOTTOM_FOLLOW_THRESHOLD_PX, deps: [turns.length, lastNodeKey] })
  // The hook keeps its stuck state in a ref (no re-render); mirror it here so
  // the「回到底部」button can appear/disappear.
  const [stuck, setStuck] = useState(true)
  const handleScroll = (event: UIEvent<HTMLDivElement>): void => {
    stick.onScroll(event)
    setStuck(stick.isStuck())
  }
  // 恢复跟随 = 瞬时到底 + 置 hook 的 stuckRef（不走 hook 单独的 smooth `stick()`：动画
  // 中途的 scroll 事件会把 stuck 翻回 false 让按钮回闪，且目标高度在流式中会过期；
  // 但也不能只赋 scrollTop —— 容器已在底时不产生 scroll 事件，stuckRef 会留在 false。
  // 见 scroll-to-bottom.ts。
  const jumpToBottom = (): void => {
    jumpScrollToBottom(stick.containerRef.current, stick.stick)
    setStuck(true)
  }

  // 切换会话首屏瞬时贴底：ConversationView 按 conversation.id 重新挂载
  //（ConversationsPage），首屏 replay 落地渲染出 transcript 时，hook 的自动
  // re-stick 走 smooth 滚动 —— 从顶部滚到底部的途中每个 scroll 事件都会把私有
  // stuckRef 判回 false，目标高度也早在异步排版完成前过期（与 12-15 同一根因）。
  // 所以 replay 首次落地时瞬时写 scrollTop 再调 stick() 恢复跟随态；后续的结构性
  // re-stick 仍交给 hook。
  const initialPinRef = useRef(false)
  useLayoutEffect(() => {
    if (initialPinRef.current || replay === null) return
    initialPinRef.current = true
    jumpScrollToBottom(stick.containerRef.current, stick.stick)
    setStuck(true)
  }, [replay, stick])

  const handleSend = (text: string): void => {
    if (sending || busy || conversation.archived) return
    setSending(true)
    // 附件随消息一起提交：`context_files` 只在真的有附件时才进 body（AC8：
    // 不带附件的请求体与改动前逐字节一致）。成功后清空，失败则保留——用户改
    // 完 prompt 可以直接重发，不必重选文件。
    const pending = files.attachments
    getApi()
      .sendMessage(conversation.id, {
        prompt: text,
        ...(pending.length > 0 ? { context_files: contextFilesFromAttachments(pending) } : {}),
      })
      .then(() => {
        setDraft('')
        files.clear()
        jumpToBottom()
      })
      .catch((err: unknown) => {
        if (err instanceof ApiError && err.status === 409) toast.warning('上一条消息还在处理，请等它结束')
        else toast.error(errorMessage(err, '发送失败'))
      })
      .finally(() => setSending(false))
  }

  /** 粘贴出来的文件（截图、从文件管理器复制的图片）→ 附件。剪贴板里只有文本
   *  时**不** preventDefault：让文本正常粘贴进输入框（kit 的默认行为）。
   *
   *  注意截图这一步：浏览器里的截图 File 通常没有磁盘路径（
   *  pathForDroppedFile 返回 ''），所以路径全空时要退回 main 直读剪贴板位图
   *  —— 这才是「Ctrl+V 一张截图」真正走的路。 */
  const handlePaste = (event: ClipboardEvent<HTMLTextAreaElement>): void => {
    const pasted = event.clipboardData?.files
    if (pasted === undefined || pasted.length === 0) return
    event.preventDefault()
    const paths = pathsFromDrop(pasted, (file: File) => window.nontica.pathForDroppedFile(file))
    if (paths.length > 0) void files.addPaths(paths)
    else void files.addFromClipboard()
  }

  /** 拖进来的文件（AC5）：总是 preventDefault —— 否则 Electron 会在窗口里导航
   *  到被拖入的文件（整页白屏，用户只能重启）。没有磁盘路径的拖放（从浏览器
   *  拖的图片）静默忽略，与 useContextAttachments 的 pathsFromDrop 同规则。 */
  const handleDrop = (event: DragEvent<HTMLTextAreaElement>): void => {
    event.preventDefault()
    const paths = pathsFromDrop(event.dataTransfer?.files, (file: File) => window.nontica.pathForDroppedFile(file))
    if (paths.length > 0) void files.addPaths(paths)
  }

  const handleStop = (): void => {
    if (active === null) return
    getApi()
      .cancelTask(active.id)
      .catch((err: unknown) => {
        toast.error(errorMessage(err, '取消失败'))
      })
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="conversation-view">
      <header className="flex shrink-0 items-center justify-between gap-3 border-b border-border px-4 py-2">
        <div className="flex min-w-0 items-center gap-2">
          <h2 className="truncate text-sm font-medium text-fg">{conversation.title === '' ? '新对话' : conversation.title}</h2>
          <Badge variant="neutral">{conversation.project_id === null ? '工作区对话' : (project?.name ?? '项目')}</Badge>
          <span className="shrink-0 text-xs text-fg-muted" title={conversation.updated_at}>
            {formatRelativeTime(conversation.updated_at)}
          </span>
        </div>
        {active !== null ? (
          <span className="flex shrink-0 items-center gap-1 text-xs text-fg-muted" data-testid="conversation-active-status">
            <StatusDot state={taskStatusView(active).dot} label={taskStatusView(active).label} />
            {taskStatusView(active).label}
          </span>
        ) : null}
      </header>

      <div className="relative flex min-h-0 flex-1 flex-col">
      <div ref={stick.containerRef} onScroll={handleScroll} className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        {loadError !== null ? (
          <p className="text-sm text-danger" role="alert">
            {loadError}
          </p>
        ) : turns.length === 0 ? (
          <div className="flex h-full items-center justify-center">
            <p className="text-sm text-fg-subtle">
              {replay === null ? '正在加载…' : conversation.archived ? '对话已归档' : '发一条消息开始对话'}
            </p>
          </div>
        ) : (
          <ol className="flex flex-col gap-4" aria-label="对话消息">
            {olderCursor !== null ? (
              <li className="flex justify-center">
                <Button variant="ghost" size="sm" disabled={loadingOlder} onClick={() => void loadOlder()}>
                  {loadingOlder ? '加载中…' : '加载更早消息'}
                </Button>
              </li>
            ) : null}
            {turns.map((turn) => (
              <li key={turn.taskId} className="flex flex-col gap-1" data-turn-status={turn.status}>
                {turn.status === 'failed' || turn.status === 'cancelled' ? (
                  <p className="text-xs text-fg-muted" data-testid="conversation-turn-note">
                    {turn.status === 'failed' ? '这一轮执行失败' : '这一轮已取消'}
                    {turn.error != null && turn.error !== '' ? (
                      <>
                        {'：'}
                        <span className="font-mono" data-testid="conversation-turn-error">
                          {turn.error}
                        </span>
                      </>
                    ) : null}
                  </p>
                ) : null}
                {turn.synthesized !== null ? (
                  <RoundSegmentsView
                    rounds={turn.synthesized}
                    attachments={turn.attachments}
                    cwd={turn.cwd}
                    taskId={turn.taskId}
                  />
                ) : turn.messages.length > 0 ? (
                  <TaskTranscriptView
                    messages={turn.messages}
                    streaming={turn.streaming}
                    running={turn.running}
                    attachments={turn.attachments}
                    cwd={turn.cwd}
                    taskId={turn.taskId}
                  />
                ) : null}
                {turn.status === 'completed' ? (
                  <FollowupSuggestionsStrip taskId={turn.taskId} busy={busy} onPick={handleSend} />
                ) : null}
              </li>
            ))}
          </ol>
        )}
      </div>
      {!stuck ? (
        <button
          type="button"
          onClick={jumpToBottom}
          className="absolute bottom-3 left-1/2 -translate-x-1/2 rounded-full border border-border bg-surface px-3 py-1 text-xs text-fg-muted shadow-md transition-colors hover:bg-surface-hover hover:text-fg"
        >
          回到底部
        </button>
      ) : null}
      </div>

      <div className="relative shrink-0 border-t border-border px-4 py-2">
        <ComposerCommandMenu {...slashMenu.menu} />
        <ChatComposer
          value={draft}
          onValueChange={slashMenu.onChangeText}
          onSubmit={handleSend}
          busy={busy}
          onStop={handleStop}
          disabled={conversation.archived || loadError !== null}
          placeholder={conversation.archived ? '对话已归档' : '给 Agent 发消息'}
          // 空列表时传 undefined 而不是空元素：kit 的插槽是「falsy 不渲染」，
          // 传一个恒真的 element 会多出一个空 wrapper（DOM 与无附件时不再一致）。
          attachments={
            files.attachments.length > 0 ? (
              <ComposerAttachments attachments={files.attachments} onRemove={files.remove} />
            ) : undefined
          }
          onPaste={handlePaste}
          onDrop={handleDrop}
          // accessory 宽度：📎 按钮（32）+ ContextRing（28）= 60，取 kit 的 64 档
          // （右侧内距 pr-28）。DOM 顺序决定并排顺序：📎 在圆环左侧。
          accessory={
            <>
              {/* mr-1: the kit's accessory slot is `flex items-center` with no
                  gap; without it the 📎 button sits flush against the ring. */}
              <div className="mr-1 inline-flex">
                <ComposerAttachButton
                  disabled={conversation.archived || loadError !== null}
                  defaultPath={composerCwd === '' ? undefined : composerCwd}
                  addPaths={files.addPaths}
                  addFromClipboard={files.addFromClipboard}
                />
              </div>
              <ContextRing sample={contextUsage} scopeLabel="本对话" />
            </>
          }
          accessoryWidth={64}
          textareaProps={slashMenu.textareaProps}
        />
      </div>
    </div>
  )
}
