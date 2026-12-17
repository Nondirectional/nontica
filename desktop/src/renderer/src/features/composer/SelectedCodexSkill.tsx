import type { JSX } from 'react'
import { cn } from '@non/ui'
import type { CodexSkill } from '../../../../shared/protocol'

export interface SelectedCodexSkillProps {
  skill: CodexSkill
  blockedReason: string | null
  onClear: () => void
}

/** Explicit Codex skill state below the composer. Selection is request
 *  metadata, so it stays visible outside the prompt text and can always be
 *  cancelled without rewriting the draft. */
export function SelectedCodexSkill({
  skill,
  blockedReason,
  onClear,
}: SelectedCodexSkillProps): JSX.Element {
  const blocked = blockedReason !== null
  return (
    <div
      className={cn(
        'flex min-w-0 items-center gap-2 rounded-md border px-2 py-1 text-xs',
        blocked
          ? 'border-warning/40 bg-warning-soft text-warning'
          : 'border-accent/30 bg-accent-soft text-fg',
      )}
      data-testid="selected-codex-skill"
      data-skill-name={skill.name}
      data-skill-path={skill.path}
      data-skill-runtime={skill.runtime_id}
      data-blocked={blocked ? 'true' : undefined}
    >
      <span className="shrink-0 text-fg-muted">Codex 技能</span>
      <span className="min-w-0 truncate font-mono font-medium">{skill.name}</span>
      <span
        className={cn('min-w-0 flex-1 truncate text-[11px]', blocked ? 'text-warning' : 'text-fg-muted')}
        data-testid={blocked ? 'codex-skill-blocked' : 'codex-skill-selected'}
      >
        {blockedReason ?? '已选'}
      </span>
      <button
        type="button"
        aria-label={`取消 Codex 技能 ${skill.name}`}
        data-testid="clear-codex-skill"
        onMouseDown={(event) => event.preventDefault()}
        onClick={onClear}
        className="shrink-0 cursor-pointer rounded px-1.5 py-0.5 text-[11px] text-fg-muted transition-colors hover:bg-surface-hover hover:text-fg"
      >
        取消
      </button>
    </div>
  )
}
