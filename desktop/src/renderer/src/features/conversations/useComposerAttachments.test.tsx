// useComposerAttachments 的行为测试：图片走 5 MiB 通道、文件走默认通道、模型不
// 支持图片时降级并 warning、单个文件失败只跳过自己、剪贴板无图只提示、超过上限不
// 并入。IPC 与 toast 都 mock，断言落在 state 与调用参数上。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { MAX_IMAGE_BYTES } from '@shared/types'
import { MAX_IMAGE_ATTACHMENTS } from './composer-attachments'
import { useComposerAttachments } from './useComposerAttachments'

const { toast, bridge } = vi.hoisted(() => ({
  toast: { error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() },
  bridge: {
    readFileBase64: vi.fn(),
    readClipboardImage: vi.fn(),
    selectFiles: vi.fn(),
  },
}))

vi.mock('@non/ui', () => ({ useToast: () => toast }))

beforeEach(() => {
  cleanup()
  vi.clearAllMocks()
  ;(window as unknown as { nontica: unknown }).nontica = bridge
})

afterEach(() => {
  cleanup()
})

/** 1×1 PNG 的 base64（足够当「内容」，本测试不真的解码）。 */
const PNG_BASE64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=='

function readResult(path: string, size = 10, contentBase64 = 'YWJj') {
  return Promise.resolve({ path, size, contentBase64 })
}

describe('useComposerAttachments', () => {
  it('reads an image through the 5 MiB channel and keeps the base64 out of the DOM', async () => {
    bridge.readFileBase64.mockImplementation((p: string) => readResult(p, PNG_BASE64.length))
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    await act(async () => {
      await result.current.addPaths(['/repo/img/shot.png'])
    })
    // 图片用 MAX_IMAGE_BYTES 读（服务端图片上限 5 MiB，不是文件的 1 MiB）。
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/repo/img/shot.png', MAX_IMAGE_BYTES)
    expect(result.current.attachments).toHaveLength(1)
    const [image] = result.current.attachments
    expect(image.kind).toBe('image')
    expect(image.path).toBe('img/shot.png')
    expect(image.sourcePath).toBe('/repo/img/shot.png')
    expect(image.contentBase64).toBe('YWJj')
    // jsdom 没有 createImageBitmap：没有预览，附件照常可用。
    expect(image.previewUrl).toBeUndefined()
  })

  it('reads a plain file without a maxBytes argument (1 MiB default)', async () => {
    bridge.readFileBase64.mockImplementation((p: string) => readResult(p, 3, 'YWJj'))
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    await act(async () => {
      await result.current.addPaths(['/tmp/notes.md'])
    })
    // 旧调用形状：只传一个参数，main 用默认 1 MiB 上限。
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/tmp/notes.md')
    expect(result.current.attachments[0]).toMatchObject({ kind: 'file', path: 'notes.md' })
  })

  it('degrades an image to a file (with a warning) when the model cannot see images', async () => {
    bridge.readFileBase64.mockImplementation((p: string) => readResult(p))
    const { result } = renderHook(() => useComposerAttachments('/repo', false))
    await act(async () => {
      await result.current.addPaths(['/repo/shot.png'])
    })
    expect(toast.warning).toHaveBeenCalledWith('当前模型不支持图片，图片将作为文件附带')
    // 降级成普通文件 → 按 1 MiB 通道读：5 MiB 读进来会被服务端的文件上限 4xx 掉。
    expect(bridge.readFileBase64).toHaveBeenCalledWith('/repo/shot.png')
    expect(result.current.attachments[0].kind).toBe('file')
  })

  it('toasts and skips a file whose read fails, adding the others', async () => {
    bridge.readFileBase64.mockImplementation((p: string) =>
      p === '/tmp/bad.png' ? Promise.reject(new Error('超过 5 MiB')) : readResult(p),
    )
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    await act(async () => {
      await result.current.addPaths(['/tmp/good.png', '/tmp/bad.png'])
    })
    expect(result.current.attachments.map((a) => a.path)).toEqual(['good.png'])
    expect(toast.error).toHaveBeenCalledTimes(1)
    expect(toast.error.mock.calls[0][0]).toContain('/tmp/bad.png')
    expect(toast.error.mock.calls[0][0]).toContain('超过 5 MiB')
  })

  it('reports an empty clipboard without adding anything', async () => {
    bridge.readClipboardImage.mockResolvedValue(null)
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    await act(async () => {
      await result.current.addFromClipboard()
    })
    expect(toast.info).toHaveBeenCalledWith('剪贴板没有图片')
    expect(result.current.attachments).toEqual([])
  })

  it('adds a clipboard screenshot under a timestamped path', async () => {
    bridge.readClipboardImage.mockResolvedValue({ contentBase64: 'YWJj', mime: 'image/png' })
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    await act(async () => {
      await result.current.addFromClipboard()
    })
    const [shot] = result.current.attachments
    expect(shot.kind).toBe('image')
    // 文件名带时间戳（避免两次粘贴互相覆盖），没有磁盘来源用 clipboard: 前缀。
    expect(shot.path).toMatch(/^clipboard-\d{8}-\d{6}\.png$/)
    expect(shot.sourcePath).toBe(`clipboard:${shot.path}`)
    // 'YWJj' = 3 字节，size 由 base64 算出来。
    expect(shot.size).toBe(3)
    expect(shot.contentBase64).toBe('YWJj')
  })

  it('drops images past the per-message cap and says so', async () => {
    bridge.readFileBase64.mockImplementation((p: string) => readResult(p))
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    const paths = Array.from({ length: MAX_IMAGE_ATTACHMENTS + 1 }, (_, i) => `/repo/s${i}.png`)
    await act(async () => {
      await result.current.addPaths(paths)
    })
    expect(result.current.attachments).toHaveLength(MAX_IMAGE_ATTACHMENTS)
    expect(toast.error).toHaveBeenCalledWith('附件数量超过上限')
  })

  it('removes one attachment by path and clears the rest', async () => {
    bridge.readFileBase64.mockImplementation((p: string) => readResult(p))
    const { result } = renderHook(() => useComposerAttachments('/repo', true))
    await act(async () => {
      await result.current.addPaths(['/repo/a.md', '/repo/b.md'])
    })
    await waitFor(() => expect(result.current.attachments).toHaveLength(2))
    act(() => {
      result.current.remove('a.md')
    })
    expect(result.current.attachments.map((a) => a.path)).toEqual(['b.md'])
    act(() => {
      result.current.clear()
    })
    expect(result.current.attachments).toEqual([])
  })
})
