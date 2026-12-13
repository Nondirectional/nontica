// Composer 的附件 chip 条（12-13-conversation-attachments）：纯展示 + 回调，
// 渲染在 `@non/ui` ChatComposer 0.10.0 的 `attachments` 插槽里（textarea 上方、
// 边框内）。空列表返回 null —— 否则调用方已经能判断，但还是留一道兜底。
//
// 图片 chip 显示的是 ≤256px 的 JPEG 预览（previewUrl），**不是**原图：原图是
// 几 MiB 的 base64，只该出现在提交 payload 里。预览生成失败（浏览器不支持
// createImageBitmap、文件其实不是图）时用文件图标占位，附件本身仍然有效。
//
// 这一层不碰 IPC / store：加、删、上限都在 useComposerAttachments 里，组件只
// 负责把 `onRemove(path)` 叫回去（与 MessageStream 的「展示不读数据」一致）。

import { IconFileText, IconX } from '@non/ui'
import type { ComposerAttachment } from './composer-attachments'
import { attachmentName } from '../tasks/context-attachments'
import { formatBytes } from '../tasks/usage-summary'

export interface ComposerAttachmentsProps {
  attachments: ComposerAttachment[]
  onRemove: (path: string) => void
}

/** 右上角的圆形 × 按钮：图片 chip 时压在缩略图角上，文件 chip 时排在行尾。 */
function RemoveButton({ path, onRemove, className }: { path: string; onRemove: (path: string) => void; className: string }) {
  return (
    <button
      type="button"
      aria-label={`移除 ${path}`}
      title={`移除 ${path}`}
      onClick={() => onRemove(path)}
      className={className}
    >
      <IconX size={10} />
    </button>
  )
}

const REMOVE_BUTTON_BASE =
  'inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-full border border-border bg-surface text-fg-muted transition-colors hover:bg-surface-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft'

function ImageChip({ attachment, onRemove }: { attachment: ComposerAttachment; onRemove: (path: string) => void }) {
  return (
    <span
      className="relative inline-flex"
      data-testid="composer-attachment"
      data-kind="image"
      data-path={attachment.path}
      title={attachment.sourcePath}
    >
      {attachment.previewUrl !== undefined ? (
        <img
          src={attachment.previewUrl}
          alt={attachmentName(attachment.path)}
          className="size-12 rounded-md border border-border object-cover"
        />
      ) : (
        <span className="inline-flex size-12 items-center justify-center rounded-md border border-border bg-surface-hover text-fg-muted">
          <IconFileText size={16} />
        </span>
      )}
      <RemoveButton
        path={attachment.path}
        onRemove={onRemove}
        className={`${REMOVE_BUTTON_BASE} absolute -top-1.5 -right-1.5`}
      />
    </span>
  )
}

function FileChip({ attachment, onRemove }: { attachment: ComposerAttachment; onRemove: (path: string) => void }) {
  return (
    <span
      className="inline-flex items-center gap-1 rounded-md border border-border px-2 py-1"
      data-testid="composer-attachment"
      data-kind="file"
      data-path={attachment.path}
      title={attachment.sourcePath}
    >
      <IconFileText size={12} className="shrink-0 text-fg-muted" />
      <span className="max-w-[10rem] truncate text-xs text-fg">{attachmentName(attachment.path)}</span>
      <span className="shrink-0 text-[10px] text-fg-subtle">{formatBytes(attachment.size)}</span>
      <RemoveButton path={attachment.path} onRemove={onRemove} className={REMOVE_BUTTON_BASE} />
    </span>
  )
}

export function ComposerAttachments({ attachments, onRemove }: ComposerAttachmentsProps) {
  if (attachments.length === 0) return null
  return (
    <div className="flex flex-wrap gap-1" data-testid="composer-attachments">
      {attachments.map((attachment) =>
        attachment.kind === 'image' ? (
          <ImageChip key={attachment.path} attachment={attachment} onRemove={onRemove} />
        ) : (
          <FileChip key={attachment.path} attachment={attachment} onRemove={onRemove} />
        ),
      )}
    </div>
  )
}
