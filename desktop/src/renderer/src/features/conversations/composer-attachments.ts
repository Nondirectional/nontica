// 对话页 composer 的附件：纯函数与常量（无 JSX、无 React、无 IPC）。
//
// 一个 ComposerAttachment 是「用户加进输入框的一份附件」：本机绝对路径（用于
// toast 文案）、送给服务端的相对 path、解码后的字节数、以及原样保留的 base64
// 正文（只在提交时进 payload，绝不进 DOM）。图片多一个 ≤256px 的 JPEG data URL
// 作预览——原图可能 5 MiB，直接塞进 <img src> 会让每次渲染都拷一份大字符串。
//
// 两类附件的归属不同（design §1）：
//   - 图片（kind 'image'）：落盘后同时作为 pi 的多模态图片送给模型（vision）；
//   - 文件（kind 'file' / 空）：只落盘，agent 需要时自己 read。
// 于是「图片」还受模型能力约束：当前模型不支持 image 输入时降级成文件
// （modelSupportsImage + useComposerAttachments 的 warning）。
//
// 状态与 IPC 编排在 useComposerAttachments.ts；本文件只留可单测的推导逻辑，
// 与 features/tasks/context-attachments.ts 的分工一致。

import type { Agent, Runtime, TaskContextFileInput } from '../../../../shared/protocol'
import { MAX_CONTEXT_FILE_BYTES } from '../../../../shared/types'
import { modelSelector, normalizeProvider } from '../agents/model-options'

export interface ComposerAttachment {
  /** 'image' = 同时作为多模态图片送给模型；'file' = 只落盘。 */
  kind: 'image' | 'file'
  /** 本机绝对路径；剪贴板图片没有磁盘来源，用 `clipboard:<时间戳>` 作身份。 */
  sourcePath: string
  /** 相对 `<cwd>/.nontica/context/<task-id>/` 的落盘路径（服务端按任务隔离目录）。 */
  path: string
  /** 解码后的字节数（图片上限 5 MiB，文件 1 MiB，都是服务端规则）。 */
  size: number
  /** 原图 / 原文件内容，只进提交 payload。 */
  contentBase64: string
  /** 仅图片：≤256px 的 JPEG data URL，进 DOM 做 chip 预览；生成失败时缺省。 */
  previewUrl?: string
}

/** 每条消息的图片上限，镜像 server 的 maxContextImagesPerTask。 */
export const MAX_IMAGE_ATTACHMENTS = 8
/** 每条消息的附件总数上限（图片 + 文件合计），镜像 maxContextFilesPerTask。 */
export const MAX_FILE_ATTACHMENTS = 20
/** 降级为普通文件后的合计上限，镜像 maxContextFilesTotal。 */
export const MAX_CONTEXT_FILES_TOTAL_BYTES = 8 << 20

/** 服务端按魔数白名单接受的图片扩展名（扩展名只用于客户端分流与文件选择框）。 */
export const IMAGE_EXTENSIONS = ['png', 'jpg', 'jpeg', 'webp', 'gif']

/** 「选择图片…」的文件选择框过滤器（Electron.FileFilter 形状）。 */
export const IMAGE_FILE_FILTERS = [{ name: '图片', extensions: IMAGE_EXTENSIONS }]

/** 预览缩略图的最长边（px）。 */
const THUMBNAIL_MAX_EDGE = 256

function basename(p: string): string {
  const idx = Math.max(p.lastIndexOf('/'), p.lastIndexOf('\\'))
  return idx === -1 ? p : p.slice(idx + 1)
}

/** 小写扩展名（不含点）；没有扩展名时返回 ''。 */
function extensionOf(p: string): string {
  const name = basename(p)
  const dot = name.lastIndexOf('.')
  return dot <= 0 || dot === name.length - 1 ? '' : name.slice(dot + 1).toLowerCase()
}

/** 按扩展名判断是不是图片（决定要不要走 5 MiB 通道 + 生成预览）。 */
export function isImagePath(p: string): boolean {
  return IMAGE_EXTENSIONS.includes(extensionOf(p))
}

/**
 * 扩展名 → mime。唯一用处是给「点击放大的原图」拼 `data:<mime>;base64,…`
 * （useContextImageThumbnail.loadContextImageOriginal）：浏览器不会替我们嗅探
 * data URL 的类型，拼错就读不出来。不认识的一律按 png（服务端有魔数复核，
 * 能给到这一步的内容几乎必然在白名单里）。
 */
export function mimeFromPath(p: string): string {
  switch (extensionOf(p)) {
    case 'jpg':
    case 'jpeg':
      return 'image/jpeg'
    case 'gif':
      return 'image/gif'
    case 'webp':
      return 'image/webp'
    default:
      return 'image/png'
  }
}

