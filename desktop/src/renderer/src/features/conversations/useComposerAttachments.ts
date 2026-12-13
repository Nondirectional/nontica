// 对话页 composer 的附件状态（12-13-conversation-attachments）。
//
// 职责只有「IPC 编排 + 状态」：读字节（window.nontica）、生成预览、把结果并进
// 列表、上限 / 降级的 toast。所有推导逻辑（path 规则、合并、payload 形状、模型
// 能力、缩略图）都在 composer-attachments.ts —— 与
// features/tasks/useContextAttachments.ts 的分工一致。
//
// 两个刻意的设计点：
//   1. 列表的真值放在 ref 里、state 只是镜像。addPaths 是 async，两次快速粘贴 /
//      拖入会并发落地；用 useState 的闭包值做合并会让后落地的一次把先落地的
//      冲掉。不过 setState 的 updater 里也不能弹 toast（StrictMode 会跑两遍，
//      且 updater 必须是纯函数），所以「谁被上限丢掉了」只能在这里算。
//   2. 图片走 5 MiB 通道，但只在「这张图真的会作为图片送出去」时。模型不支持
//      图片时它会被降级成普通文件，而服务端的文件上限是 1 MiB —— 用 5 MiB 读
//      进来只会在提交时换来一个 4xx，不如当场提示。

import { useRef, useState } from 'react'
import { useToast } from '@non/ui'
import type { ImageContentResult, ReadFileResult } from '@shared/types'
import { MAX_IMAGE_BYTES } from '@shared/types'
import { useAlive } from '../shared/useAlive'
import { attachmentTargetPath } from '../tasks/context-attachments'
import {
  clipboardImagePath,
  decodedBase64Size,
  isImagePath,
  makeThumbnail,
  mergeComposerAttachments,
  type ComposerAttachment,
} from './composer-attachments'

export interface UseComposerAttachmentsResult {
  attachments: ComposerAttachment[]
  /** 读入一批本机文件（文件选择框、拖放、粘贴出来的路径都走这里）。 */
  addPaths: (sourcePaths: readonly string[]) => Promise<void>
  /** 读剪贴板里的位图（截图）。 */
  addFromClipboard: () => Promise<void>
  remove: (path: string) => void
  clear: () => void
}

function messageOf(reason: unknown): string {
  return reason instanceof Error ? reason.message : String(reason)
}

export function useComposerAttachments(cwd: string, supportsImage: boolean): UseComposerAttachmentsResult {
  const toast = useToast()
  const alive = useAlive()
  const [attachments, setAttachments] = useState<ComposerAttachment[]>([])
  // 并发安全的真值副本；见文件头注释 1。
  const listRef = useRef<ComposerAttachment[]>([])

  const commit = (next: ComposerAttachment[]): void => {
    listRef.current = next
    setAttachments(next)
  }

  /** 读一份本机文件 → 一条 ComposerAttachment（图片顺带生成预览）。 */
  const readOne = async (sourcePath: string): Promise<ComposerAttachment> => {
    // 只有「图片扩展名 + 模型吃图」才用 5 MiB 通道；否则按普通文件（1 MiB）
    // 读，宁可当场提示，也不要让整条消息在服务端被 4xx 掉。
    const asImage = isImagePath(sourcePath) && supportsImage
    const file: ReadFileResult = asImage
      ? await window.nontica.readFileBase64(sourcePath, MAX_IMAGE_BYTES)
      : await window.nontica.readFileBase64(sourcePath)
    // 预览失败（不支持 createImageBitmap / 不是真图片）只是没有缩略图，
    // 附件本身照常添加。
    const previewUrl = asImage ? await makeThumbnail(file.contentBase64) : ''
    return {
      kind: asImage ? 'image' : 'file',
      sourcePath: file.path,
      path: attachmentTargetPath(file.path, cwd),
      size: file.size,
      contentBase64: file.contentBase64,
      ...(previewUrl === '' ? {} : { previewUrl }),
    }
  }

  /** 按上限并入并弹「超上限」提示；被丢掉的条目按成员关系算出来。 */
  const mergeWithToast = (incoming: ComposerAttachment[]): void => {
    const merged = mergeComposerAttachments(listRef.current, incoming)
    const accepted = new Set(merged.map((a) => a.path))
    const dropped = incoming.filter((a) => !accepted.has(a.path)).length
    commit(merged)
    if (dropped > 0) toast.error('附件数量超过上限')
  }

  const addPaths = async (sourcePaths: readonly string[]): Promise<void> => {
    if (sourcePaths.length === 0) return
    // 模型不支持图片时，图片仍以文件形式附带 —— 先明确告诉用户（只提示一次，
    // 而不是每张图一条）。toast 不在 alive 守卫里：全局反馈。
    if (!supportsImage && sourcePaths.some(isImagePath)) {
      toast.warning('当前模型不支持图片，图片将作为文件附带')
    }
    const results = await Promise.allSettled(sourcePaths.map(readOne))
    const ready: ComposerAttachment[] = []
    for (let i = 0; i < results.length; i += 1) {
      const result = results[i]
      if (result.status === 'fulfilled') ready.push(result.value)
      else toast.error(`${sourcePaths[i]}：${messageOf(result.reason)}`)
    }
    // 单一文件失败只跳过它自己（Promise.allSettled，不是 all）。
    if (!alive.current) return
    mergeWithToast(ready)
  }

  const addFromClipboard = async (): Promise<void> => {
    let image: ImageContentResult | null
    try {
      image = await window.nontica.readClipboardImage()
    } catch (err: unknown) {
      toast.error(`读取剪贴板失败：${messageOf(err)}`)
      return
    }
    if (image === null || image.contentBase64 === '') {
      // 剪贴板里是文字 / 空的：不是错误，只是没有图可加。
      toast.info('剪贴板没有图片')
      return
    }
    if (!supportsImage) toast.warning('当前模型不支持图片，图片将作为文件附带')
    const path = clipboardImagePath(new Date())
    const previewUrl = supportsImage ? await makeThumbnail(image.contentBase64) : ''
    if (!alive.current) return
    mergeWithToast([
      {
        kind: supportsImage ? 'image' : 'file',
        // 剪贴板图片没有磁盘来源，用 `clipboard:<path>` 当身份（去重按 path）。
        sourcePath: `clipboard:${path}`,
        path,
        size: decodedBase64Size(image.contentBase64),
        contentBase64: image.contentBase64,
        ...(previewUrl === '' ? {} : { previewUrl }),
      },
    ])
  }

  const remove = (path: string): void => {
    commit(listRef.current.filter((a) => a.path !== path))
  }

  const clear = (): void => {
    commit([])
  }

  return { attachments, addPaths, addFromClipboard, remove, clear }
}
