import type { SupervisorState, SupervisorStatus } from '../../../shared/types'

/** Build the Chinese status line shown in the header badge. */
export function supervisorStateLabel(status: SupervisorStatus): string {
  const base = stateLabel(status.state)
  if (status.reason === 'port-in-use') return `${base}（端口被占用）`
  if (status.reason === 'binaries-missing') return `${base}（缺二进制）`
  if (status.reason === 'no-dsn') return `${base}（未配置数据库）`
  return base
}

/** Chinese label per supervisor state (design §4.3). */
export function stateLabel(state: SupervisorState): string {
  switch (state) {
    case 'unavailable':
      return '不可用'
    case 'stopped':
      return '已停止'
    case 'migrating':
      return '迁移数据库…'
    case 'starting-server':
      return '启动服务…'
    case 'waiting-health':
      return '等待服务就绪…'
    case 'starting-daemon':
      return '启动守护进程…'
    case 'running':
      return '运行中'
    case 'degraded':
      return '异常'
    case 'db-unreachable':
      return '数据库不可达'
    case 'remote':
      return '远程连接'
    case 'stopping':
      return '正在停止…'
  }
}
