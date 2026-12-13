// IPC channel registration (main side). The preload script exposes the same
// names through contextBridge; sender validation rejects frames that are not
// our window (file:// packaged, dev-server loopback origin).

import { ipcMain, dialog, clipboard, nativeImage } from 'electron'
import type { BrowserWindow } from 'electron'
import { readFile, stat } from 'node:fs/promises'

import type {
  SupervisorStatus,
  PublicDesktopConfig,
  DesktopConfigPatch,
  LogLine,
  ReadFileResult,
  ImageContentResult,
} from '../shared/types'
import { MAX_CONTEXT_FILE_BYTES, MAX_IMAGE_BYTES, humanByteCap } from '../shared/types'
import type { Supervisor } from './supervisor'
import type { AppLog } from './log'
import { resolveContextImagePath } from './context-image'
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
  // `filters` (12-13-conversation-attachments) narrows the dialog to one kind
  // of file: the composer's「选择图片」passes the image extensions so the OS
  // picker greys every non-image out,「选择文件」passes nothing (= all files).
  ipcMain.handle('nontica:selectFiles', async (_e, defaultPath: unknown, filters: unknown): Promise<string[]> => {
    const win = getWindow()
    if (!guard(win)) return []
    const opts: Electron.OpenDialogOptions = { properties: ['openFile', 'multiSelections'] }
    if (typeof defaultPath === 'string' && defaultPath) opts.defaultPath = defaultPath
    if (Array.isArray(filters) && filters.length > 0) opts.filters = filters as Electron.FileFilter[]
    const result = await dialog.showOpenDialog(opts)
    return result.canceled ? [] : result.filePaths
  })

  // Reads one file as base64 for POST /api/tasks context_files. The renderer
  // is sandboxed and cannot touch the filesystem, so bytes cross IPC here.
  // The size cap is enforced with stat() *before* reading so an oversized
  // file is never buffered; errors are thrown and surface verbatim in the
  // renderer as the rejected invoke promise.
  // `maxBytes` (12-13-conversation-attachments) lets the caller pick the cap:
  // images are allowed 5 MiB (MAX_IMAGE_BYTES), everything else 1 MiB. A
  // caller that omits it keeps the plain-file behaviour.
  ipcMain.handle('nontica:readFileBase64', async (_e, path: unknown, maxBytes: unknown): Promise<ReadFileResult> => {
    const win = getWindow()
    if (!guard(win)) throw new Error('readFileBase64: sender not allowed')
    if (typeof path !== 'string' || path === '') throw new Error('readFileBase64: path must be a non-empty string')
    // The renderer picks the cap (image vs plain file); main clamps it to the
    // largest cap the server accepts for any attachment so a compromised
    // renderer cannot read an arbitrary-size file through this channel.
    const requested = typeof maxBytes === 'number' && Number.isFinite(maxBytes) && maxBytes > 0 ? maxBytes : MAX_CONTEXT_FILE_BYTES
    const cap = Math.min(requested, MAX_IMAGE_BYTES)
    const info = await stat(path).catch((err: unknown) => {
      throw new Error(`读取 ${path} 失败: ${err instanceof Error ? err.message : String(err)}`)
    })
    if (!info.isFile()) throw new Error(`${path} 不是文件`)
    if (info.size > cap) throw new Error(`${path} 超过 ${humanByteCap(cap)}`)
    const contentBase64 = await readFile(path).catch((err: unknown) => {
      throw new Error(`读取 ${path} 失败: ${err instanceof Error ? err.message : String(err)}`)
    })
    return { path, size: info.size, contentBase64: contentBase64.toString('base64') }
  })

  // 剪贴板位图 → base64 PNG（12-13-conversation-attachments）。renderer 在
  // sandbox 里拿不到 clipboard，所以「截图直接粘贴」这一条只能由 main 代读。
  // 剪贴板里没有图片时返回 null（不是错误：用户可能刚复制了文字），渲染端据此
  // 弹一个提示而不是报错。
  //
  // Electron 45 的 clipboard 是 W3C 形状的异步 API（read() → ClipboardItem[]，
  // getType() → Blob），同步的 readImage() 已经不在类型里了。剪贴板里可能是
  // TIFF / BMP / JPEG，所以统一用 nativeImage.createFromBuffer 解码后 toPNG()：
  // PNG 是 pi / 服务端白名单里最通用的一种，且必定带 alpha。
  ipcMain.handle('nontica:readClipboardImage', async (): Promise<ImageContentResult | null> => {
    if (!guard(getWindow())) return null
    const items = await clipboard.read().catch(() => [])
    for (const item of items) {
      const type = item.types.find((t: string) => t.startsWith('image/'))
      if (type === undefined) continue
      const data = await item.getType(type).catch(() => null)
      // getType 对非图片类型可能返回 ClipboardBookmark，只认 Blob。
      if (!(data instanceof Blob)) continue
      const image = nativeImage.createFromBuffer(Buffer.from(await data.arrayBuffer()))
      // 平台给了 image/* 但其实解不出图（拖影、坏数据）：试下一项。
      if (image.isEmpty()) continue
      return { contentBase64: image.toPNG().toString('base64'), mime: 'image/png' }
    }
    return null
  })

  // 读一条历史消息的图片（12-13-conversation-attachments）：气泡缩略图的数据
  // 源，路径形如 `<cwd>/.nontica/context/<taskId>/<path>`。路径校验在纯函数里
  // 做（context-image.ts），这里只负责 stat / 读字节：文件不存在 → null（气泡
  // 退化成文件 chip），超过图片上限 → 抛错（与 readFileBase64 同一套文案）。
  ipcMain.handle('nontica:readContextImage', async (_e, args: unknown): Promise<ImageContentResult | null> => {
    if (!guard(getWindow())) throw new Error('readContextImage: sender not allowed')
    const { cwd, taskId, path: relPath } = (args ?? {}) as { cwd?: unknown; taskId?: unknown; path?: unknown }
    const target = resolveContextImagePath(cwd, taskId, relPath)
    if (target === null) throw new Error('readContextImage: path escapes the task context directory')
    const info = await stat(target).catch(() => null)
    // 不存在（历史任务的文件被用户删了 / cwd 换了机器）= 可降级的事实，不是错误。
    if (info === null || !info.isFile()) return null
    if (info.size > MAX_IMAGE_BYTES) throw new Error(`${target} 超过 5 MiB`)
    const content = await readFile(target)
    // mime 留空：渲染端只把字节丢进 canvas 重编码成 JPEG data URL，不需要类型。
    return { contentBase64: content.toString('base64'), mime: '' }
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
  'readClipboardImage',
  'readContextImage',
  'getConfig',
  'saveConfig',
  'readLog',
  'setTheme',
] as const
