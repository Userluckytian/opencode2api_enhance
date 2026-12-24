import { useCallback, useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import { Loader2, RefreshCw, Search, Trash2 } from 'lucide-react'
import { api, type RedactionRecordPage } from '../lib/api'

const KIND_LABEL: Record<string, string> = {
  API_KEY: 'API 密钥',
  PRIVATE_KEY: '私钥',
  TOKEN: '令牌',
  PASSWORD: '密码',
  SECRET: '其他机密',
  SEED_PHRASE: '助记词',
  WALLET_KEY: '钱包私钥',
  BIP32_KEY: 'BIP32 扩展密钥',
  WIF_KEY: 'WIF 私钥',
  SOLANA_KEY: 'Solana 私钥',
  SOLANA_KEYPAIR: 'Solana 密钥对',
  SUI_KEY: 'Sui 私钥',
  NEAR_KEY: 'NEAR 私钥',
  APTOS_KEY: 'Aptos 私钥',
  STELLAR_KEY: 'Stellar 密钥',
  ZCASH_KEY: 'Zcash 私钥',
  AGE_KEY: 'age 密钥',
  NOSTR_KEY: 'Nostr 密钥',
  EMAIL: '邮箱',
  PHONE: '手机号',
  ID_CARD: '身份证号',
  BANK_CARD: '银行卡号',
  SSN: 'SSN',
  PASSPORT: '护照',
  IBAN: 'IBAN',
  BIRTHDAY: '生日',
  MAC: 'MAC 地址',
  SERIAL: '序列号',
  USCC: '统一社会信用代码',
  USERNAME: '用户名',
  HOSTNAME: '主机名',
  IP: 'IP 地址',
  BUCKET: 'Bucket',
  TERM: '脱敏词',
  IMAGE: '图片',
}

const KIND_OPTIONS = [
  'API_KEY', 'PRIVATE_KEY', 'TOKEN', 'PASSWORD', 'SECRET',
  'SEED_PHRASE', 'WALLET_KEY', 'BIP32_KEY', 'WIF_KEY', 'SOLANA_KEY', 'SOLANA_KEYPAIR',
  'SUI_KEY', 'NEAR_KEY', 'APTOS_KEY', 'STELLAR_KEY', 'ZCASH_KEY', 'AGE_KEY', 'NOSTR_KEY',
  'EMAIL', 'PHONE', 'ID_CARD', 'BANK_CARD', 'SSN', 'PASSPORT', 'IBAN',
  'BIRTHDAY', 'MAC', 'SERIAL', 'USCC', 'USERNAME', 'HOSTNAME', 'IP', 'BUCKET', 'TERM',
]

function kindLabel(kind: string) {
  return KIND_LABEL[kind] || kind
}

function actionLabel(action?: string) {
  if (action === 'warn') return '仅提醒'
  if (action === 'block') return '拦截'
  return '脱敏'
}

function byLabel(by?: string) {
  switch (by) {
    case 'rule':
      return '内置规则'
    case 'yours':
      return '自定义规则'
    case 'word':
      return '脱敏词'
    case 'model':
      return '本地模型'
    case 'known':
      return '已记住'
    case 'plugin':
      return '插件'
    default:
      return by || '—'
  }
}

function serviceLabel(s?: string) {
  if (s === 'provider') return '供应商服务'
  if (s === 'free-tier') return '40080 · 免费层'
  return s || '未知来源'
}

function serviceTone(s?: string) {
  if (s === 'provider') return 'bg-sky-50 text-sky-700 border-sky-100'
  if (s === 'free-tier') return 'bg-violet-50 text-violet-700 border-violet-100'
  return 'bg-zinc-50 text-zinc-600 border-zinc-200'
}

function actionTone(action?: string) {
  if (action === 'block') return 'border-red-100 bg-red-50 text-red-700'
  if (action === 'warn') return 'border-amber-100 bg-amber-50 text-amber-700'
  return 'border-zinc-200 bg-zinc-50 text-zinc-700'
}

function fmtTime(iso: string) {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}

export default function RedactionRecords({
  toast,
}: {
  toast: (msg: string, ok?: boolean) => void
}) {
  const [days, setDays] = useState(7)
  const [service, setService] = useState('')
  const [kind, setKind] = useState('')
  const [blockedOnly, setBlockedOnly] = useState(false)
  const [qInput, setQInput] = useState('')
  const [q, setQ] = useState('')
  const [page, setPage] = useState<RedactionRecordPage | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const seq = useRef(0)

  const load = useCallback(
    async (silent?: boolean) => {
      const id = ++seq.current
      if (!silent) setLoading(true)
      try {
        const r = await api.redactionRecords({
          days,
          service: service || undefined,
          kind: kind || undefined,
          q: q || undefined,
          blocked: blockedOnly || undefined,
          limit: 200,
        })
        if (id !== seq.current) return
        setPage(r)
        setError('')
      } catch (e) {
        if (id === seq.current) setError((e as Error).message)
      } finally {
        if (id === seq.current) setLoading(false)
      }
    },
    [days, service, kind, q, blockedOnly],
  )

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    const t = window.setInterval(() => {
      if (!document.hidden) void load(true)
    }, 10000)
    return () => window.clearInterval(t)
  }, [load])

  const applySearch = () => {
    setQ(qInput.trim())
  }

  const clearAll = async () => {
    if (!window.confirm('清空所有脱敏记录？此操作不可恢复（不会影响配置和日志）。')) return
    try {
      await api.redactionRecordsClear()
      toast('已清空脱敏记录')
      await load()
    } catch (e) {
      toast('清空失败：' + (e as Error).message, false)
    }
  }

  // 后端零记录时 summary.by_kind 会序列化成 null（Go nil slice）；直接读
  // .length/.slice 会抛 TypeError 致整页白屏。这里归一化成数组兜底
  // （后端也已改为返回 []，双保险防跨版本）。
  const rawSummary = page?.summary
  const summary = rawSummary
    ? { ...rawSummary, by_kind: rawSummary.by_kind ?? [] }
    : null
  const items = page?.items ?? []
  const total = page?.total ?? 0

  return (
    <div className="space-y-4">
      <div className="rounded-xl border border-amber-200 bg-amber-50/70 px-3 py-2 text-[11.5px] leading-relaxed text-amber-800">
        记录由统一的 <code className="font-mono">core/redaction</code> 模块写入，供应商服务（按实际配置端口）与 40080 免费层共用同一份列表；
        规则引擎参考 <a href="https://github.com/yetone/magpie" target="_blank" rel="noreferrer" className="underline">magpie（yetone/magpie，MIT）</a>。
        只保存请求元数据、命中类型、占位符与首字符提示，<b>不保存原值</b>；最多保留 30 天 / 100MB。
      </div>

      {/* 摘要：原 -mb-2 在 v4 space-y 下整体覆盖了默认 16px 间距并把统计卡
          上提 8px，实测压住本行文字尾 6px（遮挡）。改正数小间距紧贴卡片，
          不再用负 margin。 */}
      <div className="text-[11px] text-zinc-400 mb-1">以下统计为当前筛选范围内的汇总（分页前）</div>
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
        {[
          { label: '脱敏请求', value: summary?.requests ?? 0, tone: 'text-zinc-900' },
          { label: '已脱敏处数（不含提醒/拦截）', value: summary?.masked ?? 0, tone: 'text-teal-700' },
          { label: '仅提醒', value: summary?.warned ?? 0, tone: 'text-amber-700' },
          { label: '已拦截请求', value: summary?.blocked ?? 0, tone: 'text-red-700' },
        ].map((c) => (
          <div key={c.label} className="rounded-2xl border border-zinc-200 bg-white px-4 py-3 shadow-sm">
            <div className="text-[11.5px] text-zinc-500">{c.label}</div>
            <div className={clsx('mt-0.5 text-[20px] font-semibold tabular-nums', c.tone)}>{c.value}</div>
          </div>
        ))}
      </div>

      {summary && summary.by_kind.length > 0 ? (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-[11.5px] text-zinc-500">按类型：</span>
          {summary.by_kind.slice(0, 12).map((k) => (
            <button
              key={k.kind}
              type="button"
              onClick={() => setKind(kind === k.kind ? '' : k.kind)}
              className={clsx(
                'rounded-md border px-2 py-0.5 text-[11px] transition-colors',
                kind === k.kind
                  ? 'border-teal-200 bg-teal-50 text-teal-700'
                  : 'border-zinc-200 bg-white text-zinc-600 hover:bg-zinc-50',
              )}
            >
              {kindLabel(k.kind)} <span className="text-zinc-400">×{k.count}</span>
            </button>
          ))}
        </div>
      ) : null}

      {/* 筛选 */}
      <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-3">
        <div className="flex flex-wrap items-center gap-2">
          <select
            value={days}
            onChange={(e) => setDays(Number(e.target.value))}
            className="px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12.5px] bg-white focus:outline-none focus:ring-2 focus:ring-teal-500/30"
          >
            <option value={1}>最近 1 天</option>
            <option value={7}>最近 7 天</option>
            <option value={30}>最近 30 天</option>
          </select>
          <select
            value={service}
            onChange={(e) => setService(e.target.value)}
            className="px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12.5px] bg-white focus:outline-none focus:ring-2 focus:ring-teal-500/30"
          >
            <option value="">全部来源</option>
            <option value="provider">供应商服务（自定义源 / 插件）</option>
            <option value="free-tier">40080 · 免费层</option>
          </select>
          <select
            value={kind}
            onChange={(e) => setKind(e.target.value)}
            className="px-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12.5px] bg-white focus:outline-none focus:ring-2 focus:ring-teal-500/30"
          >
            <option value="">全部类型</option>
            {KIND_OPTIONS.map((k) => (
              <option key={k} value={k}>
                {kindLabel(k)}
              </option>
            ))}
          </select>
          <label className="inline-flex items-center gap-1.5 px-2 py-1.5 text-[12px] text-zinc-600 select-none cursor-pointer">
            <input
              type="checkbox"
              checked={blockedOnly}
              onChange={(e) => setBlockedOnly(e.target.checked)}
              className="rounded border-zinc-300"
            />
            仅看拦截
          </label>
          <div className="flex items-center gap-1.5 flex-1 min-w-[200px]">
            <div className="relative flex-1">
              <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-zinc-400" />
              <input
                type="text"
                value={qInput}
                onChange={(e) => setQInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') applySearch()
                }}
                placeholder="搜索类型 / 模型 / 端点 / 占位符"
                className="w-full pl-7 pr-2.5 py-1.5 rounded-lg border border-zinc-200 text-[12.5px] focus:outline-none focus:ring-2 focus:ring-teal-500/30"
              />
            </div>
            <button
              type="button"
              onClick={applySearch}
              className="px-2.5 py-1.5 rounded-lg text-[12px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50"
            >
              搜索
            </button>
          </div>
          <button
            type="button"
            onClick={() => void load()}
            disabled={loading}
            title="刷新"
            className="flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-[12px] text-zinc-600 hover:bg-zinc-100 disabled:opacity-40"
          >
            <RefreshCw size={13} className={clsx(loading && 'animate-spin')} />
            刷新
          </button>
          <button
            type="button"
            onClick={() => void clearAll()}
            className="flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-[12px] text-zinc-500 hover:text-red-600 hover:bg-red-50"
          >
            <Trash2 size={13} />
            清空
          </button>
        </div>
      </div>

      {error ? (
        <div className="rounded-xl border border-red-200 bg-red-50 px-3 py-2 text-[12px] text-red-700">
          加载失败：{error}
        </div>
      ) : null}

      {/* 列表 */}
      <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm overflow-hidden">
        <div className="flex items-center justify-between px-4 py-2.5 border-b border-zinc-100">
          <div className="text-[12px] font-medium text-zinc-600">
            脱敏记录 <span className="ml-1 font-normal text-zinc-400">共 {total} 条</span>
          </div>
          <div className="text-[11px] text-zinc-400">每 10 秒自动刷新</div>
        </div>

        {loading && !page ? (
          <div className="flex items-center gap-2 px-4 py-10 text-[12.5px] text-zinc-500">
            <Loader2 size={15} className="animate-spin" />
            加载脱敏记录…
          </div>
        ) : items.length === 0 ? (
          <div className="px-4 py-10 text-center">
            <div className="text-[13px] text-zinc-500">还没有脱敏记录</div>
            <div className="mt-1 text-[11.5px] text-zinc-400">
              打开隐私脱敏并命中密钥 / 个人信息 / 脱敏词 / 自定义规则后，这里会出现请求记录。
            </div>
          </div>
        ) : (
          <div className="divide-y divide-zinc-100">
            {items.map((r) => (
              <div key={r.id} className="px-4 py-3">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[12px] font-medium text-zinc-800 tabular-nums">{fmtTime(r.time)}</span>
                  <span className={clsx('rounded border px-1.5 py-0.5 text-[10.5px]', serviceTone(r.service))}>
                    {serviceLabel(r.service)}
                  </span>
                  {r.blocked ? (
                    <span className="rounded border border-red-200 bg-red-50 px-1.5 py-0.5 text-[10.5px] font-medium text-red-700">
                      已拦截
                    </span>
                  ) : null}
                  {r.endpoint ? (
                    <code className="text-[11px] text-zinc-500">{r.endpoint}</code>
                  ) : null}
                  {r.model ? (
                    <span className="rounded bg-zinc-100 px-1.5 py-0.5 text-[10.5px] font-mono text-zinc-600">
                      {r.model}
                    </span>
                  ) : null}
                  <span className="flex-1" />
                  <span className="text-[11.5px] text-zinc-500 tabular-nums">
                    命中 {r.n} 处
                    {r.masked > 0 ? ` · 已遮 ${r.masked}` : ''}
                    {r.warned ? ` · 提醒 ${r.warned}` : ''}
                  </span>
                </div>
                {r.hits && r.hits.length > 0 ? (
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {r.hits.map((h, i) => (
                      <span
                        key={`${r.id}-${h.kind}-${h.placeholder || ''}-${i}`}
                        className={clsx(
                          'inline-flex max-w-full flex-wrap items-center gap-1.5 rounded-lg border px-2 py-1 text-[11px]',
                          actionTone(h.action),
                        )}
                      >
                        <span className="font-medium">{kindLabel(h.kind)}</span>
                        <span className="rounded bg-white/70 px-1 py-0.5 text-[10px]">
                          {actionLabel(h.action)} ×{h.count || 1}
                        </span>
                        <span className="text-[10.5px] opacity-70">{byLabel(h.by)}</span>
                        {h.placeholder ? (
                          <code className="text-[10.5px] opacity-80 break-all">{h.placeholder}</code>
                        ) : null}
                        {h.head ? (
                          <span className="text-[10px] opacity-60">
                            {h.head}… · {h.len ?? 0} 字
                          </span>
                        ) : null}
                      </span>
                    ))}
                  </div>
                ) : null}
              </div>
            ))}
          </div>
        )}

        {total > items.length ? (
          <div className="border-t border-zinc-100 px-4 py-2 text-center text-[11px] text-zinc-400">
            仅显示最近 {items.length} 条（共 {total} 条），可缩小时间范围或按来源 / 类型筛选。
          </div>
        ) : null}
      </div>
    </div>
  )
}
