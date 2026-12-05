import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { DicesIcon } from 'lucide-react'
import { toast } from 'sonner'

import { Field, MultiSelect, SearchSelect } from '@/components/common'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'
import { PROTOCOL_LABELS, toastError } from '@/lib/format'
import { useAllNodes, useGroups, useSettings } from '@/lib/queries'
import type { PortBinding, PortInput } from '@/types/api'

type LanChoice = 'inherit' | 'local' | 'lan'

const lanToChoice = (v: boolean | null | undefined): LanChoice => (v == null ? 'inherit' : v ? 'lan' : 'local')
const choiceToLan = (c: LanChoice): boolean | null => (c === 'inherit' ? null : c === 'lan')

// 目标选择：节点 / 分组
function TargetSelect({
  type,
  id,
  onChange,
}: {
  type: 'node' | 'group'
  id: number | undefined
  onChange: (type: 'node' | 'group', id: number | undefined) => void
}) {
  const nodes = useAllNodes()
  const groups = useGroups()
  return (
    <div className="flex gap-2">
      <RadioGroup
        className="flex shrink-0 gap-3"
        value={type}
        onValueChange={(v) => onChange(v as 'node' | 'group', undefined)}
      >
        <label className="flex items-center gap-1.5 text-sm">
          <RadioGroupItem value="node" />
          节点
        </label>
        <label className="flex items-center gap-1.5 text-sm">
          <RadioGroupItem value="group" />
          分组
        </label>
      </RadioGroup>
      <div className="min-w-0 flex-1">
        {type === 'node' ? (
          <SearchSelect
            items={nodes.data ?? []}
            value={id}
            onChange={(v) => onChange('node', v)}
            placeholder="选择节点"
            render={(n) => (
              <span>
                {n.name} <span className="text-muted-foreground text-xs">{PROTOCOL_LABELS[n.protocol]}</span>
              </span>
            )}
          />
        ) : (
          <SearchSelect
            items={groups.data ?? []}
            value={id}
            onChange={(v) => onChange('group', v)}
            placeholder="选择分组"
            render={(g) => (
              <span>
                {g.name} <span className="text-muted-foreground text-xs">{g.member_count} 个节点</span>
              </span>
            )}
          />
        )}
      </div>
    </div>
  )
}

function LanRadio({ value, onChange, globalLan }: { value: LanChoice; onChange: (v: LanChoice) => void; globalLan?: boolean }) {
  return (
    <RadioGroup className="flex flex-wrap gap-4" value={value} onValueChange={(v) => onChange(v as LanChoice)}>
      <label className="flex items-center gap-1.5 text-sm">
        <RadioGroupItem value="inherit" />
        跟随全局（{globalLan ? '局域网' : '仅本机'}）
      </label>
      <label className="flex items-center gap-1.5 text-sm">
        <RadioGroupItem value="local" />
        仅本机
      </label>
      <label className="flex items-center gap-1.5 text-sm">
        <RadioGroupItem value="lan" />
        局域网
      </label>
    </RadioGroup>
  )
}

type PortTarget = { type: 'node' | 'group'; id: number; name: string }

