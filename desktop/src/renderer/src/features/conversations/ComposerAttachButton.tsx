// 附件入口按钮（📎）：composer 的 `accessory` 插槽里、ContextRing 左侧的
// IconButton + 向上弹出的动作菜单（12-13-conversation-attachments）。
//
// kit 没有 paperclip / image 图标（见 component-guidelines §Copy and icons：
// 缺图标先改 kit，不要自己画），所以入口用 `IconPlus`——「添加」的语义比硬凑
// 一个假回形针更准。
//
// 菜单复用 `components/FloatingMenu.tsx`（项目内唯一的非 Radix popover，已经
// 落定了文档级的关闭契约：outside pointerdown / Escape 走 document bubble、
// 焦点外移即关、关闭后焦点回锚点）。它的条目是 menuitemradio 形状——语义上更
// 像「单选」而不是「动作」，但三个动作互相排斥不了；这里三行都不传 selected，
// 视觉上就是一个普通动作菜单（勾选列保持 invisible 缩进）。这一点在实现说明
// 里如实记录，改语义要先动 FloatingMenu 的公共契约（WorkspaceSwitcher 也在用）。
//
// 选择框与剪贴板读取都在这里发起：按钮自己拥有「入口」这件事，ConversationView
// 只提供 addPaths / addFromClipboard 两个落地回调，不用管 IPC。

import { useState } from 'react'
import { IconButton, IconPlus } from '@non/ui'
import { FloatingMenu } from '../../components/FloatingMenu'
import { IMAGE_FILE_FILTERS } from './composer-attachments'

export interface ComposerAttachButtonProps {
  /** 对话已归档 / 加载失败时禁用（与 composer 自身的 disabled 一致）。 */
  disabled?: boolean
  /** 文件选择框的起始目录（对话的 cwd）；空串 = 交给系统。 */
  defaultPath?: string
  addPaths: (sourcePaths: readonly string[]) => Promise<void>
  addFromClipboard: () => Promise<void>
}

/** 菜单项的值，仅本组件内部使用。 */
const MENU_IMAGE = 'image'
const MENU_FILE = 'file'
const MENU_CLIPBOARD = 'clipboard'

export function ComposerAttachButton({ disabled = false, defaultPath, addPaths, addFromClipboard }: ComposerAttachButtonProps) {
  const [open, setOpen] = useState(false)

  const handleSelect = (value: string): void => {
    if (value === MENU_IMAGE) {
      void window.nontica.selectFiles(defaultPath, IMAGE_FILE_FILTERS).then((paths: string[]) => addPaths(paths))
      return
    }
    if (value === MENU_FILE) {
      void window.nontica.selectFiles(defaultPath).then((paths: string[]) => addPaths(paths))
      return
    }
    void addFromClipboard()
  }

  return (
    <FloatingMenu
      open={open}
      onOpenChange={setOpen}
      label="添加附件"
      // 菜单向右对齐锚点：锚点在输入框右下角，向左展开才不会拱出窗口右边缘。
      align="end"
      items={[
        { value: MENU_IMAGE, label: '选择图片…' },
        { value: MENU_FILE, label: '选择文件…' },
        { value: MENU_CLIPBOARD, label: '粘贴剪贴板图片' },
      ]}
      onSelect={handleSelect}
      anchor={
        // 不传 `tooltip`：IconButton 的 tooltip 会把按钮包进一层 Tooltip，
        // FloatingMenu 用 cloneElement 注入 ref / aria-controls 时就会打到包装
        // 元素上（锚点偏移、焦点回不来）。aria-label 已经足够。
        <IconButton
          aria-label="添加附件"
          aria-haspopup="menu"
          aria-expanded={open}
          disabled={disabled}
          onClick={() => setOpen((v) => !v)}
          data-testid="composer-attach"
        >
          <IconPlus size={14} />
        </IconButton>
      }
    />
  )
}
