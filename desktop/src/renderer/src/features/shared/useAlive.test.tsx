// useAlive 契约测试：这是「卸载后丢弃响应」约定唯一能真失败的自动化保护
// （见 useAlive.ts 头注释的可测性说明——单个调用点的守卫在 jsdom 下不可
// 观察，所以约定锁在 hook 上）。每条用例都直接断言 ref 的值，而不是
// 「卸载后 setState 没报错」——后者在 React 19 下无论守卫在不在都成立。

import { describe, expect, it } from 'vitest'
import { act, render } from '@testing-library/react'
import { StrictMode } from 'react'
import { useAlive, type AliveRef } from './useAlive'

/** 把 hook 返回的 ref 交到测试手里（同一个对象，闭包捕获的就是它）。
 *  用 holder 而不是裸 let：TS 的控制流分析看不到回调在渲染期间被同步
 *  调用，会把 `let ref: AliveRef | null` 在赋值后仍收窄成 never。 */
function Grab({ onRef }: { onRef: (ref: AliveRef) => void }) {
  onRef(useAlive())
  return null
}

function grabRef(): { holder: { ref: AliveRef | null }; onRef: (ref: AliveRef) => void } {
  const holder: { ref: AliveRef | null } = { ref: null }
  return { holder, onRef: (ref) => (holder.ref = ref) }
}

describe('useAlive', () => {
  it('is true while mounted and reads false after unmount', () => {
    const { holder, onRef } = grabRef()
    const { unmount } = render(<Grab onRef={onRef} />)
    expect(holder.ref?.current).toBe(true)
    act(() => {
      unmount()
    })
    expect(holder.ref?.current).toBe(false)
  })

  it('stays true across re-renders (only unmount flips it)', () => {
    const { holder, onRef } = grabRef()
    const seen: boolean[] = []
    const { rerender } = render(<Grab onRef={(r) => (holder.ref = r)} />)
    seen.push(holder.ref?.current ?? false)
    rerender(<Grab onRef={onRef} />)
    seen.push(holder.ref?.current ?? false)
    // 两次渲染后 ref 始终为 true：守卫不会因为一次普通的重渲染就把在途
    // 请求的结果丢掉。
    expect(seen).toEqual([true, true])
  })

  it('re-arms to true under StrictMode (setup → cleanup → setup)', () => {
    // StrictMode 双调用：setup → cleanup → setup。cleanup 置 false 后第二次
    // setup 必须复位为 true，否则首帧之后到达的所有响应都会被当成「已卸载」
    // 而丢弃——表现是「保存成功但界面没反应」，且只在开发模式出现。
    const { holder, onRef } = grabRef()
    const { unmount } = render(
      <StrictMode>
        <Grab onRef={onRef} />
      </StrictMode>,
    )
    expect(holder.ref?.current).toBe(true)
    act(() => {
      unmount()
    })
    expect(holder.ref?.current).toBe(false)
  })
})
