// Preload: the ONLY bridge between main and renderer. Exposes a minimal,
// validated whitelist on window.nontica; the renderer never touches
// ipcRenderer or Node.

import { contextBridge, ipcRenderer } from 'electron'

import type { SupervisorStatus, PublicDesktopConfig, DesktopConfigPatch, LogLine } from '../shared/types'

export interface NonticaBridge {
  getStatus(): Promise<SupervisorStatus>
  onStatus(cb: (status: SupervisorStatus) => void): () => void
  restart(): Promise<void>
  quit(): void
  selectDirectory(defaultPath?: string): Promise<string | null>
  getConfig(): Promise<PublicDesktopConfig>
  saveConfig(patch: DesktopConfigPatch): Promise<PublicDesktopConfig | null>
  readLog(tail?: number): Promise<LogLine[]>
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
  getConfig: () => ipcRenderer.invoke('nontica:getConfig'),
  saveConfig: (patch: DesktopConfigPatch) => ipcRenderer.invoke('nontica:saveConfig', patch),
  readLog: (tail?: number) => ipcRenderer.invoke('nontica:readLog', tail),
}

contextBridge.exposeInMainWorld('nontica', bridge)
