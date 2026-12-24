import { useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import {
  Loader2,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Trash2,
} from 'lucide-react'
import {
  api,
  type RedactionActionKind,
  type RedactionCategory,
  type RedactionConfig,
  type RedactionHit,
  type RedactionPreview,
  type RedactionRule,
  type RedactionView,
} from '../lib/api'
import RedactionRecords from '../components/RedactionRecords'

type Act = '' | 'warn' | 'block'

const SAMPLE_TEXT = `OPENAI_API_KEY=sk-ant-api03-Aa1Bb2Cc3Dd4Ee5Ff6Gg7Hh8Ii9Jj0Kk1Ll2Mm3Nn4Oo5Pp6Qq7Rr8Ss9Tt
DB_PASSWORD=Tr0ub4dor&3
contact: zhangsan@corp-mail.cn
手机号：13800138000
项目：ProjectX`

const ACT_SUB: Record<Act, string> = {
  '': '发给厂商前替换为占位符，回复里再还原',
  warn: '原样发送给厂商，只记录命中',
  block: '拦截整个请求：不发送，并告诉调用方原因',
}

function normalizeAction(a?: string): Act {
  if (a === 'warn' || a === 'block') return a
  return ''
}

function Seg<T extends string>({
  value,
  options,
  onChange,
  disabled,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (v: T) => void
  disabled?: boolean
}) {
  return (
    <div className={clsx('inline-flex rounded-lg border border-zinc-200 bg-zinc-50 p-0.5', disabled && 'opacity-50')}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          disabled={disabled}
          onClick={() => onChange(o.value)}
          className={clsx(
            'px-2.5 py-1 rounded-md text-[12px] transition-colors whitespace-nowrap',
            value === o.value
              ? 'bg-white text-zinc-900 shadow-sm font-medium'
              : 'text-zinc-500 hover:text-zinc-800',
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}

const ON_OFF = [
  { value: 'off', label: '关闭' },
  { value: 'on', label: '开启' },
] as const

function Row({
  title,
  sub,
  badge,
  children,
  id,
}: {
  title: string
  sub?: string
  badge?: string
  children?: React.ReactNode
  id?: string
}) {
  return (
    <div id={id} className="flex items-start gap-4 px-4 py-3.5">
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5 text-[13px] font-medium text-zinc-800">
          <span>{title}</span>
          {badge ? (
            <span className="rounded bg-teal-50 px-1.5 py-0.5 text-[10px] font-normal text-teal-700">{badge}</span>
          ) : null}
        </div>
        {sub ? <div className="mt-0.5 text-[11.5px] leading-relaxed text-zinc-500">{sub}</div> : null}
      </div>
      {children ? <div className="shrink-0 flex items-center gap-2 pt-0.5">{children}</div> : null}
    </div>
  )
}

function StringListEditor({
  values,
  placeholder,
  emptyText,
  onChange,
  disabled,
  maskable,
}: {
  values: string[]
  placeholder: string
  emptyText: string
  onChange: (next: string[]) => void
  disabled?: boolean
  maskable?: boolean
}) {
  const [input, setInput] = useState('')
  const [bulkOpen, setBulkOpen] = useState(false)
  const [bulkText, setBulkText] = useState('')
  const [hidden, setHidden] = useState(false)
  const [copied, setCopied] = useState(false)

  const addMany = (raw: string) => {
    const parts = raw
      .split(/[\n,，;；]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    if (!parts.length) return
    const next = [...values]
    const seen = new Set(values.map((v) => v.toLowerCase()))
    for (const p of parts) {
      const k = p.toLowerCase()
      if (!seen.has(k)) {
        seen.add(k)
        next.push(p)
      }
    }
    if (next.length !== values.length) onChange(next)
  }

  const addOne = () => {
    if (!input.trim()) return
    addMany(input)
    setInput('')
  }

  const remove = (idx: number) => onChange(values.filter((_, i) => i !== idx))

  const copyAll = async () => {
    try {
      await navigator.clipboard.writeText(values.join('\n'))
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      /* clipboard unavailable in some webviews */
    }
  }

  return (
    <div>
      <div className="flex flex-wrap items-center gap-2">
        <input
          type="text"
          value={input}
          disabled={disabled}
          placeholder={placeholder}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              addOne()
            }
          }}
          className="flex-1 min-w-[180px] px-3 py-1.5 rounded-lg border border-zinc-200 text-[12.5px] focus:outline-none focus:ring-2 focus:ring-teal-500/30"
        />
        <button
          type="button"
          disabled={disabled || !input.trim()}
          onClick={addOne}
          className="px-2.5 py-1.5 rounded-lg text-[12.5px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50 disabled:opacity-40"
        >
          添加
        </button>
        <button
          type="button"
          disabled={disabled}
          onClick={() => setBulkOpen((v) => !v)}
          className="px-2 py-1.5 rounded-lg text-[12px] text-zinc-500 hover:bg-zinc-100"
        >
          {bulkOpen ? '收起导入' : '导入…'}
        </button>
        {values.length > 0 ? (
          <button
            type="button"
            onClick={() => void copyAll()}
            className="px-2 py-1.5 rounded-lg text-[12px] text-zinc-500 hover:bg-zinc-100"
          >
            {copied ? '已复制' : '复制'}
          </button>
        ) : null}
        {maskable && values.length > 0 ? (
          <button
            type="button"
            onClick={() => setHidden((v) => !v)}
            className="px-2 py-1.5 rounded-lg text-[12px] text-zinc-500 hover:bg-zinc-100"
          >
            {hidden ? '显示' : '隐藏'}
          </button>
        ) : null}
      </div>

      {bulkOpen ? (
        <div className="mt-2 rounded-xl border border-zinc-200 bg-zinc-50/60 p-2">
          <textarea
            value={bulkText}
            onChange={(e) => setBulkText(e.target.value)}
            rows={3}
            disabled={disabled}
            placeholder="粘贴多个值：每行一个，或用逗号 / 分号分隔"
            spellCheck={false}
            className="w-full px-3 py-2 rounded-lg border border-zinc-200 bg-white text-[12.5px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
          />
          <div className="mt-1.5 flex items-center gap-2">
            <button
              type="button"
              disabled={disabled || !bulkText.trim()}
              onClick={() => {
                addMany(bulkText)
                setBulkText('')
                setBulkOpen(false)
              }}
              className="px-2.5 py-1 rounded-lg text-[12px] text-white bg-teal-700 hover:bg-teal-800 disabled:opacity-40"
            >
              导入
            </button>
            <button
              type="button"
              onClick={() => {
                setBulkText('')
                setBulkOpen(false)
              }}
              className="px-2.5 py-1 rounded-lg text-[12px] text-zinc-600 hover:bg-zinc-100"
            >
              取消
            </button>
          </div>
        </div>
      ) : null}

      {values.length === 0 ? (
        <div className="mt-2 text-[11.5px] text-zinc-400">{emptyText}</div>
      ) : (
        <div className="mt-2 flex flex-wrap gap-1.5">
          {values.map((v, i) => (
            <span
              key={`${v}-${i}`}
              className="inline-flex items-center gap-1 rounded-lg border border-zinc-200 bg-zinc-50 px-2 py-1 text-[12px] text-zinc-700"
            >
              <span className="font-mono">{hidden ? '••••••' : v}</span>
              <button
                type="button"
                disabled={disabled}
                onClick={() => remove(i)}
                title="移除"
                className="text-zinc-400 hover:text-red-600 disabled:opacity-40"
              >
                ×
              </button>
            </span>
          ))}
        </div>
      )}
    </div>
  )
}

function RuleListEditor({
  rules,
  onChange,
  disabled,
}: {
  rules: RedactionRule[]
  onChange: (next: RedactionRule[]) => void
  disabled?: boolean
}) {
  const [kind, setKind] = useState('API_KEY')
  const [mode, setMode] = useState<'prefix' | 'regex'>('prefix')
  const [value, setValue] = useState('')

  const add = () => {
    if (!kind.trim() || !value.trim() || rules.length >= 32) return
    const next = mode === 'regex'
      ? { kind: kind.trim(), regex: value.trim() }
      : { kind: kind.trim(), prefix: value.trim() }
    onChange([...rules, next])
    setValue('')
  }

  return (
    <div>
      {rules.length > 0 ? (
        <div className="mb-2 divide-y divide-zinc-100 rounded-xl border border-zinc-200">
          {rules.map((r, i) => (
            <div key={`${r.kind}-${r.prefix || r.regex}-${i}`} className="flex items-center gap-2 px-3 py-2">
              <span className="text-[12px] font-medium text-zinc-700">{r.kind}</span>
              <span className="rounded bg-zinc-100 px-1.5 py-0.5 text-[10.5px] text-zinc-500">{r.regex ? '正则' : '前缀'}</span>
              <code className="min-w-0 flex-1 truncate text-[12px] text-zinc-600">{r.regex || r.prefix}</code>
              <button
                type="button"
                disabled={disabled}
                onClick={() => onChange(rules.filter((_, idx) => idx !== i))}
                className="p-1 rounded text-zinc-400 hover:text-red-600 hover:bg-red-50 disabled:opacity-40"
                title="删除规则"
              >
                <Trash2 size={13} />
              </button>
            </div>
          ))}
        </div>
      ) : null}

      <div className="flex flex-wrap items-center gap-2">
        <input
          type="text"
          value={kind}
          disabled={disabled}
          onChange={(e) => setKind(e.target.value)}
          placeholder="类型名，如 API_KEY"
          spellCheck={false}
          className="w-36 px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
        />
        <Seg
          value={mode}
          options={[
            { value: 'prefix', label: '前缀' },
            { value: 'regex', label: '正则' },
          ]}
          onChange={setMode}
          disabled={disabled}
        />
        <input
          type="text"
          value={value}
          disabled={disabled}
          onChange={(e) => setValue(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              add()
            }
          }}
          placeholder={mode === 'regex' ? '例如 tok_[A-Za-z0-9]{24,}' : '例如 oc_sk_'}
          spellCheck={false}
          className="flex-1 min-w-[180px] px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
        />
        <button
          type="button"
          disabled={disabled || !kind.trim() || !value.trim() || rules.length >= 32}
          onClick={add}
          className="px-2.5 py-1.5 rounded-lg text-[12.5px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50 disabled:opacity-40"
        >
          添加
        </button>
      </div>
      <div className="mt-1.5 text-[11px] text-zinc-400">
        内置规则不认识的密钥，按前缀或正则匹配；「脱敏密钥」开启时生效。最多 32 条，类型名会变成占位符的 KIND。
      </div>
    </div>
  )
}

export default function RedactionPage({
  toast,
}: {
  toast: (msg: string, ok?: boolean) => void
}) {
  const [tab, setTab] = useState<'settings' | 'records'>('settings')
  const [cfg, setCfg] = useState<RedactionConfig | null>(null)
  const [categories, setCategories] = useState<RedactionCategory[]>([])
  const [actionKinds, setActionKinds] = useState<RedactionActionKind[]>([])
  const [scope, setScope] = useState('')
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [saving, setSaving] = useState(false)
  const [savedAt, setSavedAt] = useState<number | null>(null)

  const [showAllActions, setShowAllActions] = useState(false)
  const [previewText, setPreviewText] = useState('')
  const [previewing, setPreviewing] = useState(false)
  const [preview, setPreview] = useState<RedactionPreview | null>(null)

  const saveSeq = useRef(0)
  const saveChain = useRef<Promise<void>>(Promise.resolve())
  const loadSeq = useRef(0)
  const previewSeq = useRef(0)
  const cfgRef = useRef<RedactionConfig | null>(null)
  const categoriesRef = useRef<RedactionCategory[]>([])
  const lastSavedView = useRef<RedactionView | null>(null)

  const applyView = (v: RedactionView) => {
    const cats = v.categories ?? []
    cfgRef.current = v.config
    lastSavedView.current = v
    setCfg(v.config)
    categoriesRef.current = cats
    setCategories(cats)
    setActionKinds(v.action_kinds ?? [])
    setScope(v.scope ?? '')
    setLoadError('')
  }

  const load = async () => {
    const id = ++loadSeq.current
    const saveAtStart = saveSeq.current
    setLoading(true)
    try {
      const v = await api.redactionGet()
      // Drop stale responses, and never overwrite a save started after load began.
      if (id !== loadSeq.current || saveAtStart !== saveSeq.current) return
      applyView(v)
    } catch (e) {
      if (id !== loadSeq.current) return
      setLoadError((e as Error).message)
    } finally {
      if (id === loadSeq.current) setLoading(false)
    }
  }

  useEffect(() => {
    void load()
  }, [])

  // Serialize writes on a promise chain so requests land on the server in the
  // exact order the user made them. Optimistic state is computed from cfgRef so
  // rapid consecutive edits never read a stale render closure.
  const save = (next: RedactionConfig) => {
    const seq = ++saveSeq.current
    cfgRef.current = next
    setCfg(next)
    setSaving(true)
    const run = async () => {
      try {
        const v = await api.redactionSave(next)
        // Remember what is now on disk even when a newer write is still queued.
        lastSavedView.current = v
        if (seq !== saveSeq.current) return
        applyView(v)
        setSavedAt(Date.now())
      } catch (e) {
        if (seq !== saveSeq.current) return
        toast('保存失败：' + (e as Error).message, false)
        if (lastSavedView.current) applyView(lastSavedView.current)
      } finally {
        if (seq === saveSeq.current) setSaving(false)
      }
    }
    saveChain.current = saveChain.current.then(run, run)
  }

  const patch = (p: Partial<RedactionConfig>) => {
    const cur = cfgRef.current
    if (!cur) return
    void save({ ...cur, ...p })
  }

  const toggleCategory = (id: string, on: boolean) => {
    const cur = cfgRef.current
    if (!cur) return
    // Compute from the ref so rapid toggles on different categories before a
    // re-render never read a stale categories closure and undo each other.
    const nextCats = categoriesRef.current.map((c) => (c.id === id ? { ...c, on } : c))
    categoriesRef.current = nextCats
    setCategories(nextCats)
    const kinds: Record<string, boolean> = {}
    for (const c of nextCats) kinds[c.id] = c.id === id ? on : c.on
    void save({ ...cur, kinds })
  }

  if (loading) {
    return (
      <div className="p-6">
        <div className="flex items-center gap-2 text-[13px] text-zinc-500">
          <Loader2 size={15} className="animate-spin" />
          加载隐私脱敏设置…
        </div>
      </div>
    )
  }

  if (!cfg) {
    return (
      <div className="p-6 space-y-3">
        <div className="flex items-center gap-2">
          <ShieldCheck size={18} className="text-teal-700" />
          <h1 className="text-[16px] font-semibold text-zinc-900">隐私脱敏</h1>
        </div>
        <div className="text-[12.5px] text-red-600">加载失败：{loadError || '未知错误'}</div>
        <button
          type="button"
          onClick={() => void load()}
          className="px-3 py-1.5 rounded-lg text-[13px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50"
        >
          重试
        </button>
      </div>
    )
  }

  const maskingOn = cfg.enabled
  const norm = normalizeAction

  const groupAction = (group: ActionKindGroup, c: RedactionConfig = cfg): Act => {
    if (group === 'secret') return norm(c.action_secrets)
    if (group === 'personal') return norm(c.action_personal)
    return norm(c.action_words)
  }

  const actionOf = (k: RedactionActionKind): Act => {
    const acts = cfg.actions ?? {}
    if (Object.prototype.hasOwnProperty.call(acts, k.id)) return norm(acts[k.id])
    return groupAction(k.group)
  }

  const setKindAction = (k: RedactionActionKind, v: Act) => {
    const cur = cfgRef.current ?? cfg
    const acts = { ...(cur.actions ?? {}) }
    if (v === groupAction(k.group, cur)) delete acts[k.id]
    else acts[k.id] = v
    void save({ ...cur, actions: Object.keys(acts).length ? acts : undefined })
  }

  const explicitKinds = new Set(Object.keys(cfg.actions ?? {}))
  const primaryKinds = actionKinds.filter((k) => {
    if (explicitKinds.has(k.id)) return true
    if (k.group === 'personal') return false
    if (k.group === 'word') return (cfg.words?.length ?? 0) > 0
    return cfg.secrets
  })
  const personalKinds = actionKinds.filter(
    (k) => k.group === 'personal' && cfg.personal && !explicitKinds.has(k.id),
  )

  const actionRow = (k: RedactionActionKind) => {
    const act = actionOf(k)
    return (
      <Row key={k.id} title={k.name} sub={ACT_SUB[act]}>
        <Seg
          value={act}
          disabled={saving}
          options={[
            { value: '', label: '脱敏' },
            { value: 'warn', label: '仅提醒' },
            { value: 'block', label: '拦截' },
          ]}
          onChange={(v) => setKindAction(k, v)}
        />
      </Row>
    )
  }

  const actionLabel: Record<string, string> = { '': '脱敏', mask: '脱敏', warn: '仅提醒', block: '拦截' }

  const renderHit = (h: RedactionHit) => (
    <tr key={`${h.kind}-${h.placeholder}-${h.action ?? ''}`} className="border-t border-zinc-100">
      <td className="px-2 py-1.5 font-mono text-[11.5px] text-zinc-700">{h.kind}</td>
      <td className="px-2 py-1.5 text-[11.5px] text-zinc-500">{h.by}</td>
      <td className="px-2 py-1.5 text-[11.5px]">
        <span
          className={clsx(
            'rounded px-1.5 py-0.5 text-[10.5px]',
            h.action === 'block'
              ? 'bg-red-50 text-red-700'
              : h.action === 'warn'
                ? 'bg-amber-50 text-amber-700'
                : 'bg-teal-50 text-teal-700',
          )}
        >
          {actionLabel[h.action ?? ''] ?? h.action ?? '脱敏'}
        </span>
      </td>
      <td className="px-2 py-1.5 text-[11.5px] text-zinc-500">×{h.count}</td>
      <td className="px-2 py-1.5 font-mono text-[11px] text-zinc-600 break-all">{h.placeholder || '—'}</td>
      <td className="px-2 py-1.5 text-[11.5px] text-zinc-500">
        {h.head ? `${h.head}…` : '—'} / {h.len} 字
      </td>
    </tr>
  )

  const runPreview = async () => {
    if (!previewText.trim()) {
      toast('先输入一段要预览的文字', false)
      return
    }
    const id = ++previewSeq.current
    setPreviewing(true)
    try {
      const r = await api.redactionPreview(previewText, cfgRef.current ?? cfg)
      if (id !== previewSeq.current) return
      setPreview(r)
    } catch (e) {
      if (id !== previewSeq.current) return
      toast('预览失败：' + (e as Error).message, false)
    } finally {
      if (id === previewSeq.current) setPreviewing(false)
    }
  }

  const tabs = (
    <div className="inline-flex rounded-xl border border-zinc-200 bg-white p-1 shadow-sm">
      <button
        type="button"
        onClick={() => setTab('settings')}
        className={clsx(
          'px-3 py-1.5 rounded-lg text-[12.5px] transition-colors',
          tab === 'settings' ? 'bg-zinc-900 text-white font-medium' : 'text-zinc-600 hover:bg-zinc-100',
        )}
      >
        脱敏配置
      </button>
      <button
        type="button"
        onClick={() => setTab('records')}
        className={clsx(
          'px-3 py-1.5 rounded-lg text-[12.5px] transition-colors',
          tab === 'records' ? 'bg-zinc-900 text-white font-medium' : 'text-zinc-600 hover:bg-zinc-100',
        )}
      >
        脱敏记录
      </button>
    </div>
  )

  if (tab === 'records') {
    return (
      <div className="p-6 space-y-4">
        <div className="flex flex-wrap items-center gap-2">
          <ShieldCheck size={18} className="text-teal-700" />
          <h1 className="text-[16px] font-semibold text-zinc-900">隐私脱敏</h1>
          <span className="flex-1" />
        </div>
        {tabs}
        <RedactionRecords toast={toast} />
      </div>
    )
  }

  return (
    <div className="p-6 space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        <ShieldCheck size={18} className="text-teal-700" />
        <h1 className="text-[16px] font-semibold text-zinc-900">隐私脱敏</h1>
        <span
          className={clsx(
            'rounded px-1.5 py-0.5 text-[10.5px]',
            maskingOn ? 'bg-teal-50 text-teal-700' : 'bg-zinc-100 text-zinc-500',
          )}
        >
          {maskingOn ? '已开启' : '已关闭'}
        </span>
        <span className="flex-1" />
        <span className="text-[11.5px] text-zinc-400">
          {saving ? (
            <span className="inline-flex items-center gap-1">
              <Loader2 size={12} className="animate-spin" />
              保存中…
            </span>
          ) : savedAt ? (
            `已保存 ${new Date(savedAt).toLocaleTimeString()}`
          ) : (
            '改动自动保存'
          )}
        </span>
        <button
          type="button"
          disabled={saving}
          onClick={() => void load()}
          className="flex items-center gap-1 px-2.5 py-1 rounded-lg text-[12px] text-zinc-600 hover:bg-zinc-100 disabled:opacity-40"
        >
          <RotateCcw size={12} />
          重新加载
        </button>
      </div>

      {tabs}

      <div className="rounded-xl border border-amber-200 bg-amber-50/70 px-3 py-2 text-[11.5px] leading-relaxed text-amber-800">
        {scope || '统一模块：覆盖供应商服务（默认 30080，可配置为其它端口）与免费层网关（40080）；当前为规则引擎，本地模型与图片 OCR 后续提供。'}
        配置同时作用于供应商服务（按实际配置端口生效）与 40080 免费层网关，共用同一份脱敏模块与脱敏记录。当前为<b>规则引擎</b>，本地 AI 模型与图片 OCR 暂未包含。原值只保存在服务进程内存中，不落盘。
        <div className="mt-1 text-[11px] text-amber-700/80">
          参考源：
          <a
            href="https://github.com/yetone/magpie"
            target="_blank"
            rel="noreferrer"
            className="mx-1 underline hover:text-amber-900"
          >
            magpie（yetone/magpie）
          </a>
          （MIT）的 Privacy &amp; Security 设置结构与 <code className="font-mono">internal/redact</code> 规则引擎。
        </div>
      </div>

      {/* 总开关 */}
      <section className="bg-white rounded-2xl border border-zinc-200 shadow-sm overflow-hidden">
        <Row
          title="启用隐私脱敏"
          sub="默认关闭。开启后，下面选择的内容才会在请求离开本机前被替换为占位符，并在回复中还原。"
        >
          <Seg
            value={maskingOn ? 'on' : 'off'}
            disabled={saving}
            options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
            onChange={(v) => patch({ enabled: v === 'on' })}
          />
        </Row>
      </section>

      {/* 怎么找 */}
      <section>
        <div className="mb-1.5 text-[12px] font-medium text-zinc-500">怎么找</div>
        <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm overflow-hidden divide-y divide-zinc-100">
          <Row
            title="用本地模型查找"
            badge="后续"
            sub="AstrLink Guard / Privacy Filter 等本地模型尚未集成；后续可在本机查找规则找不到的人名、地址和密码。"
          >
            <span className="rounded-md border border-zinc-200 bg-zinc-50 px-2 py-1 text-[11px] text-zinc-400">未启用</span>
          </Row>
          <Row
            title="规则"
            sub="内置规则覆盖 API Key、私钥、Token、密码、邮箱、手机号、证件/银行卡校验等；每次请求实时匹配。"
          >
            <span className="rounded-md border border-zinc-200 bg-zinc-50 px-2 py-1 text-[11px] text-zinc-500">
              {maskingOn ? '随脱敏开启' : '等待开启'}
            </span>
          </Row>
        </div>
      </section>

      {/* 要遮什么 */}
      <section>
        <div className="mb-1.5 text-[12px] font-medium text-zinc-500">要遮什么</div>
        <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm overflow-hidden divide-y divide-zinc-100">
          <Row
            title="脱敏密钥"
            sub="API Key、私钥、Token 和密码以占位符发给模型厂商，回复里再还原。"
          >
            <Seg
              value={cfg.secrets ? 'on' : 'off'}
              disabled={saving}
              options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
              onChange={(v) => patch({ secrets: v === 'on' })}
            />
          </Row>

          {cfg.secrets ? (
            <Row
              title="保留密钥格式"
              sub="密钥以同格式假密钥发送（如 sk_… 仍是 sk_…），而不是 {{...}} 占位符，回复里再还原。"
            >
              <Seg
                value={cfg.shape ? 'on' : 'off'}
                disabled={saving}
                options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
                onChange={(v) => patch({ shape: v === 'on' })}
              />
            </Row>
          ) : null}

          <Row
            title="脱敏个人信息"
            sub="邮箱、手机号、身份证号和银行卡号也一并脱敏。"
          >
            <Seg
              value={cfg.personal ? 'on' : 'off'}
              disabled={saving}
              options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
              onChange={(v) => patch({ personal: v === 'on' })}
            />
          </Row>

          {cfg.personal
            ? categories.map((c) => (
                <div key={c.id} className="flex items-start gap-4 px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <div className="text-[12.5px] font-medium text-zinc-800">{c.name}</div>
                    <div className="mt-0.5 text-[11px] leading-relaxed text-zinc-500">{c.summary}</div>
                  </div>
                  <div className="shrink-0 pt-0.5">
                    <Seg
                      value={c.on ? 'on' : 'off'}
                      disabled={saving}
                      options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
                      onChange={(v) => toggleCategory(c.id, v === 'on')}
                    />
                  </div>
                </div>
              ))
            : null}

          <div className="px-4 py-4">
            <div className="text-[13px] font-medium text-zinc-800">脱敏词</div>
            <div className="mt-0.5 text-[11.5px] text-zinc-500">不想让模型厂商看到的词，每个值一条（人名、代号、主机名等）。</div>
            <div className="mt-2">
              <StringListEditor
                values={cfg.words ?? []}
                placeholder="人名、代号、主机名"
                emptyText="还没有脱敏词。"
                disabled={saving}
                maskable
                onChange={(next) => patch({ words: next })}
              />
            </div>
          </div>

          <Row
            title="脱敏词不区分大小写"
            sub="大小写不同也算同一个词：Nightjar 也会遮住 NIGHTJAR 和 nightjar。"
          >
            <Seg
              value={cfg.words_any_case ? 'on' : 'off'}
              disabled={saving}
              options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
              onChange={(v) => patch({ words_any_case: v === 'on' })}
            />
          </Row>

          <Row
            title="仅完整单词匹配"
            sub="不遮住长词中的一部分：ABC 遮住 ABC 和 'ABC'，不遮 XABCD；123456 不遮 0.123456。"
          >
            <Seg
              value={cfg.words_whole ? 'on' : 'off'}
              disabled={saving}
              options={ON_OFF.map((o) => ({ value: o.value, label: o.label }))}
              onChange={(v) => patch({ words_whole: v === 'on' })}
            />
          </Row>

          <div className="px-4 py-4">
            <div className="text-[13px] font-medium text-zinc-800">自定义脱敏规则</div>
            <div className="mt-2">
              <RuleListEditor
                rules={cfg.rules ?? []}
                disabled={saving}
                onChange={(next) => patch({ rules: next })}
              />
            </div>
          </div>
        </div>
      </section>

      {/* 发现敏感值时 */}
      <section>
        <div className="mb-1.5 text-[12px] font-medium text-zinc-500">发现敏感值时</div>
        <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm overflow-hidden divide-y divide-zinc-100">
          {primaryKinds.length === 0 && personalKinds.length === 0 ? (
            <Row title="对找到的都脱敏" sub="请先打开「脱敏密钥」或「脱敏个人信息」。" />
          ) : (
            <>
              {primaryKinds.map(actionRow)}
              {showAllActions
                ? personalKinds.map(actionRow)
                : personalKinds.length > 0
                  ? (
                      <Row
                        title="个人信息与其他类型"
                        sub="邮箱、手机号、证件、银行卡等，默认都脱敏；可按具体类型分别设置。"
                      >
                        <button
                          type="button"
                          onClick={() => setShowAllActions(true)}
                          className="px-2.5 py-1 rounded-lg text-[12px] text-zinc-600 bg-white border border-zinc-200 hover:bg-zinc-50"
                        >
                          显示全部类型（{personalKinds.length}）
                        </button>
                      </Row>
                    )
                  : null}
              {showAllActions && personalKinds.length > 0 ? (
                <Row title="个人信息与其他类型" sub="已展开全部类型。">
                  <button
                    type="button"
                    onClick={() => setShowAllActions(false)}
                    className="px-2.5 py-1 rounded-lg text-[12px] text-zinc-600 bg-white border border-zinc-200 hover:bg-zinc-50"
                  >
                    收起
                  </button>
                </Row>
              ) : null}
            </>
          )}

          <div className="px-4 py-4">
            <div className="text-[13px] font-medium text-zinc-800">从不脱敏</div>
            <div className="mt-0.5 text-[11.5px] text-zinc-500">
              总是按原样发送的值，整段匹配、不分大小写；例如团队邮箱、测试密钥。
            </div>
            <div className="mt-2">
              <StringListEditor
                values={cfg.allow ?? []}
                placeholder="ops@company.com, build-01"
                emptyText="还没有白名单值。"
                disabled={saving}
                onChange={(next) => patch({ allow: next })}
              />
            </div>
          </div>
        </div>
      </section>

      {/* 试一试 */}
      <section>
        <div className="mb-1.5 text-[12px] font-medium text-zinc-500">试一试</div>
        <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-4">
          <div className="flex items-center gap-1.5 text-[11.5px] text-zinc-500">
            <Sparkles size={13} className="text-teal-700" />
            粘贴一段智能体可能发送的文本：会像真实请求一样在本机脱敏，且不保存、不记住任何值。
          </div>
          <textarea
            value={previewText}
            onChange={(e) => setPreviewText(e.target.value)}
            rows={4}
            placeholder="粘贴一段文字，看看按当前配置会变成什么…"
            spellCheck={false}
            className="mt-2 w-full px-3 py-2 rounded-lg border border-zinc-200 text-[13px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
          />
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => void runPreview()}
              disabled={previewing}
              className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] text-white bg-teal-700 hover:bg-teal-800 disabled:opacity-40"
            >
              {previewing ? <Loader2 size={14} className="animate-spin" /> : <Sparkles size={13} />}
              预览脱敏结果
            </button>
            <button
              type="button"
              onClick={() => {
                setPreviewText(SAMPLE_TEXT)
                setPreview(null)
              }}
              className="px-3 py-1.5 rounded-lg text-[13px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50"
            >
              填入示例
            </button>
            <button
              type="button"
              onClick={() => {
                setPreviewText('')
                setPreview(null)
              }}
              className="px-3 py-1.5 rounded-lg text-[13px] text-zinc-600 hover:bg-zinc-100"
            >
              清空
            </button>
          </div>
          {preview ? (
            <div className="mt-3 space-y-2">
              <div>
                <div className="text-[11.5px] text-zinc-500">
                  厂商将收到（命中 <span className="font-medium text-zinc-700">{preview.n}</span> 处）
                </div>
                <pre className="mt-1 overflow-x-auto rounded-xl border border-zinc-200 bg-zinc-50 p-3 text-[12px] text-zinc-800 whitespace-pre-wrap break-all">
                  {preview.masked || '（空）'}
                </pre>
              </div>
              {preview.hits.length > 0 ? (
                <div className="overflow-hidden rounded-xl border border-zinc-100">
                  <table className="w-full text-[11.5px]">
                    <thead className="bg-zinc-50 text-zinc-500">
                      <tr>
                        <th className="text-left font-medium px-2 py-1.5">类型</th>
                        <th className="text-left font-medium px-2 py-1.5">发现者</th>
                        <th className="text-left font-medium px-2 py-1.5">动作</th>
                        <th className="text-left font-medium px-2 py-1.5">次数</th>
                        <th className="text-left font-medium px-2 py-1.5">占位符</th>
                        <th className="text-left font-medium px-2 py-1.5">提示</th>
                      </tr>
                    </thead>
                    <tbody>{preview.hits.map(renderHit)}</tbody>
                  </table>
                </div>
              ) : (
                <div className="text-[11.5px] text-zinc-400">
                  没有命中任何值。请确认「脱敏密钥 / 脱敏个人信息」已开启，或检查自定义词 / 规则。
                </div>
              )}
            </div>
          ) : null}
        </div>
      </section>

      <section className="rounded-2xl border border-zinc-200 bg-white shadow-sm px-4 py-3 text-[11.5px] leading-relaxed text-zinc-500">
        <div className="text-[12px] font-medium text-zinc-700">来源与许可</div>
        <div className="mt-1">
          本功能的设置结构、规则引擎与占位符还原机制参考
          <a
            href="https://github.com/yetone/magpie"
            target="_blank"
            rel="noreferrer"
            className="mx-1 text-teal-700 underline hover:text-teal-900"
          >
            magpie（yetone/magpie）
          </a>
          ，规则核心来自其 MIT 许可的 <code className="font-mono">internal/redact</code>（已复制到{' '}
          <code className="font-mono">core/redact</code> 并保留 LICENSE 与 provenance）。详见{' '}
          <code className="font-mono">core/redaction/README.md</code> 与{' '}
          <code className="font-mono">core/redact/README.md</code>。
        </div>
      </section>

      <div className="flex flex-wrap items-center gap-2 text-[11.5px] leading-relaxed text-zinc-400">
        <span>
          每次脱敏命中都会出现在「脱敏记录」页，并写入调用日志的 <code className="font-mono">redaction</code> 事件（只记录类型与次数，不记录原值）。
        </span>
        <button
          type="button"
          onClick={() => setTab('records')}
          className="rounded-lg border border-zinc-200 bg-white px-2 py-1 text-[11.5px] text-zinc-600 hover:bg-zinc-50"
        >
          查看脱敏记录 →
        </button>
      </div>
    </div>
  )
}

type ActionKindGroup = RedactionActionKind['group']
