// Agent 的额外能力表单项：Skills 与后续提问建议。与 AgentForm 分开，
// 让主表单专注身份 / 运行参数。Skills 用每行一个绝对路径的文本域编辑，
// 提交时才转成 wire 列表，diff 比较解析后的结果。

import { useId } from 'react'
import { FormField, Switch, Textarea } from '@non/ui'

// --- skills -------------------------------------------------------------------

/** Split the textarea into skill paths: blank lines dropped, every entry
 * trimmed. Order is preserved (pi loads --skill in order, first wins). */
export function parseSkills(text: string): string[] {
  return text
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l !== '')
}

/** Render stored paths back into the textarea. */
export function skillsText(skills: string[]): string {
  return skills.join('\n')
}

/** Same rule as the server's validateAgentSkills: paths are interpreted on
 * the runtime, so only an absolute path can be meaningful. */
export const SKILL_PATH_ERROR = 'skill 路径必须是 runtime 上的绝对路径'

export function firstSkillError(skills: string[]): string | null {
  for (const s of skills) {
    if (!s.startsWith('/')) return SKILL_PATH_ERROR
  }
  return null
}

export function SkillsField({ value, onChange, error }: SkillsFieldProps) {
  const id = useId()
  return (
    <FormField
      label="Skills"
      htmlFor={id}
      hint="每行一个 SKILL.md 或 skill 目录的绝对路径；留空则只带 pi 自动发现的用户级 / 仓库级 skills"
      error={error ?? undefined}
    >
      <Textarea
        id={id}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        rows={4}
        className="font-mono text-xs"
        placeholder={'/Users/me/.pi/agent/skills/review\n/skills/deploy/SKILL.md'}
        aria-invalid={error !== null}
      />
    </FormField>
  )
}

export interface SkillsFieldProps {
  value: string
  onChange: (text: string) => void
  error: string | null
}

export interface CapabilitySwitchProps {
  checked: boolean
  onChange: (checked: boolean) => void
  disabled?: boolean
}

/** The follow-up suggestions row (12-01-chat-followup-suggestions): when on,
 * the daemon runs one extra model call after each finished turn and the
 * server stores up to three clickable follow-up questions under the reply.
 * Off by default because of the extra call. */
export function FollowupSuggestionsSwitch({ checked, onChange, disabled }: CapabilitySwitchProps) {
  return (
    <label className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
      <span className="flex flex-col">
        <span className="text-sm">后续提问建议</span>
        <span className="text-xs text-fg-muted">
          开启后，每轮回复完成后会额外调用一次模型，在回复下方生成最多 3 个可点击的后续问题（默认关闭）
        </span>
      </span>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label="后续提问建议" />
    </label>
  )
}
