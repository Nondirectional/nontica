// Vitest setup for component tests: jest-dom matchers + jsdom polyfills
// (@non/ui's theme module calls window.matchMedia at import time).
import '@testing-library/jest-dom/vitest'

if (typeof window.matchMedia !== 'function') {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: (query: string): MediaQueryList => {
      const listeners = new Set<(event: MediaQueryListEvent) => void>()
      const mql = {
        matches: false,
        media: query,
        onchange: null,
        addListener: (listener: (event: MediaQueryListEvent) => void): void => {
          listeners.add(listener)
        },
        removeListener: (listener: (event: MediaQueryListEvent) => void): void => {
          listeners.delete(listener)
        },
        addEventListener: (type: string, listener: (event: MediaQueryListEvent) => void): void => {
          if (type === 'change') listeners.add(listener)
        },
        removeEventListener: (type: string, listener: (event: MediaQueryListEvent) => void): void => {
          if (type === 'change') listeners.delete(listener)
        },
        dispatchEvent: (): boolean => true,
      }
      return mql as MediaQueryList
    },
  })
}

// ResizeObserver is used by overlay components; jsdom lacks it.
if (typeof globalThis.ResizeObserver !== 'function') {
  class ResizeObserverStub {
    observe(): void {}
    unobserve(): void {}
    disconnect(): void {}
  }
  globalThis.ResizeObserver = ResizeObserverStub as unknown as typeof ResizeObserver
}

// The searchable Select scrolls its highlighted option into view
// (select-search.ts highlightRef); jsdom implements no layout, so it lacks
// Element.scrollIntoView and the first open would throw.
if (typeof Element.prototype.scrollIntoView !== 'function') {
  Element.prototype.scrollIntoView = (): void => {}
}

// The stick-to-bottom hook (useStickToBottom) calls container.scrollTo —
// jsdom implements no Element.scrollTo, so any test rendering such a
// scroller (IssueDetail timeline, ConversationView) would throw. Instances
// can still override it (configurable: true) for scroll spy assertions.
if (typeof Element.prototype.scrollTo !== 'function') {
  Object.defineProperty(Element.prototype, 'scrollTo', {
    writable: true,
    configurable: true,
    value: (): void => {},
  })
}
