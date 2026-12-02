// Idle auto-run settings dialog (D4): one workspace's auto_run_config —
// enabled switch, timezone select, max_in_flight, and the busy-interval
// rows. The 「现在是闲时 / 忙时」badge is computed from the FORM state via
// the same pure judge the server uses, refreshed every 30s by useNow.
// Save PATCHes only { auto_run_config } (never name); the updated workspace
// row lands via the ui:workspace frame, so no optimistic store write here.

import { useEffect, useMemo, useState } from 'react'
import {
  AppDialog,
  Badge,
  Button,
  Checkbox,
  FormField,
  IconButton,
  Input,
  Select,
  SelectItem,
  Switch,
  IconPlus,
  IconX,
} from '@non/ui'
import { useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useNow } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { formatBoundary, isIdleAt, nextBoundary, normaliseAutoRunConfig } from '../../lib/autoRun'
import type { AutoRunConfig, BusyInterval } from '../../../../shared/protocol'

const WEEKDAY_OPTIONS: Array<{ value: number; label: string }> = [
  { value: 1, label: '周一' },
  { value: 2, label: '周二' },
  { value: 3, label: '周三' },
  { value: 4, label: '周四' },
  { value: 5, label: '周五' },
  { value: 6, label: '周六' },
  { value: 7, label: '周日' },
]

const TIME_ZONE_OPTIONS = Intl.supportedValuesOf('timeZone')

interface BusyRowForm {
  /** React list key — not part of the wire shape. */
  key: number
  days: number[]
  start: string
  end: string
}

interface IdleAutoRunDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The workspace being edited; null = dialog closed. */
  workspace: { id: string; name: string } | null
}

let busyRowKeySeq = 0

function busyRowFromConfig(interval: BusyInterval): BusyRowForm {
  busyRowKeySeq += 1
  return { key: busyRowKeySeq, days: [...interval.days], start: interval.start, end: interval.end }
}

function emptyBusyRow(): BusyRowForm {
  busyRowKeySeq += 1
  return { key: busyRowKeySeq, days: [1, 2, 3, 4, 5], start: '09:00', end: '18:00' }
}

