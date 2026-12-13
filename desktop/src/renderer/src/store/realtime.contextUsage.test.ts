// 上下文使用率样本的 store 行为（12-13-context-usage-ring）：
// upsertContextUsage 的按 sampled_at 去旧（同刻也丢）、压缩后 tokens=null 的
// 「回落占位」覆盖语义、ui:context_usage 帧的 conversation / (issue, agent)
// 路由，以及 REST 首屏（conversation DTO / IssueDetail.context_usage）把旧值
// 折进 map 时不能盖掉更实时的帧。

import { describe, expect, it } from 'vitest'
import { RealtimeStore, conversationUsageKey, issueUsageKey } from './realtime'
import type { ContextUsageSample, Conversation, UIContextUsagePayload } from '../../../shared/protocol'

const WID_A = '11111111-1111-4111-8111-111111111111'

const T1 = '2026-12-13T10:00:01Z'
const T2 = '2026-12-13T10:00:02Z'
const T3 = '2026-12-13T10:00:03Z'

function sample(tokens: number | null, contextWindow: number | null, sampledAt = T1): ContextUsageSample {
  return { tokens, context_window: contextWindow, sampled_at: sampledAt }
}

function conversation(id: string, extra: Partial<Conversation> = {}): Conversation {
  return {
    id,
    workspace_id: WID_A,
    project_id: 'p1',
    agent_id: 'agent-1',
    title: `conv-${id}`,
    archived: false,
    created_at: '2026-12-13T09:00:00Z',
    updated_at: '2026-12-13T09:00:00Z',
    ...extra,
  }
}

/** 一个合法帧的最小公共部分（两个分键由各用例补）。 */
function frame(extra: Partial<UIContextUsagePayload>): UIContextUsagePayload {
  return {
    workspace_id: WID_A,
    task_id: 't1',
    tokens: 1000,
    context_window: 10000,
    sampled_at: T1,
    ...extra,
  }
}

describe('upsertContextUsage / getContextUsage', () => {
  it('写入一条样本后能按 key 读回，未知 key 返回 null', () => {
    const store = new RealtimeStore()
    const key = conversationUsageKey('c1')
    expect(store.getContextUsage(key)).toBeNull()

    store.upsertContextUsage(key, sample(6200, 10000))
    expect(store.getContextUsage(key)).toEqual({ tokens: 6200, context_window: 10000, sampled_at: T1 })
  })

  it('更旧的 sampled_at 被丢弃（延迟到达的 HTTP 响应不能覆盖新帧）', () => {
    const store = new RealtimeStore()
    const key = conversationUsageKey('c1')
    store.upsertContextUsage(key, sample(6200, 10000, T2))
    store.upsertContextUsage(key, sample(1000, 10000, T1))
    expect(store.getContextUsage(key)?.tokens).toBe(6200)
  })

  it('同一 sampled_at 也丢弃（幂等的重投递不该反复改写并触发渲染）', () => {
    const store = new RealtimeStore()
    const key = conversationUsageKey('c1')
    store.upsertContextUsage(key, sample(6200, 10000, T2))
    store.upsertContextUsage(key, sample(1000, 20000, T2))
    expect(store.getContextUsage(key)).toEqual({ tokens: 6200, context_window: 10000, sampled_at: T2 })
  })

  it('tokens 为 null 的新样本覆盖旧的非空值（压缩后回落占位，旧数字已经失效）', () => {
    const store = new RealtimeStore()
    const key = conversationUsageKey('c1')
    store.upsertContextUsage(key, sample(9000, 10000, T1))
    store.upsertContextUsage(key, sample(null, null, T2))
    expect(store.getContextUsage(key)).toEqual({ tokens: null, context_window: null, sampled_at: T2 })
  })
})

describe('upsertContextUsageFrame', () => {
  it('带 conversation_id 的帧写进 conversationUsageKey', () => {
    const store = new RealtimeStore()
    store.upsertContextUsageFrame(frame({ conversation_id: 'c1', tokens: 6200 }))
    expect(store.getContextUsage(conversationUsageKey('c1'))).toEqual({
      tokens: 6200,
      context_window: 10000,
      sampled_at: T1,
    })
  })

  it('带 issue_id + agent_id 的帧写进 issueUsageKey（issue 的会话按 agent 区分）', () => {
    const store = new RealtimeStore()
    store.upsertContextUsageFrame(frame({ issue_id: 'i1', agent_id: 'a1', tokens: 600, context_window: 1000 }))
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))?.tokens).toBe(600)
    // 别的 agent 不受影响。
    expect(store.getContextUsage(issueUsageKey('i1', 'a2'))).toBeNull()
  })

  it('两个分键都在时按 conversation 处理（一条 pi 会话只挂一个对话）', () => {
    const store = new RealtimeStore()
    store.upsertContextUsageFrame(frame({ conversation_id: 'c1', issue_id: 'i1', agent_id: 'a1' }))
    expect(store.getContextUsage(conversationUsageKey('c1'))?.tokens).toBe(1000)
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))).toBeNull()
  })

  it('没有 conversation_id 且缺 agent_id 的帧什么都不写', () => {
    const store = new RealtimeStore()
    store.upsertContextUsageFrame(frame({ issue_id: 'i1' }))
    // 缺 agent_id：不该退化成「该 issue 的某个 agent」或空 agent 键。
    expect(store.getContextUsage(issueUsageKey('i1', ''))).toBeNull()
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))).toBeNull()
    // 也不该退化成按 issue_id 当对话键写。
    expect(store.getContextUsage(conversationUsageKey('i1'))).toBeNull()
  })
})

