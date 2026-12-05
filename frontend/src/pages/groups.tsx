import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { GaugeIcon, NetworkIcon, PencilIcon, PlusIcon, Trash2Icon, UsersIcon, ZapIcon } from 'lucide-react'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'

import { DelayBadge, EmptyState, Field, MultiSelect, PageHeader, TagChip, useConfirm } from '@/components/common'
import { PortDialog } from '@/components/port-dialogs'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'
import { PROTOCOL_LABELS, STRATEGY_LABELS, toastError } from '@/lib/format'
import { useAllNodes, useGroups, useSubscriptions, useTags } from '@/lib/queries'
import type { AutoRule, Group, GroupInput, Strategy } from '@/types/api'

const STRATEGY_HINTS: Record<Strategy, string> = {
  select: '手动指定使用哪个节点，可随时切换',
  'url-test': '定时测速，自动使用延迟最低的节点',
  fallback: '按顺序使用第一个可用的节点',
  'load-balance': '将连接分散到多个节点（仅 mihomo 支持）',
}

const emptyRule = (): AutoRule => ({ match: 'any', tag_ids: [], subscription_ids: [], name_regex: '' })

function GroupDialog({ group, onClose }: { group: Group | 'new'; onClose: () => void }) {
  const qc = useQueryClient()
  const nodes = useAllNodes()
  const tags = useTags()
  const subs = useSubscriptions()
  const editing = group !== 'new' ? group : null
  const [form, setForm] = useState({
    name: editing?.name ?? '',
    strategy: editing?.strategy ?? ('select' as Strategy),
    test_url: editing?.test_url ?? '',
    interval_sec: String(editing?.interval_sec ?? 300),
    tolerance_ms: String(editing?.tolerance_ms ?? 50),
    lb_strategy: editing?.lb_strategy || 'consistent-hashing',
    enabled: editing?.enabled ?? true,
  })
  const [rule, setRule] = useState<AutoRule>(editing?.auto_rule ?? emptyRule())
  const [useRule, setUseRule] = useState(!!editing?.auto_rule)
  const set = (patch: Partial<typeof form>) => setForm((f) => ({ ...f, ...patch }))

  // 编辑时取已有的手动成员
  const members = useQuery({
    queryKey: ['groups', editing?.id, 'members'],
    queryFn: () => api.groups.members(editing!.id),
    enabled: !!editing,
  })
  const [manual, setManual] = useState<number[] | null>(null)
  const manualIds = manual ?? members.data?.filter((m) => m.source === 'manual').map((m) => m.node_id) ?? []

  const save = useMutation({
    mutationFn: () => {
      const input: GroupInput = {
        name: form.name.trim(),
        strategy: form.strategy,
        test_url: form.test_url.trim(),
        interval_sec: Number(form.interval_sec) || 300,
        tolerance_ms: Number(form.tolerance_ms) || 0,
        lb_strategy: form.strategy === 'load-balance' ? form.lb_strategy : '',
        auto_rule: useRule ? rule : null,
        enabled: form.enabled,
        node_ids: manualIds,
      }
      return editing ? api.groups.update(editing.id, input) : api.groups.create(input)
    },
    onSuccess: () => {
      toast.success('已保存')
      qc.invalidateQueries({ queryKey: ['groups'] })
      qc.invalidateQueries({ queryKey: ['nodes'] })
      qc.invalidateQueries({ queryKey: ['ports'] })
      onClose()
    },
    onError: toastError,
  })

  const auto = form.strategy !== 'select'
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90svh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{editing ? '编辑分组' : '新建分组'}</DialogTitle>
        </DialogHeader>
        <div className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="名称">
              <Input value={form.name} onChange={(e) => set({ name: e.target.value })} />
            </Field>
            <Field label="策略" hint={STRATEGY_HINTS[form.strategy]}>
              <Select value={form.strategy} onValueChange={(v) => set({ strategy: v as Strategy })}>
                <SelectTrigger className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {Object.entries(STRATEGY_LABELS).map(([k, v]) => (
                    <SelectItem key={k} value={k}>
                      {v}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
          </div>
          {auto && (
            <div className="grid gap-3 sm:grid-cols-3">
              <Field label="测速地址" className="sm:col-span-3" hint="留空使用全局设置">
                <Input value={form.test_url} onChange={(e) => set({ test_url: e.target.value })} placeholder="http://www.gstatic.com/generate_204" />
              </Field>
              <Field label="测速间隔（秒）">
                <Input value={form.interval_sec} onChange={(e) => set({ interval_sec: e.target.value.replace(/\D/g, '') })} />
              </Field>
              {form.strategy === 'url-test' && (
                <Field label="容差（毫秒）">
                  <Input value={form.tolerance_ms} onChange={(e) => set({ tolerance_ms: e.target.value.replace(/\D/g, '') })} />
                </Field>
              )}
              {form.strategy === 'load-balance' && (
                <Field label="均衡方式" className="sm:col-span-2">
                  <Select value={form.lb_strategy} onValueChange={(v) => set({ lb_strategy: v })}>
                    <SelectTrigger className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="consistent-hashing">一致性哈希</SelectItem>
                      <SelectItem value="round-robin">轮询</SelectItem>
                      <SelectItem value="sticky-sessions">粘性会话</SelectItem>
                    </SelectContent>
                  </Select>
                </Field>
              )}
            </div>
          )}

          <Field label="手动添加的节点" hint="排在自动匹配的节点之前">
            <MultiSelect
              items={nodes.data ?? []}
              value={manualIds}
              onChange={setManual}
              placeholder="不手动添加"
              render={(n) => (
                <span>
                  {n.name} <span className="text-muted-foreground text-xs">{PROTOCOL_LABELS[n.protocol]}</span>
                </span>
              )}
            />
          </Field>

          <div className="space-y-3 rounded-md border p-3">
            <label className="flex items-center gap-2 text-sm font-medium">
              <Switch checked={useRule} onCheckedChange={setUseRule} />
              按规则自动收集节点
            </label>
            {useRule && (
              <>
                <p className="text-muted-foreground text-xs">标签、订阅中的节点变化时，分组成员自动更新。停用和已失效的节点不会加入。</p>
                <RadioGroup
                  className="flex gap-4"
                  value={rule.match}
                  onValueChange={(v) => setRule((r) => ({ ...r, match: v as 'any' | 'all' }))}
                >
                  <label className="flex items-center gap-1.5 text-sm">
                    <RadioGroupItem value="any" />
                    满足任一条件
                  </label>
                  <label className="flex items-center gap-1.5 text-sm">
                    <RadioGroupItem value="all" />
                    满足全部条件
                  </label>
                </RadioGroup>
                <Field label="包含标签">
                  <MultiSelect
                    items={tags.data ?? []}
                    value={rule.tag_ids}
                    onChange={(tag_ids) => setRule((r) => ({ ...r, tag_ids }))}
                    render={(t) => <TagChip tag={t} />}
                  />
                </Field>
                <Field label="来自订阅">
                  <MultiSelect
                    items={subs.data ?? []}
                    value={rule.subscription_ids}
                    onChange={(subscription_ids) => setRule((r) => ({ ...r, subscription_ids }))}
                  />
                </Field>
                <Field label="名称匹配（正则）">
                  <Input
                    className="font-mono"
                    placeholder="例如：香港|HK"
                    value={rule.name_regex}
                    onChange={(e) => setRule((r) => ({ ...r, name_regex: e.target.value }))}
                  />
                </Field>
              </>
            )}
          </div>

          <label className="flex items-center gap-2 text-sm">
            <Switch checked={form.enabled} onCheckedChange={(enabled) => set({ enabled })} />
            启用
          </label>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button disabled={!form.name.trim() || save.isPending} onClick={() => save.mutate()}>
            保存
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function MembersSheet({ group, onClose }: { group: Group; onClose: () => void }) {
  const qc = useQueryClient()
  const status = useQuery({ queryKey: ['core', 'status'], queryFn: api.core.status })
  const members = useQuery({ queryKey: ['groups', group.id, 'members'], queryFn: () => api.groups.members(group.id) })
  const [delays, setDelays] = useState<Record<string, number>>({})
  const now = status.data?.groups?.[String(group.id)]?.now ?? group.selected_node_id

  const test = useMutation({
    mutationFn: () => api.groups.testDelay(group.id),
    onSuccess: (d) => {
      setDelays(d)
      qc.invalidateQueries({ queryKey: ['nodes'] })
    },
    onError: toastError,
  })
  const select = useMutation({
    mutationFn: (nodeId: number) => api.groups.select(group.id, nodeId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['groups'] })
      qc.invalidateQueries({ queryKey: ['core', 'status'] })
      qc.invalidateQueries({ queryKey: ['ports'] })
    },
    onError: toastError,
  })

  return (
    <Sheet open onOpenChange={(o) => !o && onClose()}>
      <SheetContent className="w-full sm:max-w-md">
        <SheetHeader>
          <SheetTitle>{group.name}</SheetTitle>
          <SheetDescription>
            {STRATEGY_LABELS[group.strategy]} · {members.data?.length ?? 0} 个节点
            {group.strategy === 'select' && ' · 点击节点切换'}
          </SheetDescription>
        </SheetHeader>
        <div className="px-4">
          <Button size="sm" variant="outline" disabled={test.isPending} onClick={() => test.mutate()}>
            <GaugeIcon className={cn(test.isPending && 'animate-pulse')} />
            全部测速
          </Button>
        </div>
        <div className="flex-1 space-y-1 overflow-y-auto px-4 pb-4">
          {members.data?.length === 0 && <EmptyState>分组中没有可用的节点</EmptyState>}
          {members.data?.map((m) => {
            const active = m.node_id === now
            return (
              <button
                type="button"
                key={m.node_id}
                disabled={group.strategy !== 'select' || select.isPending}
                onClick={() => select.mutate(m.node_id)}
                className={cn(
                  'flex w-full items-center gap-2 rounded-md border px-3 py-2 text-left text-sm',
                  active ? 'border-primary bg-primary/5' : 'enabled:hover:bg-accent',
                )}
              >
                {active && <ZapIcon className="text-primary size-4 shrink-0" />}
                <span className="min-w-0 flex-1">
                  <span className="block truncate">{m.name}</span>
                  <span className="text-muted-foreground text-xs">
                    {PROTOCOL_LABELS[m.protocol]} · {m.source === 'manual' ? '手动' : '规则匹配'}
                  </span>
                </span>
                <DelayBadge ms={delays[String(m.node_id)] ?? m.last_delay_ms} />
              </button>
            )
          })}
        </div>
      </SheetContent>
    </Sheet>
  )
}

export default function GroupsPage() {
  const qc = useQueryClient()
  const confirm = useConfirm()
  const { data: groups = [], isPending } = useGroups()
  const status = useQuery({ queryKey: ['core', 'status'], queryFn: api.core.status })
  const [editing, setEditing] = useState<Group | 'new' | null>(null)
  const [viewing, setViewing] = useState<Group | null>(null)
  const [portGroup, setPortGroup] = useState<Group | null>(null)

  const remove = async (g: Group) => {
    const ok = await confirm({
      title: `删除分组「${g.name}」？`,
      description: '绑定到该分组的端口会一并删除。节点不受影响。',
      destructive: true,
      confirmText: '删除',
    })
    if (!ok) return
    try {
      const r = await api.groups.remove(g.id)
      toast.success(r.deleted_ports?.length ? `已删除，并删除端口 ${r.deleted_ports.map((p) => p.port).join('、')}` : '已删除')
      qc.invalidateQueries({ queryKey: ['groups'] })
      qc.invalidateQueries({ queryKey: ['nodes'] })
      qc.invalidateQueries({ queryKey: ['ports'] })
    } catch (e) {
      toastError(e)
    }
  }

  const nodes = useAllNodes()
  // 优先用内核中实际生效的节点
  const nowName = (g: Group) => {
    const id = status.data?.groups?.[String(g.id)]?.now
    return nodes.data?.find((n) => n.id === id)?.name ?? g.selected_name
  }

  return (
    <>
      <PageHeader title="分组" description="把多个节点组合起来，按策略自动或手动选择出口">
        <Button size="sm" onClick={() => setEditing('new')}>
          <PlusIcon />
          新建分组
        </Button>
      </PageHeader>

      {!isPending && groups.length === 0 && (
        <Card>
          <EmptyState>还没有分组</EmptyState>
        </Card>
      )}
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {groups.map((g) => (
          <Card key={g.id} className={cn('gap-3', !g.enabled && 'opacity-60')}>
            <CardHeader>
              <CardTitle className="truncate">{g.name}</CardTitle>
              <CardDescription className="flex flex-wrap items-center gap-1.5">
                <Badge variant="secondary">{STRATEGY_LABELS[g.strategy]}</Badge>
                {g.auto_rule && <Badge variant="outline">规则</Badge>}
                {!g.enabled && <Badge variant="outline">已停用</Badge>}
              </CardDescription>
              <CardAction className="flex gap-0.5">
                <Button variant="ghost" size="icon-sm" title="分配转发端口" aria-label="分配转发端口" onClick={() => setPortGroup(g)}>
                  <NetworkIcon />
                </Button>
                <Button variant="ghost" size="icon-sm" title="编辑" onClick={() => setEditing(g)}>
                  <PencilIcon />
                </Button>
                <Button variant="ghost" size="icon-sm" title="删除" onClick={() => remove(g)}>
                  <Trash2Icon />
                </Button>
              </CardAction>
            </CardHeader>
            <CardContent className="space-y-3 text-sm">
              <div className="text-muted-foreground flex items-center gap-1.5">
                <UsersIcon className="size-4" />
                {g.member_count} 个节点
                {g.manual_count > 0 && g.auto_rule && `（手动 ${g.manual_count}）`}
              </div>
              {g.strategy === 'select' && (
                <div className="truncate">
                  当前：<span className="font-medium">{nowName(g) || '第一个节点'}</span>
                </div>
              )}
              <Button size="sm" variant="outline" className="w-full" onClick={() => setViewing(g)}>
                查看成员{g.strategy === 'select' && ' / 切换节点'}
              </Button>
            </CardContent>
          </Card>
        ))}
      </div>

      {editing && <GroupDialog group={editing} onClose={() => setEditing(null)} />}
      {viewing && <MembersSheet group={viewing} onClose={() => setViewing(null)} />}
      {portGroup && <PortDialog port="new" target={{ type: 'group', id: portGroup.id, name: portGroup.name }} onClose={() => setPortGroup(null)} />}
    </>
  )
}
