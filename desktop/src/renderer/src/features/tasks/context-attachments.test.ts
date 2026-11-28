// context-attachments.ts: target-path rule and list merge (dedupe / cap).

import { describe, expect, it } from 'vitest'
import {
  attachmentTargetPath,
  mergeAttachments,
  pathsFromDrop,
  MAX_CONTEXT_ATTACHMENTS,
  type ContextAttachment,
} from './context-attachments'

function att(path: string, size = 1): ContextAttachment {
  return { sourcePath: `/abs/${path}`, path, size }
}

describe('attachmentTargetPath', () => {
  it('keeps the sub-directory structure for files under cwd', () => {
    expect(attachmentTargetPath('/work/repo/docs/a/b.md', '/work/repo')).toBe('docs/a/b.md')
  })

  it('tolerates a trailing separator and surrounding whitespace on cwd', () => {
    expect(attachmentTargetPath('/work/repo/x.md', '  /work/repo/  ')).toBe('x.md')
  })

  it('collapses files outside cwd to their basename (same rule as the CLI)', () => {
    expect(attachmentTargetPath('/elsewhere/notes.md', '/work/repo')).toBe('notes.md')
    expect(attachmentTargetPath('/work/repo-other/notes.md', '/work/repo')).toBe('notes.md')
    expect(attachmentTargetPath('/work/repo/../secret.txt', '/work/repo')).toBe('secret.txt')
  })

  it('falls back to basename when cwd is blank', () => {
    expect(attachmentTargetPath('/x/y/z.txt', '')).toBe('z.txt')
    expect(attachmentTargetPath('/x/y/z.txt', '   ')).toBe('z.txt')
  })

  it('normalises Windows separators', () => {
    expect(attachmentTargetPath('C:\\work\\repo\\docs\\a.md', 'C:\\work\\repo')).toBe('docs/a.md')
    expect(attachmentTargetPath('D:\\other\\a.md', 'C:\\work\\repo')).toBe('a.md')
  })
})

describe('mergeAttachments', () => {
  it('appends in order and keeps existing entries', () => {
    const result = mergeAttachments([att('a.md')], [att('b.md'), att('c.md')])
    expect(result.attachments.map((a) => a.path)).toEqual(['a.md', 'b.md', 'c.md'])
    expect(result.dropped).toBe(0)
  })

  it('de-duplicates by target path; the existing entry wins', () => {
    const existing = att('a.md', 10)
    const result = mergeAttachments([existing], [att('a.md', 99)])
    expect(result.attachments).toEqual([existing])
    expect(result.dropped).toBe(0)
  })

  it('caps the list and counts what was dropped', () => {
    const twenty = Array.from({ length: MAX_CONTEXT_ATTACHMENTS }, (_, i) => att(`f${i}.md`))
    const result = mergeAttachments(twenty, [att('new1.md'), att('f0.md'), att('new2.md')])
    expect(result.attachments).toHaveLength(MAX_CONTEXT_ATTACHMENTS)
    // A duplicate beyond the cap is a duplicate, not a drop.
    expect(result.dropped).toBe(2)
  })

  it('honours a custom maxCount', () => {
    const result = mergeAttachments([att('a.md')], [att('b.md'), att('c.md')], { maxCount: 2 })
    expect(result.attachments.map((a) => a.path)).toEqual(['a.md', 'b.md'])
    expect(result.dropped).toBe(1)
  })
})

describe('pathsFromDrop', () => {
  it('maps through the preload helper and skips empty paths', () => {
    const a = new File(['a'], 'a.txt')
    const b = new File(['b'], 'b.txt')
    const list = [a, b] as unknown as FileList
    const paths = pathsFromDrop(list, (f) => (f === a ? '/abs/a.txt' : ''))
    expect(paths).toEqual(['/abs/a.txt'])
  })

  it('returns an empty list for null / undefined', () => {
    expect(pathsFromDrop(null, () => '/x')).toEqual([])
    expect(pathsFromDrop(undefined, () => '/x')).toEqual([])
  })
})
