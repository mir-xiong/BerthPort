import { useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { PlusIcon, XIcon } from 'lucide-react'
import { cn } from '@/lib/utils'

import { Popover, PopoverAnchor, PopoverContent } from '@/components/ui/popover'
type Option = { id: number; name: string; color?: string }

// 已选的现有项 ID + 待创建的名称（保存时由后端创建）
export interface NameSelection {
  ids: number[]
  names: string[]
}

export const emptyNameSelection = (): NameSelection => ({ ids: [], names: [] })

function Chip({ color, dashed, children, onRemove }: { color?: string; dashed?: boolean; children: string; onRemove: () => void }) {
  return (
    <span
      className={cn(
        'inline-flex h-6 items-center gap-1 rounded-full border px-2 text-xs',
        dashed && 'border-dashed',
      )}
      style={{ borderColor: color || undefined }}
      title={dashed ? '保存时创建' : undefined}
    >
      {dashed ? <PlusIcon className="size-3" /> : <span className="size-1.5 rounded-full" style={{ background: color || 'currentColor' }} />}
      {children}
      <button
        type="button"
        className="text-muted-foreground hover:text-foreground -mr-1 rounded-full"
        onMouseDown={(e) => e.preventDefault()}
        onClick={onRemove}
        aria-label={`移除 ${children}`}
      >
        <XIcon className="size-3" />
      </button>
    </span>
  )
}

// 选择已有项，或输入名称后回车添加待建项
export function CreatableMultiSelect({
  items,
  label,
  value,
  onChange,
}: {
  items: Option[]
  label: '分组' | '标签'
  value: NameSelection
  onChange: (v: NameSelection) => void
}) {
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  // 用方向键选中的现有标签下标，-1 表示未选（回车按输入内容处理）
  const [active, setActive] = useState(-1)
  const wrapRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  const keyword = text.trim()
  const lower = keyword.toLowerCase()
  const options = useMemo(
    () => items.filter((t) => !value.ids.includes(t.id) && (!lower || t.name.toLowerCase().includes(lower))),
    [items, value.ids, lower],
  )
  const exact = items.find((t) => t.name === keyword) ?? items.find((t) => t.name.toLowerCase() === lower)
  const canCreate = !!keyword && !exact && !value.names.some((n) => n.toLowerCase() === lower)

  const addId = (id: number) => {
    if (!value.ids.includes(id)) onChange({ ...value, ids: [...value.ids, id] })
    setText('')
    setActive(-1)
  }

  // 回车：同名标签已存在则选中它，否则作为新标签
  const commit = () => {
    if (!keyword) return
    if (exact) addId(exact.id)
    else {
      if (canCreate) onChange({ ...value, names: [...value.names, keyword] })
      setText('')
    }
  }

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    // 输入法组字过程中的回车不处理
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Enter') {
      e.preventDefault()
      if (active >= 0 && options[active]) addId(options[active].id)
      else commit()
    } else if (e.key === 'ArrowDown') {
      e.preventDefault()
      setOpen(true)
      setActive((i) => Math.min(i + 1, options.length - 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((i) => Math.max(i - 1, -1))
    } else if (e.key === 'Escape') {
      if (open) {
        // 只关闭下拉，不关闭外层对话框
        e.stopPropagation()
        setOpen(false)
      }
    } else if (e.key === 'Backspace' && !text) {
      if (value.names.length > 0) onChange({ ...value, names: value.names.slice(0, -1) })
      else if (value.ids.length > 0) onChange({ ...value, ids: value.ids.slice(0, -1) })
    }
  }

  const selected = value.ids.map((id) => items.find((t) => t.id === id)).filter((t): t is Option => !!t)
  const showList = open && (options.length > 0 || canCreate)

  return (
    <Popover open={showList}>
      <PopoverAnchor asChild>
        <div
          ref={wrapRef}
          className="border-input focus-within:border-ring focus-within:ring-ring/50 dark:bg-input/30 flex min-h-9 w-full cursor-text flex-wrap items-center gap-1 rounded-md border bg-transparent px-2 py-1 shadow-xs focus-within:ring-[3px]"
          onClick={() => inputRef.current?.focus()}
        >
          {selected.map((t) => (
            <Chip key={t.id} color={t.color} onRemove={() => onChange({ ...value, ids: value.ids.filter((x) => x !== t.id) })}>
              {t.name}
            </Chip>
          ))}
          {value.names.map((n) => (
            <Chip key={`new-${n}`} dashed onRemove={() => onChange({ ...value, names: value.names.filter((x) => x !== n) })}>
              {n}
            </Chip>
          ))}
          <input
            ref={inputRef}
            className="placeholder:text-muted-foreground h-6 min-w-24 flex-1 bg-transparent text-sm outline-none"
            placeholder={selected.length + value.names.length === 0 ? `选择或输入${label}，回车添加` : ''}
            value={text}
            maxLength={label === '分组' ? 128 : 64}
            aria-label={`选择或新建${label}`}
            onChange={(e) => {
              setText(e.target.value)
              setActive(-1)
              setOpen(true)
            }}
            onFocus={() => setOpen(true)}
            onBlur={() => {
              setOpen(false)
              setActive(-1)
            }}
            onKeyDown={onKeyDown}
          />
        </div>
      </PopoverAnchor>
      <PopoverContent
        align="start"
        className="w-(--radix-popover-trigger-width) min-w-56 p-1"
        onOpenAutoFocus={(e) => e.preventDefault()}
        onCloseAutoFocus={(e) => e.preventDefault()}
        onInteractOutside={(e) => {
          if (wrapRef.current?.contains(e.target as globalThis.Node)) e.preventDefault()
        }}
      >
        <div className="max-h-56 overflow-y-auto">
          {canCreate && (
            <button
              type="button"
              className={cn(
                'hover:bg-accent flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-sm',
                active < 0 && 'bg-accent',
              )}
              onMouseDown={(e) => e.preventDefault()}
              onClick={commit}
            >
              <PlusIcon className="size-4" />
              新建{label}「{keyword}」<span className="text-muted-foreground ml-auto text-xs">回车</span>
            </button>
          )}
          {options.map((t, i) => (
            <button
              type="button"
              key={t.id}
              className={cn(
                'hover:bg-accent flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-sm',
                i === active && 'bg-accent',
              )}
              onMouseDown={(e) => e.preventDefault()}
              onMouseEnter={() => setActive(i)}
              onClick={() => addId(t.id)}
            >
              <span className="size-2 rounded-full" style={{ background: t.color || 'var(--muted-foreground)' }} />
              {t.name}
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  )
}
