// Window + tray + single-instance lock + quit sequence (design §4.5, D7).
//
// Closing the window hides it; only the tray "退出" (or OS session end via
// before-quit) stops daemon/server and quits the app.

import { app, BrowserWindow, Tray, Menu, nativeImage, dialog } from 'electron'
import { join } from 'node:path'

import { overlayOptions, titleBarOptions } from './window-options'

/** 16x16 one-pixel-frame PNG, base64 — no external asset needed. */
const TRAY_PNG_16 = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAYAAAAf8/9cAAAAK0lEQVR4nGNgGAWjYBSMAvE/' +
    'g2EQjIIK//8zMv7/DAwMjIAAJiYmPkig4jQAAGloAw0bM32nAAAAAElFTkSuQmCC',
  'base64',
)

export interface WindowHooks {
  showStatus(): void
  restartServices(): Promise<void>
  quitApp(): Promise<void>
  /** True in remote-client mode: the tray offers 重新连接 instead of 重启服务. */
  isRemote(): boolean
}

let tray: Tray | null = null
let trayHooks: WindowHooks | null = null
let win: BrowserWindow | null = null
let quitting = false

export function setQuitting(v: boolean): void {
  quitting = v
}

export function isQuitting(): boolean {
  return quitting
}

export function getWindow(): BrowserWindow | null {
  return win
}

/** Single-instance lock. Returns false when another instance is running. */
export function requestSingleInstance(onSecondLaunch: () => void): boolean {
  const got = app.requestSingleInstanceLock()
  if (!got) return true // caller exits immediately
  app.on('second-instance', onSecondLaunch)
  return true
}

export function createWindow(preloadPath: string, rendererUrl: string | null, rendererFile: string): BrowserWindow {
  win = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 960,
    minHeight: 600,
    show: false,
    backgroundColor: '#00000000',
    title: 'nontica',
    // The app menu must not occupy a row under the hidden system titlebar
    // (R6): auto-hidden on linux/win32, Alt summons it.
    autoHideMenuBar: true,
    // Integrated titlebar (12-05): content extends into the titlebar area;
    // WindowToolbar is the only top strip. Not `frame: false` — that would
    // drop system shadows / animations / edge resizing.
    ...titleBarOptions(process.platform),
    webPreferences: {
      preload: preloadPath,
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      spellcheck: false,
    },
  })

  // First-frame overlay colors (PRD A7): mac keeps native traffic lights
  // (titleBarOverlay carries only height there); the renderer's setTheme
  // takes over on any theme change.
  if (process.platform !== 'darwin') win.setTitleBarOverlay(overlayOptions('light'))

  win.once('ready-to-show', () => win?.show())
  if (rendererUrl) {
    void win.loadURL(rendererUrl)
  } else {
    void win.loadFile(rendererFile)
  }

  // D7: closing only hides; tray exit is the real quit.
  win.on('close', (event) => {
    if (!quitting) {
      event.preventDefault()
      win?.hide()
    }
  })
  win.on('closed', () => {
    win = null
  })

  return win
}

export function focusWindow(): void {
  if (!win) return
  if (win.isMinimized()) win.restore()
  win.show()
  win.focus()
}

export function createTray(h: WindowHooks): void {
  const image = nativeImage.createFromBuffer(TRAY_PNG_16)
  tray = new Tray(image)
  tray.setToolTip('nontica')
  trayHooks = h
  applyTrayMenu()
  tray.on('double-click', () => focusWindow())
}

/** Rebuild the context menu so the mode-dependent label follows the config. */
export function updateTrayMenu(): void {
  if (!tray || !trayHooks) return
  applyTrayMenu()
}

function applyTrayMenu(): void {
  if (!tray || !trayHooks) return
  const h = trayHooks
  const menu = Menu.buildFromTemplate([
    { label: '显示主窗口', click: () => focusWindow() },
    {
      label: h.isRemote() ? '重新连接' : '重启服务',
      click: () => {
        void h.restartServices()
      },
    },
    { type: 'separator' },
    {
      label: '退出',
      click: () => {
        void h.quitApp()
      },
    },
  ])
  tray.setContextMenu(menu)
}

export function destroyTray(): void {
  tray?.destroy()
  tray = null
}

/**
 * Full quit: stop children first, then quit. Registered once in index.ts;
 * safe to call repeatedly.
 */
export function quitGracefully(stop: () => Promise<void>): void {
  setQuitting(true)
  void (async () => {
    try {
      await stop()
    } catch {
      // never block quit on stop errors
    }
    destroyTray()
    app.quit()
  })()
}

/** Centered error dialog for fatal startup problems. */
export function showError(title: string, message: string): void {
  void dialog.showMessageBox({ type: 'error', title, message, buttons: ['好的'] })
}

/** Standard app menu (zh-CN labels, mostly defaults). */
export function installAppMenu(): void {
  const template: Electron.MenuItemConstructorOptions[] = [
    {
      label: 'nontica',
      submenu: [
        { role: 'about', label: '关于 nontica' },
        { type: 'separator' },
        { role: 'hide', label: '隐藏' },
        { role: 'unhide', label: '全部显示' },
        { type: 'separator' },
        { role: 'quit', label: '退出' },
      ],
    },
    { label: '编辑', submenu: [{ role: 'undo', label: '撤销' }, { role: 'redo', label: '重做' }, { type: 'separator' }, { role: 'cut', label: '剪切' }, { role: 'copy', label: '复制' }, { role: 'paste', label: '粘贴' }, { role: 'selectAll', label: '全选' }] },
    { label: '视图', submenu: [{ role: 'reload', label: '重新加载' }, { role: 'forceReload', label: '强制重新加载' }, { role: 'toggleDevTools', label: '开发者工具' }, { type: 'separator' }, { role: 'resetZoom', label: '实际大小' }, { role: 'zoomIn', label: '放大' }, { role: 'zoomOut', label: '缩小' }, { type: 'separator' }, { role: 'togglefullscreen', label: '全屏' }] },
    { label: '窗口', submenu: [{ role: 'minimize', label: '最小化' }, { role: 'zoom', label: '缩放' }, { role: 'close', label: '关闭' }] },
  ]
  Menu.setApplicationMenu(Menu.buildFromTemplate(template))
}

/** Where the packaged renderer lives (electron-builder default layout). */
export function rendererIndexPath(): string {
  return join(__dirname, '../renderer/index.html')
}
