import type {
  AuthStatus,
  BatchAction,
  CompatReport,
  CoreStatus,
  Group,
  GroupInput,
  GroupMember,
  ImportPreview,
  ImportResult,
  LogEntry,
  Node,
  NodeImpact,
  NodeInput,
  NodeQuery,
  Page,
  ParsedProxy,
  PortBinding,
  PortInput,
  PortRef,
  PortTestResult,
  RefreshResult,
  Settings,
  Subscription,
  SubscriptionInput,
  SystemInfo,
  Tag,
  DesktopInfo,
} from '@/types/api'

// 后端统一响应格式，见 docs/架构说明.md 5.1
export interface ApiResponse<T> {
  code: number
  message: string
  data: T
}

export const CODE_UNAUTHED = 40101

export class ApiError extends Error {
  code: number
  status: number

  constructor(code: number, message: string, status: number) {
    super(message)
    this.code = code
    this.status = status
  }
}

const BASE = '/api/v1'

// 未登录时通知应用跳转登录页
export const UNAUTHED_EVENT = 'bp:unauthed'

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const isForm = init?.body instanceof FormData
  const res = await fetch(BASE + path, {
    credentials: 'same-origin',
    ...init,
    headers: isForm ? init?.headers : { 'Content-Type': 'application/json', ...init?.headers },
  })

  let body: ApiResponse<T>
  try {
    body = await res.json()
  } catch {
    throw new ApiError(res.status, `请求失败：HTTP ${res.status}`, res.status)
  }
  if (body.code !== 0) {
    if (body.code === CODE_UNAUTHED && !path.startsWith('/auth/')) {
      window.dispatchEvent(new Event(UNAUTHED_EVENT))
    }
    throw new ApiError(body.code, body.message, res.status)
  }
  return body.data
}

const get = <T>(path: string) => request<T>(path)
const send = <T>(method: string, path: string, data?: unknown) =>
  request<T>(path, { method, body: data === undefined ? undefined : JSON.stringify(data) })

function qs(params: object): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && v !== '') sp.set(k, String(v))
  }
  const s = sp.toString()
  return s ? `?${s}` : ''
}

