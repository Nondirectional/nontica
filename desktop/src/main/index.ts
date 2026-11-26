// Main process entry: single-instance lock, window, tray, supervisor, IPC.

import { app, BrowserWindow } from 'electron'
import { join } from 'node:path'

import { Supervisor } from './supervisor'
import { AppLog } from './log'
import {
  createWindow,
  createTray,
  focusWindow,
  installAppMenu,
  quitGracefully,
  rendererIndexPath,
  isQuitting,
  setQuitting,
} from './tray'
import { registerIpc } from './ipc'

// Single instance: a second launch just exits (the first instance's
// 'second-instance' handler focuses its window).
if (!app.requestSingleInstanceLock()) {
  app.quit()
} else {
  void main()
}

async function main(): Promise<void> {
  const log = new AppLog()

  app.on('second-instance', () => focusWindow())
  app.on('window-all-closed', () => {
    // D7: stay alive in the tray even with the window closed (Linux default
    // would quit; override explicitly).
  })

  await app.whenReady()
  installAppMenu()

  function broadcastStatus(): void {
    for (const win of BrowserWindow.getAllWindows()) {
      if (!win.isDestroyed()) {
        win.webContents.send('nontica:status', supervisor.getStatus())
      }
    }
  }

  const supervisor = new Supervisor({ onStatus: broadcastStatus, log })

  async function restartServices(): Promise<void> {
    await supervisor.restart(app.isPackaged, process.resourcesPath, app.getAppPath())
  }

  const quit = (): Promise<void> => {
    quitGracefully(async () => {
      await supervisor.killAll()
    })
    return Promise.resolve()
  }

  registerIpc(supervisor, log, () => BrowserWindow.getAllWindows()[0] ?? null, restartServices, quit)

  createTray({
    showStatus: () => focusWindow(),
    restartServices,
    quitApp: quit,
  })

  app.on('before-quit', (event) => {
    if (!isQuitting()) {
      event.preventDefault()
      quit()
    }
  })

  app.on('activate', () => focusWindow())

  // Renderer URL for dev (electron-vite sets ELECTRON_RENDERER_URL).
  const rendererUrl = process.env.ELECTRON_RENDERER_URL ?? null
  createWindow(join(__dirname, '../preload/index.cjs'), rendererUrl, rendererIndexPath())

  await supervisor.start(app.isPackaged, process.resourcesPath, app.getAppPath())

  log.app('nontica desktop 已启动')
}

// Mark quitting on session teardown so the close-handler stays consistent.
app.on('will-quit', () => {
  setQuitting(true)
})
