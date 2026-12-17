// ConnectionPanel component tests (12-10-settings-master-detail): the
// settings-page panel with no props — mode switch shows/hides fields,
// invalid URL blocks save+probe, probe renders three states, save succeeds
// (mock IPC) and reveals the "重新连接" button which calls restart() + the
// redial channel; no 关闭 button and no close action exists (AC4).

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, waitFor, act } from '@testing-library/react'
import { ConnectionPanel } from './ConnectionPanel'
import { ToastProvider } from '@non/ui'
import type { PublicDesktopConfig } from '../../../../shared/types'

const { getConfigMock, saveConfigMock, restartMock, probeFetchMock, requestRealtimeRedialMock, toastError, toastSuccess } = vi.hoisted(() => ({
  getConfigMock: vi.fn(),
  saveConfigMock: vi.fn(),
  restartMock: vi.fn(),
  probeFetchMock: vi.fn(),
  requestRealtimeRedialMock: vi.fn(),
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
}))

// ConnectionPanel only touches the redial channel; everything else in
// realtime/ws stays unmocked-but-unimported here.
vi.mock('../../realtime/ws', () => ({
  requestRealtimeRedial: requestRealtimeRedialMock,
}))

// 只 mock useToast（卸载守卫的用例要断言「切走后 toast 仍发出」），kit 的
// 其余组件保持真实。
vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({
      error: toastError,
      success: toastSuccess,
      info: (): void => {},
      warning: (): void => {},
    }),
  }
})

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
  codex_executable: 'codex',
  providers: ['pi'],
}

vi.stubGlobal('fetch', probeFetchMock)

function mockBridge(cfg: Partial<PublicDesktopConfig>): void {
  getConfigMock.mockResolvedValue({ ...baseConfig, ...cfg })
}

function renderPanel(): { unmount: () => void } {
  const view = render(
    <ToastProvider>
      <ConnectionPanel />
    </ToastProvider>,
  )
  return { unmount: view.unmount }
}

