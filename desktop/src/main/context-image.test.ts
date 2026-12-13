// resolveContextImagePath 单测：起点与终点都在纯函数里，不需要 electron harness。
// 这里锁的是「renderer 传来的路径不可信」这条安全边界（directory-structure
// §File bytes never enter the renderer directly）。

import { describe, expect, it } from 'vitest'
import { resolveContextImagePath } from './context-image'

const CWD = '/repo'
const TID = '0f8fad5b-d9cb-469f-a165-70867728950e'

describe('resolveContextImagePath', () => {
  it('resolves a relative path inside the task context directory', () => {
    expect(resolveContextImagePath(CWD, TID, 'shot.png')).toBe(`/repo/.nontica/context/${TID}/shot.png`)
    // 子目录合法（文件落盘时保留了 cwd 下的目录结构）。
    expect(resolveContextImagePath(CWD, TID, 'img/a.webp')).toBe(`/repo/.nontica/context/${TID}/img/a.webp`)
    // 大写 taskId 也接受（UUID 大小写不敏感）。
    expect(resolveContextImagePath(CWD, TID.toUpperCase(), 'shot.png')).toBe(`/repo/.nontica/context/${TID.toUpperCase()}/shot.png`)
  })

  it('rejects every escape shape', () => {
    // 相对逃逸 / 深层逃逸：解析后跑到任务目录之外。
    expect(resolveContextImagePath(CWD, TID, '../secret.png')).toBeNull()
    expect(resolveContextImagePath(CWD, TID, 'a/../../secret.png')).toBeNull()
    // 反斜杠写法的 .. 段（Windows 客户端）。
    expect(resolveContextImagePath(CWD, TID, 'a\\..\\..\\secret.png')).toBeNull()
    // 绝对路径从来不合法。
    expect(resolveContextImagePath(CWD, TID, '/etc/passwd')).toBeNull()
    // 前缀相同的兄弟目录：`<root> / <root>-evil` 不能被 startsWith 放过。
    expect(resolveContextImagePath(CWD, TID, '../' + TID + '-evil/x.png')).toBeNull()
  })

  it('rejects a taskId that is not a bare UUID', () => {
    expect(resolveContextImagePath(CWD, '..', 'shot.png')).toBeNull()
    expect(resolveContextImagePath(CWD, '../../etc', 'x.png')).toBeNull()
    expect(resolveContextImagePath(CWD, '', 'shot.png')).toBeNull()
    expect(resolveContextImagePath(CWD, 'not-a-uuid', 'shot.png')).toBeNull()
  })

  it('rejects a missing cwd or path', () => {
    expect(resolveContextImagePath('', TID, 'shot.png')).toBeNull()
    expect(resolveContextImagePath(undefined, TID, 'shot.png')).toBeNull()
    expect(resolveContextImagePath(CWD, TID, '')).toBeNull()
    expect(resolveContextImagePath(CWD, TID, 42)).toBeNull()
  })

  it('rejects a relative cwd', () => {
    // A relative cwd would resolve against the main process's own cwd — a
    // directory that has nothing to do with where the task ran. The server
    // always sends an absolute task.cwd; anything else is not ours to open.
    expect(resolveContextImagePath('repo', TID, 'shot.png')).toBeNull()
    expect(resolveContextImagePath('./repo', TID, 'shot.png')).toBeNull()
    expect(resolveContextImagePath('../repo', TID, 'shot.png')).toBeNull()
  })
})
