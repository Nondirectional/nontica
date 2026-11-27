// Content-Security-Policy for the renderer page.
//
// Finding (11-26-desktop-remote-client M5, verified with a real Electron 45
// run): Chromium enforces the <meta> policy of a file:// page and a
// header-injected policy as an INTERSECTION — a header can only narrow what
// the meta allows, never widen it. Runtime injection via
// `webRequest.onHeadersReceived` therefore cannot open `connect-src` for a
// remote server while the meta lists loopback only. The meta is the one
// place the connection policy is decided, so it is written as a scheme
// wildcard and this module is its single definition (index.html is generated
// from it by hand — keep both in sync; the test below pins them together).
//
// Risk accepted in prd R6 / design §9: the page loads scripts only from
// itself (`script-src 'self'` + the theme anti-flash inline), so a wildcard
// `connect-src` matters only after an XSS; the server's HUMAN_TOKEN auth is
// the real boundary, not the renderer's egress list.

/** Directives other than connect-src; unchanged from the electron-ui task. */
export const CSP_STATIC_DIRECTIVES =
  "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:"

/**
 * connect-src: 'self' plus every http(s)/ws(s) origin. The desktop may talk
 * to a loopback server, a specific bind_addr, or a remote ZeroTier host —
 * all of them are chosen by the user in desktop.json / the connection
 * settings, not by page content.
 */
export const CSP_CONNECT_SRC = "connect-src 'self' ws://*:* http://*:* https://*:* wss://*:*"

/** The complete policy string; must equal the meta tag in index.html. */
export const CSP_POLICY = `${CSP_STATIC_DIRECTIVES}; ${CSP_CONNECT_SRC}`
