import { describe, expect, it } from 'vitest'
import { connectionIssue } from './connection-issue'

describe('connectionIssue', () => {
  it('remote + never-opened reconnecting socket → unreachable warning', () => {
    expect(connectionIssue('remote', 'reconnecting', false, 'http://10.147.17.1:8080', null)).toEqual({
      tone: 'warning',
      text: '无法连接到 http://10.147.17.1:8080，正在重试…',
      showSettings: true,
    })
  })

  it('401 outranks the unreachable warning and reads as danger', () => {
    expect(connectionIssue('remote', 'reconnecting', false, 'http://h:1', 401)).toEqual({
      tone: 'danger',
      text: 'token 无效（401），请在连接设置中更新 human token',
      showSettings: true,
    })
  })

  it('401 surfaces even in local mode while the socket is not open', () => {
    expect(connectionIssue('local', 'reconnecting', true, 'http://127.0.0.1:8080', 401)?.tone).toBe('danger')
  })

  it('401 is not a banner once the socket is open — the same token just authenticated', () => {
    expect(connectionIssue('remote', 'open', true, 'http://h:1', 401)).toBeNull()
    expect(connectionIssue('local', 'open', true, 'http://127.0.0.1:8080', 401)).toBeNull()
  })

  it('no banner in local mode even when reconnecting', () => {
    expect(connectionIssue('local', 'reconnecting', false, 'http://127.0.0.1:8080', null)).toBeNull()
  })

  it('no banner when the socket did open before (dropped, not unreachable)', () => {
    expect(connectionIssue('remote', 'reconnecting', true, 'http://h:1', null)).toBeNull()
  })

  it('no banner while connecting/open or without errors', () => {
    expect(connectionIssue('remote', 'connecting', false, 'http://h:1', null)).toBeNull()
    expect(connectionIssue('remote', 'open', true, 'http://h:1', null)).toBeNull()
    expect(connectionIssue('remote', 'open', true, 'http://h:1', 500)).toBeNull()
  })
})
