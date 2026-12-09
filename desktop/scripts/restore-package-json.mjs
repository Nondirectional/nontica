// 把 package.json 从 package.json.bak 还原（set-version.mjs 在改写版本前备份）。
// 幂等：没有 .bak 就直接退出 0 —— 可以在任意时刻重复调用（postdist 每次都会跑）。
//
// 入口有二：
//   - CLI：`node scripts/restore-package-json.mjs`（postdist / dist.mjs 调用）
//   - 导入：restorePackageJson()（set-version.mjs 启动时清上次异常残留、
//     dist.mjs 的 finally 语义兜底）

import { copyFileSync, existsSync, unlinkSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const desktopRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')

/**
 * 存在 .bak 就写回 package.json 并删除 .bak；没有则什么都不做。返回是否还原过。
 * 只在 .bak 确实存在时碰文件：直接调用本脚本（没有先 set-version）绝不能改坏
 * package.json。
 */
export function restorePackageJson(root = desktopRoot) {
  const pkg = resolve(root, 'package.json')
  const bak = resolve(root, 'package.json.bak')
  if (!existsSync(bak)) return false
  copyFileSync(bak, pkg)
  unlinkSync(bak)
  console.log('[set-version] 已还原 package.json')
  return true
}

// 作为 CLI 入口运行时才还原；被 import 时不执行。
const invokedDirectly =
  process.argv[1] !== undefined && import.meta.url === pathToFileURL(process.argv[1]).href
if (invokedDirectly) {
  restorePackageJson()
}