export const api = {
  system: () => get<SystemInfo>('/system/info'),

  auth: {
    status: () => get<AuthStatus>('/auth/status'),
    login: (password: string) => send<null>('POST', '/auth/login', { password }),
    logout: () => send<null>('POST', '/auth/logout'),
    setPassword: (old_password: string, new_password: string) =>
      send<null>('PUT', '/auth/password', { old_password, new_password }),
  },

  // 仅桌面端提供
  desktop: {
    get: () => get<DesktopInfo>('/desktop'),
    checkForUpdates: () => send<null>('POST', '/desktop/check-for-updates'),
    setOpenAtLogin: (enabled: boolean) => send<DesktopInfo>('PUT', '/desktop/open-at-login', { enabled }),
  },

  nodes: {
    list: (q: NodeQuery) => get<Page<Node>>(`/nodes${qs(q)}`),
    get: (id: number, reveal = false) => get<Node>(`/nodes/${id}${reveal ? '?reveal=true' : ''}`),
    create: (in_: NodeInput) => send<Node>('POST', '/nodes', in_),
    update: (id: number, in_: NodeInput) => send<Node>('PUT', `/nodes/${id}`, in_),
    remove: (id: number) => send<{ deleted_ports: PortRef[] }>('DELETE', `/nodes/${id}`),
    impact: (id: number) => get<NodeImpact>(`/nodes/${id}/impact`),
    batch: (ids: number[], action: BatchAction, extra?: { tag_ids?: number[]; tag_names?: string[]; group_id?: number; group_ids?: number[]; group_names?: string[] }) =>
      send<null>('POST', '/nodes/batch', { ids, action, ...extra }),
    export: (ids: number[], format: 'uri' | 'base64' | 'clash') =>
      send<{ content: string }>('POST', '/nodes/export', { ids, format }),
    // original：是否为导入时的原始链接（否则由配置生成）
    share: (id: number) => get<{ uri: string; original: boolean }>(`/nodes/${id}/share`),
    testDelay: (ids: number[]) => send<Record<string, number>>('POST', '/nodes/test-delay', { ids }),
  },

  import: {
    parse: (content: string) => send<ImportPreview>('POST', '/import/parse', { content }),
    parseFile: (file: File) => {
      const fd = new FormData()
      fd.append('file', file)
      return request<ImportPreview>('/import/parse', { method: 'POST', body: fd })
    },
    commit: (data: {
      proxies: ParsedProxy[]
      tag_ids?: number[]
      tag_names?: string[]
      group_id?: number
      on_duplicate?: 'skip' | 'overwrite'
    }) => send<ImportResult>('POST', '/import/commit', data),
  },

  tags: {
    list: () => get<Tag[]>('/tags'),
    create: (name: string, color: string) => send<Tag>('POST', '/tags', { name, color }),
    update: (id: number, name: string, color: string) => send<Tag>('PUT', `/tags/${id}`, { name, color }),
    remove: (id: number) => send<null>('DELETE', `/tags/${id}`),
  },

  groups: {
    list: () => get<Group[]>('/groups'),
    get: (id: number) => get<Group>(`/groups/${id}`),
    create: (in_: GroupInput) => send<Group>('POST', '/groups', in_),
    update: (id: number, in_: GroupInput) => send<Group>('PUT', `/groups/${id}`, in_),
    remove: (id: number) => send<{ deleted_ports: PortRef[] }>('DELETE', `/groups/${id}`),
    members: (id: number) => get<GroupMember[]>(`/groups/${id}/members`),
    setMembers: (id: number, node_ids: number[]) => send<null>('PUT', `/groups/${id}/members`, { node_ids }),
    select: (id: number, node_id: number) => send<null>('PUT', `/groups/${id}/selected`, { node_id }),
    testDelay: (id: number) => send<Record<string, number>>('POST', `/groups/${id}/test-delay`),
  },

  subscriptions: {
    list: () => get<Subscription[]>('/subscriptions'),
    create: (in_: SubscriptionInput) =>
      send<{ subscription: Subscription; refresh: RefreshResult | null }>('POST', '/subscriptions', in_),
    update: (id: number, in_: SubscriptionInput) => send<Subscription>('PUT', `/subscriptions/${id}`, in_),
    remove: (id: number, deleteNodes: boolean) =>
      send<null>('DELETE', `/subscriptions/${id}?delete_nodes=${deleteNodes}`),
    refresh: (id: number) => send<RefreshResult>('POST', `/subscriptions/${id}/refresh`),
    cleanStale: (id: number) => send<{ deleted: number }>('POST', `/subscriptions/${id}/clean-stale`),
  },

  ports: {
    list: () => get<PortBinding[]>('/ports'),
    create: (in_: PortInput) => send<PortBinding>('POST', '/ports', in_),
    update: (id: number, in_: PortInput) => send<PortBinding>('PUT', `/ports/${id}`, in_),
    remove: (id: number) => send<null>('DELETE', `/ports/${id}`),
    batch: (ids: number[], action: 'enable' | 'disable' | 'delete') =>
      send<null>('POST', '/ports/batch', { ids, action }),
    batchCreate: (data: {
      target_type: 'node' | 'group'
      target_ids: number[]
      mode: 'random' | 'sequential'
      start_port?: number
      listen_lan?: boolean | null
      auth_user?: string
      auth_pass?: string
    }) => send<PortBinding[]>('POST', '/ports/batch-create', data),
    suggest: () => get<{ port: number }>('/ports/suggest'),
    check: (port: number, excludeId?: number) =>
      get<{ available: boolean; reason?: string }>(`/ports/check${qs({ port, exclude_id: excludeId })}`),
    test: (id: number) => send<PortTestResult>('POST', `/ports/${id}/test`),
  },

  core: {
    status: () => get<CoreStatus>('/core/status'),
    restart: () => send<CoreStatus>('POST', '/core/restart'),
    compat: (kind: string) => get<CompatReport>(`/core/compat?kind=${kind}`),
    switch: (kind: string) => send<CoreStatus>('PUT', '/core/kind', { kind }),
    singBoxCheck: (path?: string) =>
      get<{ ok: boolean; path: string; version?: string; error?: string }>(
        `/core/singbox/check${qs({ path })}`,
      ),
    logs: () => get<LogEntry[]>('/core/logs'),
  },

  settings: {
    get: () => get<Settings>('/settings'),
    update: (patch: Partial<Settings>) => send<Settings>('PUT', '/settings', patch),
  },
}
