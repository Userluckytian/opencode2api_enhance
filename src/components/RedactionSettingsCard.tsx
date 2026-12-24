import { useEffect, useMemo, useState } from 'react'
import clsx from 'clsx'
import {
  ChevronDown,
  ChevronRight,
  Eye,
  Loader2,
  Lock,
  Plus,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Trash2,
} from 'lucide-react'
import {
  api,
  type RedactionAction,
  type RedactionCategory,
  type RedactionConfig,
  type RedactionHit,
  type RedactionPreview,
  type RedactionRule,
  type RedactionView,
} from '../lib/api'

type RuleDraft = { kind: string; mode: 'prefix' | 'regex'; value: string }

const SAMPLE_TEXT = `OPENAI_API_KEY=sk-ant-api03-Aa1Bb2Cc3Dd4Ee5Ff6Gg7Hh8Ii9Jj0Kk1Ll2Mm3Nn4Oo5Pp6Qq7Rr8Ss9Tt
DB_PASSWORD=Tr0ub4dor&3
contact: zhangsan@corp-mail.cn
手机号：13800138000`

const ACTION_OPTIONS: { value: RedactionAction; label: string }[] = [
  { value: '', label: '脱敏（替换为占位符）' },
  { value: 'warn', label: '仅提醒（原样发送）' },
  { value: 'block', label: '拦截请求（不发送）' },
]

function Switch({
  checked,
  onChange,
  disabled,
}: {
  checked: boolean
  onChange: (next: boolean) => void
  disabled?: boolean
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={clsx(
        'relative w-9 h-5 rounded-full transition-colors shrink-0',
        checked ? 'bg-teal-600' : 'bg-zinc-300',
        disabled && 'opacity-50',
      )}
    >
      <span
        className={clsx(
          'absolute top-0.5 w-4 h-4 rounded-full bg-white shadow transition-all',
          checked ? 'left-[18px]' : 'left-0.5',
        )}
      />
    </button>
  )
}

function splitLines(s: string): string[] {
  return s
    .split(/[\n,，;；]+/)
    .map((x) => x.trim())
    .filter(Boolean)
}

function rulesToDrafts(rules: RedactionRule[] | undefined): RuleDraft[] {
  return (rules ?? []).map((r) => ({
    kind: r.kind,
    mode: r.regex ? 'regex' : 'prefix',
    value: r.regex ?? r.prefix ?? '',
  }))
}