/**
 * 剪贴板图片的落盘文件名：`clipboard-20261213-143012.png`（本地时间）。
 * 用时间戳而不是固定名，是为了同一对话框里粘两张图不互相覆盖（服务端按
 * path 去重，同名第二张会顶掉第一张）。
 */
export function clipboardImagePath(now: Date): string {
  const pad = (n: number): string => String(n).padStart(2, '0')
  const date = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}`
  const time = `${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`
  return `clipboard-${date}-${time}.png`
}

/**
 * 并入新附件：按 `path` 去重（同一 path 后到的覆盖先到的，例如再选一次同名
 * 文件），并强制两条上限（图片 ≤ 8、总数 ≤ 20）。超上限的条目直接不并入——
 * 「被丢掉了几个」不从这里返回，调用方按成员关系自己判断并发 toast（见
 * useComposerAttachments 的 drop 检测）。
 */
export function mergeComposerAttachments(
  existing: readonly ComposerAttachment[],
  incoming: readonly ComposerAttachment[],
): ComposerAttachment[] {
  const next = [...existing]
  let images = next.filter((a) => a.kind === 'image').length
  for (const attachment of incoming) {
    const at = next.findIndex((a) => a.path === attachment.path)
    if (at !== -1) {
      // 覆盖：图片计数按新旧 kind 调整，否则反复覆盖会漂移。
      if (next[at].kind === 'image') images -= 1
      if (attachment.kind === 'image') {
        if (images >= MAX_IMAGE_ATTACHMENTS) continue
        images += 1
      }
      next[at] = attachment
      continue
    }
    if (attachment.kind === 'image' && images >= MAX_IMAGE_ATTACHMENTS) continue
    if (next.length >= MAX_FILE_ATTACHMENTS) continue
    if (attachment.kind === 'image') images += 1
    next.push(attachment)
  }
  return next
}

/**
 * 提交时用的请求体形状：图片带 `kind: 'image'`，普通文件**不带 kind 键**
 * （服务端零值 = file，且不传键才能让「没有图片」的请求体与历史形状一致）。
 */
export function contextFilesFromAttachments(list: readonly ComposerAttachment[]): TaskContextFileInput[] {
  return list.map((a) =>
    a.kind === 'image'
      ? { path: a.path, content_base64: a.contentBase64, kind: 'image' as const }
      : { path: a.path, content_base64: a.contentBase64 },
  )
}

export type ContextFilesForSendResult =
  | { ok: true; files: TaskContextFileInput[]; degradedImages: number }
  | { ok: false; message: string }

/**
 * Re-check image support at send time. An image may have been added while the
 * session query was still in flight or while an active turn overrode the
 * effective model, then that override ended before the message was sent.
 * A plain file is capped at 1 MiB individually and 8 MiB in total, so images
 * can only be downgraded when they still fit those limits.
 */
export function contextFilesForSend(
  list: readonly ComposerAttachment[],
  supportsImage: boolean,
): ContextFilesForSendResult {
  const images = list.filter((a) => a.kind === 'image')
  if (supportsImage || images.length === 0) {
    return { ok: true, files: contextFilesFromAttachments(list), degradedImages: 0 }
  }
  let plainBytes = 0
  for (const a of list) {
    if (a.kind === 'file') plainBytes += a.size
  }
  for (const image of images) {
    if (image.size > MAX_CONTEXT_FILE_BYTES) {
      return {
        ok: false,
        message: `当前模型不支持图片，图片「${basename(image.path)}」超过普通文件单文件 1 MiB 上限；请移除它，或压缩后作为普通文件重新添加`,
      }
    }
    plainBytes += image.size
    if (plainBytes > MAX_CONTEXT_FILES_TOTAL_BYTES) {
      return {
        ok: false,
        message: '当前模型不支持图片，降级为普通文件后合计超过 8 MiB 上限；请移除部分附件，或调整后作为普通文件重新添加',
      }
    }
  }
  return {
    ok: true,
    degradedImages: images.length,
    files: list.map((a) => ({ path: a.path, content_base64: a.contentBase64 })),
  }
}

/** base64 → 原始字节数（不解码也能算：每 4 个字符 3 字节，减掉 '=' 补位）。
 *  剪贴板图片只有 base64、没有字节数，用它填 `size`（chip 上的大小文案）。 */
export function decodedBase64Size(contentBase64: string): number {
  const padding = contentBase64.endsWith('==') ? 2 : contentBase64.endsWith('=') ? 1 : 0
  return Math.max(0, Math.floor((contentBase64.length * 3) / 4) - padding)
}

/** base64 → 原始字节（jsdom 与浏览器都有 atob）。 */
function base64ToBytes(contentBase64: string): Uint8Array {
  const binary = atob(contentBase64)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i)
  return bytes
}

/**
 * base64 图片 → 最长边 ≤`maxEdge` 的 JPEG data URL（质量 0.8）。
 *
 * 只用于 composer 里的预览：原图 base64 可能几 MiB，直接进 `<img src>` 会让
 * React 每次渲染都握着一份大字符串。任何一步失败（非图片、浏览器不支持
 * createImageBitmap、canvas 不可用——jsdom 就是这样）都返回 ''，调用方据此
 * 退化成「没有预览」（显示文件图标占位），绝不因为预览失败而拒绝这张图。
 */
export async function makeThumbnail(contentBase64: string, maxEdge = THUMBNAIL_MAX_EDGE): Promise<string> {
  try {
    const bytes = base64ToBytes(contentBase64)
    const bitmap = await createImageBitmap(new Blob([bytes as unknown as BlobPart]))
    try {
      const longest = Math.max(bitmap.width, bitmap.height)
      if (longest === 0) return ''
      const scale = Math.min(1, maxEdge / longest)
      const canvas = document.createElement('canvas')
      canvas.width = Math.max(1, Math.round(bitmap.width * scale))
      canvas.height = Math.max(1, Math.round(bitmap.height * scale))
      const ctx = canvas.getContext('2d')
      if (ctx === null) return ''
      ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
      return canvas.toDataURL('image/jpeg', 0.8)
    } finally {
      // ImageBitmap 持有解码后的像素内存，用完立刻释放。
      bitmap.close()
    }
  } catch {
    return ''
  }
}

/**
 * The effective selection for one conversation turn. The session (or the
 * active task) fixes the engine and model; the Agent row is only the
 * fallback for an old row without a session. Model selector format follows
 * the engine (`modelSelector`): Pi keeps `provider/id`, Codex uses bare id.
 */
export interface ModelImageSelection {
  provider?: string | null
  model?: string | null
  runtimeId?: string | null
}

function runtimeImageVerdict(runtime: Runtime, provider: string, model: string): boolean | null {
  const models = runtime.models
  if (models === undefined || models.length === 0) return null
  const found = models.find((m) => modelSelector(m, provider) === model)
  if (found === undefined) return null
  // A model from an old daemon without `input` has unknown capability.
  if (found.input === undefined) return null
  return found.input.includes('image')
}

function sameEngine(runtime: Runtime, provider: string): boolean {
  return normalizeProvider(runtime.provider) === provider
}

/**
 * 当前模型能不能吃图片（prd §4.3 / design §4.3）：`RuntimeModel.input` 含
 * `'image'` 才行。判定链路处处「未知 = 允许」——宁可发出去让 pi/codex 报错，
 * 也不要因为本地数据不全就误拦用户的图：
 *   - 有效 model 为空（继承 runtime 默认）→ true；
 *   - 绑定的有效 runtime 不在列表里 / 引擎不匹配，或 runtime 没上报 models → true；
 *   - 列表里找不到这个 model（新模型、runtime 刚重启）→ true；
 *   - 旧 daemon 的模型没有 `input`（能力未知）→ true。
 * 有效引擎/模型/机器从 `selection`（会话与活动任务的快照）读取；字段为
 * `undefined` / `null`（调用方不知道）才回退 agent 当前配置，**显式空串**
 * 表示「runtime 默认 / 不绑定机器」，绝不能用 `||` 让它回退成 agent 的旧值。
 * Codex 的模型选择器是裸 id，绝不再拼 `provider/`；无绑定时只信同引擎的
 * 在线 runtime，避免不同引擎的同名模型互相误判。
 */
export function modelSupportsImage(
  agent: Agent | null | undefined,
  runtimes: readonly Runtime[],
  selection: ModelImageSelection = {},
): boolean {
  const rawProvider = selection.provider ?? agent?.provider ?? ''
  const rawModel = selection.model ?? agent?.model ?? ''
  const model = rawModel.trim()
  if (model === '') return true
  const provider = normalizeProvider(rawProvider)
  const rawRuntimeId = selection.runtimeId ?? agent?.runtime_id ?? ''
  const runtimeId = rawRuntimeId.trim()
  if (runtimeId !== '') {
    const runtime = runtimes.find((r) => r.id === runtimeId)
    if (runtime === undefined || !sameEngine(runtime, provider)) return true
    return runtimeImageVerdict(runtime, provider, model) ?? true
  }
  // No bound machine: only same-engine online runtimes are eligible. Unknown
  // when none of them lists the model; only an explicit text-only verdict on
  // every eligible runtime that lists it blocks images.
  let matched = false
  for (const runtime of runtimes) {
    if (runtime.status !== 'online' || !sameEngine(runtime, provider)) continue
    const found = (runtime.models ?? []).some((m) => modelSelector(m, provider) === model)
    if (!found) continue
    const verdict = runtimeImageVerdict(runtime, provider, model)
    if (verdict === null || verdict) return true
    matched = true
  }
  return matched ? false : true
}
