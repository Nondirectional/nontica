// Window-options constructors for the integrated titlebar (task
// 12-05-integrated-titlebar). PURE functions: `electron` is type-only here,
// so vitest tests this module without mocking electron (same pattern as
// config-merge.ts / supervisor-logic.ts).
//
// Color literals below are the ONLY place hex is allowed in desktop/ (PRD
// R8): the main process cannot read the renderer's design tokens, so they
// are copied from @non/ui's tokens.css (--bg / --fg-muted, light + dark)
// and locked there by window-options.test.ts. If a kit upgrade changes a
// token value, this table must follow — the test fails otherwise.

import type { TitleBarOverlayOptions } from 'electron'
import type { ResolvedTheme } from '../shared/types'

/** WindowToolbar height — the overlay / traffic-light container matches it. */
export const TOOLBAR_HEIGHT = 40

/** Subset of BrowserWindowConstructorOptions returned by titleBarOptions;
 *  spread into the constructor in tray.ts `createWindow`. */
export interface TitleBarOptions {
  titleBarStyle: 'hidden'
  titleBarOverlay: { height: number }
  /** macOS only — the traffic lights sit right of the AppRail Brand. */
  trafficLightPosition?: { x: number; y: number }
}

/** overlay color per theme, from @non/ui tokens.css (--bg / --fg-muted). */
export function overlayColors(theme: ResolvedTheme): Pick<TitleBarOverlayOptions, 'color' | 'symbolColor'> {
  return theme === 'dark'
    ? { color: '#0a0b0d', symbolColor: '#9da1a8' }
    : { color: '#f9fafb', symbolColor: '#4a5565' }
}

/** Titlebar-related BrowserWindow options per platform.
 *
 *  mac: `titleBarOverlay` must be set even though only `height` matters —
 *  WCO stays disabled (and `env(titlebar-area-*)` unset) without it
 *  (IsWindowControlsOverlayEnabled() requires titleBarStyle hidden AND
 *  titlebar_overlay_). Traffic lights: x = 68 (AppRail 56 + 12 gap to the
 *  Brand) is the close-button left edge; y = 13 is the offset of the button
 *  bottom from the 40px container bottom, centering the ~12-14px buttons.
 *  linux/win32: system draws minimize/maximize/close; colors are applied
 *  post-construction via setTitleBarOverlay (PRD A7), never in the ctor.
 */
export function titleBarOptions(platform: string): TitleBarOptions {
  if (platform === 'darwin') {
    return {
      titleBarStyle: 'hidden',
      titleBarOverlay: { height: TOOLBAR_HEIGHT },
      trafficLightPosition: { x: 68, y: 13 },
    }
  }
  return { titleBarStyle: 'hidden', titleBarOverlay: { height: TOOLBAR_HEIGHT } }
}

/** `nontica:setTheme` payload guard: the renderer crosses the IPC boundary as
 *  `unknown`; anything but the two literal themes is dropped by the handler. */
export function isResolvedTheme(value: unknown): value is ResolvedTheme {
  return value === 'light' || value === 'dark'
}

/** setTitleBarOverlay argument for non-mac: overlay height + themed colors. */
export function overlayOptions(theme: ResolvedTheme): TitleBarOverlayOptions {
  return { height: TOOLBAR_HEIGHT, ...overlayColors(theme) }
}
