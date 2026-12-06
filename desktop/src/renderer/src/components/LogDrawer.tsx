// Log drawer: tail of ~/.nontica/desktop.log fetched over IPC on open.

import { useEffect, useState } from 'react'
import { IconButton } from '@non/ui'
import { IconX } from '@non/ui'
import type { LogLine } from '../../../shared/types'

export function LogDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [lines, setLines] = useState<LogLine[]>([])

  useEffect(() => {
    if (!open) return
    let alive = true
    const load = (): void => {
      void window.nontica.readLog(200).then((ls: LogLine[]) => {
        if (alive) setLines(ls)
      })
    }
    load()
    const timer = setInterval(load, 2000)
    return () => {
      alive = false
      clearInterval(timer)
    }
  }, [open])

  if (!open) return null

  // top-10 bottom-0 (not inset-y-0): the drawer starts below the 40px
  // titlebar strip so its close button clears the WCO window buttons
  // (12-05-integrated-titlebar). Stays right-anchored.
  return (
    <div className="fixed bottom-0 right-0 top-10 z-40 flex w-[560px] max-w-full flex-col border-l border-border bg-bg shadow-lg">
      <div className="flex items-center justify-between border-b border-border px-4 py-2.5">
        <h2 className="text-sm font-medium">运行日志（最近 200 行）</h2>
        <IconButton aria-label="关闭日志" onClick={onClose}><IconX /></IconButton>
      </div>
      <div className="flex-1 overflow-auto px-4 py-3">
        {lines.length === 0 ? (
          <p className="text-sm text-fg-muted">暂无日志。</p>
        ) : (
          <pre className="whitespace-pre-wrap font-mono text-xs leading-relaxed">
            {lines.map((l, i) => (
              <div key={i}>
                <span className="text-fg-subtle">{l.prefix}</span> {l.text}
              </div>
            ))}
          </pre>
        )}
      </div>
      <div className="border-t border-border px-4 py-2 text-xs text-fg-subtle">
        完整日志：~/.nontica/desktop.log
      </div>
    </div>
  )
}
