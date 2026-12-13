// composer-attachments 纯函数测试：路径 / 扩展名分流、合并与上限、提交 payload
// 形状、模型能力判断。都在 jsdom 下直接跑，不渲染、不 mock IPC。

import { describe, expect, it, vi, afterEach } from 'vitest'
import type { Agent, Runtime } from '../../../../shared/protocol'
import {
  MAX_FILE_ATTACHMENTS,
  MAX_IMAGE_ATTACHMENTS,
  clipboardImagePath,
  contextFilesFromAttachments,
  decodedBase64Size,
  isImagePath,
  mimeFromPath,
  makeThumbnail,
  mergeComposerAttachments,
  modelSupportsImage,
  type ComposerAttachment,
} from './composer-attachments'

function attachment(path: string, kind: ComposerAttachment['kind'] = 'file'): ComposerAttachment {
  return {
    kind,
    sourcePath: `/local/${path}`,
    path,
    size: 3,
    contentBase64: 'YWJj',
    ...(kind === 'image' ? { previewUrl: 'data:image/jpeg;base64,UFJFVklFVw==' } : {}),
  }
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('isImagePath', () => {
  it('recognises the four server-whitelisted extensions, case-insensitively', () => {
    for (const ext of ['png', 'jpg', 'jpeg', 'webp', 'gif', 'PNG', 'JpEg']) {
      expect(isImagePath(`/tmp/shot.${ext}`)).toBe(true)
    }
    expect(isImagePath('/tmp/notes.md')).toBe(false)
    expect(isImagePath('/tmp/README')).toBe(false)
    // 点开头的隐藏文件没有扩展名，不能当成图片。
    expect(isImagePath('/tmp/.png')).toBe(false)
  })
})

describe('mimeFromPath', () => {
  it('maps the whitelisted extensions and falls back to png', () => {
    expect(mimeFromPath('a.png')).toBe('image/png')
    expect(mimeFromPath('a.jpg')).toBe('image/jpeg')
    expect(mimeFromPath('a.jpeg')).toBe('image/jpeg')
    expect(mimeFromPath('a.gif')).toBe('image/gif')
    expect(mimeFromPath('a.webp')).toBe('image/webp')
    // 未知扩展名（服务端也会用魔数复核，这里只需要一个能用的默认值）。
    expect(mimeFromPath('a.bmp')).toBe('image/png')
  })
})

describe('clipboardImagePath', () => {
  it('stamps local date + time so two pastes never collide', () => {
    // 本地时间构造（不是 UTC）：文件名只给人看，跟随用户时区。
    expect(clipboardImagePath(new Date(2026, 11, 13, 14, 30, 12))).toBe('clipboard-20261213-143012.png')
    expect(clipboardImagePath(new Date(2026, 0, 2, 3, 4, 5))).toBe('clipboard-20260102-030405.png')
  })
})

describe('mergeComposerAttachments', () => {
  it('de-duplicates by path, letting the later entry replace the earlier one', () => {
    const first = attachment('notes.md')
    const replaced = { ...attachment('notes.md'), size: 99, contentBase64: 'bmV3' }
    const merged = mergeComposerAttachments([first], [replaced])
    expect(merged).toHaveLength(1)
    expect(merged[0].size).toBe(99)
    expect(merged[0].contentBase64).toBe('bmV3')
  })

  it(`caps images at ${MAX_IMAGE_ATTACHMENTS} and the total at ${MAX_FILE_ATTACHMENTS}`, () => {
    // 固定尺寸 fixture + 同一条断言里钉住常量（quality-guidelines §Testing rules）
    expect(MAX_IMAGE_ATTACHMENTS).toBe(8)
    expect(MAX_FILE_ATTACHMENTS).toBe(20)

    const nineImages = Array.from({ length: 9 }, (_, i) => attachment(`shot-${i}.png`, 'image'))
    expect(mergeComposerAttachments([], nineImages).map((a) => a.path)).toEqual([
      'shot-0.png',
      'shot-1.png',
      'shot-2.png',
      'shot-3.png',
      'shot-4.png',
      'shot-5.png',
      'shot-6.png',
      'shot-7.png',
    ])

    // 21 个文件：第 21 个不并入；已被图片占用的名额也算在总数里。
    const files = Array.from({ length: 21 }, (_, i) => attachment(`f-${i}.md`))
    expect(mergeComposerAttachments([], files)).toHaveLength(20)
    const mixed = mergeComposerAttachments([attachment('a.png', 'image')], files)
    expect(mixed).toHaveLength(20)
    expect(mixed[0].kind).toBe('image')
    expect(mixed[mixed.length - 1].path).toBe('f-18.md')
  })

  it('counts an overridden entry once, not twice', () => {
    // 覆盖同一 path 时图片计数必须按新旧 kind 调整，否则反复选择同一个文件会漂移。
    const existing = Array.from({ length: 8 }, (_, i) => attachment(`s-${i}.png`, 'image'))
    const merged = mergeComposerAttachments(existing, [attachment('s-0.png', 'image')])
    expect(merged).toHaveLength(8)
    // 第 9 张仍然进不来：名额没被覆盖操作「让」出来。
    expect(mergeComposerAttachments(merged, [attachment('s-new.png', 'image')])).toHaveLength(8)
  })
})

describe('contextFilesFromAttachments', () => {
  it('marks images with kind and leaves plain files without the key', () => {
    const payload = contextFilesFromAttachments([attachment('shot.png', 'image'), attachment('notes.md')])
    expect(payload).toEqual([
      { path: 'shot.png', content_base64: 'YWJj', kind: 'image' },
      { path: 'notes.md', content_base64: 'YWJj' },
    ])
    // 文件条目不能带 kind 键：服务端零值 = file，多一个 "file" 也是噪声。
    expect(Object.prototype.hasOwnProperty.call(payload[1], 'kind')).toBe(false)
  })
})

describe('decodedBase64Size', () => {
  it('counts decoded bytes with padding', () => {
    expect(decodedBase64Size('')).toBe(0)
    expect(decodedBase64Size('YWJj')).toBe(3)
    expect(decodedBase64Size('YWI=')).toBe(2)
    expect(decodedBase64Size('YQ==')).toBe(1)
  })
})

describe('makeThumbnail', () => {
  it('returns an empty string when the browser cannot decode bitmaps (jsdom)', async () => {
    // jsdom 没有 createImageBitmap：预览失败必须退化成「没有预览」，不能拒绝附件。
    await expect(makeThumbnail('YWJj')).resolves.toBe('')
  })

  it('returns an empty string when decoding throws', async () => {
    vi.stubGlobal(
      'createImageBitmap',
      vi.fn(() => Promise.reject(new Error('bad image'))),
    )
    await expect(makeThumbnail('YWJj')).resolves.toBe('')
  })
})

const WID = '11111111-1111-4111-8111-111111111111'

function agent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: 'a1',
    workspace_id: WID,
    name: '助手',
    provider: 'pi',
    instruction: '',
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    extensions_inherit_pi: false,
    followup_suggestions: false,
    max_concurrent_tasks: 1,
    created_at: '2026-11-30T01:00:00Z',
    updated_at: '2026-11-30T01:00:00Z',
    ...overrides,
  }
}

