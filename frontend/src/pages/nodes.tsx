import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  CopyIcon,
  DownloadIcon,
  GaugeIcon,
  ImportIcon,
  MoreHorizontalIcon,
  NetworkIcon,
  PencilIcon,
  PlusIcon,
  QrCodeIcon,
  SearchIcon,
  Trash2Icon,
} from 'lucide-react'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'

import { DelayBadge, EmptyState, MultiSelect, PageHeader, SearchSelect, TagChip, useConfirm } from '@/components/common'
import { CreatableMultiSelect, emptyNameSelection } from '@/components/creatable-multi-select'
import { ExportDialog, ImportDialog, NodeDialog, ShareDialog } from '@/components/node-dialogs'
import { BatchPortDialog, PortDialog } from '@/components/port-dialogs'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { api } from '@/lib/api'
import { copyText, PROTOCOL_LABELS, toastError } from '@/lib/format'
import { useGroups, useSubscriptions, useTags } from '@/lib/queries'
import type { BatchAction, Node, NodeQuery } from '@/types/api'

const ALL = '__all'
const PAGE_SIZE = 50

// 批量操作：加/去标签、加入/移出分组
function BatchTargetDialog({
  action,
  ids,
  onClose,
}: {
  action: 'add_tags' | 'remove_tags' | 'add_to_group' | 'remove_from_group'
  ids: number[]
  onClose: (done: boolean) => void
}) {
  const qc = useQueryClient()
  const tags = useTags()
  const groups = useGroups()
  const [selection, setSelection] = useState(emptyNameSelection)
  const [groupId, setGroupId] = useState<number>()
  const adding = action === 'add_tags' || action === 'add_to_group'
  const isTag = action === 'add_tags' || action === 'remove_tags'
  const title = { add_tags: '添加标签', remove_tags: '移除标签', add_to_group: '加入分组', remove_from_group: '移出分组' }[action]

  const run = useMutation({
    mutationFn: () => {
      if (isTag) return api.nodes.batch(ids, action, { tag_ids: selection.ids, tag_names: selection.names })
      if (adding) return api.nodes.batch(ids, action, { group_ids: selection.ids, group_names: selection.names })
      return api.nodes.batch(ids, action, { group_id: groupId })
    },
    onSuccess: () => {
      toast.success(`${title}完成`)
      qc.invalidateQueries({ queryKey: ['nodes'] })
      qc.invalidateQueries({ queryKey: ['tags'] })
      qc.invalidateQueries({ queryKey: ['groups'] })
      onClose(true)
    },
    onError: toastError,
  })

  return (
    <Dialog open onOpenChange={(o) => !o && onClose(false)}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {title}（{ids.length} 个节点）
          </DialogTitle>
        </DialogHeader>
        {adding ? (
          <CreatableMultiSelect
            label={isTag ? '标签' : '分组'}
            items={(isTag ? tags.data : groups.data) ?? []}
            value={selection}
            onChange={setSelection}
          />
        ) : isTag ? (
          <MultiSelect items={tags.data ?? []} value={selection.ids} onChange={(ids) => setSelection({ ids, names: [] })} render={(t) => <TagChip tag={t} />} />
        ) : (
          <SearchSelect items={groups.data ?? []} value={groupId} onChange={setGroupId} placeholder="选择分组" />
        )}
        <DialogFooter>
          <Button variant="outline" onClick={() => onClose(false)}>
            取消
          </Button>
          <Button disabled={(action === 'remove_from_group' ? !groupId : !selection.ids.length && !selection.names.length) || run.isPending} onClick={() => run.mutate()}>
            确定
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export default function NodesPage() {
  const qc = useQueryClient()
  const confirm = useConfirm()
  const tags = useTags()
  const subs = useSubscriptions()
  const [params] = useSearchParams()
  const [query, setQuery] = useState<NodeQuery>(() => ({
    page: 1,
    size: PAGE_SIZE,
    tag_id: Number(params.get('tag')) || undefined,
  }))
  const [keyword, setKeyword] = useState('')
  const [selected, setSelected] = useState<number[]>([])
  const [editing, setEditing] = useState<Node | 'new' | null>(null)
  const [sharing, setSharing] = useState<Node | null>(null)
  const [portNode, setPortNode] = useState<Node | null>(null)
  const [portNodeIds, setPortNodeIds] = useState<number[] | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [exportIds, setExportIds] = useState<number[] | null>(null)
  const [batchTarget, setBatchTarget] = useState<'add_tags' | 'remove_tags' | 'add_to_group' | 'remove_from_group' | null>(null)
  const [testingIds, setTestingIds] = useState<number[]>([])

  const { data, isPending } = useQuery({
    queryKey: ['nodes', 'list', query],
    queryFn: () => api.nodes.list(query),
    placeholderData: keepPreviousData,
  })
  const core = useQuery({ queryKey: ['core', 'status'], queryFn: api.core.status })
  const nodeErrors = core.data?.node_errors ?? {}
  const nodes = data?.items ?? []
  const totalPages = data ? Math.max(1, Math.ceil(data.total / data.size)) : 1

  const setFilter = (patch: Partial<NodeQuery>) => {
    setQuery((q) => ({ ...q, ...patch, page: 1 }))
    setSelected([])
  }
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ['nodes'] })
    qc.invalidateQueries({ queryKey: ['ports'] })
    qc.invalidateQueries({ queryKey: ['groups'] })
  }

  const batch = useMutation({
    mutationFn: ({ ids, action }: { ids: number[]; action: BatchAction }) => api.nodes.batch(ids, action),
    onSuccess: () => {
      setSelected([])
      refresh()
    },
    onError: toastError,
  })

  const testDelay = async (ids: number[]) => {
    if (ids.length === 0) return
    setTestingIds((t) => [...t, ...ids])
    try {
      const res = await api.nodes.testDelay(ids)
      const ok = Object.values(res).filter((v) => v >= 0).length
      toast.success(`测速完成：${ok}/${ids.length} 可用`)
      qc.invalidateQueries({ queryKey: ['nodes'] })
    } catch (e) {
      toastError(e)
    } finally {
      setTestingIds((t) => t.filter((x) => !ids.includes(x)))
    }
  }

  // 复制分享链接：有导入时的原始链接则复制原始链接
  const copyLinks = async (ids: number[]) => {
    try {
      if (ids.length === 1) {
        const { uri, original } = await api.nodes.share(ids[0])
        await copyText(uri, original ? '已复制原始链接' : '已复制链接（由配置生成）')
      } else {
        const { content } = await api.nodes.export(ids, 'uri')
        await copyText(content, `已复制 ${ids.length} 个节点链接`)
      }
    } catch (e) {
      toastError(e)
    }
  }

  const removeOne = async (n: Node) => {
    let impact
    try {
      impact = await api.nodes.impact(n.id)
    } catch (e) {
      return toastError(e)
    }
    const ok = await confirm({
      title: `删除节点「${n.name}」？`,
      description: (
        <div className="space-y-1">
          {impact.ports.length > 0 && (
            <p>以下端口将一并删除：{impact.ports.map((p) => p.port).join('、')}</p>
          )}
          {impact.groups.length > 0 && <p>将从分组中移除：{impact.groups.join('、')}</p>}
          {impact.ports.length === 0 && impact.groups.length === 0 && <p>该节点未被端口或分组使用。</p>}
        </div>
      ),
      destructive: true,
      confirmText: '删除',
    })
    if (!ok) return
    try {
      await api.nodes.remove(n.id)
      toast.success('已删除')
      refresh()
    } catch (e) {
      toastError(e)
    }
  }

  const removeSelected = async () => {
    const ok = await confirm({
      title: `删除 ${selected.length} 个节点？`,
      description: '绑定到这些节点的端口会一并删除，并从所有分组中移除。',
      destructive: true,
      confirmText: '删除',
    })
    if (ok) batch.mutate({ ids: selected, action: 'delete' })
  }

  const allChecked = nodes.length > 0 && nodes.every((n) => selected.includes(n.id))
  const subName = (id: number | null) => subs.data?.find((s) => s.id === id)?.name

  return (
    <>
      <PageHeader title="节点" description={data ? `共 ${data.total} 个节点` : undefined}>
        <Button size="sm" variant="outline" onClick={() => setEditing('new')}>
          <PlusIcon />
          新建
        </Button>
        <Button size="sm" onClick={() => setImportOpen(true)}>
          <ImportIcon />
          导入
        </Button>
      </PageHeader>

      <div className="mb-3 flex flex-wrap gap-2">
        <form
          className="relative w-full sm:w-64"
          onSubmit={(e) => {
            e.preventDefault()
            setFilter({ keyword })
          }}
        >
          <SearchIcon className="text-muted-foreground absolute top-2.5 left-2.5 size-4" />
          <Input
            className="pl-8"
            placeholder="搜索名称或服务器，回车确认"
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            onBlur={() => keyword !== (query.keyword ?? '') && setFilter({ keyword })}
          />
        </form>
        <Select value={query.protocol ?? ALL} onValueChange={(v) => setFilter({ protocol: v === ALL ? undefined : v })}>
          <SelectTrigger className="w-36">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>全部协议</SelectItem>
            {Object.entries(PROTOCOL_LABELS).map(([k, v]) => (
              <SelectItem key={k} value={k}>
                {v}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={query.tag_id ? String(query.tag_id) : ALL}
          onValueChange={(v) => setFilter({ tag_id: v === ALL ? undefined : Number(v) })}
        >
          <SelectTrigger className="w-36">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>全部标签</SelectItem>
            {tags.data?.map((t) => (
              <SelectItem key={t.id} value={String(t.id)}>
                {t.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={query.subscription_id ? String(query.subscription_id) : ALL}
          onValueChange={(v) => setFilter({ subscription_id: v === ALL ? undefined : Number(v) })}
        >
          <SelectTrigger className="w-36">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>全部来源</SelectItem>
            {subs.data?.map((s) => (
              <SelectItem key={s.id} value={String(s.id)}>
                {s.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select value={query.status ?? ALL} onValueChange={(v) => setFilter({ status: v === ALL ? undefined : v })}>
          <SelectTrigger className="w-28">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>全部状态</SelectItem>
            <SelectItem value="active">未失效</SelectItem>
            <SelectItem value="stale">已失效</SelectItem>
          </SelectContent>
        </Select>
      </div>

      {selected.length > 0 && (
        <div className="bg-muted/60 mb-3 flex flex-wrap items-center gap-2 rounded-md px-3 py-2">
          <span className="text-sm">已选 {selected.length}</span>
          <Button size="xs" variant="outline" onClick={() => setPortNodeIds(selected)}>
            分配转发端口
          </Button>
          <Button size="xs" variant="outline" onClick={() => testDelay(selected)}>
            测速
          </Button>
          <Button size="xs" variant="outline" onClick={() => copyLinks(selected)}>
            复制链接
          </Button>
          <Button size="xs" variant="outline" onClick={() => batch.mutate({ ids: selected, action: 'enable' })}>
            启用
          </Button>
          <Button size="xs" variant="outline" onClick={() => batch.mutate({ ids: selected, action: 'disable' })}>
            停用
          </Button>
          <Button size="xs" variant="outline" onClick={() => setBatchTarget('add_tags')}>
            加标签
          </Button>
          <Button size="xs" variant="outline" onClick={() => setBatchTarget('remove_tags')}>
            去标签
          </Button>
          <Button size="xs" variant="outline" onClick={() => setBatchTarget('add_to_group')}>
            加入分组
          </Button>
          <Button size="xs" variant="outline" onClick={() => setBatchTarget('remove_from_group')}>
            移出分组
          </Button>
          <Button size="xs" variant="outline" onClick={() => setExportIds(selected)}>
            导出
          </Button>
          <Button size="xs" variant="outline" className="text-destructive" onClick={removeSelected}>
            删除
          </Button>
          <Button size="xs" variant="ghost" className="ml-auto" onClick={() => setSelected([])}>
            取消选择
          </Button>
        </div>
      )}

      <Card className="py-0">
        {!isPending && nodes.length === 0 ? (
          <EmptyState>没有节点。点击「导入」粘贴分享链接或订阅内容。</EmptyState>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox
                    checked={allChecked}
                    onCheckedChange={(v) =>
                      setSelected((s) =>
                        v ? [...new Set([...s, ...nodes.map((n) => n.id)])] : s.filter((id) => !nodes.some((n) => n.id === id)),
                      )
                    }
                  />
                </TableHead>
                <TableHead>名称</TableHead>
                <TableHead className="w-28">协议</TableHead>
                <TableHead className="hidden lg:table-cell">服务器</TableHead>
                <TableHead className="hidden md:table-cell">标签</TableHead>
                <TableHead>所属分组</TableHead>
                <TableHead className="w-20">延迟</TableHead>
                <TableHead className="w-16">启用</TableHead>
                <TableHead className="w-10" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {nodes.map((n) => (
                <TableRow key={n.id} className={cn(!n.enabled && 'opacity-60')}>
                  <TableCell>
                    <Checkbox
                      checked={selected.includes(n.id)}
                      onCheckedChange={(v) => setSelected((s) => (v ? [...s, n.id] : s.filter((x) => x !== n.id)))}
                    />
                  </TableCell>
                  <TableCell className="max-w-72">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate font-medium">{n.name}</span>
                      {n.status === 'stale' && <Badge variant="destructive">已失效</Badge>}
                      {nodeErrors[n.id] && <Badge variant="destructive">配置异常</Badge>}
                    </div>
                    <div className="text-muted-foreground truncate text-xs">
                      {n.original_name !== n.name && <span title="原始名称">{n.original_name} · </span>}
                      {n.source === 'subscription' ? `订阅：${subName(n.subscription_id) ?? '-'}` : n.source === 'import' ? '导入' : '手动'}
                    </div>
                  </TableCell>
                  <TableCell>
                    <Badge variant="outline">{PROTOCOL_LABELS[n.protocol] ?? n.protocol}</Badge>
                  </TableCell>
                  <TableCell className="text-muted-foreground hidden max-w-48 truncate font-mono text-xs lg:table-cell">
                    {n.server}:{n.port}
                  </TableCell>
                  <TableCell className="hidden md:table-cell">
                    <div className="flex flex-wrap gap-1">
                      {n.tags.map((t) => (
                        <TagChip key={t.id} tag={t} />
                      ))}
                    </div>
                  </TableCell>
                  <TableCell>
                    <div className="flex max-w-64 flex-wrap gap-1">
                      {n.groups?.length ? n.groups.map((g) => (
                        <Badge key={g.id} variant="outline" className="max-w-full" title={`${g.name}（${g.source === 'auto' ? '规则匹配' : '手动加入'}）`}>
                          <span className="truncate">{g.name}</span>
                        </Badge>
                      )) : <span className="text-muted-foreground">—</span>}
                    </div>
                  </TableCell>
                  <TableCell>
                    {nodeErrors[n.id] ? (
                      <span className="text-destructive block max-w-56 whitespace-normal break-words text-xs">{nodeErrors[n.id]}</span>
                    ) : testingIds.includes(n.id) ? (
                      <span className="text-muted-foreground text-xs">测试中…</span>
                    ) : (
                      <button type="button" title="点击测速" onClick={() => testDelay([n.id])}>
                        <DelayBadge ms={n.last_delay_ms} />
                      </button>
                    )}
                  </TableCell>
                  <TableCell>
                    <Switch
                      checked={n.enabled}
                      onCheckedChange={(v) => batch.mutate({ ids: [n.id], action: v ? 'enable' : 'disable' })}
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
                        <DropdownMenuItem onClick={() => setPortNode(n)}>
                          <NetworkIcon />
                          分配转发端口
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => setEditing(n)}>
                          <PencilIcon />
                          编辑
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => copyLinks([n.id])}>
                          <CopyIcon />
                          复制链接
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => testDelay([n.id])}>
                          <GaugeIcon />
                          测速
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => setSharing(n)}>
                          <QrCodeIcon />
                          分享
                        </DropdownMenuItem>
                        <DropdownMenuItem onClick={() => setExportIds([n.id])}>
                          <DownloadIcon />
                          导出
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem variant="destructive" onClick={() => removeOne(n)}>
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

      {totalPages > 1 && (
        <div className="mt-3 flex items-center justify-end gap-2 text-sm">
          <Button
            size="sm"
            variant="outline"
            disabled={(query.page ?? 1) <= 1}
            onClick={() => setQuery((q) => ({ ...q, page: (q.page ?? 1) - 1 }))}
          >
            上一页
          </Button>
          <span className="tabular-nums">
            {query.page} / {totalPages}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={(query.page ?? 1) >= totalPages}
            onClick={() => setQuery((q) => ({ ...q, page: (q.page ?? 1) + 1 }))}
          >
            下一页
          </Button>
        </div>
      )}

      {editing && <NodeDialog node={editing} onClose={() => setEditing(null)} />}
      {portNode && <PortDialog port="new" target={{ type: 'node', id: portNode.id, name: portNode.name }} onClose={() => setPortNode(null)} />}
      {portNodeIds && <BatchPortDialog nodeIds={portNodeIds} onClose={() => setPortNodeIds(null)} />}
      {sharing && <ShareDialog node={sharing} onClose={() => setSharing(null)} />}
      {importOpen && <ImportDialog onClose={() => setImportOpen(false)} />}
      {exportIds && <ExportDialog ids={exportIds} onClose={() => setExportIds(null)} />}
      {batchTarget && (
        <BatchTargetDialog
          action={batchTarget}
          ids={selected}
          onClose={(done) => {
            setBatchTarget(null)
            if (done) setSelected([])
          }}
        />
      )}
    </>
  )
}
