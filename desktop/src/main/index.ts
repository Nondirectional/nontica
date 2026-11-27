// Main process entry: single-instance lock, window, tray, supervisor, IPC.

import { app, BrowserWindow } from 'electron'
import { join } from 'node:path'

import { Supervisor } from './supervisor'
import { AppLog } from './log'
import {
  createWindow,
  createTray,
  updateTrayMenu,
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
    const status = supervisor.getStatus()
    for (const win of BrowserWindow.getAllWindows()) {
      if (!win.isDestroyed()) {
        win.webContents.send('nontica:status', status)
      }
    }
    // The tray label depends on the mode; rebuild it on every status push.
    updateTrayMenu()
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
    isRemote: () => supervisor.isRemote,
  })

  app.on('before-quit', (event) => {
    if (!isQuitting()) {
      event.preventDefault()
      quit()
    }
  })

  app.on('activate', () => focusWindow())

  // Start the supervisor BEFORE the window exists: the renderer builds its
  // realtime client from its very first getStatus(), and until start() has
  // loaded desktop.json that answer is the built-in default (local hosting,
  // loopback). A remote client would briefly dial 127.0.0.1 and retarget.
  // In remote mode start() only reads the config, so this costs nothing.
  await supervisor.start(app.isPackaged, process.resourcesPath, app.getAppPath())

  // Renderer URL for dev (electron-vite sets ELECTRON_RENDERER_URL).
  const rendererUrl = process.env.ELECTRON_RENDERER_URL ?? null
  createWindow(join(__dirname, '../preload/index.cjs'), rendererUrl, rendererIndexPath())

  log.app('nontica desktop 已启动')
}

// Mark quitting on session teardown so the close-handler stays consistent.
app.on('will-quit', () => {
  setQuitting(true)
})
