// 打包前的版本写入（design §7.5，12-09-release-version-foundation）：
//
//   NONTICA_VERSION=9.9.9 pnpm dist        → package.json 写成 9.9.9
//   git tag 9.9.9 上 pnpm dist              → 同上（git describe 命中 tag）
//   其余一切（无 tag、*-dirty、显式 dev）    → 'dev'
//
// electron-builder 读 package.json 的 version 命名产物，所以必须临时改写；
// 原文件先备份为 package.json.bak（已 gitignore），dist 结束（无论成败）由
// restore 还原成 0.1.0 占位 —— 仓库里 package.json 的 version 字段永远是
// 0.1.0，真实版本只活在构建产物里。链式编排与还原保障见 scripts/dist.mjs。

import { copyFileSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { restorePackageJson } from './restore-package-json.mjs'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const pkgPath = resolve(root, 'package.json')

/**
 * 版本来源：显式 NONTICA_VERSION 优先；否则按 Makefile 同款规则算 git ——
 * `git describe --tags --exact-match --dirty`：HEAD 不在 tag 上 → 非零退出 →
 * dev；在 tag 上但工作区有改动 → 输出带 -dirty 后缀（仍是成功退出）→ dev。
 * 三种「非发布」情形统一成 dev。
 */
function computeVersion() {
  const fromEnv = process.env.NONTICA_VERSION
  if (fromEnv !== undefined && fromEnv !== '') return fromEnv
  try {
    const v = execFileSync('git', ['describe', '--tags', '--exact-match', '--dirty'], {
      cwd: root,
      encoding: 'utf8',
    }).trim()
    if (v === '' || v.endsWith('-dirty')) return 'dev'
    return v
  } catch {
    return 'dev'
  }
}

function main() {
  const v = computeVersion()
  if (v !== 'dev' && !/^\d+\.\d+\.\d+$/.test(v)) {
    console.error(`[set-version] NONTICA_VERSION 必须是 x.y.z 或 dev，收到：${v}`)
    process.exit(1)
  }

  // 上次异常退出可能留下 .bak（此时 package.json 已是改写态）：先还原，
  // 保证这次备份的是仓库占位原文而不是上次的改写值。
  restorePackageJson(root)

  copyFileSync(pkgPath, resolve(root, 'package.json.bak'))
  try {
    // npm version 会顺带校验版本格式；--no-git-tag-version 不碰 git，
    // --allow-same-version 容许注入值恰好等于占位 0.1.0。
    execFileSync('npm', ['version', v, '--no-git-tag-version', '--allow-same-version'], {
      cwd: root,
      stdio: 'pipe',
    })
    console.log(`[set-version] package.json version → ${v}（打包后由 restore 还原为占位值）`)
  } catch (err) {
    // 写入失败（极少数：npm 缺失 / git 环境异常）不能留下半改写状态。
    restorePackageJson(root)
    console.error(`[set-version] npm version 失败：${err instanceof Error ? err.message : String(err)}`)
    process.exit(1)
  }
}

main()
