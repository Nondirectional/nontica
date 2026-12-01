// Connection settings dialog (M4): mode / server URL / human token,
// connection probe, save. The dialog reads its initial values from
// window.nontica.getConfig() and writes via saveConfig(); apply happens on
// the next "重新连接" (window.nontica.restart()), never mid-session.

import { useEffect, useState } from 'react'
import { AppDialog, Banner, Button, FormField, Input, Select, SelectItem, useToast } from '@non/ui'
import { probeConnection, validateRemoteUrl } from './probe-connection'
import { requestRealtimeRedial } from '../../realtime/ws'
import type { ProbeResult } from './probe-connection'
import type { DesktopConfigPatch, PublicDesktopConfig } from '../../../../shared/types'
import type { DesktopMode } from '../../../../shared/types'

interface ConnectionSettingsProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

type ProbeState =
  | { kind: 'idle' }
  | { kind: 'probing' }
  | { kind: 'done'; result: ProbeResult }

const PROBE_COPY: Record<ProbeResult, string> = {
  ok: '连接成功，token 有效',
  unauthorized: '服务器可达，但 token 无效',
  unreachable: '无法连接到该地址（网络不可达或被浏览器策略拦截）',
}

export function ConnectionSettings({ open, onOpenChange }: ConnectionSettingsProps) {
  const toast = useToast()

  const [mode, setMode] = useState<DesktopMode>('local')
  // The mode the supervisor was in when the dialog loaded: saveConfig
  // restarts the supervisor iff the saved mode differs from it.
  const [savedMode, setSavedMode] = useState<DesktopMode>('local')
  const [remoteUrl, setRemoteUrl] = useState('')
  const [token, setToken] = useState('')
  const [hasHumanToken, setHasHumanToken] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [probe, setProbe] = useState<ProbeState>({ kind: 'idle' })
  const [saving, setSaving] = useState(false)
  const [savedPatch, setSavedPatch] = useState<DesktopConfigPatch | null>(null)

  // Prime the form from the sanitized config each time the dialog opens.
  useEffect(() => {
    if (!open) return
    let cancelled = false
    setLoaded(false)
    setProbe({ kind: 'idle' })
    setSavedPatch(null)
    void window.nontica.getConfig().then((cfg: PublicDesktopConfig) => {
      if (cancelled) return // closed and re-opened before the first read resolved
      setMode(cfg.mode === 'remote' ? 'remote' : 'local')
      setSavedMode(cfg.mode === 'remote' ? 'remote' : 'local')
      setRemoteUrl(cfg.remote_url)
      setHasHumanToken(cfg.has_human_token)
      setToken('')
      setLoaded(true)
    })
    return () => {
      cancelled = true
    }
  }, [open])

  const urlError = validateRemoteUrl(remoteUrl, mode)
  const canSave = loaded && urlError === null && !saving

  const handleProbe = (): void => {
    if (probe.kind === 'probing') return
    if (urlError !== null) return
    setProbe({ kind: 'probing' })
    void probeConnection(remoteUrl.trim(), token === '' ? null : token)
      .then((result) => {
        setProbe({ kind: 'done', result })
      })
      .catch(() => setProbe({ kind: 'done', result: 'unreachable' }))
  }

  const handleSave = (): void => {
    if (!canSave) return
    const patch: DesktopConfigPatch = {
      mode,
      remote_url: mode === 'remote' ? remoteUrl : '',
      // Empty token = keep the stored one (only remote mode offers the field;
      // a first-time set always comes through this dialog).
      ...(mode === 'remote' && token !== '' ? { human_token: token } : {}),
    }
    setSaving(true)
    void window.nontica
      .saveConfig(patch)
      .then((result: PublicDesktopConfig | null) => {
        if (result === null) {
          toast.error('保存失败：字段无效')
          return
        }
        setSavedPatch(patch)
        // saveConfig restarts the supervisor when the mode changed (local ↔
        // remote): the new server is already in use after this resolves.
        // A remote→remote address edit only re-emits status; a token change
        // still needs the explicit redial.
        const modeChanged = savedMode !== mode
        toast.success(
          modeChanged
            ? '已保存并已切换到' + (mode === 'remote' ? '远程' : '本地') + '模式'
            : mode === 'remote'
              ? '已保存。地址变化已即时生效；token 变更请点「重新连接」'
              : '已保存，重新连接后生效',
        )
        setSavedMode(mode)
      })
      .catch(() => toast.error('保存失败'))
      .finally(() => setSaving(false))
  }

  const handleReconnect = (): void => {
    void window.nontica
      .restart()
      .then(() => {
        setSavedPatch(null)
        onOpenChange(false)
        // The supervisor only re-emits the identical status in remote mode,
        // so the status edge in connectRealtime never fires — ask App for an
        // explicit redial instead (12-01-cold-start-persisted-workspace-init).
        requestRealtimeRedial()
      })
      .catch(() => toast.error('重新连接失败'))
  }

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title="连接设置"
      width="md"
      footer={
        <div className="flex items-center gap-2">
          {savedPatch !== null && (
            <Button variant="primary" size="sm" onClick={handleReconnect}>
              重新连接
            </Button>
          )}
          <Button variant="secondary" size="sm" onClick={() => onOpenChange(false)}>
            关闭
          </Button>
          <Button variant="primary" size="sm" loading={saving} disabled={!canSave} onClick={handleSave}>
            保存
          </Button>
        </div>
      }
    >
      <div className="space-y-4">
        {savedPatch !== null && (
          <Banner tone="info">已保存，重新连接后生效。确认无误后点击「重新连接」。</Banner>
        )}

        <FormField label="模式" htmlFor="conn-mode">
          <Select
            id="conn-mode"
            value={mode}
            onValueChange={(v) => {
              setMode(v === 'remote' ? 'remote' : 'local')
              setProbe({ kind: 'idle' })
              setSavedPatch(null)
            }}
          >
            <SelectItem value="local">本机托管</SelectItem>
            <SelectItem value="remote">远程客户端</SelectItem>
          </Select>
        </FormField>

        {mode === 'remote' && (
          <>
            <FormField label="server 地址" htmlFor="conn-remote-url" required error={urlError ?? undefined}>
              <Input
                id="conn-remote-url"
                value={remoteUrl}
                onChange={(e) => setRemoteUrl(e.target.value)}
                placeholder="http://10.147.17.1:8080"
              />
            </FormField>

            <FormField
              label="human token"
              htmlFor="conn-token"
              hint={hasHumanToken ? '已设置，留空保持不变' : '未设置'}
            >
              <Input
                id="conn-token"
                type="password"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder={hasHumanToken ? '已设置，留空保持不变' : '未设置'}
              />
            </FormField>

            <div className="flex items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                loading={probe.kind === 'probing'}
                disabled={urlError !== null || remoteUrl.trim() === ''}
                onClick={handleProbe}
              >
                测试连接
              </Button>
              {probe.kind === 'done' && (
                <Banner tone={probe.result === 'ok' ? 'info' : probe.result === 'unauthorized' ? 'warning' : 'danger'} className="flex-1">
                  {PROBE_COPY[probe.result]}
                </Banner>
              )}
            </div>
          </>
        )}

        {mode === 'local' && (
          <p className="text-sm text-fg-muted">
            本机托管模式将自动启动 migrate / server / daemon，配置请直接编辑 ~/.nontica/desktop.json。
          </p>
        )}
      </div>
    </AppDialog>
  )
}
