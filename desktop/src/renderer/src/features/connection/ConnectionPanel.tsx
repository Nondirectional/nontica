// Connection panel (设置页右侧详情, 12-10-settings-master-detail): the old
// ConnectionSettings dialog re-homed as an embedded page panel — mode /
// remote server URL / human token, local daemon providers and Codex
// executable, connection probe, save. It is mounted by
// SettingsPage with NO props; every mount (= entering the 设置页) re-reads
// window.nontica.getConfig() and re-primes the form, so unsaved edits are
// lost on leaving — the same "reload on every open" behavior the dialog had.
// Save writes via saveConfig(); apply happens on the next "重新连接"
// (window.nontica.restart() + requestRealtimeRedial()), never mid-session.
// There is no 关闭 button: leaving the page = switching to another view.

import { useEffect, useState } from 'react'
import { Banner, Button, Checkbox, FormField, Input, Select, SelectItem, useToast } from '@non/ui'
import { probeConnection, validateRemoteUrl } from './probe-connection'
import { requestRealtimeRedial } from '../../realtime/ws'
import { useAlive } from '../shared/useAlive'
import type { ProbeResult } from './probe-connection'
import { DESKTOP_PROVIDERS, parseDesktopProviders } from '../../../../shared/types'
import type { DesktopConfigPatch, DesktopMode, DesktopProvider, PublicDesktopConfig } from '../../../../shared/types'

type ProbeState =
  | { kind: 'idle' }
  | { kind: 'probing' }
  | { kind: 'done'; result: ProbeResult }

const PROBE_COPY: Record<ProbeResult, string> = {
  ok: '连接成功，token 有效',
  unauthorized: '服务器可达，但 token 无效',
  unreachable: '无法连接到该地址（网络不可达或被浏览器策略拦截）',
}

const PROVIDER_COPY: Record<DesktopProvider, string> = {
  pi: 'Pi',
  codex: 'Codex',
}

function storedProviders(value: unknown): DesktopProvider[] {
  return value === undefined ? ['pi'] : parseDesktopProviders(value) ?? []
}

function storedCodexExecutable(value: unknown): string {
  return typeof value === 'string' && value.trim() !== '' ? value.trim() : 'codex'
}

