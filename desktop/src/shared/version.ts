// 发布版本常量与严格解析 / 比较（design §7.1，与 Go 侧 internal/version 同一套
// 规则，12-09-release-version-foundation）。纯函数、无环境依赖，主进程与渲染
// 进程共用；vitest（无 define 注入）与 pnpm dev（未设 NONTICA_VERSION）下
// APP_VERSION 一律为 'dev'，真实值只由 electron.vite.config.ts 的 define 在
// 构建期注入。
//
// 为什么不用 Electron 运行时版本 API（app 的 getVersion）：打包前
// set-version.mjs 临时改写的 package.json 会被 postdist 还原成 0.1.0 占位，
// 开发态下拿到的永远是占位值；__VERSION__ 在构建那一刻由 NONTICA_VERSION
// 决定，与 check-bin-version 机械核对的内嵌 server 版本同源（PRD R5.3 明确
// 禁止横幅比较走运行时版本）。

/** 构建期注入（electron-vite define）；未注入（vitest / 普通脚本）回退 dev。 */
declare const __VERSION__: string

/** 本桌面端的构建版本：x.y.z 或 'dev'。模块加载时求值一次。 */
export const APP_VERSION: string = typeof __VERSION__ === 'string' ? __VERSION__ : 'dev'

/** 严格 x.y.z 解析结果的元组。 */
export type VersionTriple = [number, number, number]

/**
 * 与 Go version.Parse 严格同规则的解析：恰三段、每段为非负整数、拒绝前导零
 * （"01.2.0" 会被 Go 拒绝，避免它与 "1.2.0" 数值相等但展示不同的歧义）、拒绝
 * 空串 / 空白 / v 前缀 / 预发布后缀 / build metadata / 符号。任何不合法 → null
 * （调用方把不可解析一律当「未知」而非「过旧」，dev 构建因此永不触发横幅）。
 *
 * 上限差异：Go 每段是 uint64，这里用 Number 承载，超过 Number.MAX_SAFE_INTEGER
 * 视为不可解析（实际版本号远达不到该量级，语义一致：溢出即拒绝）。
 */
const VERSION_RE = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/

export function parseVersion(s: string): VersionTriple | null {
  const m = VERSION_RE.exec(s)
  if (!m) return null
  const parts: VersionTriple = [Number(m[1]), Number(m[2]), Number(m[3])]
  if (parts.some((n) => !Number.isSafeInteger(n) || n < 0)) return null
  return parts
}

/** 逐段数值比较：a<b → 负数，相等 → 0，a>b → 正数。入参必须已通过 parseVersion。 */
export function compareVersion(a: VersionTriple, b: VersionTriple): number {
  for (let i = 0; i < 3; i++) {
    if (a[i] !== b[i]) return a[i] < b[i] ? -1 : 1
  }
  return 0
}

/**
 * 「桌面端过旧」横幅文案（design §7.4）：self（本端构建版本）低于 min（server
 * 要求的最低客户端版本）时返回提示，否则返回 null。self 或 min 不可解析（含
 * 'dev'、空串）→ null：提示只该出现在「两边都是确定版本且确实过旧」时。
 */
export function clientUpgradeNotice(self: string, min: string): string | null {
  const s = parseVersion(self)
  const m = parseVersion(min)
  if (!s || !m) return null
  if (compareVersion(s, m) >= 0) return null
  return `桌面端过旧（当前 ${self}），请升级到 ≥ ${min}`
}
