// IPC channel registration (main side). The preload script exposes the same
// names through contextBridge; sender validation rejects frames that are not
// our window (file:// packaged, dev-server loopback origin).

import { ipcMain, dialog } from 'electron'
import type { BrowserWindow } from 'electron'
import { readFile, stat } from 'node:fs/promises'

import type { SupervisorStatus, PublicDesktopConfig, DesktopConfigPatch, LogLine, ReadFileResult } from '../shared/types'
import { MAX_CONTEXT_FILE_BYTES } from '../shared/types'
import type { Supervisor } from './supervisor'
import type { AppLog } from './log'
import { isResolvedTheme, overlayOptions } from './window-options'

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

  // Multi-file picker for task context attachments. Returns [] on cancel.
  ipcMain.handle('nontica:selectFiles', async (_e, defaultPath: unknown): Promise<string[]> => {
    const win = getWindow()
    if (!guard(win)) return []
    const opts: Electron.OpenDialogOptions = { properties: ['openFile', 'multiSelections'] }
    if (typeof defaultPath === 'string' && defaultPath) opts.defaultPath = defaultPath
    const result = await dialog.showOpenDialog(opts)
    return result.canceled ? [] : result.filePaths
  })

  // Reads one file as base64 for POST /api/tasks context_files. The renderer
  // is sandboxed and cannot touch the filesystem, so bytes cross IPC here.
  // The size cap is enforced with stat() *before* reading so an oversized
  // file is never buffered; errors are thrown and surface verbatim in the
  // renderer as the rejected invoke promise.
  ipcMain.handle('nontica:readFileBase64', async (_e, path: unknown): Promise<ReadFileResult> => {
    const win = getWindow()
    if (!guard(win)) throw new Error('readFileBase64: sender not allowed')
    if (typeof path !== 'string' || path === '') throw new Error('readFileBase64: path must be a non-empty string')
    const info = await stat(path).catch((err: unknown) => {
      throw new Error(`读取 ${path} 失败: ${err instanceof Error ? err.message : String(err)}`)
    })
    if (!info.isFile()) throw new Error(`${path} 不是文件`)
    if (info.size > MAX_CONTEXT_FILE_BYTES) throw new Error(`${path} 超过 1 MiB`)
    const contentBase64 = await readFile(path).catch((err: unknown) => {
      throw new Error(`读取 ${path} 失败: ${err instanceof Error ? err.message : String(err)}`)
    })
    return { path, size: info.size, contentBase64: contentBase64.toString('base64') }
  })

  ipcMain.handle('nontica:restart', async (): Promise<void> => {
    if (!guard(getWindow())) return
    await restartServices()
  })

  ipcMain.handle('nontica:quit', async (): Promise<void> => {
    if (!guard(getWindow())) return
    await quitApp()
  })

  // Renderer's resolved theme → window-button overlay colors (12-05).
  // mac has no system-drawn overlay colors; ignored there.
  ipcMain.handle('nontica:setTheme', (_e, theme: unknown): void => {
    if (!guard(getWindow())) return
    if (!isResolvedTheme(theme)) return
    const win = getWindow()
    if (win && process.platform !== 'darwin') win.setTitleBarOverlay(overlayOptions(theme))
  })
}

/** Names exposed on window.nontica by the preload script. */
export const IPC_CHANNELS = [
  'getStatus',
  'onStatus',
  'restart',
  'quit',
  'selectDirectory',
  'selectFiles',
  'readFileBase64',
  'getConfig',
  'saveConfig',
  'readLog',
  'setTheme',
] as const
