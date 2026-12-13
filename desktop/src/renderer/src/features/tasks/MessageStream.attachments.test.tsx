// 历史气泡里的图片缩略图（12-13-conversation-attachments）：MessageStream 的
// 图片分支需要真实的 createImageBitmap + canvas 才会渲染，jsdom 两样都没有，
// 所以这里显式 stub 掉，断言落在「IPC 被调用 + <img> 的 src 是缩略图 + 点击
// 能放大」这三件事上。删掉任何一个分支（读 IPC、缩图、退化）都会变红。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { Message, TaskContextFileView } from '../../../../shared/protocol'
import { RoundSegmentsView } from './MessageStream'
import { layoutRounds } from './round-layout'
import { _resetContextImageCacheForTests } from './useContextImageThumbnail'

const { bridge } = vi.hoisted(() => ({
  bridge: { readContextImage: vi.fn() },
}))

const TASK_ID = '0f8fad5b-d9cb-469f-a165-70867728950e'
const THUMBNAIL = 'data:image/jpeg;base64,VEhVTUI='

function userRound(content: string) {
  const messages: Message[] = [
    { id: 'm1', task_id: TASK_ID, seq: 1, type: 'user', content, created_at: '2026-11-30T01:00:00Z' },
  ]
  return layoutRounds(messages)
}

function renderWith(attachments: TaskContextFileView[] | undefined) {
  return render(<RoundSegmentsView rounds={userRound('看图')} attachments={attachments} cwd="/repo" taskId={TASK_ID} />)
}

beforeEach(() => {
  _resetContextImageCacheForTests()
  bridge.readContextImage.mockReset()
  ;(window as unknown as { nontica: unknown }).nontica = bridge
  // 缩图链路：位图解码 + canvas 落成 JPEG data URL。
  vi.stubGlobal(
    'createImageBitmap',
    vi.fn(() => Promise.resolve({ width: 512, height: 256, close: vi.fn() })),
  )
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage: vi.fn() } as unknown as CanvasRenderingContext2D)
  vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockReturnValue(THUMBNAIL)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('user bubble attachments', () => {
  it('reads a historical image through the IPC and renders its thumbnail', async () => {
    bridge.readContextImage.mockResolvedValue({ contentBase64: 'YWJj', mime: '' })
    renderWith([{ path: 'shot.png', size: 4, kind: 'image' }])

    const chip = await screen.findByTestId('user-attachment')
    expect(bridge.readContextImage).toHaveBeenCalledWith({ cwd: '/repo', taskId: TASK_ID, path: 'shot.png' })
    expect(chip.getAttribute('data-kind')).toBe('image')
    const img = chip.querySelector('img')
    expect(img?.getAttribute('src')).toBe(THUMBNAIL)
    // 只进 DOM 的是缩略图，不是原图。
    expect(img?.getAttribute('src')).not.toContain('YWJj')

    // 点击放大：AppDialog 里换成**原图**（按需再读一次 IPC），不是 256px 缩略图。
    fireEvent.click(chip)
    const dialog = await screen.findByRole('dialog')
    expect(dialog.textContent).toContain('shot.png')
    await waitFor(() => expect(dialog.querySelector('img')?.getAttribute('src')).toBe('data:image/png;base64,YWJj'))
    expect(bridge.readContextImage).toHaveBeenCalledTimes(2)
  })

  it('degrades to a file chip when the image cannot be read', async () => {
    // Two ways the IPC can fail to produce bytes: the file is gone (null) or
    // main refuses it (rejected: path escape, over the size cap). Both must
    // land on the same fallback — a rejected promise must not surface as an
    // unhandled error or an endless placeholder.
    bridge.readContextImage.mockResolvedValue(null)
    const first = renderWith([{ path: 'gone.png', size: 9, kind: 'image' }])
    let chip = await screen.findByTestId('user-attachment')
    await waitFor(() => expect(chip.getAttribute('data-kind')).toBe('file'))
    expect(chip.getAttribute('data-fallback')).toBe('true')
    expect(chip.textContent).toContain('gone.png')
    expect(chip.querySelector('img')).toBeNull()
    first.unmount()

    bridge.readContextImage.mockRejectedValue(new Error('/x/gone.png 超过 5 MiB'))
    renderWith([{ path: 'huge.png', size: 9, kind: 'image' }])
    chip = await screen.findByTestId('user-attachment')
    await waitFor(() => expect(chip.getAttribute('data-kind')).toBe('file'))
    expect(chip.getAttribute('data-fallback')).toBe('true')
    expect(chip.textContent).toContain('huge.png')
    expect(chip.querySelector('img')).toBeNull()
  })

  it('renders a plain file attachment without touching the image IPC', async () => {
    renderWith([{ path: 'notes.md', size: 1536 }])
    const chip = screen.getByTestId('user-attachment')
    expect(chip.getAttribute('data-kind')).toBe('file')
    expect(chip.getAttribute('data-fallback')).toBeNull()
    expect(chip.textContent).toContain('notes.md')
    expect(chip.textContent).toContain('1.5 KiB')
    expect(bridge.readContextImage).not.toHaveBeenCalled()
  })

  it('renders nothing extra when a turn has no attachments', () => {
    renderWith(undefined)
    expect(screen.getByTestId('user-bubble').textContent).toBe('看图')
    expect(screen.queryByTestId('user-attachments')).toBeNull()
  })
})
