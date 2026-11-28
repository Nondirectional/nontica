// useContextAttachments tests: add / remove / merge, and the payload shape
// (a body that never arrived is dropped rather than sent as an empty file).

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { contextFilesPayload, useContextAttachments } from './useContextAttachments'
import type { ContextAttachment } from './context-attachments'

const toastError = vi.hoisted(() => vi.fn())
vi.mock('@non/ui', () => ({
  useToast: () => ({ error: toastError, success: vi.fn(), info: vi.fn(), warning: vi.fn() }),
}))

const readFileBase64 = vi.fn()
beforeEach(() => {
  cleanup()
  toastError.mockClear()
  readFileBase64.mockReset()
  ;(window as unknown as { nontica: unknown }).nontica = { readFileBase64 }
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

function resolved(path: string, size = 10, body = 'QUJD') {
  return Promise.resolve({ path, size, contentBase64: body })
}

describe('useContextAttachments', () => {
  it('maps a picked file to <cwd>/.nontica/context/<basename> and keeps its body', async () => {
    readFileBase64.mockImplementation((p: string) => resolved(p, 3, 'YWJj'))
    const { result } = renderHook(() => useContextAttachments('/repo'))
    act(() => {
      result.current.addAttachments(['/tmp/notes.md'])
    })
    await waitFor(() => {
      expect(result.current.attachments).toEqual([{ sourcePath: '/tmp/notes.md', path: 'notes.md', size: 3 }])
    })
    expect(contextFilesPayload(result.current.attachments, result.current.attachmentBodies)).toEqual([
      { path: 'notes.md', content_base64: 'YWJj' },
    ])
  })

  it('toasts and skips a file whose read fails, adding the others', async () => {
    readFileBase64.mockImplementation((p: string) =>
      p === '/tmp/bad.txt' ? Promise.reject(new Error('file is too large')) : resolved(p),
    )
    const { result } = renderHook(() => useContextAttachments('/repo'))
    act(() => {
      result.current.addAttachments(['/tmp/good.txt', '/tmp/bad.txt'])
    })
    await waitFor(() => {
      expect(result.current.attachments.map((a) => a.path)).toEqual(['good.txt'])
    })
    expect(toastError).toHaveBeenCalledTimes(1)
    expect(toastError.mock.calls[0][0]).toContain('/tmp/bad.txt')
    expect(toastError.mock.calls[0][0]).toContain('file is too large')
  })

  it('removeAttachment drops both the entry and its body', async () => {
    readFileBase64.mockImplementation((p: string) => resolved(p))
    const { result } = renderHook(() => useContextAttachments('/repo'))
    act(() => {
      result.current.addAttachments(['/tmp/a.txt'])
    })
    await waitFor(() => {
      expect(result.current.attachments).toHaveLength(1)
    })
    act(() => {
      result.current.removeAttachment('a.txt')
    })
    expect(result.current.attachments).toEqual([])
    expect(result.current.attachmentBodies.size).toBe(0)
  })

  it('contextFilesPayload skips an attachment whose body is not loaded yet', () => {
    const attachments: ContextAttachment[] = [
      { sourcePath: '/x', path: 'x.txt', size: 1 },
      { sourcePath: '/y', path: 'y.txt', size: 2 },
    ]
    expect(contextFilesPayload(attachments, new Map([['y.txt', 'eW']]))).toEqual([{ path: 'y.txt', content_base64: 'eW' }])
  })
})
