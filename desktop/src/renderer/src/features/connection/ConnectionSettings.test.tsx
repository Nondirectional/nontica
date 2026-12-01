// ConnectionSettings component tests: mode switch shows/hides fields,
// invalid URL blocks save+probe, probe renders three states, save succeeds
// (mock IPC) and reveals the "重新连接" button which calls restart().

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react'
import { ConnectionSettings } from './ConnectionSettings'
import { ToastProvider } from '@non/ui'
import type { PublicDesktopConfig } from '../../../../shared/types'

const { getConfigMock, saveConfigMock, restartMock, probeFetchMock, requestRealtimeRedialMock } = vi.hoisted(() => ({
  getConfigMock: vi.fn(),
  saveConfigMock: vi.fn(),
  restartMock: vi.fn(),
  probeFetchMock: vi.fn(),
  requestRealtimeRedialMock: vi.fn(),
}))

// ConnectionSettings only touches the redial channel; everything else in
// realtime/ws stays unmocked-but-unimported here.
vi.mock('../../realtime/ws', () => ({
  requestRealtimeRedial: requestRealtimeRedialMock,
}))

const baseConfig: PublicDesktopConfig = {
  database_url: 'postgres://db/local',
  bind_addr: '127.0.0.1',
  port: 8080,
  mode: 'local',
  remote_url: '',
  has_daemon_token: true,
  has_human_token: false,
  max_concurrent: 4,
  pi_executable: 'pi',
}

vi.stubGlobal('fetch', probeFetchMock)

function mockBridge(cfg: Partial<PublicDesktopConfig>): void {
  getConfigMock.mockResolvedValue({ ...baseConfig, ...cfg })
}

function renderDialog(): void {
  render(
    <ToastProvider>
      <ConnectionSettings open={true} onOpenChange={() => {}} />
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  getConfigMock.mockReset()
  saveConfigMock.mockReset()
  restartMock.mockReset()
  probeFetchMock.mockReset()
  requestRealtimeRedialMock.mockReset()
  saveConfigMock.mockResolvedValue({ ...baseConfig, mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
  restartMock.mockResolvedValue(undefined)
  Object.defineProperty(window, 'nontica', {
    configurable: true,
    value: { getConfig: getConfigMock, saveConfig: saveConfigMock, restart: restartMock },
  })
})

afterEach(() => {
  cleanup()
})

/** Open the Radix Select and pick an option (plain click works in jsdom —
 * the kit Select's trigger falls through to the non-mouse path). */
function chooseMode(label: string): void {
  fireEvent.click(screen.getByRole('combobox'))
  fireEvent.click(screen.getByRole('option', { name: label }))
}

describe('ConnectionSettings', () => {
  it('local mode: hides remote fields, shows the local note', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    expect(screen.getByLabelText(/模式/)).toBeInTheDocument()
    expect(screen.queryByLabelText(/server 地址/)).not.toBeInTheDocument()
    expect(screen.getByText(/本机托管模式将自动启动/)).toBeInTheDocument()
  })

  it('switching to remote reveals URL + token fields', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    expect(screen.getByLabelText(/server 地址/)).toBeInTheDocument()
    expect(screen.getByLabelText(/human token/)).toBeInTheDocument()
  })

  it('switching to remote with an empty address shows the required error and keeps save disabled', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    expect(screen.getByText('请填写 server 地址')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '测试连接' })).toBeDisabled()
  })

  it('invalid remote URL blocks save and probe with an inline error', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://h:8080/api' } })
    fireEvent.click(screen.getByRole('button', { name: '测试连接' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(screen.getByText('地址不能包含路径')).toBeInTheDocument()
    expect(probeFetchMock).not.toHaveBeenCalled()
    expect(saveConfigMock).not.toHaveBeenCalled()
  })

  it('probe reports ok / unauthorized / unreachable', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })

    probeFetchMock.mockResolvedValue({ status: 200, ok: true })
    fireEvent.click(screen.getByRole('button', { name: '测试连接' }))
    await waitFor(() => expect(screen.getByText('连接成功，token 有效')).toBeInTheDocument())

    probeFetchMock.mockImplementation((url: unknown) =>
      Promise.resolve(String(url).endsWith('/api/health') ? { status: 200, ok: true } : { status: 401, ok: false }),
    )
    fireEvent.click(screen.getByRole('button', { name: '测试连接' }))
    await waitFor(() => expect(screen.getByText('服务器可达，但 token 无效')).toBeInTheDocument())

    probeFetchMock.mockRejectedValue(new Error('network down'))
    fireEvent.click(screen.getByRole('button', { name: '测试连接' }))
    await waitFor(() => expect(screen.getByText('无法连接到该地址（网络不可达或被浏览器策略拦截）')).toBeInTheDocument())
  })

  it('save sends the patch and reveals 重新连接 which calls restart()', async () => {
    // Local → remote is a mode change: saveConfig itself restarts the
    // supervisor, so the toast says the switch already happened. The banner
    // + 重新连接 stay (a token edit still needs the explicit redial).
    mockBridge({ mode: 'local', remote_url: '', has_human_token: true })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })
    fireEvent.change(screen.getByLabelText(/human token/), { target: { value: 'tok-1' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalledTimes(1))
    expect(saveConfigMock.mock.calls[0][0]).toEqual({
      mode: 'remote',
      remote_url: 'http://10.147.17.1:8080',
      human_token: 'tok-1',
    })
    expect(screen.getByText('已保存并已切换到远程模式')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重新连接' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '重新连接' }))
    await waitFor(() => expect(restartMock).toHaveBeenCalledTimes(1))
    // The restart alone does nothing to a remote-mode socket (the supervisor
    // only re-emits the identical status): the explicit redial makes App
    // retarget the live client.
    expect(requestRealtimeRedialMock).toHaveBeenCalledTimes(1)
  })

  it('a same-mode save (remote address edit) keeps the re-dial wording', async () => {
    mockBridge({ mode: 'remote', remote_url: 'http://old.example:8080', has_human_token: true })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalledTimes(1))
    expect(screen.getByText('已保存。地址变化已即时生效；token 变更请点「重新连接」')).toBeInTheDocument()
  })

  it('a failed restart does not request a redial', async () => {
    mockBridge({ mode: 'local', remote_url: '', has_human_token: true })
    restartMock.mockRejectedValue(new Error('restart failed'))
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getByRole('button', { name: '重新连接' }))
    await waitFor(() => expect(restartMock).toHaveBeenCalledTimes(1))
    expect(requestRealtimeRedialMock).not.toHaveBeenCalled()
  })

  it('saveConfig returning null surfaces the failure toast (no reconnect)', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    saveConfigMock.mockResolvedValue(null)
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: '重新连接' })).not.toBeInTheDocument()
  })

  it('token left empty with has_human_token=true is omitted from the patch', async () => {
    mockBridge({ mode: 'remote', remote_url: 'http://10.147.17.1:8080', has_human_token: true })
    renderDialog()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalled())
    expect(saveConfigMock.mock.calls[0][0]).toEqual({ mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
  })
})
