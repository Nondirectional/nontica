// Type declaration for the contextBridge API exposed by src/preload/index.ts.

import type { NonticaBridge } from '../preload/index'

declare global {
  interface Window {
    nontica: NonticaBridge
  }
}

export {}
