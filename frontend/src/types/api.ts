// 与后端 service 层结构一一对应

export type Protocol =
  | 'ss'
  | 'ssr'
  | 'vmess'
  | 'vless'
  | 'trojan'
  | 'hysteria'
  | 'hysteria2'
  | 'tuic'
  | 'anytls'
  | 'socks5'
  | 'http'

export type Config = Record<string, unknown>

export interface Page<T> {
  items: T[]
  total: number
  page: number
  size: number
}

export interface TagBrief {
  id: number
  name: string
  color: string
}

export interface Tag extends TagBrief {
  created_at: string
  updated_at: string
  node_count: number
}

export interface Node {
  id: number
  name: string
  original_name: string
  protocol: Protocol
  server: string
  port: number
  config: Config
  fingerprint: string
  source: 'manual' | 'import' | 'subscription'
  subscription_id: number | null
  status: 'active' | 'stale'
  enabled: boolean
  sort: number
  last_delay_ms: number | null
  last_tested_at: string | null
  tags: TagBrief[]
  groups: { id: number; name: string; source: 'manual' | 'auto' }[]
  created_at: string
  updated_at: string
}

export interface NodeInput {
  name: string
  protocol: Protocol
  server: string
  port: number
  config: Config
  enabled?: boolean
  tag_ids?: number[]
  // 不存在的标签在保存时创建
  tag_names?: string[]
}

export interface NodeQuery {
  page?: number
  size?: number
  keyword?: string
  protocol?: string
  tag_id?: number
  group_id?: number
  subscription_id?: number
  status?: string
  enabled?: boolean
}

export interface PortRef {
  id: number
  port: number
  name: string
}

export interface NodeImpact {
  ports: PortRef[]
  groups: string[]
}

export type BatchAction =
  | 'delete'
  | 'enable'
  | 'disable'
  | 'add_tags'
  | 'remove_tags'
  | 'add_to_group'
  | 'remove_from_group'

export type Strategy = 'select' | 'url-test' | 'fallback' | 'load-balance'

export interface AutoRule {
  match: 'any' | 'all'
  tag_ids: number[]
  subscription_ids: number[]
  name_regex: string
}

export interface Group {
  id: number
  name: string
  strategy: Strategy
  test_url: string
  interval_sec: number
  tolerance_ms: number
  lb_strategy: string
  auto_rule: AutoRule | null
  selected_node_id: number | null
  enabled: boolean
  sort: number
  member_count: number
  manual_count: number
  selected_name: string
}

export interface GroupInput {
  name: string
  strategy: Strategy
  test_url?: string
  interval_sec?: number
  tolerance_ms?: number
  lb_strategy?: string
  auto_rule?: AutoRule | null
  enabled?: boolean
  node_ids?: number[]
}

export interface GroupMember {
  node_id: number
  name: string
  protocol: Protocol
  source: 'manual' | 'auto'
  last_delay_ms: number | null
}

export interface Subscription {
  id: number
  name: string
  url: string
  user_agent: string
  update_interval_min: number
  tag_id: number | null
  enabled: boolean
  last_updated_at: string | null
  last_error: string
  upload_bytes: number | null
  download_bytes: number | null
  total_bytes: number | null
  expire_at: string | null
  node_count: number
  stale_count: number
}

export interface SubscriptionInput {
  name: string
  url: string
  user_agent?: string
  update_interval_min?: number
  enabled?: boolean
  auto_tag?: boolean
  tag_id?: number
}

export interface RefreshResult {
  added: number
  updated: number
  stale: number
  duplicated: number
  failed: number
}

export interface ParsedProxy {
  name: string
  protocol: Protocol
  server: string
  port: number
  config: Config
}

export interface PreviewItem {
  index: number
  raw: string
  proxy?: ParsedProxy
  error?: string
  fingerprint?: string
  duplicate_of?: { id: number; name: string }
  dup_in_batch?: boolean
}

export interface ImportPreview {
  format: 'uri' | 'base64' | 'clash' | 'sing-box'
  items: PreviewItem[]
  valid: number
  failed: number
  duplicates: number
}

export interface ImportResult {
  added: number
  updated: number
  skipped: number
  failed: { name: string; error: string }[]
}

export type PortStateKind = 'running' | 'error' | 'disabled' | 'pending'

export interface PortState {
  state: PortStateKind
  error?: string
}

export interface PortBinding {
  id: number
  name: string
  port: number
  target_type: 'node' | 'group'
  target_id: number
  listen_lan: boolean | null
  auth_user: string
  auth_pass: string
  udp: boolean
  enabled: boolean
  target_name: string
  effective_lan: boolean
  status: PortState
  proxy_http: string
  proxy_socks5: string
  group_now_node_id?: number
  group_now_node_name?: string
}

export interface PortInput {
  name?: string
  port?: number
  target_type: 'node' | 'group'
  target_id: number
  listen_lan?: boolean | null
  auth_user?: string
  auth_pass?: string
  udp?: boolean
  enabled?: boolean
}

export interface PortTestResult {
  ok: boolean
  delay_ms: number
  status: number
  error?: string
}

export type CoreKind = 'mihomo' | 'sing-box'

export interface CoreStatus {
  kind: CoreKind
  running: boolean
  version: string
  started_at: string | null
  last_error: string
  node_errors?: Record<string, string>
  applied_at: string | null
  ports: Record<string, PortState>
  groups: Record<string, { now: number }>
}

export interface CompatReport {
  kind: CoreKind
  unsupported_nodes: string[]
  degraded_groups: string[]
  disabled_groups: string[]
  affected_ports: number[]
}

export interface LogEntry {
  time: string
  level: string
  msg: string
}

export interface ThemeSetting {
  name: string
  mode: 'light' | 'dark' | 'system'
}

export interface Settings {
  'core.kind': CoreKind
  'core.singbox_path': string
  'core.log_level': string
  'port.range': [number, number]
  'port.listen_lan': boolean
  'port.require_auth_on_lan': boolean
  'test.url': string
  'test.timeout_ms': number
  'sub.default_ua': string
  'sub.default_interval_min': number
  'ui.theme': ThemeSetting
}

export interface AuthStatus {
  password_enabled: boolean
  logged_in: boolean
  local_only: boolean
  setup_required: boolean
  // 运行在桌面端：无需登录，可设置开机自启
  desktop: boolean
}

export interface DesktopInfo {
  open_at_login: boolean
  can_update: boolean
}

export interface SystemInfo {
  name: string
  version: string
  db_type: string
  data_dir: string
}