export function PortDialog({ port, target, onClose }: { port: PortBinding | 'new'; target?: PortTarget; onClose: () => void }) {
  const qc = useQueryClient()
  const settings = useSettings()
  const editing = port !== 'new' ? port : null
  const [form, setForm] = useState({
    name: editing?.name ?? '',
    port: editing ? String(editing.port) : '',
    target_type: editing?.target_type ?? target?.type ?? ('node' as const),
    target_id: editing?.target_id ?? target?.id,
    lan: lanToChoice(editing?.listen_lan),
    auth_user: editing?.auth_user ?? '',
    auth_pass: editing?.auth_pass ?? '',
    udp: editing?.udp ?? true,
    enabled: editing?.enabled ?? true,
  })
  const [portHint, setPortHint] = useState<{ ok: boolean; text: string } | null>(null)
  const set = (patch: Partial<typeof form>) => setForm((f) => ({ ...f, ...patch }))

  const checkPort = async (v: string) => {
    const n = Number(v)
    if (!v || !Number.isInteger(n)) return setPortHint(null)
    try {
      const r = await api.ports.check(n, editing?.id)
      setPortHint(r.available ? { ok: true, text: '端口可用' } : { ok: false, text: r.reason ?? '端口不可用' })
    } catch (e) {
      setPortHint({ ok: false, text: (e as Error).message })
    }
  }
  const randomPort = async () => {
    try {
      const { port } = await api.ports.suggest()
      set({ port: String(port) })
      setPortHint({ ok: true, text: '端口可用' })
    } catch (e) {
      toastError(e)
    }
  }

  const save = useMutation({
    mutationFn: () => {
      if (!form.target_id) throw new Error('请选择绑定目标')
      const input: PortInput = {
        name: form.name.trim(),
        port: form.port ? Number(form.port) : undefined,
        target_type: form.target_type,
        target_id: form.target_id,
        listen_lan: choiceToLan(form.lan),
        auth_user: form.auth_user.trim(),
        auth_pass: form.auth_pass,
        udp: form.udp,
        enabled: form.enabled,
      }
      return editing ? api.ports.update(editing.id, input) : api.ports.create(input)
    },
    onSuccess: (p) => {
      toast.success(editing ? '已保存' : `已创建端口 ${p.port}`)
      qc.invalidateQueries({ queryKey: ['ports'] })
      onClose()
    },
    onError: toastError,
  })

  const lanEffective = form.lan === 'inherit' ? settings.data?.['port.listen_lan'] : form.lan === 'lan'
  const authRequired = lanEffective && settings.data?.['port.require_auth_on_lan']

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{editing ? `编辑端口 ${editing.port}` : '新建端口'}</DialogTitle>
        </DialogHeader>
        <div className="space-y-4">
          <Field label="绑定目标">
            {target ? (
              <div className="break-all text-sm">{target.type === 'node' ? '节点' : '分组'} · {target.name}</div>
            ) : (
              <TargetSelect
                type={form.target_type}
                id={form.target_id}
                onChange={(t, id) => set({ target_type: t, target_id: id })}
              />
            )}
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field
              label="端口"
              hint={
                portHint ? (
                  <span className={portHint.ok ? 'text-emerald-600' : 'text-destructive'}>{portHint.text}</span>
                ) : (
                  '留空则随机分配'
                )
              }
            >
              <div className="flex gap-1">
                <Input
                  inputMode="numeric"
                  placeholder="随机"
                  value={form.port}
                  onChange={(e) => {
                    set({ port: e.target.value.replace(/\D/g, '') })
                    setPortHint(null)
                  }}
                  onBlur={(e) => checkPort(e.target.value)}
                />
                <Button type="button" variant="outline" size="icon" title="随机端口" onClick={randomPort}>
                  <DicesIcon />
                </Button>
              </div>
            </Field>
            <Field label="备注名">
              <Input value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="可选" />
            </Field>
          </div>
          <Field label="监听范围">
            <LanRadio value={form.lan} onChange={(lan) => set({ lan })} globalLan={settings.data?.['port.listen_lan']} />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="用户名" hint={authRequired ? '开放局域网时必须设置认证' : '留空表示无需认证'}>
              <Input value={form.auth_user} onChange={(e) => set({ auth_user: e.target.value })} autoComplete="off" />
            </Field>
            <Field label="密码">
              <Input
                type="password"
                value={form.auth_pass}
                onChange={(e) => set({ auth_pass: e.target.value })}
                autoComplete="new-password"
              />
            </Field>
          </div>
          <div className="flex gap-6">
            <label className="flex items-center gap-2 text-sm">
              <Switch checked={form.udp} onCheckedChange={(udp) => set({ udp })} />
              UDP 转发
            </label>
            <label className="flex items-center gap-2 text-sm">
              <Switch checked={form.enabled} onCheckedChange={(enabled) => set({ enabled })} />
              启用
            </label>
          </div>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button disabled={save.isPending} onClick={() => save.mutate()}>
            保存
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function BatchPortDialog({ nodeIds, onClose }: { nodeIds?: number[]; onClose: () => void }) {
  const qc = useQueryClient()
  const nodes = useAllNodes()
  const groups = useGroups()
  const settings = useSettings()
  const [type, setType] = useState<'node' | 'group'>('node')
  const [ids, setIds] = useState<number[]>(nodeIds ?? [])
  const [mode, setMode] = useState<'random' | 'sequential'>('random')
  const [start, setStart] = useState('')
  const [lan, setLan] = useState<LanChoice>('inherit')
  const [user, setUser] = useState('')
  const [pass, setPass] = useState('')

  const save = useMutation({
    mutationFn: () =>
      api.ports.batchCreate({
        target_type: type,
        target_ids: ids,
        mode,
        start_port: mode === 'sequential' ? Number(start) : undefined,
        listen_lan: choiceToLan(lan),
        auth_user: user.trim(),
        auth_pass: pass,
      }),
    onSuccess: (list) => {
      toast.success(`已创建 ${list.length} 个端口`)
      qc.invalidateQueries({ queryKey: ['ports'] })
      onClose()
    },
    onError: toastError,
  })

  const items: { id: number; name: string }[] = type === 'node' ? (nodes.data ?? []) : (groups.data ?? [])
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>批量创建端口</DialogTitle>
        </DialogHeader>
        <div className="space-y-4">
          {nodeIds ? (
            <Field label="绑定目标"><span className="text-sm">已选 {ids.length} 个节点</span></Field>
          ) : (
            <>
              <Field label="目标类型">
                <RadioGroup
                  className="flex gap-4"
                  value={type}
                  onValueChange={(v) => {
                    setType(v as 'node' | 'group')
                    setIds([])
                  }}
                >
                  <label className="flex items-center gap-1.5 text-sm">
                    <RadioGroupItem value="node" />
                    节点
                  </label>
                  <label className="flex items-center gap-1.5 text-sm">
                    <RadioGroupItem value="group" />
                    分组
                  </label>
                </RadioGroup>
              </Field>
              <Field label={`选择${type === 'node' ? '节点' : '分组'}（${ids.length}）`}>
                <div className="flex gap-2">
                  <MultiSelect items={items} value={ids} onChange={setIds} placeholder="可多选" />
                  <Button variant="outline" onClick={() => setIds(items.map((i) => i.id))}>
                    全选
                  </Button>
                </div>
              </Field>
            </>
          )}
          <Field label="端口分配">
            <div className="flex items-center gap-4">
              <RadioGroup className="flex gap-4" value={mode} onValueChange={(v) => setMode(v as 'random' | 'sequential')}>
                <label className="flex items-center gap-1.5 text-sm">
                  <RadioGroupItem value="random" />
                  随机
                </label>
                <label className="flex items-center gap-1.5 text-sm">
                  <RadioGroupItem value="sequential" />
                  从指定端口起连续
                </label>
              </RadioGroup>
              {mode === 'sequential' && (
                <Input className="w-28" placeholder="起始端口" value={start} onChange={(e) => setStart(e.target.value.replace(/\D/g, ''))} />
              )}
            </div>
          </Field>
          <Field label="监听范围">
            <LanRadio value={lan} onChange={setLan} globalLan={settings.data?.['port.listen_lan']} />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="用户名">
              <Input value={user} onChange={(e) => setUser(e.target.value)} autoComplete="off" />
            </Field>
            <Field label="密码">
              <Input type="password" value={pass} onChange={(e) => setPass(e.target.value)} autoComplete="new-password" />
            </Field>
          </div>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button disabled={ids.length === 0 || save.isPending} onClick={() => save.mutate()}>
            创建 {ids.length} 个端口
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
