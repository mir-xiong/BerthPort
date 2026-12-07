import { request } from './api'

export type SyncMode = 'merge' | 'push' | 'pull'
export interface SyncConfig {
  provider: 'webdav'
  url: string
  directory: string
  user: string
  password?: string
  passphrase?: string
  device: string
  auto: boolean
  interval: number
  mode: SyncMode
  scope: string[] | null
  conditional: boolean
}
export interface SyncInfo {
  config: SyncConfig
  configured: boolean
  status: {
    initialized: boolean
    local_revision: string
    last_attempt: string
    last_success: string
    next: string
    error: string
    conflicts: number
    notice: string
  }
}
export interface BackupVersion {
  id: string
  date: string
  device: string
  kind: 'local' | 'sync' | 'manual'
}
export interface SyncRequest {
  mode: SyncMode | 'restore'
  version?: string
  token?: string
  choices?: Record<string, 'local' | 'remote'>
  reveal?: boolean
}
export interface SyncConflict {
  key: string
  id: string
  object: string
  field: string
  local: string
  remote: string
  reason: string
}
export interface Change {
  object: string
  action: string
  lan: boolean
}
export interface SyncPlan {
  local_time: string
  token: string
  conflicts: SyncConflict[] | null
  local: Change[] | null
  remote: Change[] | null
  local_count: number
  remote_count: number
  device: string
  version: BackupVersion
  applied: boolean
  stale: boolean
  blocked: boolean
}
const action = <T>(path: string, body: unknown, method = 'POST') =>
  request<T>(`/sync/${path}`, { method, body: JSON.stringify(body) })
export const syncApi = {
  info: () => request<SyncInfo>('/sync'),
  configure: (config: SyncConfig, test: boolean) =>
    action<SyncInfo>(test ? 'test' : 'config', config, test ? 'POST' : 'PUT'),
  history: () => request<BackupVersion[]>('/sync/history'),
  recoveryPoints: () => request<BackupVersion[]>('/sync/history?local=true'),
  backup: () => action<BackupVersion>('backup', {}),
  remove: (id: string) => action<boolean>('history/' + encodeURIComponent(id), {}, 'DELETE'),
  run: (req: SyncRequest) => action<SyncPlan>('run', req),
}
