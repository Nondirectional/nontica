// 历史消息图片缩略图（12-13-conversation-attachments）。
//
// 气泡里的图片不在服务端的 replay 数据里（回显只有 `{path,size,kind}`，内容
// 不出服务端），desktop 直接读本机落盘的附件：`<cwd>/.nontica/context/<taskId>/<path>`
// 经 main 的 `readContextImage`。原图最大 5 MiB，所以拿到字节后立刻用 canvas
// 缩成 ≤256px 的 JPEG data URL —— 只有这个 data URL 进 DOM。
//
// 三级缓存（模块级 Map，跨组件/跨轮共享）：同一个 (cwd, taskId, path) 在一次
// 会话里只会读一次盘、只会解码一次；滚动、翻页、重渲染都不重复付这份成本。
// 缓存的是 **Promise** 而不是结果，所以同一帧内并发的多个消费者也只发起一次
// IPC（与 realtime 的 cached-getter 思路一致）。
//
// 返回值三态（组件据此决定画什么）：
//   undefined → 还在读（占位）
//   null      → 读不到 / 内容不是图片（退化成文件 chip，不留破图）
//   string    → data URL

import { useEffect, useState } from 'react'
import type { ImageContentResult } from '@shared/types'
import { useAlive } from '../shared/useAlive'
import { makeThumbnail, mimeFromPath } from '../conversations/composer-attachments'

const cache = new Map<string, Promise<string | null>>()

function cacheKey(cwd: string, taskId: string, path: string): string {
  return `${cwd}|${taskId}|${path}`
}

/** 读一次并缩图；失败一律 null（气泡退化成 chip，不打断渲染）。 */
function load(cwd: string, taskId: string, path: string): Promise<string | null> {
  const key = cacheKey(cwd, taskId, path)
  const hit = cache.get(key)
  if (hit !== undefined) return hit
  const pending = window.nontica
    .readContextImage({ cwd, taskId, path })
    // 显式标注参数类型：window.nontica 在项目 tsconfig 下被推断成 any（全局
    // Window 增强不参与方法调用），不标就丢掉整条链的类型（hook-guidelines）。
    .then((result: ImageContentResult | null) => (result === null ? null : makeThumbnail(result.contentBase64)))
    .then((url: string) => (url === '' ? null : url))
    .catch(() => null)
  cache.set(key, pending)
  return pending
}

/**
 * 按需读**原图**（气泡缩略图点开放大时用）：不做缩放、不进缓存，因为原图最多
 * 5 MiB，只有用户明确点开的那一张才配进 DOM。读不到 / 失败 → null，对话框退回
 * 显示缩略图。
 */
export async function loadContextImageOriginal(cwd: string, taskId: string, path: string): Promise<string | null> {
  try {
    const result = await window.nontica.readContextImage({ cwd, taskId, path })
    if (result === null) return null
    return `data:${mimeFromPath(path)};base64,${result.contentBase64}`
  } catch {
    return null
  }
}

/** 仅供测试：清空模块级缓存（每个用例的 cwd / taskId 不同时其实不需要）。 */
export function _resetContextImageCacheForTests(): void {
  cache.clear()
}

export function useContextImageThumbnail(cwd: string, taskId: string, path: string): string | null | undefined {
  const alive = useAlive()
  const usable = cwd !== '' && taskId !== '' && path !== ''
  const key = usable ? cacheKey(cwd, taskId, path) : ''
  // 记录「这份结果属于哪个 key」：key 变了（换任务 / 换对话）就不能再拿旧图。
  const [resolved, setResolved] = useState<{ key: string; url: string | null } | null>(null)

  useEffect(() => {
    if (key === '') return
    let cancelled = false
    void load(cwd, taskId, path).then((url) => {
      if (cancelled || !alive.current) return
      setResolved({ key, url })
    })
    return () => {
      cancelled = true
    }
  }, [key, cwd, taskId, path, alive])

  if (key === '') return null
  if (resolved !== null && resolved.key === key) return resolved.url
  return undefined
}
