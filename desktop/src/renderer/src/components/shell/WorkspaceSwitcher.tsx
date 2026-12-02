// Top-bar workspace switcher: a small dropdown listing every workspace (check
// mark on the current one), inline create, a delete entry with confirm, and a
// per-workspace 「闲时推进设置」 entry opening the IdleAutoRunDialog.
// The workspace list is global metadata (ui:workspace frames), so the
// dropdown stays current without polling. Switching asks App (via the store +
// onSwitch callback) to reconnect the socket for the new workspace.

import { useEffect, useRef, useState } from 'react'
import { Button, IconCheck, IconChevronDown, IconX, Input, useConfirm, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useCurrentWorkspace, useWorkspaces } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { IdleAutoRunDialog } from '../../features/autorun/IdleAutoRunDialog'

export function WorkspaceSwitcher({ onSwitch }: { onSwitch: (workspaceId: string) => void }) {
  const toast = useToast()
  const { confirm } = useConfirm()
  const workspaces = useWorkspaces()
  const current = useCurrentWorkspace()
  const [open, setOpen] = useState(false)
  const [creating, setCreating] = useState(false)
  const [name, setName] = useState('')
  /** The workspace whose auto-run dialog is open (null = closed). Kept at
   *  this level so the dropdown can unmount while the dialog stays. */
  const [autoRunWs, setAutoRunWs] = useState<{ id: string; name: string } | null>(null)
  const rootRef = useRef<HTMLDivElement | null>(null)

  // Close on any outside click (the dropdown is a plain popover-free list —
  // the kit has no lightweight menu yet).
  useEffect(() => {
    if (!open) return
    const onPointerDown = (event: PointerEvent): void => {
      if (rootRef.current && !rootRef.current.contains(event.target as Node)) setOpen(false)
    }
    window.addEventListener('pointerdown', onPointerDown)
    return () => window.removeEventListener('pointerdown', onPointerDown)
  }, [open])

  const create = (): void => {
    if (name.trim() === '') return
    getApi()
      .createWorkspace(name.trim())
      .then((ws) => {
        // The ws layer also broadcasts ui:workspace, but switch immediately:
        // no round-trip dependency for the common "create then land in it" path.
        realtimeStore.upsertWorkspace(ws)
        onSwitch(ws.id)
        toast.success(`workspace「${ws.name}」已创建`)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '创建失败')
      })
      .finally(() => {
        setCreating(false)
        setName('')
      })
  }

  const remove = (id: string, label: string): void => {
    void confirm({
      title: `删除 workspace「${label}」？`,
      description: '将级联删除其下的所有项目、agent、任务与 issue，不可恢复。',
      confirmText: '删除',
      danger: true,
    }).then((ok) => {
      if (!ok) return
      getApi()
        .deleteWorkspace(id)
        .then(() => toast.success('workspace 已删除'))
        .catch((err: unknown) => {
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '删除失败')
        })
    })
  }

  return (
    <div ref={rootRef} className="relative" data-testid="workspace-switcher">
      <button
        type="button"
        className="app-no-drag flex max-w-52 cursor-pointer items-center gap-1.5 rounded-md border border-border bg-surface px-2 py-1 text-xs text-fg transition-colors hover:border-border-strong"
        aria-label="切换 workspace"
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
      >
        <span className="truncate">{current?.name ?? '选择 workspace'}</span>
        <IconChevronDown size={12} className="shrink-0 text-fg-muted" />
      </button>

      {open && (
        <div className="absolute left-0 top-full z-50 mt-1 w-64 rounded-lg border border-border bg-surface p-1 shadow-lg">
          <ul aria-label="workspace 列表" className="max-h-60 overflow-y-auto">
            {workspaces.map((ws) => {
              const isCurrent = ws.id === current?.id
              return (
                <li key={ws.id} className="group flex items-center gap-1">
                  <button
                    type="button"
                    data-workspace-id={ws.id}
                    aria-current={isCurrent || undefined}
                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm text-fg transition-colors hover:bg-surface-hover"
                    onClick={() => {
                      setOpen(false)
                      if (!isCurrent) onSwitch(ws.id)
                    }}
                  >
                    <IconCheck size={14} className={isCurrent ? 'shrink-0 text-accent' : 'invisible shrink-0'} />
                    <span className="min-w-0 flex-1 truncate">{ws.name}</span>
                  </button>
                  <button
                    type="button"
                    aria-label={`闲时推进设置 ${ws.name}`}
                    className="cursor-pointer rounded p-1 text-fg-subtle opacity-0 transition-opacity hover:text-fg group-hover:opacity-100"
                    onClick={() => {
                      setOpen(false)
                      setAutoRunWs({ id: ws.id, name: ws.name })
                    }}
                  >
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                      <path d="M13 2 3 14h9l-1 8 10-12h-9l1-8z" />
                    </svg>
                  </button>
                  <button
                    type="button"
                    aria-label={`删除 workspace ${ws.name}`}
                    className="mr-1 cursor-pointer rounded p-1 text-fg-subtle opacity-0 transition-opacity hover:text-fg group-hover:opacity-100"
                    onClick={() => {
                      setOpen(false)
                      remove(ws.id, ws.name)
                    }}
                  >
                    <IconX size={12} />
                  </button>
                </li>
              )
            })}
          </ul>
          <div className="mt-1 border-t border-border pt-1">
            {creating ? (
              <div className="flex items-center gap-1 p-1">
                <Input
                  aria-label="新 workspace 名称"
                  placeholder="名称"
                  autoFocus
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault()
                      create()
                    }
                    if (e.key === 'Escape') {
                      e.preventDefault()
                      setCreating(false)
                      setName('')
                    }
                  }}
                />
                <Button variant="primary" size="sm" disabled={name.trim() === ''} onClick={create}>
                  创建
                </Button>
              </div>
            ) : (
              <button
                type="button"
                className="w-full cursor-pointer rounded-md px-2 py-1.5 text-left text-sm text-fg-muted transition-colors hover:bg-surface-hover hover:text-fg"
                onClick={() => setCreating(true)}
              >
                ＋ 新建 workspace…
              </button>
            )}
          </div>
        </div>
      )}

      <IdleAutoRunDialog
        open={autoRunWs !== null}
        workspace={autoRunWs}
        onOpenChange={(o) => {
          if (!o) setAutoRunWs(null)
        }}
      />
    </div>
  )
}