describe('conversation DTO 的首屏样本', () => {
  it('upsertConversation 携带 context_usage 时立即可读（REST 首屏就有圆环）', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertConversation(conversation('c1', { context_usage: sample(6200, 10000) }))
    expect(store.getContextUsage(conversationUsageKey('c1'))).toEqual({
      tokens: 6200,
      context_window: 10000,
      sampled_at: T1,
    })
  })

  it('已有更新的帧样本时，DTO 里的旧值不覆盖它', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertContextUsage(conversationUsageKey('c1'), sample(8000, 10000, T2))
    store.upsertConversation(conversation('c1', { context_usage: sample(1000, 10000, T1) }))
    expect(store.getContextUsage(conversationUsageKey('c1'))?.tokens).toBe(8000)
  })

  it('setConversations（列表整页加载）同样把 context_usage 折进 map，且同样去旧', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertContextUsage(conversationUsageKey('c2'), sample(8000, 10000, T3))
    store.setConversations([
      conversation('c1', { context_usage: sample(2000, 10000, T1) }),
      conversation('c2', { context_usage: sample(1000, 10000, T1) }),
    ])
    expect(store.getContextUsage(conversationUsageKey('c1'))?.tokens).toBe(2000)
    // c2 已有更新的样本（更早写入但 sampled_at 更晚的 T3）。
    expect(store.getContextUsage(conversationUsageKey('c2'))?.tokens).toBe(8000)
  })
})

describe('setIssueContextUsage', () => {
  it('按 agent 分键写入 issue 的样本', () => {
    const store = new RealtimeStore()
    store.setIssueContextUsage('i1', [
      { agent_id: 'a1', tokens: 600, context_window: 1000, sampled_at: T1 },
      { agent_id: 'a2', tokens: 300, context_window: 1000, sampled_at: T1 },
    ])
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))?.tokens).toBe(600)
    expect(store.getContextUsage(issueUsageKey('i1', 'a2'))?.tokens).toBe(300)
  })

  it('不覆盖更实时的帧样本，且 samples 缺省（老服务器）时安全无事', () => {
    const store = new RealtimeStore()
    store.upsertContextUsage(issueUsageKey('i1', 'a1'), sample(900, 1000, T3))
    store.setIssueContextUsage('i1', [{ agent_id: 'a1', tokens: 600, context_window: 1000, sampled_at: T1 }])
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))?.tokens).toBe(900)
    expect(() => store.setIssueContextUsage('i2', undefined)).not.toThrow()
    expect(store.getContextUsage(issueUsageKey('i2', 'a1'))).toBeNull()
  })
})

describe('workspace 作用域与级联', () => {
  it('setCurrentWorkspace 清空采样（workspace 作用域，与 conversations / comments 一致）', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertContextUsage(conversationUsageKey('c1'), sample(6200, 10000))
    store.upsertContextUsage(issueUsageKey('i1', 'a1'), sample(600, 1000))
    expect(store.getContextUsage(conversationUsageKey('c1'))).not.toBeNull()

    store.setCurrentWorkspace('22222222-2222-4222-8222-222222222222')
    expect(store.getContextUsage(conversationUsageKey('c1'))).toBeNull()
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))).toBeNull()
  })

  it('旧的 sampled_at 字符串比较陷阱：无小数位的时间戳不能当作「更新」', () => {
    const store = new RealtimeStore()
    // '…:01Z' 作为字符串排在 '…:01.5Z' 之后（'Z' > '.'），按瞬时比较则更早。
    store.upsertContextUsage(conversationUsageKey('c1'), sample(7000, 10000, '2026-12-13T10:00:01.500Z'))
    store.upsertContextUsage(conversationUsageKey('c1'), sample(1000, 10000, '2026-12-13T10:00:01Z'))
    expect(store.getContextUsage(conversationUsageKey('c1'))?.tokens).toBe(7000)
  })
})
