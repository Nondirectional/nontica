// IPC channel registration (main side). The preload script exposes the same
// names through contextBridge; sender validation rejects frames that are not
// our window (file:// packaged, dev-server loopback origin).

import { ipcMain, dialog } from 'electron'
import type { BrowserWindow } from 'electron'

import type { SupervisorStatus, PublicDesktopConfig, DesktopConfigPatch, LogLine } from '../shared/types'
import type { Supervisor } from './supervisor'
import type { AppLog } from './log'

/** Allowed origins for renderer-initiated IPC. */
function senderAllowed(win: BrowserWindow | null): boolean {
  if (!win) return false
  const frame = win.webContents
  if (!frame) return false
  try {
    const origin = new URL(frame.getURL()).origin
    if (origin === 'file://') return true // packaged renderer
    const devUrl = process.env.ELECTRON_RENDERER_URL
    if (devUrl && origin === new URL(devUrl).origin) return true
    if (/^https?:\/\/(127\.0\.0\.1|localhost)(:\d+)?$/.test(origin)) return true
    return false
  } catch {
    return false
  }
}

function guard(win: BrowserWindow | null): boolean {
  return senderAllowed(win)
}

export function registerIpc(
  supervisor: Supervisor,
  log: AppLog,
  getWindow: () => BrowserWindow | null,
  restartServices: () => Promise<void>,
  quitApp: () => Promise<void>,
): void {
  ipcMain.handle('nontica:getStatus', (): SupervisorStatus => supervisor.getStatus())

  ipcMain.handle('nontica:getConfig', (): PublicDesktopConfig => supervisor.getConfig())

  ipcMain.handle('nontica:saveConfig', async (_e, patch: unknown): Promise<PublicDesktopConfig | null> => {
    if (!guard(getWindow())) return null
    return supervisor.saveConfig(patch as DesktopConfigPatch)
  })

  ipcMain.handle('nontica:readLog', (_e, tail: unknown): LogLine[] => {
    const n = typeof tail === 'number' && Number.isFinite(tail) ? Math.min(Math.max(Math.trunc(tail), 1), 500) : 200
    return log.tail(n)
  })

  ipcMain.handle('nontica:selectDirectory', async (_e, defaultPath: unknown): Promise<string | null> => {
    const win = getWindow()
    if (!guard(win)) return null
    const opts: Electron.OpenDialogOptions = { properties: ['openDirectory'] }
    if (typeof defaultPath === 'string' && defaultPath) opts.defaultPath = defaultPath
    const result = await dialog.showOpenDialog(opts)
    return result.canceled || result.filePaths.length === 0 ? null : result.filePaths[0]
  })

  ipcMain.handle('nontica:restart', async (): Promise<void> => {
    if (!guard(getWindow())) return
    await restartServices()
  })

  ipcMain.handle('nontica:quit', async (): Promise<void> => {
    if (!guard(getWindow())) return
    await quitApp()
  })
}

/** Names exposed on window.nontica by the preload script. */
export const IPC_CHANNELS = [
  'getStatus',
  'onStatus',
  'restart',
  'quit',
  'selectDirectory',
  'getConfig',
  'saveConfig',
  'readLog',
] as const
