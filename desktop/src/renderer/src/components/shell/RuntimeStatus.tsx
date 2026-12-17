import { useState } from 'react'
import { AppDialog, Button, StatusDot } from '@non/ui'
import { useRuntimes } from '../../store/hooks'
import { modelSelector, runtimeLabel } from '../../features/agents/model-options'
import { CODEX_PERMISSION_NOTICE, runtimeHint, runtimeReady } from '../../features/agents/runtime-hints'

/** Keep reading the live WS catalog while the dialog is open. */
export function RuntimeStatus() {
  const [open, setOpen] = useState(false)
  const runtimes = useRuntimes()
  const online = runtimes.filter((rt) => rt.status === 'online').length
  return (
    <>
      <Button variant="ghost" size="sm" aria-label="查看运行时" onClick={() => setOpen(true)}>
        <StatusDot state={online ? 'on' : 'off'} label={online ? 'runtime 在线' : 'runtime 离线'} />
        运行时 {online}/{runtimes.length}
      </Button>
      <AppDialog open={open} onOpenChange={setOpen} title="执行机与运行时">
        <div className="max-h-[60vh] space-y-3 overflow-y-auto text-sm">
          {runtimes.length === 0 && <p className="text-fg-muted">暂无已注册的运行时。请检查连接和执行机配置。</p>}
          {runtimes.some((rt) => rt.provider === 'codex') && (
            <p className="text-xs text-fg-muted">{CODEX_PERMISSION_NOTICE}</p>
          )}
          {runtimes.map((rt) => (
            <section key={rt.id} className="space-y-1 rounded-md border border-border p-3">
              <div className="flex items-center justify-between gap-2">
                <strong className="min-w-0 break-all">{runtimeLabel(rt)}</strong>
                <span className="shrink-0 text-xs text-fg-muted">
                  {runtimeReady(rt) ? '在线' : rt.status === 'online' ? '在线，暂不可用' : '离线'}
                </span>
              </div>
              <p className="break-all text-xs text-fg-subtle">
                {rt.id} · CLI {rt.cli_version || '未知'} · daemon {rt.daemon_version || '未知'}
              </p>
              <p className="text-xs text-fg-muted">{runtimeHint(rt)}</p>
              <details>
                <summary className="cursor-pointer text-xs">模型目录（{rt.models?.length ?? 0}）</summary>
                <ul className="mt-1 space-y-1 break-all text-xs text-fg-muted">
                  {rt.models?.map((m) => (
                    <li key={modelSelector(m, rt.provider)}>
                      {modelSelector(m, rt.provider)}{m.default && ' · 默认'}
                      {m.input?.includes('image') && ' · 支持图片'}
                      {m.thinking_levels && ` · 推理强度 ${m.thinking_levels.join(' / ') || '仅默认'}`}
                    </li>
                  ))}
                </ul>
              </details>
            </section>
          ))}
        </div>
      </AppDialog>
    </>
  )
}
