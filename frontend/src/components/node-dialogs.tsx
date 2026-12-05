import { useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { DownloadIcon, EyeIcon, FileUpIcon } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'

import { CopyButton, Field, SearchSelect } from '@/components/common'
import { emptyNameSelection, CreatableMultiSelect } from '@/components/creatable-multi-select'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { copyText, PROTOCOL_LABELS, toastError } from '@/lib/format'
import { useGroups, useTags } from '@/lib/queries'
import type { Config, ImportPreview, Node, Protocol } from '@/types/api'

// ---------- 导入 ----------

export function ImportDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const tags = useTags()
  const groups = useGroups()
  const fileRef = useRef<HTMLInputElement>(null)
  const [content, setContent] = useState('')
  const [preview, setPreview] = useState<ImportPreview | null>(null)
  const [picked, setPicked] = useState<number[]>([])
  const [tagSel, setTagSel] = useState(emptyNameSelection)
  const [groupId, setGroupId] = useState<number | undefined>()
  const [onDup, setOnDup] = useState<'skip' | 'overwrite'>('skip')

  const onParsed = (p: ImportPreview) => {
    setPreview(p)
    // 默认勾选可导入且不重复的
    setPicked(p.items.filter((i) => i.proxy && !i.duplicate_of && !i.dup_in_batch).map((i) => i.index))
  }

  const parse = useMutation({
    mutationFn: (f?: File) => (f ? api.import.parseFile(f) : api.import.parse(content)),
    onSuccess: onParsed,
    onError: toastError,
  })

  const commit = useMutation({
    mutationFn: () =>
      api.import.commit({
        proxies: preview!.items.filter((i) => i.proxy && picked.includes(i.index)).map((i) => i.proxy!),
        tag_ids: tagSel.ids,
        tag_names: tagSel.names,
        group_id: groupId,
        on_duplicate: onDup,
      }),
    onSuccess: (r) => {
      toast.success(`新增 ${r.added}，更新 ${r.updated}，跳过 ${r.skipped}${r.failed?.length ? `，失败 ${r.failed.length}` : ''}`)
      r.failed?.forEach((f) => toast.error(`${f.name}：${f.error}`))
      qc.invalidateQueries({ queryKey: ['nodes'] })
      qc.invalidateQueries({ queryKey: ['tags'] })
      qc.invalidateQueries({ queryKey: ['groups'] })
      onClose()
    },
    onError: toastError,
  })

  const valid = preview?.items.filter((i) => i.proxy) ?? []

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>导入节点</DialogTitle>
          <DialogDescription>
            支持分享链接（每行一个）、Base64 订阅内容、Clash YAML、sing-box JSON。重复节点按指纹识别。
          </DialogDescription>
        </DialogHeader>

        {!preview ? (
          <div className="min-w-0 space-y-3">
            <Textarea
              className="field-sizing-fixed h-64 resize-none font-mono text-xs break-all"
              placeholder={'vless://...\ntrojan://...\n或粘贴 Clash / sing-box 配置'}
              value={content}
              onChange={(e) => setContent(e.target.value)}
            />
            <input
              ref={fileRef}
              type="file"
              className="hidden"
              accept=".yaml,.yml,.json,.txt,.conf"
              onChange={(e) => {
                const f = e.target.files?.[0]
                if (f) parse.mutate(f)
                e.target.value = ''
              }}
            />
            <DialogFooter>
              <Button variant="outline" onClick={() => fileRef.current?.click()} disabled={parse.isPending}>
                <FileUpIcon />
                选择文件
              </Button>
              <Button disabled={!content.trim() || parse.isPending} onClick={() => parse.mutate(undefined)}>
                解析
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <div className="min-w-0 space-y-4">
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <Badge variant="secondary">格式：{preview.format}</Badge>
              <span>
                可导入 <b>{preview.valid}</b>，失败 <b>{preview.failed}</b>，重复 <b>{preview.duplicates}</b>
              </span>
              <Button variant="link" size="sm" className="ml-auto" onClick={() => setPreview(null)}>
                重新输入
              </Button>
            </div>
            <div className="max-h-72 overflow-auto rounded-md border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-10">
                      <Checkbox
                        checked={valid.length > 0 && picked.length === valid.length}
                        onCheckedChange={(v) => setPicked(v ? valid.map((i) => i.index) : [])}
                      />
                    </TableHead>
                    <TableHead>名称</TableHead>
                    <TableHead>协议</TableHead>
                    <TableHead>地址</TableHead>
                    <TableHead>状态</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {preview.items.map((it) => (
                    <TableRow key={it.index} className={cn(!it.proxy && 'text-muted-foreground')}>
                      <TableCell>
                        {it.proxy && (
                          <Checkbox
                            checked={picked.includes(it.index)}
                            onCheckedChange={(v) =>
                              setPicked((p) => (v ? [...p, it.index] : p.filter((x) => x !== it.index)))
                            }
                          />
                        )}
                      </TableCell>
                      <TableCell className="max-w-48 truncate">{it.proxy?.name ?? it.raw}</TableCell>
                      <TableCell>{it.proxy && PROTOCOL_LABELS[it.proxy.protocol]}</TableCell>
                      <TableCell className="max-w-40 truncate font-mono text-xs">
                        {it.proxy && `${it.proxy.server}:${it.proxy.port}`}
                      </TableCell>
                      <TableCell className="text-xs">
                        {it.error ? (
                          <span className="text-destructive" title={it.error}>
                            {it.error}
                          </span>
                        ) : it.duplicate_of ? (
                          <span className="text-amber-600">与「{it.duplicate_of.name}」重复</span>
                        ) : it.dup_in_batch ? (
                          <span className="text-amber-600">本次导入中重复</span>
                        ) : (
                          <span className="text-emerald-600">新节点</span>
                        )}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="添加标签" hint="输入新名称回车添加，导入时创建">
                <CreatableMultiSelect label="标签" items={tags.data ?? []} value={tagSel} onChange={setTagSel} />
              </Field>
              <Field label="加入分组">
                <SearchSelect items={groups.data ?? []} value={groupId} onChange={setGroupId} placeholder="不加入" />
              </Field>
            </div>
            <Field label="与已有节点重复时">
              <RadioGroup className="flex gap-4" value={onDup} onValueChange={(v) => setOnDup(v as 'skip' | 'overwrite')}>
                <label className="flex items-center gap-1.5 text-sm">
                  <RadioGroupItem value="skip" />
                  跳过
                </label>
                <label className="flex items-center gap-1.5 text-sm">
                  <RadioGroupItem value="overwrite" />
                  覆盖名称与配置
                </label>
              </RadioGroup>
            </Field>
            <DialogFooter>
              <Button variant="outline" onClick={onClose}>
                取消
              </Button>
              <Button disabled={picked.length === 0 || commit.isPending} onClick={() => commit.mutate()}>
                导入 {picked.length} 个节点
              </Button>
            </DialogFooter>
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}

// ---------- 编辑 ----------

type FieldDef = { key: string; label: string; secret?: boolean; options?: string[]; bool?: boolean }

const TLS_FIELDS: FieldDef[] = [
  { key: 'tls', label: 'TLS', bool: true },
  { key: 'servername', label: 'SNI' },
  { key: 'skip-cert-verify', label: '跳过证书验证', bool: true },
]
const TRANSPORT: FieldDef = { key: 'network', label: '传输方式', options: ['tcp', 'ws', 'grpc', 'h2', 'http', 'httpupgrade', 'xhttp'] }

// 常用字段，其余字段在 JSON 中编辑。字段名与 mihomo 一致
const PROTOCOL_FIELDS: Record<Protocol, FieldDef[]> = {
  ss: [
    { key: 'cipher', label: '加密方式' },
    { key: 'password', label: '密码', secret: true },
    { key: 'plugin', label: '插件' },
  ],
  ssr: [
    { key: 'cipher', label: '加密方式' },
    { key: 'password', label: '密码', secret: true },
    { key: 'protocol', label: '协议' },
    { key: 'protocol-param', label: '协议参数', secret: true },
    { key: 'obfs', label: '混淆' },
    { key: 'obfs-param', label: '混淆参数' },
  ],
  vmess: [
    { key: 'uuid', label: 'UUID', secret: true },
    { key: 'alterId', label: 'alterId' },
    { key: 'cipher', label: '加密方式' },
    TRANSPORT,
    ...TLS_FIELDS,
  ],
  vless: [{ key: 'uuid', label: 'UUID', secret: true }, { key: 'flow', label: 'Flow' }, TRANSPORT, ...TLS_FIELDS],
  trojan: [{ key: 'password', label: '密码', secret: true }, { key: 'sni', label: 'SNI' }, TRANSPORT, { key: 'skip-cert-verify', label: '跳过证书验证', bool: true }],
  hysteria: [
    { key: 'auth-str', label: '认证', secret: true },
    { key: 'sni', label: 'SNI' },
    { key: 'up', label: '上行' },
    { key: 'down', label: '下行' },
    { key: 'obfs', label: '混淆' },
    { key: 'skip-cert-verify', label: '跳过证书验证', bool: true },
  ],
  hysteria2: [
    { key: 'password', label: '密码', secret: true },
    { key: 'sni', label: 'SNI' },
    { key: 'ports', label: '端口跳跃' },
    { key: 'obfs', label: '混淆' },
    { key: 'obfs-password', label: '混淆密码', secret: true },
    { key: 'skip-cert-verify', label: '跳过证书验证', bool: true },
  ],
  tuic: [
    { key: 'uuid', label: 'UUID', secret: true },
    { key: 'password', label: '密码', secret: true },
    { key: 'sni', label: 'SNI' },
    { key: 'congestion-controller', label: '拥塞控制' },
    { key: 'udp-relay-mode', label: 'UDP 中继模式' },
    { key: 'skip-cert-verify', label: '跳过证书验证', bool: true },
  ],
  anytls: [
    { key: 'password', label: '密码', secret: true },
    { key: 'sni', label: 'SNI' },
    { key: 'skip-cert-verify', label: '跳过证书验证', bool: true },
  ],
  socks5: [
    { key: 'username', label: '用户名' },
    { key: 'password', label: '密码', secret: true },
    { key: 'tls', label: 'TLS', bool: true },
  ],
  http: [
    { key: 'username', label: '用户名' },
    { key: 'password', label: '密码', secret: true },
    { key: 'tls', label: 'TLS', bool: true },
    { key: 'sni', label: 'SNI' },
  ],
}

function ConfigField({ def, value, onChange }: { def: FieldDef; value: unknown; onChange: (v: unknown) => void }) {
  if (def.bool) {
    return (
      <label className="flex h-9 items-center gap-2 text-sm">
        <Switch checked={value === true} onCheckedChange={onChange} />
        {def.label}
      </label>
    )
  }
  if (def.options) {
    return (
      <Field label={def.label}>
        <Select value={(value as string) || 'tcp'} onValueChange={onChange}>
          <SelectTrigger className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {def.options.map((o) => (
              <SelectItem key={o} value={o}>
                {o}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
    )
  }
  return (
    <Field label={def.label}>
      <Input
        type={def.secret ? 'password' : 'text'}
        autoComplete="off"
        value={value == null ? '' : String(value)}
        onChange={(e) => {
          const v = e.target.value
          onChange(def.key === 'alterId' && /^\d+$/.test(v) ? Number(v) : v)
        }}
      />
    </Field>
  )
}

export function NodeDialog({ node, onClose }: { node: Node | 'new'; onClose: () => void }) {
  const qc = useQueryClient()
  const tags = useTags()
  const editing = node !== 'new' ? node : null
  const [name, setName] = useState(editing?.name ?? '')
  const [protocol, setProtocol] = useState<Protocol>(editing?.protocol ?? 'vless')
  const [server, setServer] = useState(editing?.server ?? '')
  const [port, setPort] = useState(editing ? String(editing.port) : '443')
  const [enabled, setEnabled] = useState(editing?.enabled ?? true)
  const [tagSel, setTagSel] = useState(() => ({ ids: editing?.tags.map((t) => t.id) ?? [], names: [] as string[] }))
  const [config, setConfig] = useState<Config>(editing?.config ?? {})
  const [json, setJson] = useState(() => JSON.stringify(editing?.config ?? {}, null, 2))
  const [jsonError, setJsonError] = useState('')

  // 字段与 JSON 文本同步更新
  const applyConfig = (next: Config) => {
    setConfig(next)
    setJson(JSON.stringify(next, null, 2))
    setJsonError('')
  }

  const setKey = (key: string, v: unknown) => {
    const next = { ...config }
    if (v === '' || v === false || v == null) delete next[key]
    else next[key] = v
    applyConfig(next)
  }

  const reveal = async () => {
    if (!editing) return
    try {
      const n = await api.nodes.get(editing.id, true)
      applyConfig(n.config)
    } catch (e) {
      toastError(e)
    }
  }

  const save = useMutation({
    mutationFn: () => {
      if (jsonError) throw new Error('高级配置 JSON 格式错误')
      const input = {
        name: name.trim(),
        protocol,
        server: server.trim(),
        port: Number(port),
        config,
        enabled,
        tag_ids: tagSel.ids,
        tag_names: tagSel.names,
      }
      return editing ? api.nodes.update(editing.id, input) : api.nodes.create(input)
    },
    onSuccess: () => {
      toast.success('已保存')
      qc.invalidateQueries({ queryKey: ['nodes'] })
      qc.invalidateQueries({ queryKey: ['tags'] })
      onClose()
    },
    onError: toastError,
  })

  const hasMasked = Object.values(config).some((v) => v === '******')

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90svh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{editing ? '编辑节点' : '新建节点'}</DialogTitle>
          {editing && editing.original_name !== editing.name && (
            <DialogDescription>原始名称：{editing.original_name}</DialogDescription>
          )}
        </DialogHeader>
        <div className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="名称">
              <Input value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label="协议">
              <Select value={protocol} onValueChange={(v) => setProtocol(v as Protocol)} disabled={!!editing}>
                <SelectTrigger className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {Object.entries(PROTOCOL_LABELS).map(([k, v]) => (
                    <SelectItem key={k} value={k}>
                      {v}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
            <Field label="服务器">
              <Input value={server} onChange={(e) => setServer(e.target.value)} />
            </Field>
            <Field label="端口">
              <Input value={port} inputMode="numeric" onChange={(e) => setPort(e.target.value.replace(/\D/g, ''))} />
            </Field>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            {PROTOCOL_FIELDS[protocol].map((def) => (
              <ConfigField key={def.key} def={def} value={config[def.key]} onChange={(v) => setKey(def.key, v)} />
            ))}
          </div>

          <Field
            label="高级配置（mihomo 字段格式）"
            hint={
              jsonError ? (
                <span className="text-destructive">{jsonError}</span>
              ) : (
                '不含 name / type / server / port。上方字段与此处同步。'
              )
            }
          >
            <Textarea
              className="field-sizing-fixed h-40 font-mono text-xs break-all"
              value={json}
              onChange={(e) => {
                setJson(e.target.value)
                try {
                  const v = JSON.parse(e.target.value)
                  if (typeof v !== 'object' || Array.isArray(v) || v === null) throw new Error('必须是 JSON 对象')
                  setJsonError('')
                } catch (err) {
                  setJsonError((err as Error).message)
                }
              }}
              onBlur={() => {
                if (!jsonError) applyConfig(JSON.parse(json))
              }}
            />
          </Field>
          {hasMasked && (
            <div className="text-muted-foreground flex items-center gap-2 text-xs">
              敏感字段已打码，保存时保持原值不变。
              <Button variant="link" size="xs" onClick={reveal}>
                <EyeIcon />
                显示原值
              </Button>
            </div>
          )}

          <Field label="标签" hint="输入新名称回车添加，保存时创建">
            <CreatableMultiSelect label="标签" items={tags.data ?? []} value={tagSel} onChange={setTagSel} />
          </Field>
          <label className="flex items-center gap-2 text-sm">
            <Switch checked={enabled} onCheckedChange={setEnabled} />
            启用
          </label>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            取消
          </Button>
          <Button disabled={!name.trim() || !server.trim() || !port || save.isPending} onClick={() => save.mutate()}>
            保存
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// ---------- 分享 / 导出 ----------

export function ShareDialog({ node, onClose }: { node: Node; onClose: () => void }) {
  const { data, error } = useQuery({ queryKey: ['share', node.id], queryFn: () => api.nodes.share(node.id), gcTime: 0 })
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>分享 {node.name}</DialogTitle>
        </DialogHeader>
        {error && <div className="text-destructive text-sm">{error.message}</div>}
        {data && (
          <div className="space-y-3">
            <div className="flex justify-center rounded-md bg-white p-4">
              <QRCodeSVG value={data.uri} size={220} />
            </div>
            <div className="bg-muted flex items-start gap-2 rounded-md p-2">
              <code className="flex-1 text-xs break-all">{data.uri}</code>
              <CopyButton text={data.uri} label="已复制分享链接" />
            </div>
            <p className="text-muted-foreground text-xs">
              {data.original ? '导入时的原始链接' : '由当前配置生成（手动新建、Clash / sing-box 导入或修改过配置的节点）'}
            </p>
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}

const EXPORT_FORMATS = { uri: '分享链接', base64: 'Base64 订阅', clash: 'Clash YAML' } as const

export function ExportDialog({ ids, onClose }: { ids: number[]; onClose: () => void }) {
  const [format, setFormat] = useState<keyof typeof EXPORT_FORMATS>('uri')
  const { data, error, isFetching } = useQuery({
    queryKey: ['export', ids, format],
    queryFn: () => api.nodes.export(ids, format),
    gcTime: 0,
  })
  const content = data?.content ?? ''
  const filename = useMemo(() => `berthport-${format}.${format === 'clash' ? 'yaml' : 'txt'}`, [format])

  const download = () => {
    const url = URL.createObjectURL(new Blob([content], { type: 'text/plain' }))
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.click()
    URL.revokeObjectURL(url)
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>导出 {ids.length} 个节点</DialogTitle>
        </DialogHeader>
        <RadioGroup className="flex gap-4" value={format} onValueChange={(v) => setFormat(v as keyof typeof EXPORT_FORMATS)}>
          {Object.entries(EXPORT_FORMATS).map(([k, v]) => (
            <label key={k} className="flex items-center gap-1.5 text-sm">
              <RadioGroupItem value={k} />
              {v}
            </label>
          ))}
        </RadioGroup>
        {error ? (
          <div className="text-destructive text-sm">{error.message}</div>
        ) : (
          <Textarea readOnly className={cn('field-sizing-fixed h-72 resize-none font-mono text-xs break-all', isFetching && 'opacity-50')} value={content} />
        )}
        <DialogFooter>
          <Button variant="outline" disabled={!content} onClick={download}>
            <DownloadIcon />
            下载
          </Button>
          <Button disabled={!content} onClick={() => copyText(content)}>
            复制
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
