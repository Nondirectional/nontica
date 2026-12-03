// Context-file attachment state shared by the new-item dialogs (NewIssueDialog;
// the visible list plus the base64 bodies read at add time (keyed by target
// path, never re-read from disk at submit). Purely additive merges, so a
// rejected read halfway through cannot leave a half entry.

import { useState } from 'react'
import type { DragEvent } from 'react'
import { useToast } from '@non/ui'
import type { ReadFileResult } from '@shared/types'
import {
  attachmentTargetPath,
  mergeAttachments,
  pathsFromDrop,
  MAX_CONTEXT_ATTACHMENTS,
  type ContextAttachment,
} from './context-attachments'

export interface UseContextAttachmentsResult {
  attachments: ContextAttachment[]
  /** base64 body keyed by target path. */
  attachmentBodies: Map<string, string>
  dragOver: boolean
  addAttachments: (sourcePaths: readonly string[]) => void
  removeAttachment: (path: string) => void
  handleDragOver: (event: DragEvent<HTMLElement>) => void
  handleDragLeave: () => void
  handleDrop: (event: DragEvent<HTMLElement>) => void
  reset: () => void
}

export function useContextAttachments(cwd: string): UseContextAttachmentsResult {
  const toast = useToast()
  const [attachments, setAttachments] = useState<ContextAttachment[]>([])
  const [attachmentBodies, setAttachmentBodies] = useState<Map<string, string>>(() => new Map())
  const [dragOver, setDragOver] = useState(false)

  /**
   * Reads every picked path through the preload bridge and merges it into the
   * list. One failing file (missing, > 1 MiB, unreadable) is toasted and
   * skipped; the rest still land.
   */
  const addAttachments = (sourcePaths: readonly string[]): void => {
    if (sourcePaths.length === 0) return
    void Promise.allSettled(
      sourcePaths.map((sourcePath) =>
        window.nontica.readFileBase64(sourcePath).then((file: ReadFileResult) => ({
          sourcePath: file.path,
          path: attachmentTargetPath(file.path, cwd),
          size: file.size,
          body: file.contentBase64,
        })),
      ),
    ).then((results) => {
      const ready: Array<ContextAttachment & { body: string }> = []
      for (let i = 0; i < results.length; i += 1) {
        const result = results[i]
        if (result.status === 'fulfilled') {
          ready.push(result.value)
        } else {
          const reason = result.reason
          toast.error(`${sourcePaths[i]}：${reason instanceof Error ? reason.message : String(reason)}`)
        }
      }
      const { attachments: merged, dropped } = mergeAttachments(
        attachments,
        ready.map((entry): ContextAttachment => ({ sourcePath: entry.sourcePath, path: entry.path, size: entry.size })),
      )
      setAttachments(merged)
      setAttachmentBodies((prev) => {
        const next = new Map(prev)
        for (const file of ready) if (!prev.has(file.path)) next.set(file.path, file.body)
        return next
      })
      if (dropped > 0) toast.warning(`最多 ${MAX_CONTEXT_ATTACHMENTS} 个文件，已忽略 ${dropped} 个`)
    })
  }

  const removeAttachment = (path: string): void => {
    setAttachments((prev) => prev.filter((a) => a.path !== path))
    setAttachmentBodies((prev) => {
      const next = new Map(prev)
      next.delete(path)
      return next
    })
  }

  const handleDragOver = (event: DragEvent<HTMLElement>): void => {
    event.preventDefault()
    setDragOver(true)
  }

  const handleDragLeave = (): void => setDragOver(false)

  const handleDrop = (event: DragEvent<HTMLElement>): void => {
    event.preventDefault()
    setDragOver(false)
    addAttachments(pathsFromDrop(event.dataTransfer.files, window.nontica.pathForDroppedFile))
  }

  const reset = (): void => {
    setAttachments([])
    setAttachmentBodies(new Map())
  }

  return {
    attachments,
    attachmentBodies,
    dragOver,
    addAttachments,
    removeAttachment,
    handleDragOver,
    handleDragLeave,
    handleDrop,
    reset,
  }
}

/** The request-body shape of the current attachments (shared by task and issue creation). */
export function contextFilesPayload(
  attachments: ContextAttachment[],
  bodies: Map<string, string>,
): Array<{ path: string; content_base64: string }> {
  return attachments.flatMap((a) => {
    const content = bodies.get(a.path)
    // A missing body (read still in flight, or the IPC read failed) would be
    // sent as an empty file and the server rejects the whole request with
    // "is empty" — drop it here so the caller's own error toast is the signal.
    return content ? [{ path: a.path, content_base64: content }] : []
  })
}