function runtime(models?: Runtime['models']): Runtime {
  return {
    id: 'r1',
    daemon_id: 'd1',
    provider: 'pi',
    status: 'online',
    max_concurrent_tasks: 1,
    created_at: '2026-11-30T01:00:00Z',
    ...(models === undefined ? {} : { models }),
  }
}

const vision = { id: 'm1', name: 'm1', provider: 'p', api: 'a', reasoning: false, context_window: 1000, max_tokens: 100, input: ['text', 'image'] }
const textOnly = { id: 'm2', name: 'm2', provider: 'p', api: 'a', reasoning: false, context_window: 1000, max_tokens: 100, input: ['text'] }
const noInputField = { id: 'm3', name: 'm3', provider: 'p', api: 'a', reasoning: false, context_window: 1000, max_tokens: 100 }

describe('modelSupportsImage', () => {
  it('treats every unknown as allowed', () => {
    // 无 agent / 无 model / 找不到 runtime / runtime 没上报 models / 找不到 model：
    // 全部放行（prd §4.3：宁可让 pi 报错，也不要误拦）。
    expect(modelSupportsImage(null, [])).toBe(true)
    expect(modelSupportsImage(undefined, [runtime()])).toBe(true)
    expect(modelSupportsImage(agent(), [runtime([textOnly])])).toBe(true)
    expect(modelSupportsImage(agent({ model: 'p/m1', runtime_id: 'gone' }), [runtime([vision])])).toBe(true)
    expect(modelSupportsImage(agent({ model: 'p/m1', runtime_id: 'r1' }), [runtime()])).toBe(true)
    expect(modelSupportsImage(agent({ model: 'p/m1', runtime_id: 'r1' }), [runtime([])])).toBe(true)
    expect(modelSupportsImage(agent({ model: 'p/nope', runtime_id: 'r1' }), [runtime([vision])])).toBe(true)
    // model 的 input 字段缺省 = 旧 pi = 没声明，也放行。
    expect(modelSupportsImage(agent({ model: 'p/m3', runtime_id: 'r1' }), [runtime([noInputField])])).toBe(true)
  })

  it('reads the model input list when it is there', () => {
    expect(modelSupportsImage(agent({ model: 'p/m1', runtime_id: 'r1' }), [runtime([vision, textOnly])])).toBe(true)
    expect(modelSupportsImage(agent({ model: 'p/m2', runtime_id: 'r1' }), [runtime([vision, textOnly])])).toBe(false)
  })
})