beforeEach(() => {
  cleanup()
  getConfigMock.mockReset()
  saveConfigMock.mockReset()
  restartMock.mockReset()
  probeFetchMock.mockReset()
  requestRealtimeRedialMock.mockReset()
  toastError.mockReset()
  toastSuccess.mockReset()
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

describe('ConnectionPanel', () => {
  it('local mode: hides remote fields, shows the local note', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderPanel()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    expect(screen.getByLabelText(/模式/)).toBeInTheDocument()
    expect(screen.queryByLabelText(/server 地址/)).not.toBeInTheDocument()
    expect(screen.getByText(/本机托管模式将自动启动/)).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Pi' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Codex' })).not.toBeChecked()
    expect(screen.queryByLabelText(/Codex 可执行文件/)).not.toBeInTheDocument()
  })

  it('falls back to legacy Pi-only when an older main omits the new runtime fields', async () => {
    const legacy: Record<string, unknown> = { ...baseConfig }
    delete legacy.providers
    delete legacy.codex_executable
    getConfigMock.mockResolvedValue(legacy)
    renderPanel()
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())
    expect(screen.getByRole('checkbox', { name: 'Pi' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Codex' })).not.toBeChecked()
  })

  it('saves explicit Codex-only providers and codex_executable without Pi', async () => {
    mockBridge({ mode: 'local', remote_url: '', providers: ['pi'], codex_executable: 'codex' })
    saveConfigMock.mockResolvedValue({
      ...baseConfig,
      mode: 'local',
      providers: ['codex'],
      codex_executable: '/opt/codex',
    })
    renderPanel()
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())

    fireEvent.click(screen.getByRole('checkbox', { name: 'Pi' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Codex' }))
    fireEvent.change(screen.getByLabelText(/human token/), { target: { value: 'local-test-human' } })
    fireEvent.change(screen.getByLabelText(/Codex 可执行文件/), { target: { value: ' /opt/codex ' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(saveConfigMock).toHaveBeenCalledTimes(1))
    expect(saveConfigMock.mock.calls[0][0]).toEqual({
      mode: 'local',
      remote_url: '',
      human_token: 'local-test-human',
      providers: ['codex'],
      codex_executable: '/opt/codex',
    })
  })

  it('requires at least one local engine and a Codex executable when Codex is enabled', async () => {
    mockBridge({ mode: 'local', remote_url: '', providers: ['pi'], codex_executable: 'codex' })
    renderPanel()
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())

    fireEvent.click(screen.getByRole('checkbox', { name: 'Pi' }))
    expect(screen.getByText('请至少启用一个执行引擎')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()

    fireEvent.click(screen.getByRole('checkbox', { name: 'Codex' }))
    fireEvent.change(screen.getByLabelText(/Codex 可执行文件/), { target: { value: ' ' } })
    expect(screen.getByText('请填写 Codex 可执行文件')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(saveConfigMock).not.toHaveBeenCalled()
  })

  it('switching to remote reveals URL + token fields', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderPanel()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    expect(screen.getByLabelText(/server 地址/)).toBeInTheDocument()
    expect(screen.getByLabelText(/human token/)).toBeInTheDocument()
  })

  it('switching to remote with an empty address shows the required error and keeps save disabled', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderPanel()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    expect(screen.getByText('请填写 server 地址')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '测试连接' })).toBeDisabled()
  })

  it('invalid remote URL blocks save and probe with an inline error', async () => {
    mockBridge({ mode: 'local', remote_url: '' })
    renderPanel()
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
    renderPanel()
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
    renderPanel()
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
    expect(toastSuccess).toHaveBeenCalledWith('已保存并已切换到远程模式')
    expect(screen.getByRole('button', { name: '重新连接' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '重新连接' }))
    await waitFor(() => expect(restartMock).toHaveBeenCalledTimes(1))
    // The restart alone does nothing to a remote-mode socket (the supervisor
    // only re-emits the identical status): the explicit redial makes App
    // retarget the live client.
    expect(requestRealtimeRedialMock).toHaveBeenCalledTimes(1)
    // AC4：重新连接成功后没有任何关闭动作，也不再有关闭按钮——页面留在
    // 原地（离开设置页 = 用户切到别的视图）。
    expect(screen.queryByRole('button', { name: '关闭' })).not.toBeInTheDocument()
  })

  it('a same-mode save (remote address edit) keeps the re-dial wording', async () => {
    mockBridge({ mode: 'remote', remote_url: 'http://old.example:8080', has_human_token: true })
    renderPanel()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalledTimes(1))
    expect(toastSuccess).toHaveBeenCalledWith('已保存。地址变化已即时生效；token 变更请点「重新连接」')
  })

  it('a failed restart does not request a redial', async () => {
    mockBridge({ mode: 'local', remote_url: '', has_human_token: true })
    restartMock.mockRejectedValue(new Error('restart failed'))
    renderPanel()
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
    renderPanel()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    chooseMode('远程客户端')
    fireEvent.change(screen.getByLabelText(/server 地址/), { target: { value: 'http://10.147.17.1:8080' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: '重新连接' })).not.toBeInTheDocument()
  })

  it('token left empty with has_human_token=true is omitted from the patch', async () => {
    mockBridge({ mode: 'remote', remote_url: 'http://10.147.17.1:8080', has_human_token: true })
    renderPanel()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(saveConfigMock).toHaveBeenCalled())
    expect(saveConfigMock.mock.calls[0][0]).toEqual({ mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
  })

  it('never renders a 关闭 button (the page has no close semantics)', () => {
    // AC4 的独立回归：无论面板处于什么状态，「关闭」按钮都不存在——旧弹窗
    // 时代的 footer 有它，内嵌面板没有（离开设置页 = 切到别的视图）。
    mockBridge({ mode: 'local', remote_url: '' })
    renderPanel()
    expect(screen.queryByRole('button', { name: '关闭' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '保存' })).toBeInTheDocument()
  })

  // --- 卸载后的在途请求 ----------------------------------------------------
  // 弹窗时代本组件常驻不卸载；改为设置页内嵌面板后每次切走都会卸载。
  //
  // 这里**不**测「本地 setState 被守卫丢弃」：ConnectionPanel 是叶子组件，
  // 整棵卸载后本地 setState 在 jsdom 下零可观察（React 19 静默 no-op，
  // 不报错不渲染），那样的用例删掉守卫也照样通过（12-10 评审实证）。守卫
  // 本身的契约锁在 features/shared/useAlive.test.tsx。
  //
  // 能测且值得测的是两个**刻意的例外**：它们不受存活守卫，把守卫写过头
  // （连 toast / redial 一起 return 掉）会使用户切走后丢失全局反馈。

  it('a save response landing after unmount still toasts (global feedback is not guarded)', async () => {
    let resolveSave: (cfg: PublicDesktopConfig) => void = () => {}
    saveConfigMock.mockReturnValueOnce(
      new Promise<PublicDesktopConfig>((resolve) => {
        resolveSave = resolve
      }),
    )
    mockBridge({ mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
    const { unmount } = renderPanel()
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    expect(saveConfigMock).toHaveBeenCalledTimes(1)
    // 用户切走（面板卸载）后响应才落地。
    unmount()
    await act(async () => {
      resolveSave({ ...baseConfig, mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
      await Promise.resolve()
    })
    // 守卫写过头的回归：若把 toast 挪到 `if (!alive.current) return` 之后，
    // 用户切走后就不知道保存成功/失败了。
    expect(toastSuccess).toHaveBeenCalledTimes(1)
    expect(toastError).not.toHaveBeenCalled()
  })

  it('a save failure landing after unmount still toasts the error', async () => {
    saveConfigMock.mockImplementationOnce(
      () =>
        new Promise<PublicDesktopConfig | null>((_, reject) =>
          setTimeout(() => reject(new Error('boom')), 0),
        ),
    )
    mockBridge({ mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
    const { unmount } = renderPanel()
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    unmount()
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('保存失败'))
    expect(toastSuccess).not.toHaveBeenCalled()
  })

  it('a 重新连接 that finishes after unmount still requests the redial', async () => {
    let resolveRestart: () => void = () => {}
    restartMock.mockReturnValueOnce(
      new Promise<void>((resolve) => {
        resolveRestart = resolve
      }),
    )
    mockBridge({ mode: 'remote', remote_url: 'http://10.147.17.1:8080' })
    const { unmount } = renderPanel()
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' })).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(screen.getByRole('button', { name: '重新连接' })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: '重新连接' }))
    expect(restartMock).toHaveBeenCalledTimes(1)
    unmount()
    await act(async () => {
      resolveRestart()
      await Promise.resolve()
    })
    // redial 是模块级通道，不随面板存活：用户点过的重连必须完成。守卫写过
    // 头（把它挪进 if (alive.current)）会让这次重连静默丢失。
    expect(requestRealtimeRedialMock).toHaveBeenCalledTimes(1)
  })
})