export default function RedactionSettingsCard({
  toast,
}: {
  toast: (msg: string, ok?: boolean) => void
}) {
  const [cfg, setCfg] = useState<RedactionConfig | null>(null)
  const [categories, setCategories] = useState<RedactionCategory[]>([])
  const [scope, setScope] = useState('')
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [saving, setSaving] = useState(false)
  const [dirty, setDirty] = useState(false)

  const [wordsDraft, setWordsDraft] = useState('')
  const [allowDraft, setAllowDraft] = useState('')
  const [rules, setRules] = useState<RuleDraft[]>([])
  const [advancedOpen, setAdvancedOpen] = useState(false)

  const [previewText, setPreviewText] = useState('')
  const [previewing, setPreviewing] = useState(false)
  const [preview, setPreview] = useState<RedactionPreview | null>(null)

  const applyView = (v: RedactionView) => {
    setCfg(v.config)
    setCategories(v.categories ?? [])
    setScope(v.scope ?? '')
    setWordsDraft((v.config.words ?? []).join('\n'))
    setAllowDraft((v.config.allow ?? []).join('\n'))
    setRules(rulesToDrafts(v.config.rules))
    setLoadError('')
  }

  const load = async () => {
    setLoading(true)
    try {
      const v = await api.redactionGet()
      applyView(v)
      setDirty(false)
      setPreview(null)
    } catch (e) {
      setLoadError((e as Error).message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void load()
  }, [])

  const patch = (p: Partial<RedactionConfig>) => {
    setCfg((prev) => (prev ? { ...prev, ...p } : prev))
    setDirty(true)
  }

  const patchCategory = (id: string, on: boolean) => {
    setCategories((prev) => prev.map((c) => (c.id === id ? { ...c, on } : c)))
    setDirty(true)
  }

  const patchRule = (idx: number, p: Partial<RuleDraft>) => {
    setRules((prev) => prev.map((r, i) => (i === idx ? { ...r, ...p } : r)))
    setDirty(true)
  }

  const addRule = () => {
    setRules((prev) => [...prev, { kind: 'CUSTOM', mode: 'prefix', value: '' }])
    setDirty(true)
  }

  const removeRule = (idx: number) => {
    setRules((prev) => prev.filter((_, i) => i !== idx))
    setDirty(true)
  }

  const buildConfig = (): RedactionConfig => {
    const kinds: Record<string, boolean> = {}
    for (const c of categories) kinds[c.id] = c.on
    const outRules: RedactionRule[] = rules
      .filter((r) => r.kind.trim() && r.value.trim())
      .map((r) => {
        const kind = r.kind.trim().toUpperCase().replace(/[^A-Z0-9_]/g, '_') || 'CUSTOM'
        return r.mode === 'regex' ? { kind, regex: r.value.trim() } : { kind, prefix: r.value.trim() }
      })
    return {
      enabled: cfg?.enabled ?? false,
      secrets: cfg?.secrets ?? true,
      personal: cfg?.personal ?? true,
      kinds,
      words: splitLines(wordsDraft),
      words_any_case: cfg?.words_any_case ?? false,
      words_whole: cfg?.words_whole ?? false,
      rules: outRules,
      actions: cfg?.actions,
      action_secrets: cfg?.action_secrets ?? '',
      action_personal: cfg?.action_personal ?? '',
      action_words: cfg?.action_words ?? '',
      allow: splitLines(allowDraft),
      shape: cfg?.shape ?? false,
    }
  }

  const save = async () => {
    setSaving(true)
    try {
      const v = await api.redactionSave(buildConfig())
      applyView(v)
      setDirty(false)
      toast('隐私脱敏设置已保存（约 3 秒内热生效）')
    } catch (e) {
      toast('保存失败：' + (e as Error).message, false)
    } finally {
      setSaving(false)
    }
  }

  const runPreview = async () => {
    if (!previewText.trim()) {
      toast('先输入一段要预览的文字', false)
      return
    }
    setPreviewing(true)
    try {
      const r = await api.redactionPreview(previewText, buildConfig())
      setPreview(r)
    } catch (e) {
      toast('预览失败：' + (e as Error).message, false)
    } finally {
      setPreviewing(false)
    }
  }

  const actionLabel = useMemo(() => {
    const m: Record<string, string> = {
      '': '脱敏',
      mask: '脱敏',
      warn: '仅提醒',
      block: '拦截',
    }
    return (a?: string) => m[a ?? ''] ?? a ?? '脱敏'
  }, [])

  if (loading) {
    return (
      <section className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-5">
        <div className="flex items-center gap-2 text-[13px] text-zinc-500">
          <Loader2 size={15} className="animate-spin" />
          加载隐私脱敏设置…
        </div>
      </section>
    )
  }

  if (!cfg) {
    return (
      <section className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-5">
        <h2 className="text-lg font-semibold text-zinc-900">隐私脱敏</h2>
        <div className="mt-2 text-[12.5px] text-red-600">加载失败：{loadError || '未知错误'}</div>
        <button
          onClick={() => void load()}
          className="mt-3 px-3 py-1.5 rounded-lg text-[13px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50"
        >
          重试
        </button>
      </section>
    )
  }

  const hitRow = (h: RedactionHit) => (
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
          {actionLabel(h.action)}
        </span>
      </td>
      <td className="px-2 py-1.5 text-[11.5px] text-zinc-500">×{h.count}</td>
      <td className="px-2 py-1.5 font-mono text-[11px] text-zinc-600 break-all">
        {h.placeholder || '—'}
      </td>
      <td className="px-2 py-1.5 text-[11.5px] text-zinc-500">
        {h.head ? `${h.head}…` : '—'} / {h.len} 字
      </td>
    </tr>
  )

  return (
    <section className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-5">
      <div className="flex items-start gap-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <ShieldCheck size={18} className="text-teal-700" />
            <h2 className="text-lg font-semibold text-zinc-900">隐私脱敏</h2>
            <span
              className={clsx(
                'rounded px-1.5 py-0.5 text-[10.5px]',
                cfg.enabled ? 'bg-teal-50 text-teal-700' : 'bg-zinc-100 text-zinc-500',
              )}
            >
              {cfg.enabled ? '已开启' : '已关闭'}
            </span>
          </div>
          <p className="mt-1 text-[12px] text-zinc-500">
            在请求发给自定义模型源 / 插件供应商前，把密钥、个人信息和自定义敏感词替换为占位符，响应返回时自动还原。
            默认关闭；原值仅保存在内存中，不落盘。
          </p>
        </div>
        <span className="flex-1" />
        <div className="flex items-center gap-2 pt-0.5">
          <span className="text-[11.5px] text-zinc-500">{cfg.enabled ? '开' : '关'}</span>
          <Switch checked={cfg.enabled} onChange={(v) => patch({ enabled: v })} />
        </div>
      </div>

      <div className="mt-3 rounded-xl border border-amber-200 bg-amber-50/70 px-3 py-2 text-[11.5px] leading-relaxed text-amber-800">
        {scope || '仅作用于供应商服务（30080）；免费层引擎（40080）不在本进程内，暂不覆盖。'}
        当前为首期<b>规则引擎</b>，本地 AI 模型与图片 OCR 暂未包含。
      </div>

      {/* 检测范围 */}
      <div className="mt-4 border-t border-zinc-100 pt-4">
        <div className="text-[13px] font-medium text-zinc-800">检测范围</div>
        <div className="mt-2 grid gap-2 sm:grid-cols-2">
          <div className="flex items-start gap-3 rounded-xl border border-zinc-200 px-3 py-2.5">
            <Lock size={15} className="mt-0.5 text-teal-700 shrink-0" />
            <div className="min-w-0 flex-1">
              <div className="text-[12.5px] font-medium text-zinc-800">机密信息</div>
              <div className="mt-0.5 text-[11.5px] text-zinc-500">
                API Key、私钥、Token、密码、连接串、Authorization / Cookie 等
              </div>
            </div>
            <Switch checked={cfg.secrets} onChange={(v) => patch({ secrets: v })} />
          </div>
          <div className="flex items-start gap-3 rounded-xl border border-zinc-200 px-3 py-2.5">
            <Eye size={15} className="mt-0.5 text-teal-700 shrink-0" />
            <div className="min-w-0 flex-1">
              <div className="text-[12.5px] font-medium text-zinc-800">个人信息</div>
              <div className="mt-0.5 text-[11.5px] text-zinc-500">
                邮箱、手机号、身份证、银行卡（Luhn 校验）及下方细分类型
              </div>
            </div>
            <Switch checked={cfg.personal} onChange={(v) => patch({ personal: v })} />
          </div>
        </div>

        <div className="mt-3 rounded-xl border border-dashed border-zinc-200 px-3 py-2 text-[11.5px] leading-relaxed text-zinc-400">
          后续阶段（本版本暂未启用）：本地 AI 模型（AstrLink Guard ~38MB / Privacy Filter ~1.6GB）、图片 OCR 脱敏、每模型阈值。
        </div>

        {cfg.personal ? (
          <div className="mt-3">
            <div className="text-[12px] text-zinc-500">
              个人信息细分类型
              <span className="ml-1 text-[11px] text-zinc-400">（关闭的类别不脱敏）</span>
            </div>
            <div className="mt-2 grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
              {categories.map((c) => (
                <div
                  key={c.id}
                  className="flex items-start gap-2 rounded-xl border border-zinc-100 bg-zinc-50/40 px-3 py-2"
                >
                  <div className="min-w-0 flex-1">
                    <div className="text-[12px] font-medium text-zinc-800">{c.name}</div>
                    <div className="mt-0.5 text-[11px] leading-snug text-zinc-500">{c.summary}</div>
                  </div>
                  <Switch checked={c.on} onChange={(v) => patchCategory(c.id, v)} />
                </div>
              ))}
            </div>
          </div>
        ) : (
          <div className="mt-2 text-[11.5px] text-zinc-400">开启「个人信息」后可配置细分类型。</div>
        )}
      </div>

      {/* 自定义词 */}
      <div className="mt-4 border-t border-zinc-100 pt-4">
        <div className="text-[13px] font-medium text-zinc-800">自定义词</div>
        <p className="mt-0.5 text-[11.5px] text-zinc-500">
          项目代号、客户名、主机名等固定字符串；每行一个，也可用逗号分隔。
        </p>
        <textarea
          value={wordsDraft}
          onChange={(e) => {
            setWordsDraft(e.target.value)
            setDirty(true)
          }}
          rows={3}
          placeholder={'nightjar\nProject-X\n内部主机名'}
          spellCheck={false}
          className="mt-2 w-full px-3 py-2 rounded-lg border border-zinc-200 text-[13px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
        />
        <div className="mt-2 flex flex-wrap gap-4 text-[12px] text-zinc-600">
          <label className="flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={cfg.words_any_case ?? false}
              onChange={(e) => patch({ words_any_case: e.target.checked })}
              className="w-3.5 h-3.5"
            />
            忽略大小写
          </label>
          <label className="flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={cfg.words_whole ?? false}
              onChange={(e) => patch({ words_whole: e.target.checked })}
              className="w-3.5 h-3.5"
            />
            整词匹配
            <span className="text-[11px] text-zinc-400">（不匹配更长单词中的一部分）</span>
          </label>
        </div>
      </div>

      {/* 自定义规则 */}
      <div className="mt-4 border-t border-zinc-100 pt-4">
        <div className="flex items-center gap-2">
          <div className="text-[13px] font-medium text-zinc-800">自定义规则</div>
          <span className="text-[11px] text-zinc-400">最多 32 条；随「机密信息」开关生效</span>
          <span className="flex-1" />
          <button
            type="button"
            onClick={addRule}
            disabled={rules.length >= 32}
            className="flex items-center gap-1 px-2.5 py-1 rounded-lg text-[12px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50 disabled:opacity-40"
          >
            <Plus size={13} />
            添加规则
          </button>
        </div>
        {rules.length === 0 ? (
          <div className="mt-2 text-[11.5px] text-zinc-400">
            还没有自定义规则。可添加「前缀」或「正则」来识别 magpie 内置规则不认识的密钥格式。
          </div>
        ) : (
          <div className="mt-2 space-y-2">
            {rules.map((r, idx) => (
              <div key={idx} className="flex flex-wrap items-center gap-2 rounded-xl border border-zinc-100 bg-zinc-50/40 p-2">
                <input
                  value={r.kind}
                  onChange={(e) => patchRule(idx, { kind: e.target.value })}
                  placeholder="类型名，如 CUSTOM"
                  spellCheck={false}
                  className="w-36 px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
                />
                <select
                  value={r.mode}
                  onChange={(e) => patchRule(idx, { mode: e.target.value as 'prefix' | 'regex' })}
                  className="px-2 py-1.5 rounded-lg border border-zinc-200 text-[12px] bg-white"
                >
                  <option value="prefix">前缀</option>
                  <option value="regex">正则（RE2）</option>
                </select>
                <input
                  value={r.value}
                  onChange={(e) => patchRule(idx, { value: e.target.value })}
                  placeholder={r.mode === 'regex' ? '例如 tok_[A-Za-z0-9]{24,}' : '例如 oc_sk_'}
                  spellCheck={false}
                  className="flex-1 min-w-[180px] px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
                />
                <button
                  type="button"
                  onClick={() => removeRule(idx)}
                  title="删除规则"
                  className="p-1.5 rounded-lg text-zinc-400 hover:text-red-600 hover:bg-red-50"
                >
                  <Trash2 size={14} />
                </button>
              </div>
            ))}
          </div>
        )}
        <div className="mt-1.5 text-[11px] text-zinc-400">
          前缀规则要求前缀后至少 8 位字母/数字/下划线；类型名会变成占位符的 KIND，例如 CUSTOM → {'{{CUSTOM_xxxxxxxx}}'}。
        </div>
      </div>

      {/* 命中动作 */}
      <div className="mt-4 border-t border-zinc-100 pt-4">
        <div className="text-[13px] font-medium text-zinc-800">命中后的动作</div>
        <div className="mt-2 grid gap-3 sm:grid-cols-3">
          <label className="text-[12px] text-zinc-600">
            机密信息
            <select
              value={cfg.action_secrets ?? ''}
              onChange={(e) => patch({ action_secrets: e.target.value as RedactionAction })}
              className="mt-1 w-full px-2.5 py-2 rounded-lg border border-zinc-200 text-[12.5px] bg-white"
            >
              {ACTION_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>{o.label}</option>
              ))}
            </select>
          </label>
          <label className="text-[12px] text-zinc-600">
            个人信息
            <select
              value={cfg.action_personal ?? ''}
              onChange={(e) => patch({ action_personal: e.target.value as RedactionAction })}
              className="mt-1 w-full px-2.5 py-2 rounded-lg border border-zinc-200 text-[12.5px] bg-white"
            >
              {ACTION_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>{o.label}</option>
              ))}
            </select>
          </label>
          <label className="text-[12px] text-zinc-600">
            自定义词
            <select
              value={cfg.action_words ?? ''}
              onChange={(e) => patch({ action_words: e.target.value as RedactionAction })}
              className="mt-1 w-full px-2.5 py-2 rounded-lg border border-zinc-200 text-[12.5px] bg-white"
            >
              {ACTION_OPTIONS.map((o) => (
                <option key={o.value} value={o.value}>{o.label}</option>
              ))}
            </select>
          </label>
        </div>
        <div className="mt-1.5 text-[11px] text-zinc-400">
          「仅提醒」会原样发送并记录命中；「拦截请求」会返回 400 且不发送到上游。
        </div>
      </div>

      {/* 高级 */}
      <div className="mt-4 border-t border-zinc-100 pt-4">
        <button
          type="button"
          onClick={() => setAdvancedOpen((v) => !v)}
          className="flex items-center gap-1.5 text-[13px] font-medium text-zinc-800"
        >
          {advancedOpen ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          高级
        </button>
        {advancedOpen ? (
          <div className="mt-3 space-y-3">
            <div className="flex items-start gap-3 rounded-xl border border-zinc-100 bg-zinc-50/40 px-3 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="text-[12.5px] font-medium text-zinc-800">形变假密钥</div>
                <div className="mt-0.5 text-[11.5px] text-zinc-500">
                  不生成 {'{{...}}'} 占位符，而是生成同前缀、同长度、同字符类别的假密钥（如 sk_xxx → 另一个 sk_xxx）。
                  适合上游会校验密钥格式的场景。
                </div>
              </div>
              <Switch checked={cfg.shape ?? false} onChange={(v) => patch({ shape: v })} />
            </div>
            <div>
              <div className="text-[12.5px] font-medium text-zinc-800">永不脱敏（白名单）</div>
              <p className="mt-0.5 text-[11.5px] text-zinc-500">
                完全匹配的值原样发送，不区分大小写；每行一个。
              </p>
              <textarea
                value={allowDraft}
                onChange={(e) => {
                  setAllowDraft(e.target.value)
                  setDirty(true)
                }}
                rows={3}
                placeholder={'sk-test-xxxx\n张三'}
                spellCheck={false}
                className="mt-2 w-full px-3 py-2 rounded-lg border border-zinc-200 text-[13px] font-mono focus:outline-none focus:ring-2 focus:ring-teal-500/30"
              />
            </div>
          </div>
        ) : null}
      </div>

      {/* 保存/撤销 */}
      <div className="mt-4 flex flex-wrap items-center gap-2 border-t border-zinc-100 pt-4">
        <button
          type="button"
          onClick={() => void save()}
          disabled={saving || !dirty}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] text-white bg-zinc-900 hover:bg-zinc-800 disabled:opacity-40"
        >
          {saving ? <Loader2 size={14} className="animate-spin" /> : null}
          保存设置
        </button>
        <button
          type="button"
          onClick={() => void load()}
          disabled={!dirty || saving}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] text-zinc-600 hover:bg-zinc-100 disabled:opacity-40"
        >
          <RotateCcw size={13} />
          撤销
        </button>
        <span className="text-[11.5px] text-zinc-400">
          {dirty ? '有未保存的修改' : '已与配置同步'}
          ；保存后供应商服务约 3 秒内热生效
        </span>
      </div>

      {/* 试一试 */}
      <div className="mt-4 border-t border-zinc-100 pt-4">
        <div className="flex items-center gap-2">
          <Sparkles size={15} className="text-teal-700" />
          <div className="text-[13px] font-medium text-zinc-800">试一试</div>
          <span className="text-[11px] text-zinc-400">仅预览，不保存、不记住任何值</span>
        </div>
        <textarea
          value={previewText}
          onChange={(e) => setPreviewText(e.target.value)}
          rows={4}
          placeholder={'粘贴一段文字，看看按当前草稿配置会变成什么…'}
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
                  <tbody>{preview.hits.map(hitRow)}</tbody>
                </table>
              </div>
            ) : (
              <div className="text-[11.5px] text-zinc-400">
                没有命中任何值。请确认「机密信息 / 个人信息」已开启，或检查自定义词 / 规则。
              </div>
            )}
          </div>
        ) : null}
      </div>
    </section>
  )
}