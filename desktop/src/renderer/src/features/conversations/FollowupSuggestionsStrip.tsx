// Follow-up suggestion strip under a finished conversation turn (12-01-chat-
// followup-suggestions design §7). Three states: nothing (no suggestions and
// not pending → renders nothing), pending skeleton (the client watched the
// turn finish with the agent's switch on and waits for the frame, design
// §6), pills (one secondary button per suggestion; the tooltip shows the
// FULL prompt because the user has not seen the text a click will send).
// While a turn runs (`busy`) every pill is disabled: a click would race the
// 409 "conversation is busy" path. The skeleton occupies the same height as
// the pills so the stick-to-bottom layout does not jump when they land.

import { Button, Tooltip } from '@non/ui'
import { useFollowupSuggestions } from '../../store/hooks'

export interface FollowupSuggestionsStripProps {
  taskId: string
  /** A turn of the conversation is running / queued: pills are inert. */
  busy: boolean
  onPick: (prompt: string) => void
}

/** How long the client waits for the suggestions frame after the watched
 * turn finished: the server's 60 s generation run plus slack. Absolute
 * deadlines are stored in the store, so a remount never restarts the wait. */
export const FOLLOWUP_PENDING_MS = 75_000

/** Widths of the three placeholder pills, staggered like real labels. */
const SKELETON_WIDTHS = ['w-24', 'w-32', 'w-28'] as const

export function FollowupSuggestionsStrip({ taskId, busy, onPick }: FollowupSuggestionsStripProps) {
  const { suggestions, pending } = useFollowupSuggestions(taskId)
  if (suggestions.length === 0 && !pending) return null
  return (
    <div
      className="flex flex-col gap-1.5"
      data-followup-suggestions
      data-followup-pending={pending ? 'true' : undefined}
      aria-busy={pending ? 'true' : undefined}
    >
      <span className="text-xs text-fg-muted">接下来可以问</span>
      {pending ? (
        <div className="flex flex-wrap gap-2" aria-hidden="true">
          {SKELETON_WIDTHS.map((width) => (
            <span key={width} className={`h-6 animate-pulse rounded-md bg-surface-hover ${width}`} />
          ))}
        </div>
      ) : (
        <ul className="flex flex-wrap gap-2">
          {suggestions.map((s) => (
            <li key={s.prompt} className="max-w-full">
              <Tooltip label={s.prompt}>
                <Button
                  variant="secondary"
                  size="sm"
                  className="max-w-full"
                  disabled={busy}
                  onClick={() => onPick(s.prompt)}
                >
                  <span className="max-w-full truncate">{s.label}</span>
                </Button>
              </Tooltip>
            </li>
          ))}
        </ul>
      )}
      {pending ? <span className="sr-only">正在生成后续提问建议…</span> : null}
    </div>
  )
}
