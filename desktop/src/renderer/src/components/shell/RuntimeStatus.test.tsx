import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { realtimeStore } from '../../store/realtime'
import { RuntimeStatus } from './RuntimeStatus'

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

it('shows separate engines on one device and drops cleared catalog entries without closing', () => {
  const model = {
    id: 'demo', provider: 'vendor', name: '', api: '', reasoning: true, context_window: 0, max_tokens: 0,
  }
  const rt = {
    id: 'cx', daemon_id: 'same', provider: 'codex', device_name: 'Mac', status: 'online',
    max_concurrent_tasks: 1, created_at: '', models: [{ ...model, thinking_levels: ['high'] }],
  }
  realtimeStore.upsertRuntime(rt)
  realtimeStore.upsertRuntime({ ...rt, id: 'pi', provider: 'pi', models: [model] })
  render(<RuntimeStatus />)
  fireEvent.click(screen.getByRole('button', { name: '查看运行时' }))
  expect(screen.getByText(/YOLO/)).toBeTruthy()
  expect(screen.getByText('Mac · Pi')).toBeTruthy()
  expect(screen.getByText('Mac · Codex')).toBeTruthy()
  expect(screen.getByText(/demo · 推理强度 high/)).toBeTruthy()
  act(() => realtimeStore.upsertRuntime({ ...rt, models: [], blocked_reason: 'models_unavailable' }))
  expect(screen.queryByText(/推理强度 high/)).toBeNull()
  expect(screen.getByText('vendor/demo')).toBeTruthy()
  expect(screen.getByText('在线，暂不可用')).toBeTruthy()
})
