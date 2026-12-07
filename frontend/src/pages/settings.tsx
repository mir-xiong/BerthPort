import { useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { toast } from 'sonner'

import { Field, PageHeader, useConfirm } from '@/components/common'
import { ThemeList, ThemeModeButtons } from '@/components/theme-picker'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'
import { toastError } from '@/lib/format'
import { useSettings } from '@/lib/queries'
import type { CoreKind, Settings } from '@/types/api'

function Section({ title, description, children }: { title: string; description?: string; children: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
        {description && <CardDescription>{description}</CardDescription>}
      </CardHeader>
      <CardContent className="space-y-4">{children}</CardContent>
    </Card>
  )
}

function CoreSection({ settings }: { settings: Settings }) {
  const qc = useQueryClient()
  const confirm = useConfirm()
  const status = useQuery({ queryKey: ['core', 'status'], queryFn: api.core.status })
  const [path, setPath] = useState(settings['core.singbox_path'])
  const [check, setCheck] = useState<{ ok: boolean; text: string } | null>(null)

  const saveSettings = useMutation({
    mutationFn: (patch: Partial<Settings>) => api.settings.update(patch),
    onSuccess: (s) => {
      qc.setQueryData(['settings'], s)
      toast.success('已保存')
    },
    onError: toastError,
  })

  const checkSingBox = async () => {
    try {
      const r = await api.core.singBoxCheck(path || undefined)
      setCheck(r.ok ? { ok: true, text: `${r.path}：${r.version}` } : { ok: false, text: r.error ?? '不可用' })
    } catch (e) {
      setCheck({ ok: false, text: (e as Error).message })
    }
  }

  const switchCore = async (kind: CoreKind) => {
    if (kind === status.data?.kind) return
    let report
    try {
      report = await api.core.compat(kind)
    } catch (e) {
      return toastError(e)
    }
    const issues = report.unsupported_nodes.length + report.degraded_groups.length + report.disabled_groups.length
    const ok = await confirm({
      title: `切换到 ${kind}？`,
      description: (
        <div className="space-y-1 text-sm">
          <p>切换时所有端口会短暂中断。</p>
          {issues === 0 && <p>当前配置全部兼容。</p>}
          {report.unsupported_nodes.length > 0 && <p>不支持的节点：{report.unsupported_nodes.join('、')}</p>}
          {report.degraded_groups.length > 0 && <p>策略降级为自动测速的分组：{report.degraded_groups.join('、')}</p>}
          {report.disabled_groups.length > 0 && <p>无法使用的分组：{report.disabled_groups.join('、')}</p>}
          {report.affected_ports.length > 0 && <p>受影响的端口：{report.affected_ports.join('、')}</p>}
        </div>
      ),
      confirmText: '切换',
    })
    if (!ok) return
    try {
      const s = await api.core.switch(kind)
      qc.setQueryData(['core', 'status'], s)
      qc.invalidateQueries({ queryKey: ['settings'] })
      qc.invalidateQueries({ queryKey: ['ports'] })
      toast.success(`已切换到 ${kind}`)
    } catch (e) {
      toastError(e)
    }
  }

  return (
    <Section title="内核" description="mihomo 内置于程序中；sing-box 需要单独安装">
      <Field label="当前内核">
        <RadioGroup className="flex gap-4" value={status.data?.kind ?? settings['core.kind']} onValueChange={(v) => switchCore(v as CoreKind)}>
          <label className="flex items-center gap-1.5 text-sm">
            <RadioGroupItem value="mihomo" />
            mihomo（推荐）
          </label>
          <label className="flex items-center gap-1.5 text-sm">
            <RadioGroupItem value="sing-box" />
            sing-box
          </label>
        </RadioGroup>
      </Field>
      <Field
        label="sing-box 程序路径"
        hint={check ? <span className={check.ok ? 'text-emerald-600' : 'text-destructive'}>{check.text}</span> : '留空则从 PATH 中查找'}
      >
        <div className="flex gap-2">
          <Input value={path} onChange={(e) => setPath(e.target.value)} placeholder="/usr/local/bin/sing-box" />
          <Button variant="outline" onClick={checkSingBox}>
            检测
          </Button>
          <Button variant="outline" onClick={() => saveSettings.mutate({ 'core.singbox_path': path.trim() })}>
            保存
          </Button>
        </div>
      </Field>
      <Field label="日志级别">
        <Select value={settings['core.log_level']} onValueChange={(v) => saveSettings.mutate({ 'core.log_level': v })}>
          <SelectTrigger className="w-40">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {['debug', 'info', 'warning', 'error', 'silent'].map((l) => (
              <SelectItem key={l} value={l}>
                {l}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
    </Section>
  )
}

function GeneralSection({ settings }: { settings: Settings }) {
  const qc = useQueryClient()
  const [form, setForm] = useState(() => ({
    rangeStart: String(settings['port.range'][0]),
    rangeEnd: String(settings['port.range'][1]),
    listenLan: settings['port.listen_lan'],
    requireAuth: settings['port.require_auth_on_lan'],
    testUrl: settings['test.url'],
    timeout: String(settings['test.timeout_ms']),
    ua: settings['sub.default_ua'],
    interval: String(settings['sub.default_interval_min']),
  }))
  const set = (patch: Partial<typeof form>) => setForm((f) => ({ ...f, ...patch }))

  const save = useMutation({
    mutationFn: () =>
      api.settings.update({
        'port.range': [Number(form.rangeStart), Number(form.rangeEnd)],
        'port.listen_lan': form.listenLan,
        'port.require_auth_on_lan': form.requireAuth,
        'test.url': form.testUrl.trim(),
        'test.timeout_ms': Number(form.timeout),
        'sub.default_ua': form.ua.trim(),
        'sub.default_interval_min': Number(form.interval),
      }),
    onSuccess: (s) => {
      qc.setQueryData(['settings'], s)
      qc.invalidateQueries({ queryKey: ['ports'] })
      toast.success('已保存')
    },
    onError: toastError,
  })
  const num = (v: string) => v.replace(/\D/g, '')

  return (
    <>
      <Section title="端口" description="新建端口的默认行为">
        <Field label="随机分配范围">
          <div className="flex items-center gap-2">
            <Input className="w-28" value={form.rangeStart} onChange={(e) => set({ rangeStart: num(e.target.value) })} />
            <span>—</span>
            <Input className="w-28" value={form.rangeEnd} onChange={(e) => set({ rangeEnd: num(e.target.value) })} />
          </div>
        </Field>
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={form.listenLan} onCheckedChange={(listenLan) => set({ listenLan })} />
          默认开放给局域网（监听 0.0.0.0）
        </label>
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={form.requireAuth} onCheckedChange={(requireAuth) => set({ requireAuth })} />
          开放局域网的端口必须设置用户名和密码
        </label>
      </Section>
      <Section title="测速与订阅">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="测速地址" className="sm:col-span-2">
            <Input value={form.testUrl} onChange={(e) => set({ testUrl: e.target.value })} />
          </Field>
          <Field label="超时（毫秒）">
            <Input value={form.timeout} onChange={(e) => set({ timeout: num(e.target.value) })} />
          </Field>
          <Field label="订阅默认 User-Agent" className="sm:col-span-2">
            <Input value={form.ua} onChange={(e) => set({ ua: e.target.value })} />
          </Field>
          <Field label="订阅默认更新间隔（分钟）">
            <Input value={form.interval} onChange={(e) => set({ interval: num(e.target.value) })} />
          </Field>
        </div>
        <Button disabled={save.isPending} onClick={() => save.mutate()}>
          保存
        </Button>
      </Section>
    </>
  )
}

function PasswordSection() {
  const qc = useQueryClient()
  const auth = useQuery({ queryKey: ['auth'], queryFn: api.auth.status })
  const [oldPw, setOldPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const enabled = auth.data?.password_enabled

  const save = useMutation({
    mutationFn: (clear: boolean) => api.auth.setPassword(oldPw, clear ? '' : newPw),
    onSuccess: (_, clear) => {
      toast.success(clear ? '已取消密码' : '密码已更新')
      setOldPw('')
      setNewPw('')
      qc.invalidateQueries({ queryKey: ['auth'] })
    },
    onError: toastError,
  })

  return (
    <Section
      title="管理员密码"
      description={
        auth.data?.local_only
          ? '管理后台仅监听本机，密码可选'
          : '管理后台已对外开放，建议设置密码'
      }
    >
      <div className="grid gap-3 sm:grid-cols-2">
        {enabled && (
          <Field label="当前密码">
            <Input type="password" value={oldPw} onChange={(e) => setOldPw(e.target.value)} autoComplete="current-password" />
          </Field>
        )}
        <Field label={enabled ? '新密码' : '设置密码'} hint="至少 6 位">
          <Input type="password" value={newPw} onChange={(e) => setNewPw(e.target.value)} autoComplete="new-password" />
        </Field>
      </div>
      <div className="flex gap-2">
        <Button disabled={newPw.length < 6 || save.isPending} onClick={() => save.mutate(false)}>
          {enabled ? '修改密码' : '启用密码'}
        </Button>
        {enabled && auth.data?.local_only && (
          <Button variant="outline" disabled={!oldPw || save.isPending} onClick={() => save.mutate(true)}>
            取消密码
          </Button>
        )}
      </div>
    </Section>
  )
}

function DesktopSection() {
  const qc = useQueryClient()
  const info = useQuery({ queryKey: ['desktop'], queryFn: api.desktop.get })
  const update = useMutation({ mutationFn: api.desktop.checkForUpdates, onError: toastError })
  const toggle = useMutation({
    mutationFn: api.desktop.setOpenAtLogin,
    onSuccess: (data) => {
      qc.setQueryData(['desktop'], data)
      toast.success(data.open_at_login ? '已开启开机自动启动' : '已关闭开机自动启动')
    },
    onError: toastError,
  })
  return (
    <Section title="桌面端" description="开机自动启动时只在托盘运行，不弹出窗口，代理端口照常可用">
      <label className="flex items-center gap-2 text-sm">
        <Switch
          checked={info.data?.open_at_login ?? false}
          disabled={info.isPending || toggle.isPending}
          onCheckedChange={(enabled) => toggle.mutate(enabled)}
        />
        开机自动启动
      </label>
      <Field label="软件更新" hint={info.data?.can_update === false ? '当前安装方式请从发布页下载安装包。' : '发现新版本时会提醒。重启应用会短暂中断代理连接。'}>
        <Button variant="outline" disabled={!info.data || update.isPending} onClick={() => update.mutate()}>
          {info.data?.can_update === false ? '打开版本下载页' : '检查更新'}
        </Button>
      </Field>
    </Section>
  )
}

export default function SettingsPage() {
  // 设置加载后再渲染表单，保证初始值正确
  const { data: settings } = useSettings()
  const auth = useQuery({ queryKey: ['auth'], queryFn: api.auth.status })
  const desktop = auth.data?.desktop

  return (
    <>
      <PageHeader title="设置" />
      <div className="grid gap-4 lg:grid-cols-2">
        <div className="space-y-4">
          {settings && <CoreSection settings={settings} />}
          <Section title="外观" description="主题来自 tweakcn，悬停预览，点击应用">
            <ThemeList columns={2} className="max-h-96" />
            <ThemeModeButtons />
          </Section>
          {/* 桌面端只能从本机窗口访问，不需要管理员密码 */}
          {desktop ? <DesktopSection /> : auth.data && <PasswordSection />}
        </div>
        <div className="space-y-4">
          <Section title="配置同步" description="通过 WebDAV 备份、恢复或同步多台设备的配置">
            <Button asChild variant="outline"><Link to="/settings/sync">配置同步与备份</Link></Button>
          </Section>
          {settings && <GeneralSection settings={settings} />}
        </div>
      </div>
    </>
  )
}
