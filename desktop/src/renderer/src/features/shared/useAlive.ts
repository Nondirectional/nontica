// 存活守卫（12-09-agents-master-detail 引入的约定，12-10 抽成 hook）：
// 「卸载后到达的请求结果一律丢弃」——组件在途的请求响应落地时，用户可能
// 已经切走（父组件按 key 重挂载，或整棵页面卸载），此时再 setState 轻则
// 打在已卸载组件上，重则通过 onSaved 这类回调把 UI 拽回旧对象、丢掉用户
// 正在输入的内容。
//
// 用法：`.then` / `.finally` 里 `if (!alive.current) return`（或
// `if (alive.current) setX(...)`）。两个刻意的例外，不要一并「守卫」：
//   - toast：全局反馈，不依赖组件存活，用户切走后也该知道保存失败了；
//   - 模块级通道（如 requestRealtimeRedial）：用户点过的动作必须完成。
//
// ref 而不是 state：它在 effect cleanup 里被写，不该触发重渲染。effect
// 内先置 true 是为 StrictMode 双调用——cleanup 置 false 后 re-run 时要复位。
//
// 可测性说明：React 18 起对已卸载组件的 setState 是静默 no-op（不抛错、
// 不打 console.error、不触发渲染），所以「卸载后 setState 的后果」在 jsdom
// 下**不可观察**——不要为单个调用点写「响应在卸载后落地」的用例，那类
// 用例在删掉守卫后照样通过（12-10 评审实证）。守卫的保护落在两处：
//   1. 本 hook 的契约（useAlive.test.tsx：卸载后 alive.current === false）；
//   2. 调用点与 AgentForm / ConnectionPanel 保持同形（code review）。
// 只有当被守卫的回调会改动**仍然存活**的父组件状态时（AgentForm 的
// onSaved），才能写出真能失败的集成用例（AgentsPage.test.tsx）。

import { useEffect, useRef } from 'react'

/** 读取方式：`alive.current`。挂载期间恒为 true，卸载后恒为 false。 */
export interface AliveRef {
  readonly current: boolean
}

export function useAlive(): AliveRef {
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
    }
  }, [])
  return alive
}
