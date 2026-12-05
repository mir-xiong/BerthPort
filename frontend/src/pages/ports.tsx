import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  CopyIcon,
  GaugeIcon,
  GlobeIcon,
  LayersIcon,
  LockIcon,
  MonitorIcon,
  MoreHorizontalIcon,
  PencilIcon,
  PlusIcon,
  Trash2Icon,
} from 'lucide-react'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'

import { EmptyState, PageHeader, useConfirm } from '@/components/common'
import { BatchPortDialog, PortDialog } from '@/components/port-dialogs'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { copyText, toastError } from '@/lib/format'
import type { PortBinding } from '@/types/api'

function StatusDot({ p }: { p: PortBinding }) {
  const { state, error } = p.status
  const [color, label] = {
    running: ['bg-emerald-500', '运行中'],
    error: ['bg-destructive', error || '启动失败'],
    pending: ['bg-amber-400 animate-pulse', '正在下发配置'],
    disabled: ['bg-muted-foreground/40', '已停用'],
  }[state]
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className={cn('inline-block size-2.5 rounded-full', color)} />
      </TooltipTrigger>
      <TooltipContent className="max-w-xs">{label}</TooltipContent>
    </Tooltip>
  )
}

export default function PortsPage() {
  const qc = useQueryClient()
  const confirm = useConfirm()
  const { data: ports = [], isPending } = useQuery({ queryKey: ['ports'], queryFn: api.ports.list })
  const [editing, setEditing] = useState<PortBinding | 'new' | null>(null)
  const [batchOpen, setBatchOpen] = useState(false)
  const [selected, setSelected] = useState<number[]>([])
  const [testing, setTesting] = useState<Record<number, string>>({})

  const sorted = useMemo(() => [...ports].sort((a, b) => a.port - b.port), [ports])
  const refresh = () => qc.invalidateQueries({ queryKey: ['ports'] })

  const batch = useMutation({
    mutationFn: ({ ids, action }: { ids: number[]; action: 'enable' | 'disable' | 'delete' }) => api.ports.batch(ids, action),
    onSuccess: () => {
      setSelected([])
      refresh()
    },
    onError: toastError,
  })

  const remove = async (ids: number[]) => {
    const ok = await confirm({
      title: `删除 ${ids.length} 个端口？`,
      description: '端口会立即停止监听。',
      destructive: true,
      confirmText: '删除',
    })
    if (ok) batch.mutate({ ids, action: 'delete' })
  }

  const test = async (p: PortBinding) => {
    setTesting((t) => ({ ...t, [p.id]: '测试中…' }))
    try {
      const r = await api.ports.test(p.id)
      setTesting((t) => ({ ...t, [p.id]: r.ok ? `${r.delay_ms} ms` : r.error || `HTTP ${r.status}` }))
      if (!r.ok) toast.error(`端口 ${p.port} 测试失败：${r.error || `HTTP ${r.status}`}`)
    } catch (e) {
      setTesting((t) => ({ ...t, [p.id]: '失败' }))
      toastError(e)
    }
  }

  const allChecked = sorted.length > 0 && selected.length === sorted.length

  return (
    <>
      <PageHeader title="端口" description="每个端口同时支持 HTTP 与 SOCKS5 代理，绑定到一个节点或分组">
        {selected.length > 0 && (
          <>
            <span className="text-muted-foreground text-sm">已选 {selected.length}</span>
            <Button size="sm" variant="outline" onClick={() => batch.mutate({ ids: selected, action: 'enable' })}>
              启用
            </Button>
            <Button size="sm" variant="outline" onClick={() => batch.mutate({ ids: selected, action: 'disable' })}>
              停用
            </Button>
            <Button size="sm" variant="outline" className="text-destructive" onClick={() => remove(selected)}>
              删除
            </Button>
          </>
        )}
        <Button size="sm" variant="outline" onClick={() => setBatchOpen(true)}>
          <LayersIcon />
          批量创建
        </Button>
        <Button size="sm" onClick={() => setEditing('new')}>
          <PlusIcon />
          新建端口
        </Button>
      </PageHeader>

      <Card className="py-0">
        {!isPending && sorted.length === 0 ? (
          <EmptyState>还没有端口。先导入节点，然后为节点或分组创建端口。</EmptyState>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox
                    checked={allChecked}
                    onCheckedChange={(v) => setSelected(v ? sorted.map((p) => p.id) : [])}
                  />
                </TableHead>
                <TableHead className="w-24">端口</TableHead>
                <TableHead>目标</TableHead>
                <TableHead className="hidden md:table-cell">监听</TableHead>
                <TableHead className="hidden lg:table-cell">代理地址</TableHead>
                <TableHead className="w-24">测试</TableHead>
                <TableHead className="w-16 text-right">启用</TableHead>
                <TableHead className="w-10" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {sorted.map((p) => (
                <TableRow key={p.id} className={cn(!p.enabled && 'opacity-60')}>
                  <TableCell>
                    <Checkbox
                      checked={selected.includes(p.id)}
                      onCheckedChange={(v) => setSelected((s) => (v ? [...s, p.id] : s.filter((x) => x !== p.id)))}
                    />
                  </TableCell>
                  <TableCell>
                    <div className="flex items-center gap-2">
                      <StatusDot p={p} />
                      <span className="font-mono font-medium">{p.port}</span>
                    </div>
                    {p.name && <div className="text-muted-foreground text-xs">{p.name}</div>}
                  </TableCell>
                  <TableCell className="max-w-64">
                    <div className="flex items-center gap-1.5">
                      <Badge variant="secondary" className="shrink-0">
                        {p.target_type === 'node' ? '节点' : '分组'}
                      </Badge>
                      <span className="truncate">{p.target_name || <span className="text-destructive">目标不存在</span>}</span>
                    </div>
                    {p.group_now_node_name && (
                      <div className="text-muted-foreground truncate text-xs">当前：{p.group_now_node_name}</div>
                    )}
                    {p.status.state === 'error' && (
                      <div className="text-destructive truncate text-xs" title={p.status.error}>
                        {p.status.error}
                      </div>
                    )}
                  </TableCell>
                  <TableCell className="hidden md:table-cell">
                    <div className="flex items-center gap-1.5 text-sm">
                      {p.effective_lan ? <GlobeIcon className="size-3.5" /> : <MonitorIcon className="size-3.5" />}
                      {p.effective_lan ? '局域网' : '本机'}
                      {p.auth_user && <LockIcon className="text-muted-foreground size-3.5" aria-label="已设置认证" />}
                    </div>
                  </TableCell>
                  <TableCell className="hidden lg:table-cell">
                    <div className="flex gap-1">
                      <Button variant="outline" size="xs" onClick={() => copyText(p.proxy_http, '已复制 HTTP 代理地址')}>
                        <CopyIcon />
                        HTTP
                      </Button>
                      <Button variant="outline" size="xs" onClick={() => copyText(p.proxy_socks5, '已复制 SOCKS5 代理地址')}>
                        <CopyIcon />
                        SOCKS5
                      </Button>
                    </div>
                  </TableCell>
                  <TableCell>
                    <Button variant="ghost" size="xs" disabled={p.status.state !== 'running'} onClick={() => test(p)}>
                      <GaugeIcon />
                      <span className="tabular-nums">{testing[p.id] ?? '测试'}</span>
                    </Button>
                  </TableCell>
                  <TableCell className="text-right">
                    <Switch
                      checked={p.enabled}
                      onCheckedChange={(v) => batch.mutate({ ids: [p.id], action: v ? 'enable' : 'disable' })}
                    />
                  </TableCell>
                  <TableCell>
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button variant="ghost" size="icon-sm">
                          <MoreHorizontalIcon />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <DropdownMenuItem onClick={() => setEditing(p)}>
                          <PencilIcon />
                          编辑
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => copyText(p.proxy_http, '已复制 HTTP 代理地址')}>
                          <CopyIcon />
                          复制 HTTP 地址
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => copyText(p.proxy_socks5, '已复制 SOCKS5 代理地址')}>
                          <CopyIcon />
                          复制 SOCKS5 地址
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem variant="destructive" onClick={() => remove([p.id])}>
                          <Trash2Icon />
                          删除
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Card>

      {editing && <PortDialog port={editing} onClose={() => setEditing(null)} />}
      {batchOpen && <BatchPortDialog onClose={() => setBatchOpen(false)} />}
    </>
  )
}
