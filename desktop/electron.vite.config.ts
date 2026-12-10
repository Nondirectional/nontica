import { defineConfig } from 'electron-vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { resolve } from 'node:path'

export default defineConfig({
  main: {
    // 构建期版本注入（12-09-release-version-foundation）：src/shared/version.ts
    // 的 __VERSION__ 由它落地；pnpm dev 未设 NONTICA_VERSION 时为 'dev'。
    define: {
      __VERSION__: JSON.stringify(process.env.NONTICA_VERSION ?? 'dev'),
    },
    build: {
      externalizeDeps: true,
      // Pin CJS: package.json has "type": "module" but the main process entry
      // must load as CJS ("type" also affects the bundled out/main/index.js).
      rolldownOptions: {
        output: {
          format: 'cjs',
          entryFileNames: '[name].cjs',
          chunkFileNames: '[name]-[hash].cjs',
        },
      },
    },
  },
  preload: {
    define: {
      __VERSION__: JSON.stringify(process.env.NONTICA_VERSION ?? 'dev'),
    },
    build: {
      externalizeDeps: true,
      rolldownOptions: {
        output: {
          format: 'cjs',
          entryFileNames: '[name].cjs',
          chunkFileNames: '[name]-[hash].cjs',
        },
      },
    },
  },
  renderer: {
    root: 'src/renderer',
    define: {
      __VERSION__: JSON.stringify(process.env.NONTICA_VERSION ?? 'dev'),
    },
    server: {
      port: 5173,
      strictPort: true,
    },
    plugins: [react(), tailwindcss()],
    resolve: {
      alias: {
        '@shared': resolve(__dirname, 'src/shared'),
      },
      // kit 0.6 的 Markdown/ChatComposer 入口会拉 react-markdown（peer 是 React）；
      // 不 dedupe 会从 kit 的 pnpm store 路径解析出第二份 React → 白屏（kit README）。
      dedupe: ['react', 'react-dom'],
    },
    build: {
      rolldownOptions: {
        output: {
          format: 'es',
          entryFileNames: 'assets/[name].js',
          chunkFileNames: 'assets/[name]-[hash].js',
          assetFileNames: 'assets/[name][extname]',
        },
      },
    },
    optimizeDeps: {
      // @non/ui 源码直出（TS 源码随包分发）：必须排除预打包，让 Vite 走源码管线即时编译。
      exclude: ['@non/ui'],
      // include 必须与 exclude 成对：否则 Radix DismissableLayer 双实例，
      // modal Dialog 内的 Select/Popover 弹层不可点（non-ui-kit README）。
      include: [
        '@radix-ui/react-dialog',
        '@radix-ui/react-dropdown-menu',
        '@radix-ui/react-popover',
        '@radix-ui/react-select',
        '@radix-ui/react-slot',
        '@radix-ui/react-switch',
        '@radix-ui/react-tabs',
        '@radix-ui/react-tooltip',
        'react-remove-scroll',
        // kit 的 ChatComposer 入口会拉 react-markdown；其 peer 是 React，不 dedupe 时 pnpm 会从
        // kit 的 store 路径解析出第二份 React → 白屏（non-ui-kit README，见 resolve.dedupe）。
        // rehype-highlight 必须一起预构建：本仓库不用 kit 的 Markdown，但 @non/ui 是 barrel +
        // optimizeDeps.exclude，index.ts 顶层 `export { Markdown }` 仍会执行 rehype-highlight 的
        // import 链；其 lowlight → highlight.js/lib/core 是 CJS，不经 esbuild 预构建会以 ESM 被
        // 浏览器解析，报「does not provide an export named 'default'」让首屏白屏。
        'react-markdown',
        'remark-gfm',
        'rehype-highlight',
      ],
    },
  },
})
