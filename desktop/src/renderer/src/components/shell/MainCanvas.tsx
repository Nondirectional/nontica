// Canvas card (design D4): the page sits as a rounded surface inset from the
// rail / toolbar, like Multica's MainCanvas. Children lay out horizontally.

import type { ReactNode } from 'react'

export function MainCanvas({ children }: { children: ReactNode }) {
  return (
    <main
      data-testid="content-region"
      className="m-2 flex min-h-0 min-w-0 flex-1 overflow-hidden rounded-lg bg-surface shadow-sm ring-1 ring-border"
    >
      {children}
    </main>
  )
}
