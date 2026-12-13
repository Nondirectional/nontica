// ComposerAttachments 的 contract 测试：空列表不渲染、图片 chip 有预览图、
// 文件 chip 有名字与大小、× 把 path 交回去。组件是纯展示，不 mock 任何东西。

import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { ComposerAttachments } from './ComposerAttachments'
import type { ComposerAttachment } from './composer-attachments'

function image(path: string, previewUrl?: string): ComposerAttachment {
  return {
    kind: 'image',
    sourcePath: `/local/${path}`,
    path,
    size: 2048,
    contentBase64: 'YWJj',
    ...(previewUrl === undefined ? {} : { previewUrl }),
  }
}

function file(path: string, size: number): ComposerAttachment {
  return { kind: 'file', sourcePath: `/local/${path}`, path, size, contentBase64: 'YWJj' }
}

afterEach(() => cleanup())

describe('ComposerAttachments', () => {
  it('renders nothing for an empty list', () => {
    const { container } = render(<ComposerAttachments attachments={[]} onRemove={vi.fn()} />)
    expect(container.innerHTML).toBe('')
    expect(screen.queryByTestId('composer-attachments')).toBeNull()
  })

  it('renders an image chip with its preview and a remove button', () => {
    const onRemove = vi.fn()
    render(
      <ComposerAttachments
        attachments={[image('shot.png', 'data:image/jpeg;base64,UFJFVklFVw==')]}
        onRemove={onRemove}
      />,
    )
    const chip = screen.getByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('image')
    expect(chip.getAttribute('data-path')).toBe('shot.png')
    const img = chip.querySelector('img')
    expect(img?.getAttribute('src')).toBe('data:image/jpeg;base64,UFJFVklFVw==')
    fireEvent.click(screen.getByRole('button', { name: '移除 shot.png' }))
    expect(onRemove).toHaveBeenCalledWith('shot.png')
  })

  it('falls back to a file icon when an image has no preview', () => {
    render(<ComposerAttachments attachments={[image('shot.png')]} onRemove={vi.fn()} />)
    const chip = screen.getByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('image')
    expect(chip.querySelector('img')).toBeNull()
  })

  it('renders a file chip with name and size', () => {
    render(<ComposerAttachments attachments={[file('docs/notes.md', 1536)]} onRemove={vi.fn()} />)
    const chip = screen.getByTestId('composer-attachment')
    expect(chip.getAttribute('data-kind')).toBe('file')
    // 显示的是最后一段文件名，不是整条相对路径；大小走 formatBytes。
    expect(chip.textContent).toContain('notes.md')
    expect(chip.textContent).not.toContain('docs/')
    expect(chip.textContent).toContain('1.5 KiB')
  })

  it('removes by path, keeping the other chips', () => {
    const onRemove = vi.fn()
    render(<ComposerAttachments attachments={[file('a.md', 1), file('b.md', 2)]} onRemove={onRemove} />)
    fireEvent.click(screen.getByRole('button', { name: '移除 b.md' }))
    expect(onRemove).toHaveBeenCalledWith('b.md')
    expect(screen.getAllByTestId('composer-attachment')).toHaveLength(2)
  })
})