export function IdleAutoRunDialog({ open, onOpenChange, workspace }: IdleAutoRunDialogProps) {
  const toast = useToast()
  const [enabled, setEnabled] = useState(false)
  const [timezone, setTimezone] = useState('Asia/Shanghai')
  const [maxInFlight, setMaxInFlight] = useState(2)
  const [busyRows, setBusyRows] = useState<BusyRowForm[]>([])
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  // Re-seed the form from the workspace's saved config each time the dialog
  // opens for a workspace. The store row is authoritative (ui:workspace frames
  // keep it current); normalise again to be safe against direct callers. Only
  // `open` / the workspace id re-seed: a ui:workspace frame for ANY workspace
  // (another window renaming, another workspace's PATCH) must not discard the
  // user's unsaved edits, so the row is read once here, not subscribed to.
  const workspaceId = workspace?.id ?? null
  useEffect(() => {
    if (!open || workspaceId === null) return
    const saved = normaliseAutoRunConfig(
      realtimeStore.getWorkspaces().find((ws) => ws.id === workspaceId)?.auto_run_config,
    )
    setEnabled(saved.enabled)
    setTimezone(saved.timezone)
    setMaxInFlight(saved.max_in_flight)
    setBusyRows(saved.busy.map(busyRowFromConfig))
    setError('')
  }, [open, workspaceId])

  const now = useNow(30_000)
  const formConfig: AutoRunConfig = useMemo(
    () => ({ enabled, timezone, max_in_flight: maxInFlight, busy: busyRows.map(({ days, start, end }) => ({ days, start, end })) }),
    [enabled, timezone, maxInFlight, busyRows],
  )
  const idleNow = isIdleAt(formConfig, now)
  const boundary = nextBoundary(formConfig, now)

  const toggleDay = (rowKey: number, day: number): void => {
    setBusyRows((rows) =>
      rows.map((row) =>
        row.key === rowKey
          ? { ...row, days: row.days.includes(day) ? row.days.filter((d) => d !== day) : [...row.days, day].sort() }
          : row,
      ),
    )
  }

  const save = (): void => {
    if (workspace === null || saving) return
    if (!Number.isInteger(maxInFlight) || maxInFlight < 1 || maxInFlight > 10) {
      setError('并发上限必须是 1–10 的整数')
      return
    }
    setSaving(true)
    setError('')
    const config: AutoRunConfig = { enabled, timezone, max_in_flight: maxInFlight, busy: busyRows.map(({ days, start, end }) => ({ days, start, end })) }
    getApi()
      .updateWorkspace(workspace.id, { auto_run_config: config })
      .then(() => {
        toast.success('闲时推进设置已保存')
        onOpenChange(false)
      })
      .catch((err: unknown) => {
        setError(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '保存失败')
      })
      .finally(() => setSaving(false))
  }

  if (workspace === null) return null

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title="闲时推进设置"
      width="lg"
      footer={
        <div className="flex items-center justify-between">
          <span className="text-xs text-fg-subtle">保存后立即生效，无需重启</span>
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)} disabled={saving}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={saving} onClick={save}>
              保存
            </Button>
          </div>
        </div>
      }
    >
      <div className="space-y-4">
        <div className="flex items-center justify-between">
          <label htmlFor="autorun-enabled" className="text-sm text-fg">
            启用闲时自动推进
          </label>
          <Switch id="autorun-enabled" checked={enabled} onCheckedChange={setEnabled} aria-label="启用闲时自动推进" />
        </div>

        <FormField label="时区" htmlFor="autorun-timezone">
          <Select id="autorun-timezone" value={timezone} onValueChange={setTimezone}>
            {TIME_ZONE_OPTIONS.map((tz) => (
              <SelectItem key={tz} value={tz}>
                {tz}
              </SelectItem>
            ))}
          </Select>
        </FormField>

        <FormField label="并发上限" htmlFor="autorun-max-in-flight" hint="闲时窗口内同时在跑的自动 run 数量上限（1–10）">
          <Input
            id="autorun-max-in-flight"
            type="number"
            min={1}
            max={10}
            step={1}
            value={String(maxInFlight)}
            onChange={(e) => {
              const parsed = Number(e.target.value)
              setMaxInFlight(Number.isFinite(parsed) ? parsed : 0)
            }}
          />
        </FormField>

        <div>
          <div className="mb-1 text-xs font-medium text-fg-muted">忙时时段（窗口外均为闲时；留空 = 全天闲时）</div>
          <div className="space-y-2">
            {busyRows.length === 0 && <p className="text-xs text-fg-subtle">未配置忙时 — 任意时间都会推进。</p>}
            {busyRows.map((row) => (
              <div key={row.key} className="rounded-md border border-border p-2" data-testid={`autorun-busy-row-${row.key}`}>
                <div className="flex flex-wrap items-center gap-1.5">
                  {WEEKDAY_OPTIONS.map((day) => (
                    <label key={day.value} className="flex cursor-pointer items-center gap-1 text-xs text-fg-muted">
                      <Checkbox checked={row.days.includes(day.value)} onCheckedChange={() => toggleDay(row.key, day.value)} aria-label={day.label} />
                      {day.label}
                    </label>
                  ))}
                  <IconButton
                    aria-label="删除该时段"
                    size="sm"
                    className="ml-auto"
                    onClick={() => setBusyRows((rows) => rows.filter((r) => r.key !== row.key))}
                  >
                    <IconX size={14} />
                  </IconButton>
                </div>
                <div className="mt-2 flex items-center gap-2">
                  <Input
                    type="time"
                    aria-label="开始时间"
                    className="w-28"
                    value={row.start}
                    onChange={(e) => setBusyRows((rows) => rows.map((r) => (r.key === row.key ? { ...r, start: e.target.value } : r)))}
                  />
                  <span className="text-xs text-fg-subtle">至</span>
                  <Input
                    type="time"
                    aria-label="结束时间"
                    className="w-28"
                    value={row.end}
                    onChange={(e) => setBusyRows((rows) => rows.map((r) => (r.key === row.key ? { ...r, end: e.target.value } : r)))}
                  />
                  {row.end <= row.start && row.start !== '' && row.end !== '' && (
                    <span className="text-xs text-fg-subtle">（跨午夜）</span>
                  )}
                </div>
              </div>
            ))}
          </div>
          <Button variant="secondary" size="sm" className="mt-2" onClick={() => setBusyRows((rows) => [...rows, emptyBusyRow()])}>
            <IconPlus size={14} />
            添加时段
          </Button>
        </div>

        {error !== '' && (
          <p className="text-xs text-danger" role="alert">
            {error}
          </p>
        )}

        <div className="flex items-center gap-2 rounded-md border border-border px-3 py-2">
          <Badge variant={idleNow ? 'success' : 'neutral'}>{idleNow ? '现在是闲时' : '现在是忙时'}</Badge>
          {boundary !== null && <span className="text-xs text-fg-subtle">下个边界：{formatBoundary(formConfig, boundary)}</span>}
        </div>
      </div>
    </AppDialog>
  )
}
