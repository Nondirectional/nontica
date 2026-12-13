// 历史图片缩略图的路径解析（12-13-conversation-attachments，纯函数）。
//
// 背景：对话页的历史气泡要显示「这条消息附带的图片」，而图片内容从来不进
// 服务端的 wire（回显只有 {path,size,kind}）。desktop 直接读本机落盘的文件：
// `<cwd>/.nontica/context/<task-id>/<path>`（daemon 的任务级附件目录，见
// design §3.1）。renderer 是 sandbox，路径与字节都经 main 过一遍，所以路径
// **必须**在 main 侧校验：renderer 传来的 cwd / taskId / path 都是不可信输入。
//
// 校验规则与服务端 handler 的 validateContextFiles 同构：
//   - cwd 非空字符串；
//   - taskId 必须是 UUID 形状（路径里的一段，绝不接受 `..` / 分隔符）；
//   - path 必须相对且不含 `..` 段，resolve 后仍必须落在该任务子目录内。
// 校验不过返回 null（ipc.ts 把它翻成一条用户可读的错误），文件不存在由调用方
// （ipc.ts 的 stat）负责返回 null——两种情况语义不同，不要混起来。
//
// 抽成纯函数（不 import electron / fs）是为了能在 jsdom 下单测：main 的
// ipcMain.handle 注册需要真实的 electron 模块，vitest 里没有这套 harness。

import * as nodePath from 'node:path'

/** UUID（8-4-4-4-12），大小写不敏感；task id 是服务端生成的 UUID 字符串。 */
const TASK_ID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

/**
 * `<cwd>/.nontica/context/<taskId>/<relPath>` 的绝对路径；输入不合法或路径
 * 逃逸出该任务子目录时返回 null。
 */
export function resolveContextImagePath(cwd: unknown, taskId: unknown, relPath: unknown): string | null {
  // cwd must be absolute: a relative one would be resolved against the main
  // process's own cwd, which is nowhere the task ran. The server always sends
  // an absolute task.cwd; anything else is not a path we should touch.
  if (typeof cwd !== 'string' || !nodePath.isAbsolute(cwd)) return null
  if (typeof taskId !== 'string' || !TASK_ID_RE.test(taskId)) return null
  if (typeof relPath !== 'string' || relPath === '') return null
  // 绝对路径永远不合法：客户端只能指向任务目录里的相对文件。
  if (nodePath.isAbsolute(relPath)) return null
  // `..` 段在 Windows 上也可能写成反斜杠，两种分隔符都查。
  if (relPath.split(/[\\/]/).includes('..')) return null
  const root = nodePath.resolve(cwd, '.nontica', 'context', taskId)
  const target = nodePath.resolve(root, relPath)
  // 前缀 + 分隔符：防 `/root/task2` 这种「前缀相同但是兄弟目录」的匹配。
  if (!target.startsWith(root + nodePath.sep)) return null
  return target
}
