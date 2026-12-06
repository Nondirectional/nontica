// Preload: the ONLY bridge between main and renderer. Exposes a minimal,
// validated whitelist on window.nontica; the renderer never touches
// ipcRenderer or Node.

import { contextBridge, ipcRenderer, webUtils } from 'electron'

import type { SupervisorStatus, PublicDesktopConfig, DesktopConfigPatch, LogLine, ReadFileResult, ResolvedTheme } from '../shared/types'

export interface NonticaBridge {
  getStatus(): Promise<SupervisorStatus>
  onStatus(cb: (status: SupervisorStatus) => void): () => void
  restart(): Promise<void>
  quit(): void
  selectDirectory(defaultPath?: string): Promise<string | null>
  selectFiles(defaultPath?: string): Promise<string[]>
  readFileBase64(path: string): Promise<ReadFileResult>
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
  selectFiles: (defaultPath?: string) => ipcRenderer.invoke('nontica:selectFiles', defaultPath),
  readFileBase64: (path: string) => ipcRenderer.invoke('nontica:readFileBase64', path),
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
