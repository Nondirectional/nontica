// 打包机械闸门（AC14 / design §7.5）：desktop/bin/nontica-server 是随包分发的
// 二进制，它必须与本次打包写入 package.json 的版本一致 —— 否则 AppImage 名字
// 说 9.9.9、里面跑的却是旧 server，用户拿到的健康上报 / 协议行为全是旧版。
// 这一步在 electron-builder 之前运行，把「版本错配」挡在产物诞生之前。
//
// 通过条件：`nontica-server --version` 首行第二段（Go 侧 version.Line 定死格式
// `nontica-server <version>[ (commit <sha>)]`，<version> 为 x.y.z 或 dev）等于
// package.json 的 version；`dev == dev` 也算相等。

import { execFileSync } from 'node:child_process'
import { createRequire } from 'node:module'
import { accessSync, constants } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const binPath = resolve(root, 'bin', 'nontica-server')
const pkgVersion = createRequire(import.meta.url)(resolve(root, 'package.json')).version

let binVersion
try {
  accessSync(binPath, constants.X_OK)
} catch {
  console.error('[check-bin-version] 找不到 desktop/bin/nontica-server：请先在仓库根目录运行 make build-desktop')
  process.exit(2)
}

try {
  const out = execFileSync(binPath, ['--version'], { encoding: 'utf8' })
  // 只认首行第二个空白分隔 token：格式由 Go version.Line 定死（跨侧契约）。
  const firstLine = out.split('\n')[0] ?? ''
  binVersion = firstLine.trim().split(/\s+/)[1] ?? ''
} catch (err) {
  console.error(
    `[check-bin-version] nontica-server --version 执行失败（旧二进制？请重新 make build-desktop）：${
      err instanceof Error ? err.message : String(err)
    }`,
  )
  process.exit(1)
}

if (binVersion !== pkgVersion) {
  console.error(
    `[check-bin-version] 版本不一致：nontica-server --version = ${binVersion || '(无法解析)'}，package.json = ${pkgVersion}。\n` +
      '请用当前代码重新运行 make build-desktop（或让 NONTICA_VERSION 与内嵌二进制一致）。',
  )
  process.exit(1)
}

console.log(`[check-bin-version] 内嵌 server 版本一致：${binVersion}`)
