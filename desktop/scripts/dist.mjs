// dist 链条的后半段（electron-vite build → 内嵌 server 版本核对 → electron-builder）
// 的还原保障：package.json 的版本改写（set-version.mjs 已备份为 .bak）无论这
// 三步成功还是失败都要还原。pnpm 的 postdist 钩子只在整条 dist 成功时执行
// （实测 pnpm 11：失败即短路，postdist 不运行），所以还原必须在这里兜底，
// postdist 仅作为成功路径的双保险（幂等）。

import { spawnSync } from 'node:child_process'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { restorePackageJson } from './restore-package-json.mjs'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')

/** devDependency 的可执行文件路径（.bin shim；Windows 需要显式 .cmd）。 */
function bin(name) {
  const p = resolve(root, 'node_modules', '.bin', name)
  return process.platform === 'win32' ? `${p}.cmd` : p
}

const steps = [
  { cmd: bin('electron-vite'), args: ['build'] },
  { cmd: process.execPath, args: [resolve(root, 'scripts', 'check-bin-version.mjs')] },
  { cmd: bin('electron-builder'), args: ['--config', 'electron-builder.yml'] },
]

let failed = null
for (const step of steps) {
  const r = spawnSync(step.cmd, step.args, { cwd: root, stdio: 'inherit' })
  if (r.error) {
    failed = `无法执行 ${step.cmd}: ${r.error.message}`
    break
  }
  if (r.status !== 0) {
    failed = `步骤失败（exit ${r.status ?? '?'}）: ${step.cmd} ${step.args.join(' ')}`
    break
  }
}

// 成功与失败都还原（AC14/AC15 都断言 git diff --quiet desktop/package.json）。
restorePackageJson(root)

if (failed !== null) {
  console.error(`[dist] ${failed}`)
  process.exit(1)
}
