// Onboarding page (PRD W8): shown when the server has no workspace at all.
// One input + one button: create the first workspace, auto-select it, and the
// app continues into the normal (still empty) task view.

import { useState } from 'react'
import { Button, Input } from '@non/ui'
import { useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { realtimeStore } from '../../store/realtime'

export function OnboardingPage() {
  const toast = useToast()
  const [name, setName] = useState('')
  const [creating, setCreating] = useState(false)

  const create = (): void => {
    if (creating) return
    if (name.trim() === '') {
      toast.warning('请填写 workspace 名称')
      return
    }
    setCreating(true)
    getApi()
      .createWorkspace(name.trim())
      .then((ws) => {
        toast.success(`workspace「${ws.name}」已创建`)
        // The server also broadcasts ui:workspace, but in onboarding there is
        // no socket yet (nothing selected), so seed the store ourselves —
        // showOnboarding is derived from useWorkspaces() and would otherwise
        // stay true.
        realtimeStore.upsertWorkspace(ws)
        realtimeStore.setCurrentWorkspace(ws.id)
        getApi().setWorkspaceId(ws.id)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '创建失败')
      })
      .finally(() => setCreating(false))
  }

  return (
    <div className="flex min-h-0 flex-1 items-center justify-center px-6" data-testid="onboarding-page">
      <div className="w-full max-w-sm space-y-4 text-center">
        <div className="space-y-1">
          <h2 className="text-lg font-semibold text-fg">创建你的第一个 workspace</h2>
          <p className="text-sm text-fg-muted">
            workspace 是你的隔离空间：任务、issue、agent 与项目都归属于它。
          </p>
        </div>
        <Input
          aria-label="workspace 名称"
          placeholder="例如 我的工作区"
          value={name}
          onChange={(e) => setName(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              create()
            }
          }}
        />
        <Button variant="primary" className="w-full" loading={creating} onClick={create}>
          创建 workspace
        </Button>
      </div>
    </div>
  )
}