export function ConnectionPanel() {
  const toast = useToast()

  const [mode, setMode] = useState<DesktopMode>('local')
  // savedMode 是「上次已知的服务模式」：载入时取自配置，保存成功后就地
  // 更新。saveConfig 若发现保存的 mode 与它不同（local ↔ remote）会自行
  // 重启 supervisor；toast 文案也靠它判断是否发生了模式切换。
  const [savedMode, setSavedMode] = useState<DesktopMode>('local')
  const [remoteUrl, setRemoteUrl] = useState('')
  const [savedUrl, setSavedUrl] = useState('')
  const [token, setToken] = useState('')
  const [hasHumanToken, setHasHumanToken] = useState(false)
  const [providers, setProviders] = useState<DesktopProvider[]>(['pi'])
  const [codexExecutable, setCodexExecutable] = useState('codex')
  const [loaded, setLoaded] = useState(false)
  const [probe, setProbe] = useState<ProbeState>({ kind: 'idle' })
  const [saving, setSaving] = useState(false)
  const [savedPatch, setSavedPatch] = useState<DesktopConfigPatch | null>(null)

  // 卸载后到达的请求结果一律丢弃（约定见 useAlive.ts）：弹窗时代本组件常驻
  // 不卸载，现在每次离开设置页都会卸载。toast 与 requestRealtimeRedial 是
  // 刻意的例外，不进守卫。
  const alive = useAlive()

  // Prime the form from the sanitized config on mount. This component is
  // remounted every time the 设置页 opens (SettingsPage renders it fresh),
  // so [] runs the read exactly once per entry — same "re-prime on open"
  // behavior as the dialog era. The cancelled guard stays: under StrictMode's
  // double-invoke a stale response must not write state.
  useEffect(() => {
    let cancelled = false
    void window.nontica.getConfig().then((cfg: PublicDesktopConfig) => {
      if (cancelled) return // unmounted before the first read resolved
      setMode(cfg.mode === 'remote' ? 'remote' : 'local')
      setSavedMode(cfg.mode === 'remote' ? 'remote' : 'local')
      setRemoteUrl(cfg.remote_url)
      setSavedUrl(cfg.remote_url)
      setHasHumanToken(cfg.has_human_token)
      setToken('')
      setProviders(storedProviders(cfg.providers))
      setCodexExecutable(storedCodexExecutable(cfg.codex_executable))
      setLoaded(true)
    })
    return () => {
      cancelled = true
    }
  }, [])

  const tokenHint = mode === 'local' && savedMode === 'remote'
    ? '留空恢复本机令牌'
    : mode === 'remote' && (savedMode !== mode || remoteUrl.trim().replace(/\/+$/, '') !== savedUrl)
      ? '新地址不会沿用原令牌，请按需填写'
      : hasHumanToken ? '已设置，留空保持不变' : '未设置'
  const urlError = validateRemoteUrl(remoteUrl, mode)
  const providersError =
    loaded && mode === 'local' && providers.length === 0 ? '请至少启用一个执行引擎' : undefined
  const codexExecutableError =
    loaded && mode === 'local' && providers.includes('codex') && codexExecutable.trim() === ''
      ? '请填写 Codex 可执行文件'
      : undefined
  const canSave =
    loaded && urlError === null && providersError === undefined && codexExecutableError === undefined && !saving

  const handleProbe = (): void => {
    if (probe.kind === 'probing') return
    if (urlError !== null) return
    setProbe({ kind: 'probing' })
    void probeConnection(remoteUrl.trim(), token === '' ? null : token)
      .then((result) => {
        if (!alive.current) return
        setProbe({ kind: 'done', result })
      })
      .catch(() => {
        if (alive.current) setProbe({ kind: 'done', result: 'unreachable' })
      })
  }

  const handleSave = (): void => {
    if (!canSave) return
    const patch: DesktopConfigPatch = {
      mode,
      remote_url: mode === 'remote' ? remoteUrl : '',
      // The main process keeps credentials scoped to the saved target.
      ...(token.trim() !== '' ? { human_token: token.trim() } : {}),
      // 远程模式不覆盖本机 daemon 的引擎配置；切回本机时沿用当前表单值。
      ...(mode === 'local'
        ? {
            providers: [...providers],
            ...(codexExecutable.trim() !== '' ? { codex_executable: codexExecutable.trim() } : {}),
          }
        : {}),
    }
    setSaving(true)
    void window.nontica
      .saveConfig(patch)
      .then((result: PublicDesktopConfig | null) => {
        // toast 是全局的：先于存活守卫发出，用户已切走也该知道结果。
        if (result === null) {
          toast.error('保存失败：字段无效')
          return
        }
        const modeChanged = savedMode !== mode
        toast.success(
          modeChanged
            ? '已保存并已切换到' + (mode === 'remote' ? '远程' : '本地') + '模式'
            : mode === 'remote'
              ? '已保存。地址变化已即时生效；token 变更请点「重新连接」'
              : '已保存，重新连接后生效',
        )
        // 以下都是面板局部状态：卸载后没有意义。
        if (!alive.current) return
        setSavedPatch(patch)
        // saveConfig restarts the supervisor when the mode changed (local ↔
        // remote): the new server is already in use after this resolves.
        // A remote→remote address edit only re-emits status; a token change
        // still needs the explicit redial.
        setSavedMode(mode)
        setSavedUrl(result.remote_url)
        setHasHumanToken(result.has_human_token)
        setToken('')
        if (mode === 'local') {
          setProviders(storedProviders(result.providers))
          setCodexExecutable(storedCodexExecutable(result.codex_executable))
        }
      })
      .catch(() => toast.error('保存失败'))
      .finally(() => {
        if (alive.current) setSaving(false)
      })
  }

  const handleReconnect = (): void => {
    void window.nontica
      .restart()
      .then(() => {
        if (alive.current) setSavedPatch(null)
        // No dialog to close any more: leaving the page is the user's next
        // navigation. The supervisor only re-emits the identical status in
        // remote mode, so the status edge in connectRealtime never fires —
        // ask App for an explicit redial instead
        // (12-01-cold-start-persisted-workspace-init).
        requestRealtimeRedial()
      })
      .catch(() => toast.error('重新连接失败'))
  }

  const handleProviderChange = (provider: DesktopProvider, checked: boolean): void => {
    setProviders((current) =>
      DESKTOP_PROVIDERS.filter((candidate) =>
        candidate === provider ? checked : current.includes(candidate),
      ),
    )
    setSavedPatch(null)
  }

  // 三段式内嵌面板（对齐 AgentForm / PanelHeader：头部 h-12 与折叠条同高，
  // 字段区独立滚动容器 max-w-3xl，底部动作条收尾）——不再是 dialog。
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* 头部标题：与 PanelHeader / AgentForm 头部同高同内边距，与折叠条
          （也由 PanelHeader 渲染）对齐。 */}
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
        <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">连接</h2>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
          {savedPatch !== null && (
            <Banner tone="info">已保存，重新连接后生效。确认无误后点击「重新连接」。</Banner>
          )}

          <FormField label="模式" htmlFor="conn-mode">
            <Select
              id="conn-mode"
              value={mode}
              onValueChange={(v) => {
                setMode(v === 'remote' ? 'remote' : 'local')
                setToken('')
                setProbe({ kind: 'idle' })
                setSavedPatch(null)
              }}
            >
              <SelectItem value="local">本机托管</SelectItem>
              <SelectItem value="remote">远程客户端</SelectItem>
            </Select>
          </FormField>

          <FormField
            label="human token"
            htmlFor="conn-token"
            hint={tokenHint}
          >
            <Input
              id="conn-token"
              type="password"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              placeholder={tokenHint}
            />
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
            <>
              <FormField label="执行引擎" error={providersError}>
                <div className="flex flex-wrap items-center gap-6">
                  {DESKTOP_PROVIDERS.map((provider) => (
                    <div key={provider} className="flex items-center gap-2">
                      <Checkbox
                        id={`conn-provider-${provider}`}
                        aria-label={PROVIDER_COPY[provider]}
                        checked={providers.includes(provider)}
                        onCheckedChange={(checked) => handleProviderChange(provider, checked === true)}
                      />
                      <label htmlFor={`conn-provider-${provider}`} className="text-sm text-fg">
                        {PROVIDER_COPY[provider]}
                      </label>
                    </div>
                  ))}
                </div>
              </FormField>

              {providers.includes('codex') && (
                <FormField
                  label="Codex 可执行文件"
                  htmlFor="conn-codex-executable"
                  required
                  error={codexExecutableError}
                  hint="默认从 PATH 调用 codex；仅启用 Codex 时不会探测或启动 Pi。"
                >
                  <Input
                    id="conn-codex-executable"
                    value={codexExecutable}
                    onChange={(e) => {
                      setCodexExecutable(e.target.value)
                      setSavedPatch(null)
                    }}
                    placeholder="codex"
                  />
                </FormField>
              )}

              <Banner tone="info">
                <div className="space-y-1">
                  <p>
                    本机托管模式将自动启动 migrate / server / daemon。daemon
                    配置中的凭据只有 daemon_token，桌面 human_token 不会传给 daemon。
                  </p>
                  <p>
                    Codex 使用执行机本地登录，Pi 使用本机 Pi 配置；账号凭据不会经桌面复制。启用 Codex 或内置管理工具时，请设置 human token，并确保
                    HUMAN_TOKEN 与 DAEMON_TOKEN 不同且非空。
                  </p>
                </div>
              </Banner>
            </>
          )}
        </div>
      </div>
      {/* 底部动作条（原 dialog footer 原样搬入，仅删掉「关闭」——内嵌页面
          没有「关闭」语义，离开设置页 = 切到别的视图）。 */}
      <div className="flex h-12 shrink-0 items-center justify-end gap-2 border-t border-border px-4">
        {savedPatch !== null && (
          <Button variant="primary" size="sm" onClick={handleReconnect}>
            重新连接
          </Button>
        )}
        <Button variant="primary" size="sm" loading={saving} disabled={!canSave} onClick={handleSave}>
          保存
        </Button>
      </div>
    </div>
  )
}
