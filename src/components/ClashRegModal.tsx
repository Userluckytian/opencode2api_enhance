import { useCallback, useEffect, useState } from 'react'
import clsx from 'clsx'
import {
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  FlaskConical,
  Loader2,
  Plug,
  PowerOff,
  Rocket,
} from 'lucide-react'
import Modal from './Modal'
import {
  api,
  type ClashRegApplyResult,
  type ClashRegNode,
  type ClashRegPreview,
  type ClashRegStatus,
} from '../lib/api'

/**
 * Clash 外部控制接管 WARP 注册源：配置弹窗。
 *
 * 契约（冻结，勿自创字段）：
 *   POST /api/admin/clash-reg/preview {url,secret}
 *   POST /api/admin/clash-reg/apply   {url,secret,count?,exclude_cf?,udp_only?,restart?,subscription_content?}
 *   POST /api/admin/clash-reg/stop    {}
 *   GET  /api/admin/clash-reg/status
 */

function fmtSync(ts?: string): string {
  if (!ts) return '—'
  const t = Date.parse(ts)
  if (!Number.isFinite(t)) return ts
  try {
    return new Date(t).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return ts
  }
}

export default function ClashRegModal({
  open,
  onClose,
  onApplied,
  toast,
}: {
  open: boolean
  onClose: () => void
  /** 应用成功后通知父页面刷新状态 */
  onApplied?: () => void
  toast: (msg: string, ok?: boolean) => void
}) {
  const [status, setStatus] = useState<ClashRegStatus | null>(null)
  const [statusLoading, setStatusLoading] = useState(false)

  const [url, setUrl] = useState('')
  const [secret, setSecret] = useState('')

  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [excludeCf, setExcludeCf] = useState(true)
  const [udpOnly, setUdpOnly] = useState(true)
  const [count, setCount] = useState('8')
  const [subContent, setSubContent] = useState('')

  const [previewing, setPreviewing] = useState(false)
  const [preview, setPreview] = useState<ClashRegPreview | null>(null)
  const [previewOk, setPreviewOk] = useState(false)
  const [previewErr, setPreviewErr] = useState('')
  // 勾选的节点指纹（预览默认按选源优先级勾好前 count 行，用户可改）。
  // 非空 = 白名单：应用与巡查只在其中选；全不勾 = 自动选源。
  const [checked, setChecked] = useState<Set<string>>(new Set())
  // 预览默认展示前 12 行（够覆盖 8 槽位 + 少量），点「展开」放开到 40 行，
  // 便于勾选更多劣化替补（Q2：展示 12 但想勾到 16+ 的诉求）。
  const [showAll, setShowAll] = useState(false)

  const [applying, setApplying] = useState(false)
  const [applyErr, setApplyErr] = useState('')
  const [stopping, setStopping] = useState(false)

  const loadStatus = useCallback(async () => {
    setStatusLoading(true)
    try {
      const s = await api.clashRegStatus()
      setStatus(s)
    } catch (e) {
      setStatus(null)
      setPreviewErr((e as Error).message)
    } finally {
      setStatusLoading(false)
    }
  }, [])

  // 打开时：拉一次当前接管状态，清掉上次的预览/错误（地址与密钥输入保留，方便反复调）。
  useEffect(() => {
    if (!open) return
    setPreview(null)
    setPreviewOk(false)
    setPreviewErr('')
    setApplyErr('')
    void loadStatus()
  }, [open, loadStatus])

  const closeIfIdle = () => {
    if (applying) return
    onClose()
  }

  const doPreview = async () => {
    if (previewing || applying) return
    setPreviewErr('')
    setApplyErr('')
    if (!url.trim() && !status?.url_set) {
      setPreviewErr('请填写 Clash 外部控制地址')
      return
    }
    setPreviewing(true)
    setShowAll(false)
    try {
      const r = await api.clashRegPreview(url.trim(), secret)
      setPreview(r)
      if (r.error) {
        setPreviewOk(false)
        setPreviewErr(r.error)
        setChecked(new Set())
      } else {
        setPreviewOk(true)
        // 默认勾选 = 选源优先级前 count 行的有效节点（与后端自动选源结果一致，
        // 用户看到的默认态就是「不改也能用」；取消勾选即可剔除页脚/不想要的节点）。
        const n = Math.max(1, Number.parseInt(count, 10) || 8)
        const auto = (r.nodes || [])
          .filter((x) => x.fingerprint && !x.cf && (x.udp || x.delay > 0))
          .slice(0, n)
          .map((x) => x.fingerprint as string)
        setChecked(new Set(auto))
      }
    } catch (e) {
      setPreview(null)
      setPreviewOk(false)
      setPreviewErr((e as Error).message)
    } finally {
      setPreviewing(false)
    }
  }

  const doApply = async () => {
    if (applying || previewing) return
    setApplyErr('')
    if (!url.trim() && !status?.url_set) {
      setApplyErr('请填写 Clash 外部控制地址')
      return
    }
    let n = Number.parseInt(count, 10)
    if (!Number.isFinite(n) || n < 1) n = 8
    setApplying(true)
    try {
      const r: ClashRegApplyResult = await api.clashRegApply({
        url: url.trim(),
        secret,
        count: n,
        exclude_cf: excludeCf,
        udp_only: udpOnly,
        restart: true,
        subscription_content: subContent.trim() || undefined,
        // 勾选非空 = 白名单（按表格顺序）；全不勾 = 交回后端自动选源。
        selected: checked.size > 0 ? Array.from(checked) : undefined,
      })
      const st = (r.status ?? '').toLowerCase()
      if (st === 'error' || st === 'failed' || st === 'fail') {
        const msg = r.note || '应用失败'
        setApplyErr(msg)
        toast(msg, false)
        return
      }
      // need_subscription：Clash /proxies 不返回节点 server，后端无法自动取订阅，
      // 接管尚未完成。绝不能报「已应用」（曾误报成功）。展开高级选项引导粘贴。
      if (st === 'need_subscription') {
        const msg = r.note || '未能自动获取订阅内容，请在下方「高级选项」粘贴订阅内容后再应用'
        setAdvancedOpen(true)
        setApplyErr(msg)
        toast(msg, false)
        return
      }
      toast(
        `Clash 接管已应用：导入 ${r.imported} 个节点${r.engine_restarted ? '，引擎已重启' : ''}`,
        true,
      )
      // 后端 note 里的「槽位 ≠ 唯一服务器」警示必须让用户看到（重复水源是
      // 水位不涨的隐形原因），单独一条红 toast，不淹没在成功提示里。
      if (r.note && r.note.includes('注意')) {
        toast(r.note.slice(r.note.indexOf('注意')), false)
      }
      setApplying(false)
      onApplied?.()
      onClose()
    } catch (e) {
      const msg = (e as Error).message || '应用失败'
      setApplyErr(msg)
      toast(msg, false)
    } finally {
      setApplying(false)
    }
  }

  const doStop = async () => {
    if (stopping || applying) return
    setStopping(true)
    setApplyErr('')
    try {
      await api.clashRegStop()
      toast('已停用 Clash 接管', true)
      await loadStatus()
      onApplied?.()
    } catch (e) {
      const msg = (e as Error).message || '停用失败'
      setApplyErr(msg)
      toast(msg, false)
    } finally {
      setStopping(false)
    }
  }

  const needSubNotice = !previewOk && !subContent.trim()
  const errText = previewErr || (preview?.error ?? '')

  return (
    <Modal
      open={open}
      onClose={closeIfIdle}
      title={
        <span className="inline-flex items-center gap-2">
          <Plug size={18} className="text-teal-700" />
          Clash 接管
        </span>
      }
      subtitle="通过 Clash 外部控制接口读取出口节点，接管 WARP 注册源"
      width="max-w-[760px]"
      footer={
        <>
          <button
            type="button"
            onClick={() => void doPreview()}
            disabled={previewing || applying}
            className="flex items-center gap-1.5 px-3 py-2 rounded-lg text-[13px] text-teal-700 bg-teal-50 hover:bg-teal-100 disabled:opacity-40 disabled:cursor-not-allowed"
          >
            {previewing ? <Loader2 size={14} className="animate-spin" /> : <FlaskConical size={14} />}
            {previewing ? '测试中…' : '测试并预览'}
          </button>
          <span className="flex-1" />
          {applying ? (
            <span className="text-[12px] text-amber-700">正在注册新出口，最长约90秒</span>
          ) : null}
          <button
            type="button"
            onClick={() => void doApply()}
            disabled={applying || previewing}
            className="flex items-center gap-1.5 px-4 py-2 rounded-lg text-[13px] font-medium text-white bg-teal-600 hover:bg-teal-700 disabled:opacity-50 disabled:cursor-not-allowed"
          >
            {applying ? <Loader2 size={14} className="animate-spin" /> : <Rocket size={14} />}
            {applying ? '应用并重启中…' : '一键应用并重启'}
          </button>
        </>
      }
    >
      {/* 当前接管状态：enabled 时顶部绿条 */}
      {status?.enabled ? (
        <div className="rounded-xl border border-green-200 bg-green-50 px-3.5 py-2.5">
          <div className="flex items-center gap-2 flex-wrap text-[13px] text-green-800">
            <span className="w-1.5 h-1.5 rounded-full bg-green-500" />
            <span className="font-medium">接管运行中</span>
            <span className="text-green-700">·</span>
            <span>上次同步 {fmtSync(status.last_sync)}</span>
            <span className="text-green-700">·</span>
            <span>节点 {status.node_count}</span>
            <span className="text-green-700">·</span>
            <span>槽位 {status.slots?.length ?? 0}</span>
            <span className="flex-1" />
            <button
              type="button"
              onClick={() => void doStop()}
              disabled={stopping || applying}
              className="flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[12px] text-red-600 bg-white border border-red-200 hover:bg-red-50 disabled:opacity-40"
            >
              {stopping ? <Loader2 size={12} className="animate-spin" /> : <PowerOff size={12} />}
              {stopping ? '停用中…' : '停用接管'}
            </button>
          </div>
          {status.slots && status.slots.length > 0 ? (
            <div className="mt-2 flex items-center gap-1.5 flex-wrap">
              {status.slots.map((s) => (
                <span
                  key={`${s.port}-${s.ip}`}
                  title={`${s.ip}:${s.port} · 延迟 ${s.delay}ms · 失败 ${s.fail}`}
                  className={clsx(
                    'inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] font-mono',
                    s.alive ? 'bg-white text-green-700 border border-green-200' : 'bg-white text-zinc-500 border border-zinc-200',
                  )}
                >
                  <span className={clsx('w-1 h-1 rounded-full', s.alive ? 'bg-green-500' : 'bg-zinc-400')} />
                  :{s.port}
                </span>
              ))}
            </div>
          ) : null}
        </div>
      ) : null}

      {status?.warning ? (
        <div className="rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-[12px] text-amber-800 flex items-start gap-1.5">
          <AlertTriangle size={13} className="mt-0.5 flex-none" />
          <span>{status.warning}</span>
        </div>
      ) : null}

      {status && !status.enabled && !statusLoading ? (
        <div className="text-[12px] text-zinc-400">当前未启用 Clash 接管。</div>
      ) : null}

      {!status?.enabled ? (
        <div className="rounded-lg bg-teal-50 border border-teal-100 px-3 py-2 text-[12px] text-teal-800">
          当前为直连模式（本机 IP 出口，已可用）。接管后升级为 WARP 轮换出口池，引擎自动切换、额度耗尽可补新。
        </div>
      ) : null}

      {/* 基本配置 */}
      <div className="space-y-3">
        <div>
          <label className="block text-[12px] font-medium text-zinc-600 mb-1">
            Clash 外部控制地址
          </label>
          <input
            type="text"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder="http://127.0.0.1:9097"
            className="w-full px-3 py-2 rounded-lg border border-zinc-200 text-[13px] text-zinc-800 placeholder:text-zinc-400 focus:outline-none focus:border-teal-500 focus:ring-1 focus:ring-teal-500"
          />
        </div>
        <div>
          <label className="block text-[12px] font-medium text-zinc-600 mb-1">密钥</label>
          <input
            type="password"
            value={secret}
            onChange={(e) => setSecret(e.target.value)}
            autoComplete="off"
            placeholder={status?.url_set ? '已保存（留空沿用）' : 'Clash 外部控制密钥'}
            className="w-full px-3 py-2 rounded-lg border border-zinc-200 text-[13px] text-zinc-800 placeholder:text-zinc-400 focus:outline-none focus:border-teal-500 focus:ring-1 focus:ring-teal-500"
          />
          <div className="mt-1 text-[11px] text-zinc-400">
            仅存本机配置文件，不会外发；地址仅允许本机/局域网。
          </div>
        </div>
      </div>

      {/* 高级选项（默认收起） */}
      <div className="rounded-xl border border-zinc-100 bg-zinc-50/60">
        <button
          type="button"
          onClick={() => setAdvancedOpen((v) => !v)}
          className="w-full flex items-center gap-1.5 px-3.5 py-2.5 text-[12.5px] font-medium text-zinc-600 hover:text-zinc-800"
        >
          {advancedOpen ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
          高级选项
        </button>
        {advancedOpen ? (
          <div className="px-3.5 pb-3.5 space-y-3 border-t border-zinc-100 pt-3">
            <div className="flex items-center gap-5 flex-wrap">
              <label className="inline-flex items-center gap-1.5 text-[12.5px] text-zinc-700 cursor-pointer">
                <input
                  type="checkbox"
                  checked={excludeCf}
                  onChange={(e) => setExcludeCf(e.target.checked)}
                  className="accent-teal-600"
                />
                排除 Cloudflare 节点
              </label>
              <label className="inline-flex items-center gap-1.5 text-[12.5px] text-zinc-700 cursor-pointer">
                <input
                  type="checkbox"
                  checked={udpOnly}
                  onChange={(e) => setUdpOnly(e.target.checked)}
                  className="accent-teal-600"
                />
                仅 UDP 可用
              </label>
              <label className="inline-flex items-center gap-1.5 text-[12.5px] text-zinc-700">
                槽位数
                <input
                  type="number"
                  min={1}
                  max={64}
                  value={count}
                  onChange={(e) => setCount(e.target.value)}
                  className="w-16 px-2 py-1 rounded-md border border-zinc-200 text-[12.5px] text-zinc-800 focus:outline-none focus:border-teal-500"
                />
              </label>
            </div>
            <div>
              <label className="block text-[12px] font-medium text-zinc-600 mb-1">
                订阅内容（可选：粘贴订阅 URL 内容 / base64 / YAML，自动抓取失败时使用）
              </label>
              <textarea
                value={subContent}
                onChange={(e) => setSubContent(e.target.value)}
                rows={4}
                placeholder="自动抓取失败时，把订阅返回的原始内容粘贴到这里"
                className="w-full px-3 py-2 rounded-lg border border-zinc-200 text-[12px] font-mono text-zinc-800 placeholder:text-zinc-400 focus:outline-none focus:border-teal-500 focus:ring-1 focus:ring-teal-500 resize-y"
              />
            </div>
          </div>
        ) : null}
      </div>

      {/* 预览结果 */}
      {errText ? (
        <div className="rounded-lg bg-red-50 border border-red-200 px-3 py-2 text-[12px] text-red-700 flex items-start gap-1.5">
          <AlertCircle size={13} className="mt-0.5 flex-none" />
          <span className="break-all">{errText}</span>
        </div>
      ) : null}

      {preview ? (
        <div className="space-y-2">
          <div className="flex items-center gap-2 text-[12px] text-zinc-500">
            <CheckCircle2 size={13} className="text-teal-600" />
            预览结果
          </div>
          <div className="flex items-center gap-2 flex-wrap text-[12px]">
            <span className="px-2 py-1 rounded-md bg-zinc-50 border border-zinc-100 text-zinc-700">
              总节点 <b className="tabular-nums text-zinc-900">{preview.summary?.total ?? 0}</b>
            </span>
            <span className="px-2 py-1 rounded-md bg-zinc-50 border border-zinc-100 text-zinc-700">
              去重水源 <b className="tabular-nums text-zinc-900">{preview.summary?.unique_ip ?? 0}</b>
            </span>
            <span className="px-2 py-1 rounded-md bg-teal-50 border border-teal-100 text-teal-700">
              有效候选 <b className="tabular-nums">{preview.summary?.valid ?? 0}</b>
            </span>
            <span className="px-2 py-1 rounded-md bg-amber-50 border border-amber-100 text-amber-700">
              CF 剔除 <b className="tabular-nums">{preview.summary?.cf ?? 0}</b>
            </span>
          </div>
          {preview.nodes && preview.nodes.length > 0 ? (() => {
            // 与后端 selectClashRegNodes/preview 同规则排序（旧后端未排序时这里兜底）：
            // 有效（非CF且可用）在前、其中延迟升序，前 12 行 = 最优先入槽的候选。
            const isV = (n: ClashRegNode) => !n.cf && (n.udp || n.delay > 0)
            const countN = Math.max(1, Number.parseInt(count, 10) || 8)
            const sorted = [...preview.nodes].sort((a, b) => {
              const va = isV(a)
              const vb = isV(b)
              if (va !== vb) return va ? -1 : 1
              const za = a.delay <= 0
              const zb = b.delay <= 0
              if (va && za !== zb) return za ? 1 : -1
              if (va && a.delay !== b.delay) return a.delay - b.delay
              return a.name < b.name ? -1 : a.name > b.name ? 1 : 0
            })
            // 表头「全选」只作用于当前可见行，避免收起态下勾了看不见的节点。
            const visible = showAll ? sorted : sorted.slice(0, 12)
            const visibleFP = visible.filter((x) => x.fingerprint)
            return (
            <div className="rounded-xl border border-zinc-100 overflow-hidden">
              <table className="w-full text-[12px]">
                <thead className="bg-zinc-50 text-zinc-500">
                  <tr>
                    <th className="w-8 px-2 py-1.5">
                      <input
                        type="checkbox"
                        className="accent-teal-600"
                        title="全选/全不选当前可见节点（全不选 = 自动选源；要勾更多先点下方展开）"
                        checked={visibleFP.length > 0 && visibleFP.every((x) => checked.has(x.fingerprint as string))}
                        onChange={(e) => {
                          setChecked((prev) => {
                            const next = new Set(prev)
                            if (e.target.checked) visibleFP.forEach((x) => next.add(x.fingerprint as string))
                            else visibleFP.forEach((x) => next.delete(x.fingerprint as string))
                            return next
                          })
                        }}
                      />
                    </th>
                    <th className="text-left font-medium px-2 py-1.5">名称</th>
                    <th className="text-left font-medium px-2 py-1.5">类型</th>
                    <th className="text-left font-medium px-2 py-1.5">UDP</th>
                    <th className="text-right font-medium px-2 py-1.5">延迟</th>
                    <th className="text-left font-medium px-2 py-1.5">CF</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((n, i) => (
                    <tr key={`${n.name}-${i}`} className="border-t border-zinc-100">
                      <td className="px-2 py-1.5 text-center">
                        <input
                          type="checkbox"
                          className="accent-teal-600"
                          disabled={!n.fingerprint}
                          title={n.fingerprint ? '勾选纳入接管白名单（取消即排除，巡查也不会再选用）' : '未取到 server，无法勾选'}
                          checked={!!n.fingerprint && checked.has(n.fingerprint)}
                          onChange={(e) => {
                            setChecked((prev) => {
                              const next = new Set(prev)
                              const fp = n.fingerprint
                              if (!fp) return next
                              if (e.target.checked) next.add(fp)
                              else next.delete(fp)
                              return next
                            })
                          }}
                        />
                      </td>
                      <td className="px-2 py-1.5 text-zinc-800 truncate max-w-[260px]" title={`${n.name} · ${n.server}:${n.port}`}>
                        <span className={clsx('inline-block w-1.5 h-1.5 rounded-full mr-1.5', n.alive ? 'bg-green-500' : 'bg-zinc-300')} />
                        {n.name || '—'}
                      </td>
                      <td className="px-2 py-1.5 text-zinc-600">{n.type || '—'}</td>
                      <td className="px-2 py-1.5">
                        <span className={clsx('px-1 rounded text-[11px]', n.udp ? 'bg-green-50 text-green-700' : 'bg-zinc-100 text-zinc-400')}>
                          {n.udp ? 'UDP' : '否'}
                        </span>
                      </td>
                      <td className="px-2 py-1.5 text-right tabular-nums text-zinc-600">
                        {n.delay > 0 ? `${n.delay}ms` : '—'}
                      </td>
                      <td className="px-2 py-1.5">
                        {n.cf ? (
                          <span className="px-1 rounded text-[11px] bg-amber-50 text-amber-700">CF</span>
                        ) : (
                          <span className="text-zinc-300">—</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <div className="px-3 py-1.5 text-[11px] text-zinc-400 bg-zinc-50 border-t border-zinc-100 flex items-center gap-2 flex-wrap">
                <span>
                  已勾 {checked.size} 个：前 {countN} 个进注册槽位，其余作为劣化替补（巡查只在这批里换源）。共 {preview.nodes.length} 个节点；全不勾 = 交回自动选源
                </span>
                {preview.nodes.length > 12 ? (
                  <button
                    onClick={() => setShowAll((v) => !v)}
                    className="ml-auto text-teal-700 hover:underline flex-none"
                  >
                    {showAll ? `收起（只看前 12）` : `展开全部 ${preview.nodes.length} 行`}
                  </button>
                ) : null}
              </div>
            </div>
            )
          })() : (
            <div className="text-[12px] text-zinc-400">未返回节点。</div>
          )}
        </div>
      ) : null}

      {/* 应用前提示（不阻断） */}
      {needSubNotice ? (
        <div className="rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-[12px] text-amber-800 flex items-start gap-1.5">
          <AlertTriangle size={13} className="mt-0.5 flex-none" />
          <span>未自动抓到节点 server，建议粘贴订阅内容，否则可能沿用订阅URL方式。</span>
        </div>
      ) : null}

      {applyErr ? (
        <div className="rounded-lg bg-red-50 border border-red-200 px-3 py-2 text-[12px] text-red-700 break-all">
          {applyErr}
        </div>
      ) : null}
    </Modal>
  )
}
