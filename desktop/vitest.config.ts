import { defineConfig } from 'vitest/config'
import { resolve } from 'node:path'

export default defineConfig({
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.{ts,tsx}'],
    // jest-dom matchers (toBeInTheDocument etc.) for component tests.
    setupFiles: ['src/renderer/src/test/setup.ts'],
    // Main-process modules that touch electron are not imported by the pure
    // logic files under test; nothing to mock at the config level.
    deps: {
      optimizer: {
        web: {
          include: ['@non/ui'],
        },
      },
    },
  },
  resolve: {
    alias: {
      '@shared': resolve(__dirname, 'src/shared'),
    },
  },
})
