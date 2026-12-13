// Preload: the ONLY bridge between main and renderer. Exposes a minimal,
// validated whitelist on window.nontica; the renderer never touches
// ipcRenderer or Node.

import { contextBridge, ipcRenderer, webUtils } from 'electron'
import type { FileFilter } from 'electron'

import type {
  SupervisorStatus,
  PublicDesktopConfig,
  DesktopConfigPatch,
  LogLine,
  ReadFileResult,
  ImageContentResult,
  ResolvedTheme,
} from '../shared/types'

export interface NonticaBridge {
  getStatus(): Promise<SupervisorStatus>
  onStatus(cb: (status: SupervisorStatus) => void): () => void
  restart(): Promise<void>
  quit(): void
  selectDirectory(defaultPath?: string): Promise<string | null>
  /** Multi-file picker. `filters` (12-13-conversation-attachments) narrows it
   *  to image extensions for the composer's「选择图片」; omit for any file. */
  selectFiles(defaultPath?: string, filters?: FileFilter[]): Promise<string[]>
  /** Read one file as base64. `maxBytes` defaults to 1 MiB; the composer
   *  passes MAX_IMAGE_BYTES (5 MiB) for image attachments. */
  readFileBase64(path: string, maxBytes?: number): Promise<ReadFileResult>
  /** The clipboard's bitmap as base64 PNG (12-13-conversation-attachments);
   *  null when the clipboard holds no image. The renderer is sandboxed and
   *  cannot reach `clipboard`, so this is the only way to paste a screenshot. */
  readClipboardImage(): Promise<ImageContentResult | null>
  /** Read one historical attachment image: `<cwd>/.nontica/context/<taskId>/<path>`.
   *  null when the file is gone (the bubble degrades to a file chip); a path
   *  that escapes the task directory is rejected by main. */
  readContextImage(args: { cwd: string; taskId: string; path: string }): Promise<ImageContentResult | null>
  /** Absolute path of a File object received in a drag-and-drop handler.
   *  Electron ≥ 32 removed File.path; webUtils.getPathForFile is the only
   *  way, and it is only reachable from the preload context. */
  pathForDroppedFile(file: File): string
  getConfig(): Promise<PublicDesktopConfig>
  saveConfig(patch: DesktopConfigPatch): Promise<PublicDesktopConfig | null>
  readLog(tail?: number): Promise<LogLine[]>
  /** Report the renderer's resolved theme so main can recolor the window
   *  controls overlay (12-05-integrated-titlebar; no-op on mac). */
  setTheme(theme: ResolvedTheme): Promise<void>
  /** `process.platform` from the sandboxed preload — available from the
   *  first frame (shell/renderer preload_utils SetProcessProperties). */
  readonly platform: string
}

const bridge: NonticaBridge = {
  getStatus: () => ipcRenderer.invoke('nontica:getStatus'),
  onStatus: (cb) => {
    const listener = (_event: unknown, status: SupervisorStatus): void => cb(status)
    ipcRenderer.on('nontica:status', listener)
    return () => {
      ipcRenderer.removeListener('nontica:status', listener)
    }
  },
  restart: () => ipcRenderer.invoke('nontica:restart'),
  quit: () => {
    void ipcRenderer.invoke('nontica:quit')
  },
  selectDirectory: (defaultPath?: string) => ipcRenderer.invoke('nontica:selectDirectory', defaultPath),
  selectFiles: (defaultPath?: string, filters?: FileFilter[]) =>
    ipcRenderer.invoke('nontica:selectFiles', defaultPath, filters),
  readFileBase64: (path: string, maxBytes?: number) => ipcRenderer.invoke('nontica:readFileBase64', path, maxBytes),
  readClipboardImage: () => ipcRenderer.invoke('nontica:readClipboardImage'),
  readContextImage: (args: { cwd: string; taskId: string; path: string }) =>
    ipcRenderer.invoke('nontica:readContextImage', args),
  pathForDroppedFile: (file: File) => {
    try {
      return webUtils.getPathForFile(file)
    } catch {
      return ''
    }
  },
  getConfig: () => ipcRenderer.invoke('nontica:getConfig'),
  saveConfig: (patch: DesktopConfigPatch) => ipcRenderer.invoke('nontica:saveConfig', patch),
  readLog: (tail?: number) => ipcRenderer.invoke('nontica:readLog', tail),
  setTheme: (theme: ResolvedTheme) => ipcRenderer.invoke('nontica:setTheme', theme),
  platform: process.platform,
}

contextBridge.exposeInMainWorld('nontica', bridge)
