// Safe-area math for the Window Controls Overlay (task 12-05-integrated-
// titlebar). The WCO env vars (titlebar-area-x / titlebar-area-width) use
// the WINDOW as origin, while WindowToolbar starts right of the 56px
// AppRail — so horizontal offsets are computed against 100vw, not the
// toolbar's own 100%. Fallbacks reproduce the pre-WCO spacing exactly:
// with env() unset, x=0px and width=100vw collapse the right formula to
// the old 8px (pr-2) and the left one to 12px.
//
// The window-button widths vary with the GTK theme (Adwaita ≈118px, Breeze
// narrower; some themes like Yaru put buttons on the LEFT), hence the
// env()-derived math instead of hard-coded button widths.

/** AppRail width (the `w-14` in components/shell/AppRail.tsx). */
export const RAIL_WIDTH = 56
/** Gap between the toolbar actions and the window buttons. */
export const ACTIONS_GAP = 8

/** Right padding of the toolbar action area: window-button width + ACTIONS_GAP.
 *  Used as an inline
 *  paddingRight — a margin would leave a dead zone outside the drag region.
 */
export function toolbarActionsPaddingRight(): string {
  return `calc(100vw - env(titlebar-area-x, 0px) - env(titlebar-area-width, 100vw) + ${ACTIONS_GAP}px)`
}

/** Left padding of the toolbar status area: yields to themes that put the
 *  window buttons on the left (titlebar-area-x > 0); 12px elsewhere. */
export function toolbarStatusPaddingLeft(): string {
  return `calc(env(titlebar-area-x, 0px) + 12px)`
}
