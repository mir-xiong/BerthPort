import { useState } from 'react'
import { Link } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Field, PageHeader, useConfirm } from '@/components/common'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { formatTime, toastError } from '@/lib/format'
import {
  syncApi,
  type Change,
  type SyncConfig,
  type SyncInfo,
  type SyncMode,
  type SyncPlan,
  type SyncRequest,
} from '@/lib/config-sync'

const modes = { merge: '合并本机与远端', push: '用本机覆盖远端', pull: '用远端覆盖本机' }
const types = { manual: '手动备份', local: '本机恢复点', sync: '同步历史' }
const when = (v: string) => (v.startsWith('0001-') ? '—' : formatTime(v))
function ModeSelect({ value, change, label }: { value: SyncMode; change: (m: SyncMode) => void; label: string }) {
  return (
    <select
      aria-label={label}
      className="border-input bg-background rounded-md border px-3 py-2 text-sm"
      value={value}
      onChange={(e) => change(e.target.value as SyncMode)}
    >
      {Object.entries(modes).map(([k, v]) => (
        <option key={k} value={k}>
          {v}
        </option>
      ))}
    </select>
  )
}
function Connection({ info }: { info: SyncInfo }) {
  const qc = useQueryClient(),
    confirm = useConfirm()
  const [draft, setDraft] = useState(info.config)
  const [repeat, setRepeat] = useState('')
  const [feedback, setFeedback] = useState('')
  const patch = (v: Partial<SyncConfig>) => {
    setFeedback('')
    setDraft((d) => ({ ...d, ...v }))
  }
  const same =
    draft.url === info.config.url &&
    draft.directory === info.config.directory &&
    draft.user === info.config.user &&
    info.configured
  const save = useMutation({
    mutationFn: async (test: boolean) => {
      if (!same && !draft.passphrase) throw new Error('请输入备份口令')
      if (draft.passphrase && draft.passphrase !== repeat) throw new Error('两次输入的备份口令不一致')
      if (!test && draft.auto && draft.mode !== 'merge' && (!info.config.auto || draft.mode !== info.config.mode)) {
        if (
          !(await confirm({
            title: '启用自动覆盖？',
            description: `每次自动同步都会${modes[draft.mode]}。目标端的独有修改可能被替换。`,
            confirmText: '启用此方向',
            destructive: true,
          }))
        )
          return
      }
      const data = await syncApi.configure(draft, test)
      setFeedback(
        data.config.conditional
          ? '连接成功，支持备份、恢复和同步'
          : '连接成功，此存储缺少原子并发保护，将在写入前重新比较远端内容',
      )
      if (test) {
        setDraft((current) => ({ ...current, conditional: data.config.conditional }))
      } else {
        setDraft(data.config)
        setRepeat('')
        qc.setQueryData(['sync-info'], data)
        await qc.invalidateQueries({ queryKey: ['sync-history'] })
        toast.success('同步设置已保存')
      }
    },
    onError: toastError,
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>存储连接</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="存储方式">
            <span className="text-sm">WebDAV</span>
          </Field>
          <Field label="设备名称">
            <Input aria-label="设备名称" value={draft.device} onChange={(e) => patch({ device: e.target.value })} />
          </Field>
          <Field label="服务地址">
            <Input
              aria-label="服务地址"
              placeholder="https://dav.example.com/"
              value={draft.url}
              onChange={(e) => patch({ url: e.target.value })}
            />
          </Field>
          <Field label="目录">
            <Input aria-label="目录" value={draft.directory} onChange={(e) => patch({ directory: e.target.value })} />
          </Field>
          <Field label="用户名">
            <Input aria-label="用户名" value={draft.user} onChange={(e) => patch({ user: e.target.value })} />
          </Field>
          <Field label="服务密码或应用密码">
            <Input
              type="password"
              autoComplete="new-password"
              placeholder={same ? '留空沿用原密码' : ''}
              aria-label="服务密码或应用密码"
              value={draft.password ?? ''}
              onChange={(e) => patch({ password: e.target.value })}
            />
          </Field>
          <Field label="备份口令" hint="换机恢复需要同一口令。">
            <Input
              type="password"
              autoComplete="new-password"
              placeholder={same ? '已配置' : ''}
              aria-label="备份口令"
              value={draft.passphrase ?? ''}
              onChange={(e) => patch({ passphrase: e.target.value })}
            />
          </Field>
          <Field label="确认备份口令">
            <Input
              type="password"
              autoComplete="new-password"
              aria-label="确认备份口令"
              value={repeat}
              onChange={(e) => setRepeat(e.target.value)}
            />
          </Field>
        </div>
        <Field label="同时同步偏好">
          <div className="flex flex-wrap gap-4">
            {Object.entries({ theme: '主题', test: '测速', subscription: '订阅默认参数' }).map(([k, v]) => (
              <label key={k} className="flex items-center gap-2 text-sm">
                <input
                  type="checkbox"
                  checked={draft.scope?.includes(k) ?? false}
                  onChange={(e) =>
                    patch({
                      scope: e.target.checked
                        ? [...(draft.scope ?? []), k]
                        : (draft.scope ?? []).filter((x) => x !== k),
                    })
                  }
                />
                {v}
              </label>
            ))}
          </div>
          <p className="text-muted-foreground mt-2 text-xs">全局随机端口范围会随端口绑定始终同步。</p>
        </Field>
        <label className="flex items-center gap-2 text-sm">
          <Switch
            disabled={!same}
            checked={draft.auto && same}
            onCheckedChange={(auto) => patch({ auto })}
          />
          自动同步
          <span className="text-muted-foreground">
            {!same
              ? '保存新空间后需要重新完成首次同步'
              : !draft.conditional
                ? '未提供并发保护，远端变化时会重新比较'
                : !info.status.initialized
                  ? '首次自动任务会建立同步基线'
                  : ''}
          </span>
        </label>
        {draft.auto && (
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="自动同步方式">
              <ModeSelect label="自动同步方式" value={draft.mode} change={(mode) => patch({ mode })} />
            </Field>
            <Field label="间隔（分钟）">
              <Input
                type="number"
                aria-label="间隔（分钟）"
                min={1}
                max={10080}
                value={draft.interval}
                onChange={(e) => patch({ interval: Number(e.target.value) })}
              />
            </Field>
          </div>
        )}
        <div className="flex gap-2">
          <Button variant="outline" disabled={save.isPending} onClick={() => save.mutate(true)}>
            测试连接
          </Button>
          <Button disabled={save.isPending} onClick={() => save.mutate(false)}>
            保存设置
          </Button>
        </div>
        {feedback && (
          <p role="status" className="text-muted-foreground text-sm">
            {feedback}
          </p>
        )}
      </CardContent>
    </Card>
  )
}
function Changes({ label, items }: { label: string; items: Change[] | null }) {
  return (
    <details>
      <summary className="cursor-pointer text-sm">
        {label} · {items?.length ?? 0} 项变化
      </summary>
      <ul className="mt-2 space-y-1 text-sm">
        {items?.map((v, i) => (
          <li key={i}>
            {v.action} · {v.object}
            {v.lan ? '（局域网监听变化）' : ''}
          </li>
        ))}
      </ul>
    </details>
  )
}
const fields: Record<string, string> = {
  name: '名称',
  port: '端口',
  target: '转发目标',
  enabled: '启用状态',
  interval_sec: '测速间隔',
  listen_lan: '局域网监听',
  server: '服务器',
  strategy: '分组策略',
  url: '订阅地址',
  auth_pass: '认证密码',
  raw_uri: '原始链接',
  sort: '顺序',
  subscription: '订阅归属',
  selected: '选中节点',
}
function Workspace({ info }: { info: SyncInfo }) {
  const qc = useQueryClient(),
    confirm = useConfirm()
  const [mode, setMode] = useState<SyncMode>('merge'),
    [plan, setPlan] = useState<SyncPlan | null>(null),
    [operation, setOperation] = useState<SyncRequest>({ mode: 'merge' })
  const [choices, setChoices] = useState<NonNullable<SyncRequest['choices']>>({}),
    [reveal, setReveal] = useState(false)
  const history = useQuery({
    queryKey: ['sync-history', info.config.url, info.config.directory, info.config.user],
    queryFn: syncApi.history,
    retry: false,
  })
  const recoveryPoints = useQuery({
    queryKey: ['sync-history', 'local', info.config.url, info.config.directory, info.config.user],
    queryFn: syncApi.recoveryPoints,
    enabled: history.isError,
    retry: false,
  })
  const versions = history.data ?? recoveryPoints.data
  const [changed, setChanged] = useState<string[]>([])
  const run = useMutation({
    mutationFn: syncApi.run,
    onSuccess: async (data, req) => {
      if (data.applied) {
        setPlan(null)
        toast.success(req.mode === 'restore' ? '已恢复，自动同步已暂停' : '同步完成')
        await qc.invalidateQueries()
        return
      }
      const previous = new Map(plan?.conflicts?.map((c) => [c.key, c.id]))
      setChanged((prior) =>
        (data.conflicts ?? [])
          .filter((c) => {
            const old = previous.get(c.key)
            return !req.choices?.[c.id] && (prior.includes(c.key) || (old && old !== c.id))
          })
          .map((c) => c.key),
      )
      setPlan(data)
      const ids = new Set(data.conflicts?.map((c) => c.id))
      setChoices(Object.fromEntries(Object.entries(req.choices ?? {}).filter(([k]) => ids.has(k))))
      if (data.stale) toast.info('配置已变化，请重新核对预览和标出的待选项')
      await qc.invalidateQueries({ queryKey: ['sync-info'] })
    },
    onError: toastError,
  })
  function preview(req: SyncRequest) {
    setChoices({})
    setReveal(false)
    setChanged([])
    setOperation(req)
    run.mutate(req)
  }
  const backup = useMutation({
    mutationFn: syncApi.backup,
    onSuccess: () => {
      toast.success('已保存远端备份')
      qc.invalidateQueries({ queryKey: ['sync-history'] })
    },
    onError: toastError,
  })
  const remove = useMutation({
    mutationFn: syncApi.remove,
    onSuccess: () => qc.invalidateQueries({ queryKey: ['sync-history'] }),
    onError: toastError,
  })
  const busy = run.isPending || backup.isPending || remove.isPending,
    conflicts = plan?.conflicts ?? [],
    selected = conflicts.filter((c) => choices[c.id]).length
  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle>配置同步</CardTitle>
        </CardHeader>
        <CardContent className="space-y-4">
          {info.status.conflicts > 0 && (
            <Button variant="outline" disabled={busy} onClick={() => preview({ mode: 'merge' })}>
              处理冲突（{info.status.conflicts}）
            </Button>
          )}
          <div className="flex flex-wrap gap-2">
            <ModeSelect label="手动同步方式" value={mode} change={setMode} />
            <Button disabled={busy || !info.config.conditional} onClick={() => preview({ mode })}>
              预览同步
            </Button>
            <Button variant="outline" disabled={busy} onClick={() => backup.mutate()}>
              立即备份
            </Button>
          </div>
          {!info.config.conditional && <p className="text-sm">当前存储仅支持备份与恢复。</p>}
          <dl className="text-muted-foreground grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
            {[
              ['上次尝试', info.status.last_attempt],
              ['上次成功', info.status.last_success],
              ['下次自动同步', info.status.next],
            ].map(([l, t]) => (
              <div key={l} className="contents">
                <dt>{l}</dt>
                <dd>{when(t)}</dd>
              </div>
            ))}
          </dl>
          {info.status.error && <p className="text-destructive text-sm">{info.status.error}</p>}
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>备份与恢复点</CardTitle>
        </CardHeader>
        <CardContent className="space-y-2">
          {history.isLoading && <p>正在读取备份…</p>}
          {history.error && (
            <p role="alert">
              {history.error.message}{' '}
              <Button variant="outline" onClick={() => history.refetch()}>
                重试
              </Button>
            </p>
          )}
          {versions?.length === 0 && <p className="text-muted-foreground text-sm">暂无备份</p>}
          {versions?.map((v) => (
            <div key={v.id} className="flex flex-wrap items-center justify-between gap-2 border-b py-2 text-sm">
              <div>
                {types[v.kind]} · {v.device}
                <div className="text-muted-foreground">{when(v.date)}</div>
              </div>
              <div className="flex gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={busy}
                  onClick={() => preview({ mode: 'restore', version: v.id })}
                >
                  预览恢复
                </Button>
                {v.kind === 'manual' && (
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={busy}
                    onClick={async () => {
                      if (
                        await confirm({
                          title: '删除这份远端备份？',
                          description: `${v.device} · ${when(v.date)}`,
                          destructive: true,
                        })
                      )
                        remove.mutate(v.id)
                    }}
                  >
                    删除
                  </Button>
                )}
              </div>
            </div>
          ))}
        </CardContent>
      </Card>
      <Dialog
        open={!!plan}
        onOpenChange={(open) => {
          if (!open && !busy) {
            setPlan(null)
            setReveal(false)
            run.reset()
          }
        }}
      >
        <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{operation.mode === 'restore' ? '恢复历史版本' : modes[operation.mode]}</DialogTitle>
            <DialogDescription>
              {plan?.version.id
                ? `远端版本或恢复点 · ${plan.version.device} · ${when(plan.version.date)}`
                : '将创建首个同步版本'}
            </DialogDescription>
          </DialogHeader>
          {plan && (
            <>
              <p className="text-sm">
                本机 {plan.device} · {plan.local_count} 项 · {when(plan.local_time)}　远端或恢复点 · {plan.remote_count} 项
              </p>
              <Changes label="本机" items={plan.local} />
              {operation.mode !== 'restore' && <Changes label="远端" items={plan.remote} />}
              {conflicts.length > 0 && (
                <>
                  <div className="flex items-center justify-between">
                    <h3 className="font-medium">
                      冲突处理 · 已选 {selected} / {conflicts.length}
                    </h3>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={busy}
                      onClick={() => {
                        setReveal(!reveal)
                        run.mutate({ ...operation, choices, reveal: !reveal })
                      }}
                    >
                      {reveal ? '隐藏字段值' : '显示完整值'}
                    </Button>
                  </div>
                  {conflicts.map((c) => (
                    <fieldset key={c.id} className="rounded-md border p-3 text-sm">
                      <legend className="px-1 font-medium">
                        {c.object} · {fields[c.field] ?? c.field}
                      </legend>
                      <p className="text-muted-foreground mb-2">
                        {changed.includes(c.key) ? '内容已更新，请重新选择。 ' : ''}
                        {c.reason}
                      </p>
                      {(['local', 'remote'] as const).map((side) => (
                        <label key={side} className="flex items-baseline gap-2 break-all py-1">
                          <input
                            type="radio"
                            name={c.id}
                            checked={choices[c.id] === side}
                            disabled={busy}
                            onChange={() => {
                              const picked = { ...choices, [c.id]: side }
                              setChoices(picked)
                              run.mutate({ ...operation, choices: picked, reveal })
                            }}
                          />
                          {side === 'local' ? '保留本机' : '使用远端'} · {c[side]}
                        </label>
                      ))}
                    </fieldset>
                  ))}
                </>
              )}
              {plan.blocked && selected === conflicts.length && (
                <p role="alert" className="text-destructive text-sm">
                  当前选择仍然存在约束冲突，请调整选项，或修改配置后重新比较。
                </p>
              )}
              <DialogFooter>
                <Button variant="outline" disabled={busy} onClick={() => setPlan(null)}>
                  取消
                </Button>
                <Button variant="outline" disabled={busy} onClick={() => run.mutate({ ...operation, choices, reveal })}>
                  重新比较
                </Button>
                <Button
                  disabled={busy || plan.blocked || selected < conflicts.length}
                  onClick={() => run.mutate({ ...operation, token: plan.token, choices, reveal })}
                >
                  {busy ? '处理中…' : '确认应用'}
                </Button>
              </DialogFooter>
            </>
          )}
        </DialogContent>
      </Dialog>
    </>
  )
}
export default function ConfigSyncPage() {
  const info = useQuery({ queryKey: ['sync-info'], queryFn: syncApi.info, refetchInterval: 15000 })
  return (
    <>
      <Link to="/settings" className="text-muted-foreground text-sm hover:underline">
        返回设置
      </Link>
      <PageHeader title="配置同步" />
      {info.data ? (
        <div className="grid gap-4 xl:grid-cols-2">
          <Connection key={JSON.stringify(info.data.config)} info={info.data} />
          <div className="space-y-4">
            {info.data.configured && (
              <Workspace
                key={[info.data.config.url, info.data.config.directory, info.data.config.user].join('|')}
                info={info.data}
              />
            )}
          </div>
        </div>
      ) : (
        <p>{info.error?.message ?? '正在读取同步设置…'}</p>
      )}
    </>
  )
}
