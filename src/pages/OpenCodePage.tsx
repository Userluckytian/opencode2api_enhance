import { useCallback, useEffect, useRef, useState } from 'react'
import clsx from 'clsx'
import {
  Activity,
  AlertCircle,
  Copy,
  Globe,
  ListChecks,
  Loader2,
  Play,
  Plug,
  Power,
  RefreshCw,
  ShieldCheck,
  Waves,
  Zap,
} from 'lucide-react'
import {
  api,
  warpPoolPhase,
  type ClashRegStatus,
  type DirectProbeResult,
  type FreeTierEngineStatus,
  type FreeTierModelsView,
  type WarpCooldownState,
  type WarpSample,
} from '../lib/api'
import ClashRegModal from '../components/ClashRegModal'

/**
 * OpenCode 页（2026-12-23 精简重构）。
 *
 * 对齐 warp-pool（18080）面板的信息密度：只留两块——
 *   ① 状态总览（引擎状态 + WARP 出口池生命周期）
 *   ② 接入信息（API 地址 + 密钥，点击复制）
 * 其余区块（注册节点池、出口池表单、可用模型表、通道状态条、今日稳定性）
 * 按用户决定整体移除，不搬迁、不保留。08 引擎起 /healthz 直接给出
 * 池相位（补池/退避/恢复/就绪/池空），一个状态源足够撑起整页。
 */

/** 上下文档位：1048576 → 1M，200000 → 200K，0 → —。 */
function fmtCtx(n?: number): string {
  if (!n) return '—'
  if (n >= 1048576) return `${Math.round(n / 1048576)}M`
  if (n >= 1000) return `${Math.round(n / 1000)}K`
  return String(n)
}

/** 相对时间：把 RFC3339 时间戳转成「3 分钟后 / 已到期 / —」。 */
function fmtRel(ts?: string): string {
  if (!ts) return '—'
  const t = Date.parse(ts)
  if (!Number.isFinite(t)) return '—'
  const diff = t - Date.now()
  if (diff <= 0) return '已到期'
  const min = Math.round(diff / 60000)
  if (min < 60) return `${min} 分钟后`
  const hr = Math.round(min / 60)
  if (hr < 24) return `${hr} 小时后`
  return `${Math.round(hr / 24)} 天后`
}

/** 引擎状态徽章：ready / degraded / starting / failed / stopped。 */
function stateBadge(state: string, running: boolean): [string, string] {
  if (state === 'ready' && running) return ['bg-green-50 text-green-700', '运行中']
  if (state === 'degraded') return ['bg-amber-50 text-amber-700', '降级']
  if (state === 'starting') return ['bg-amber-50 text-amber-700', '启动中']
  if (state === 'failed') return ['bg-red-50 text-red-600', '异常']
  return ['bg-zinc-100 text-zinc-500', '已停止']
}

/** 池相位 → 徽章样式 + 文案（技术准确口径）。 */
function phaseBadge(phase: string): [string, string] | null {
  switch (phase) {
    case 'ready':
      return ['bg-green-50 text-green-700', '✓ 出口全部就绪']
    case 'refilling':
      return ['bg-blue-50 text-blue-700', '↻ 补池中 · 正在注册新 /64，无需干预']
    case 'recovering':
      return ['bg-blue-50 text-blue-700', '↻ 恢复中 · 出口排队换新的 /64']
    case 'paused':
      return ['bg-amber-50 text-amber-700', '⏸ 退避中 · 检测到重复出口，已自动暂停补池（保护，非故障）']
    case 'degraded':
      return ['bg-amber-50 text-amber-700', '未满 · 暂未在补池']
    case 'empty':
      return ['bg-red-50 text-red-600', '⛔ 无可用出口']
    default:
      return null // 旧引擎没有该字段：不显示相位
  }
}

export default function OpenCodePage({ toast }: { toast: (msg: string, ok?: boolean) => void }) {
  const [status, setStatus] = useState<FreeTierEngineStatus | null>(null)
  const [models, setModels] = useState<FreeTierModelsView | null>(null)
  const [showAll, setShowAll] = useState(false)
  const [probing, setProbing] = useState<Set<string>>(() => new Set())
  const [probeResults, setProbeResults] = useState<
    Record<string, { ok: boolean; status: number; retryAfterAt?: string }>
  >({})
  const probingRef = useRef<Set<string>>(new Set())
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState<'start' | 'stop' | 'restart' | null>(null)
  // restartingAt 非 0 = 本页刚点过重启（乐观标记，驱动轮询等它重新就绪）。
  const [restartingAt, setRestartingAt] = useState(0)
  const restartingAtRef = useRef(0)
  const aliveRef = useRef(true)
  const [clashRegOpen, setClashRegOpen] = useState(false)
  // Clash 接管状态。三态阶梯下这是「模式指示」而非「锁」：
  //   enabled=true → WARP 优先；enabled=false → 直连起步（仍可用）。
  // 旧后端没有 clash-reg 接口（404）：clashKnown=false，界面完全退回本轮之前
  // 的行为，绝不显示引导/横幅，避免把「不认识」误报成「未接管」。
  const [clashReg, setClashReg] = useState<ClashRegStatus | null>(null)
  const [clashKnown, setClashKnown] = useState(false)
  const [directProbe, setDirectProbe] = useState<DirectProbeResult | null>(null)
  const [startingDirect, setStartingDirect] = useState(false)
  const [warpCooldown, setWarpCooldown] = useState<WarpCooldownState | null>(null)

  useEffect(() => {
    restartingAtRef.current = restartingAt
  }, [restartingAt])
  useEffect(() => {
    aliveRef.current = true
    return () => {
      aliveRef.current = false
    }
  }, [])

  const reload = useCallback(async () => {
    // 并行拉引擎状态、Clash 接管状态与冷却账本。
    const [sRes, cRes, wcRes] = await Promise.allSettled([
      api.freeTierEngineStatus(),
      api.clashRegStatus(),
      api.freeTierWarpCooldown(),
    ])
    if (!aliveRef.current) return
    if (sRes.status === 'fulfilled') setStatus(sRes.value)
    else setStatus(null)
    if (cRes.status === 'fulfilled') {
      setClashReg(cRes.value)
      setClashKnown(true)
    } else {
      // 404/旧后端：clashKnown 保持 false，界面退回本轮之前的行为。
      setClashReg(null)
    }
    if (wcRes.status === 'fulfilled') setWarpCooldown(wcRes.value)
    else setWarpCooldown(null)
    try {
      const mv = await api.freeTierModels()
      // 重启窗口内端口没监听时的 transport 错误不覆盖已有列表（避免列表闪红）。
      if (aliveRef.current && !(mv.error && restartingAtRef.current > 0)) setModels(mv)
    } catch {
      /* 引擎未启动时忽略 */
    } finally {
      if (aliveRef.current) setLoading(false)
    }
  }, [])

  useEffect(() => {
    void reload()
    const t = window.setInterval(() => void reload(), 5000)
    return () => window.clearInterval(t)
  }, [reload])

  const copyText = async (text: string, label: string) => {
    if (!text) return
    try {
      await navigator.clipboard.writeText(text)
      toast(`已复制${label}`)
    } catch {
      toast(`复制${label}失败`, false)
    }
  }

  // 启停/重启引擎。重启走 async：WARP 首次出口注册最长 90s，同步等会把
  // 一次点击变成转圈一分半；面板用轮询把真实进度显示出来。
  const doAction = async (kind: 'start' | 'stop' | 'restart') => {
    setBusy(kind)
    try {
      if (kind === 'restart') {
        const s = await api.freeTierEngineRestartAsync()
        setStatus(s)
        setRestartingAt(Date.now())
        toast('引擎正在重启（首次 WARP 注册中）', true)
        return
      }
      const fn = kind === 'start' ? api.freeTierEngineStart : api.freeTierEngineStop
      const s = await fn()
      setStatus(s)
      toast(kind === 'start' ? '引擎已启动' : '引擎已停止', kind !== 'stop')
      void reload()
    } catch (e) {
      toast((e as Error).message, false)
    } finally {
      setBusy(null)
    }
  }

  // 重启窗口轮询：先确认停过（phase 1），再等进程起来且引擎完成初始化（phase 2）。
  // 注意：WARP 池限流/初始化失败时引擎会以 degraded 启动（running=true, healthy=false）。
  // 若只等 healthy=true 会一直转圈到超时；此时等「完成重启且非 starting」（degraded 收尾）并展示原因。
  useEffect(() => {
    if (!restartingAt) return
    const startedAt = restartingAt
    let alive = true
    let sawDown = false
    const tick = async () => {
      if (!alive) return
      const elapsed = Date.now() - startedAt
      if (elapsed > 150000) {
        if (alive) setRestartingAt(0)
        return
      }
      try {
        const st = await api.freeTierEngineStatus()
        if (!alive) return
        setStatus(st)
        // 引擎进程监听就绪且管理器重启流程已收尾（含 degraded：WARP 池暂未就绪但进程活着）
        const up = st.running && !st.restarting && st.state !== 'starting' && st.state !== 'stopping'
        if (!up) sawDown = true
        if (!sawDown && elapsed < 8000) return
        if (up && (sawDown || elapsed >= 8000)) {
          setRestartingAt(0)
          void reload()
          if (!st.healthy && st.error) {
            toast(`引擎已启动，但 WARP 暂未就绪：${st.error}`, false)
          }
        }
      } catch {
        // 连不上 = 引擎已停（phase 1 达成）
        sawDown = true
      }
    }
    void tick()
    const t = window.setInterval(tick, 2000)
    return () => {
      alive = false
      window.clearInterval(t)
    }
  }, [restartingAt, reload])

  // probeOne 对单个模型发一次最小请求，用真实状态码判定可用性。
  // 引擎自身的 availability 探测是周期性的（~1h/模型），想「现在就确认」时手动触发。
  const probeOne = async (modelId: string) => {
    if (probingRef.current.has(modelId)) return
    probingRef.current.add(modelId)
    setProbing(new Set(probingRef.current))
    try {
      const r = await api.freeTierProbe(modelId)
      const first = r.results[0]
      if (first) {
        setProbeResults((prev) => ({
          ...prev,
          [modelId]: { ok: first.ok, status: first.status, retryAfterAt: first.retry_after_at },
        }))
      }
      if (r.note) toast(r.note, false)
      else if (first && !first.ok && first.status === 429 && first.retry_after_at) {
        // 免费额度耗尽时上游给的是以小时计的重置时间，不说出来用户只会反复点。
        toast(`${modelId} → 429 免费额度已用尽，约 ${fmtRel(first.retry_after_at)}重置`, false)
      } else toast(`${modelId} → ${first?.status ?? 'ERR'}（${first?.latency_ms ?? 0}ms）`, first?.ok)
    } catch (e) {
      toast((e as Error).message, false)
    } finally {
      if (aliveRef.current) {
        probingRef.current.delete(modelId)
        setProbing(new Set(probingRef.current))
      }
    }
  }

  const [stateCls, stateText] = stateBadge(status?.state ?? 'stopped', status?.running ?? false)
  const engineRestarting = restartingAt > 0 || Boolean(status?.restarting)
  const warpExpected = status?.egress_mode === 'warp' || Boolean(status?.warp_state) || Boolean(status?.warp_status)
  const warpTarget = status?.warp_size || (warpExpected ? (status?.warp_pool_effective ?? 0) : 0)
  const warpReady = status?.warp_active ?? 0
  const warpStandby = status?.warp_standby ?? 0
  const warpCooling = status?.warp_cooling ?? 0
  const warpUnavailable = status?.warp_state === 'unavailable' || status?.warp_status === 'unavailable'
  const phase = engineRestarting
    ? ''
    : warpUnavailable
      ? ''
      : warpPoolPhase(status) || (warpExpected && warpReady === 0 ? 'empty' : '')
  const [phaseCls, phaseText] = phaseBadge(phase) ?? ['', '']
  const noUsableExit = !engineRestarting && phase === 'empty'
  // 三态阶梯（直连起步）：
  //   clashKnown=false → 旧后端（无 clash-reg 接口）：完全退回原行为，不引导不禁用。
  //   known && !enabled && 引擎未跑 → 引导卡（直连起步 / Clash 接管 二选一）。
  //   known && !enabled && 引擎在跑 → 直连运行态：正常状态卡 + 出口 chip + 温和升级提示。
  //   known && enabled → WARP 模式，一切照旧。
  const clashUnlocked = Boolean(clashReg?.enabled)
  const directMode = clashKnown && !clashUnlocked
  const engineRunning = Boolean(status?.running)
  const showGuide = directMode && !engineRunning
  const egressIp = status?.direct_egress_ip || directProbe?.egress_ip || ''

  // 引导卡上的直连自检（仅引导态拉一次）。
  useEffect(() => {
    if (!showGuide || directProbe) return
    let alive = true
    void (async () => {
      try {
        const r = await api.freeTierDirectProbe()
        if (alive) setDirectProbe(r)
      } catch {
        // 旧后端 404 或网络异常：不显示自检行即可
      }
    })()
    return () => {
      alive = false
    }
  }, [showGuide, directProbe])

  // 引导卡「先用直连开始」：起引擎（后端自动写直连配置），随后轮询接管进度。
  const startDirect = async () => {
    setStartingDirect(true)
    try {
      const s = await api.freeTierEngineStart()
      setStatus(s)
      toast('直连模式启动中（本机 IP 出口，无需等待 WARP 注册）', true)
      void reload()
    } catch (e) {
      toast((e as Error).message, false)
    } finally {
      setStartingDirect(false)
    }
  }

  return (
    <div className="p-6 flex flex-col gap-4">
      {showGuide ? (
        /* 已知未接管且引擎未运行：二选一引导（直连起步是一等公民，不是锁） */
        <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-6">
          <div className="flex items-center gap-2 text-teal-700 mb-2">
            <Zap size={16} />
            <span className="text-[12px] font-medium">开始使用免费层</span>
          </div>
          <h1 className="text-[18px] font-semibold text-zinc-900">选择出口模式</h1>
          <p className="mt-2 text-[13px] text-zinc-600 leading-relaxed">
            <b>直连起步</b>：匿名流量直接用你本机 IP，开箱即用；额度只有一份家宽配额，耗尽需等上游恢复。
          </p>
          <p className="mt-1 text-[13px] text-zinc-600 leading-relaxed">
            <b>Clash 接管（推荐）</b>：用你的 Clash 节点注册 WARP /64 出口池，额度按出口轮换、耗尽自动补新。
          </p>
          {directProbe ? (
            <p className={clsx('mt-2 text-[12px]', directProbe.reachable ? 'text-green-700' : 'text-red-600')}>
              {directProbe.reachable
                ? `✓ 直连自检通过 · 你的出口 ${directProbe.egress_ip || '?'} · ${directProbe.latency_ms}ms`
                : `✗ 检测到本机无法直连 opencode.ai（${directProbe.error || '超时'}）—— 这台电脑需要走 Clash 接管`}
            </p>
          ) : null}
          <div className="mt-4 flex items-center gap-3 flex-wrap">
            <button
              onClick={() => setClashRegOpen(true)}
              className="inline-flex items-center gap-2 px-5 py-2.5 rounded-xl text-[14px] font-medium text-white bg-teal-600 hover:bg-teal-700"
            >
              <Plug size={16} />
              配置 Clash 接管（推荐）
            </button>
            <button
              onClick={() => void startDirect()}
              disabled={startingDirect || !status?.bin_exists}
              title={status?.bin_exists ? '' : '引擎未安装：请把 opencode2api-win 放入 bin/ 目录'}
              className="inline-flex items-center gap-2 px-4 py-2.5 rounded-xl text-[13px] font-medium text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50 disabled:opacity-40"
            >
              {startingDirect ? <Loader2 size={14} className="animate-spin" /> : <Play size={14} />}
              先用直连开始
            </button>
          </div>
        </div>
      ) : (
        <>
          {directMode ? (
            <div className="rounded-xl bg-sky-50 border border-sky-200 px-4 py-2.5 text-[12.5px] text-sky-800 flex items-center gap-2 flex-wrap">
              <Globe size={14} className="flex-none" />
              直连模式：匿名流量走本机 IP{egressIp ? `（${egressIp}）` : ''}，额度耗尽需等上游恢复；点「Clash接管」可升级为轮换出口池。
            </div>
          ) : null}
          {/* ① 状态总览：引擎状态 + 池相位 + 关键计数 + 操作，一行看全 */}
          <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-5">
        <div className="flex items-center gap-3 flex-wrap">
          <Zap size={18} className="text-teal-700" />
          <h1 className="text-[16px] font-semibold text-zinc-900">OpenCode</h1>
          <span
            className={clsx(
              'flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium',
              engineRestarting || status?.state === 'starting' ? 'bg-amber-50 text-amber-700' : stateCls,
            )}
          >
            <span
              className={clsx(
                'w-1.5 h-1.5 rounded-full',
                engineRestarting || status?.state === 'starting'
                  ? 'bg-amber-500 animate-pulse'
                  : status?.state === 'degraded'
                    ? 'bg-amber-500'
                    : status?.running
                      ? 'bg-green-500'
                      : 'bg-zinc-400',
              )}
            />
            {engineRestarting ? '重启中' : status?.state === 'starting' ? '启动中' : stateText}
          </span>
          <span className="flex-1" />
          <button
            onClick={() => void reload()}
            className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] text-zinc-700 bg-white border border-zinc-200 hover:bg-zinc-50"
          >
            <RefreshCw size={14} className={loading ? 'animate-spin' : ''} />
            刷新
          </button>
          <button
            onClick={() => setClashRegOpen(true)}
            title="Clash 接管：用 Clash 外部控制节点接管 WARP 注册源"
            className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-[12px] text-zinc-500 hover:text-teal-700 hover:bg-teal-50 border border-zinc-200"
          >
            <Plug size={13} />
            Clash接管
          </button>
          {status?.running ? (
            <button
              onClick={() => void doAction('stop')}
              disabled={busy !== null}
              className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] text-red-600 bg-red-50 hover:bg-red-100 disabled:opacity-40"
            >
              {busy === 'stop' ? <Loader2 size={14} className="animate-spin" /> : <Power size={14} />}
              停止
            </button>
          ) : (
            <button
              onClick={() => void doAction('start')}
              disabled={busy !== null || engineRestarting || !status?.bin_exists}
              title={status?.bin_exists ? '未完成 Clash 接管时将以直连模式启动' : '引擎未安装：请把 opencode2api-win 放入 bin/ 目录'}
              className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] text-teal-700 bg-teal-50 hover:bg-teal-100 disabled:opacity-40"
            >
              {busy === 'start' ? <Loader2 size={14} className="animate-spin" /> : <Play size={14} />}
              启动
            </button>
          )}
          <button
            onClick={() => void doAction('restart')}
            disabled={busy !== null || engineRestarting || !status?.bin_exists}
            title={
              engineRestarting
                ? '引擎正在重启（WARP 首次出口注册最长 90s），请等待完成'
                : '重启引擎'
            }
            className={clsx(
              'flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-[13px] disabled:opacity-60',
              engineRestarting
                ? 'text-amber-800 bg-amber-50 border border-amber-200 cursor-default'
                : 'text-teal-700 bg-teal-50 hover:bg-teal-100',
            )}
          >
            {busy === 'restart' || engineRestarting ? <Loader2 size={14} className="animate-spin" /> : <RefreshCw size={14} />}
            {engineRestarting ? '重启中' : '重启'}
          </button>
        </div>

        {/* 池相位一行：08 引擎起有值；旧引擎无字段则退回计数显示 */}
        {(phase && !engineRestarting) || engineRestarting ? (
          <div className="mt-3">
            {engineRestarting ? (
              <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[12px] bg-amber-50 text-amber-700">
                <Loader2 size={11} className="animate-spin" />
                引擎重启中{warpTarget > 0 ? ` · 出口 ${warpReady}/${warpTarget}` : ''}
              </span>
            ) : (
              <span className={clsx('inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[12px] font-medium', phaseCls)}>
                {phaseText}
              </span>
            )}
          </div>
        ) : null}

        {/* WARP 出口池计数一行：WARP 模式下即使池空/初始化失败也保留，避免整块消失 */}
        {warpTarget > 0 || warpExpected ? (
          <div className="mt-3 flex items-center gap-4 text-[12.5px] text-zinc-600 flex-wrap">
            <span className="inline-flex items-center gap-1.5 text-teal-700 font-medium">
              <Waves size={14} /> 出口池
            </span>
            <span>
              就绪 <b className={warpReady > 0 ? 'text-green-700' : 'text-red-600'}>{warpReady}</b>/{warpTarget || '—'}
            </span>
            <span>
              待命 <b>{warpStandby}</b>
            </span>
            {(status?.warp_pending_replacements ?? 0) > 0 ? (
              <span>
                待替换 <b className="text-blue-700">{status?.warp_pending_replacements}</b>
              </span>
            ) : null}
            <span>
              冷却 <b className={warpCooling > 0 ? 'text-amber-700' : ''}>{warpCooling}</b>
            </span>
            {warpCooldown?.exists ? (
              <span title={warpCooldown.path}>
                账本 <b className={warpCooldown.cooling > 0 ? 'text-amber-700' : ''}>{warpCooldown.cooling}</b> 个
                {warpCooldown.earliest_until ? `（最早 ${fmtRel(warpCooldown.earliest_until)}到期）` : ''}
                {(warpCooldown.expired ?? 0) > 0 ? ` · 已过期 ${warpCooldown.expired}` : ''}
              </span>
            ) : null}
            <PoolSparkline history={status?.warp_history ?? []} />
          </div>
        ) : null}

        {/* WARP 未初始化/不可用：配置了 WARP 但引擎没有可用池时明确提示原因 */}
        {status?.warp_quota_paused_until ? (
          <div className="mt-3 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2.5 text-[12.5px] text-amber-900 leading-relaxed">
            <b>上游匿名免费额度限流中（429）</b>：引擎已按上游给的 Retry-After 暂停注册与重验，预计{' '}
            <b>{new Date(status.warp_quota_paused_until).toLocaleTimeString()}</b>（{fmtRel(status.warp_quota_paused_until)}）自动恢复。
            <div className="mt-1 text-[12px] text-amber-800">期间反复点重启不会提前恢复；恢复后出口会自动补池。</div>
          </div>
        ) : null}
        {warpUnavailable && !status?.warp_quota_paused_until ? (
          <div className="mt-3 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-[12px] text-amber-900">
            WARP 未初始化或不可用：{status?.error || '后台重试中'}
          </div>
        ) : null}

        {/* 自动降级提示：reason 含「未做降级」时仍展示为提示（不是已降级），不再静默过滤 */}
        {status?.warp_fallback?.applied ? (
          status.warp_fallback.reason?.includes('未做降级') ? (
            <div className="mt-3 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-[12px] text-amber-800">
              WARP 持续为空（{status.warp_fallback.reason || '出口池连续为空'}）；已保持 WARP 模式，出口恢复后自动补池。
            </div>
          ) : (
            <div className="mt-3 rounded-lg bg-orange-50 border border-orange-200 px-3 py-2 text-[12px] text-orange-800">
              WARP 已自动降级为直连（{status.warp_fallback.reason || '出口池连续为空'}）；出口恢复后可在设置里重新启用。
            </div>
          )
        ) : null}

        {/* 池空才出现的行动指引；退避/补池中不显示（那是自愈，不该催用户动手） */}
        {noUsableExit && !status?.warp_quota_paused_until ? (
          <div className="mt-3 rounded-lg bg-red-50 border border-red-200 px-3 py-2 text-[12px] text-red-700">
            当前没有可用出口（冷却 {warpCooling} 个）：请求会立即返回失败。处理：① 等冷却到期；② 换出口代理/注册源后重启引擎；③ 接上可用的 IPv6/代理网络。
          </div>
        ) : null}
          </div>
        </>
      )}

      {/* ② 接入信息 */}
      <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-5">
        <div className="flex items-center gap-2 mb-4">
          <ShieldCheck size={16} className="text-teal-600" />
          <h3 className="text-[15px] font-semibold text-zinc-900">接入信息</h3>
          <span className="flex-1" />
          <span className="text-[12px] text-zinc-400">
            {status?.error ? status.error : status?.version ? `引擎 ${status.version}` : status?.bin_exists ? '引擎已安装' : '引擎未安装'}
          </span>
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="rounded-xl border border-zinc-100 bg-zinc-50/60 p-4">
            <div className="text-[12px] text-zinc-500 mb-1.5">OpenCode API 地址</div>
            <button
              onClick={() => void copyText(status?.address ?? '', 'API 地址')}
              className="flex items-center gap-1 text-teal-700 hover:underline"
              title="点击复制"
            >
              <code className="text-[13px]">{status?.address ?? 'http://127.0.0.1:40080/v1'}</code>
              <Copy size={12} />
            </button>
            <div className="mt-1 text-[11px] text-zinc-400">
              {status?.model_shown ?? 0} / {status?.model_total ?? 0} 个免费模型可用
            </div>
          </div>
          <div className="rounded-xl border border-zinc-100 bg-zinc-50/60 p-4">
            <div className="text-[12px] text-zinc-500 mb-1.5">API 密钥</div>
            <button
              onClick={() => void copyText(status?.api_key ?? '', 'API 密钥')}
              className="flex items-center gap-1 text-zinc-600 hover:underline"
              title="点击复制"
            >
              <code className="text-[13px]">{status?.api_key ?? '—'}</code>
              <Copy size={12} />
            </button>
            <div className="mt-1 text-[11px] text-zinc-400">配置客户端时使用此地址 + 密钥</div>
          </div>
        </div>
        {!status?.bin_exists ? (
          <div className="mt-3 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-[12px] text-amber-900">
            <span className="inline-flex items-center gap-1.5">
              <AlertCircle size={12} />未找到引擎二进制：
            </span>
            <code className="mx-1 text-[11px]">{status?.bin_path || 'bin/opencode2api-win.exe'}</code>
            —— 请把 opencode2api-win 放入该目录后点「启动」。
          </div>
        ) : null}
      </div>

      {/* ③ 可用模型：紧凑网格。点=探测结论（绿=真可用 / 黄=受限 / 灰=不可用）。
          「在 /v1/models 里」不等于能用，所以状态一律以 probe_ok 为准。
          未解锁的引导态下隐藏模型卡。 */}
      {!showGuide ? (
      <div className="bg-white rounded-2xl border border-zinc-200 shadow-sm p-5">
        <div className="flex items-center gap-2 flex-wrap">
          <ListChecks size={16} className="text-teal-600" />
          <h3 className="text-[15px] font-semibold text-zinc-900">可用模型</h3>
          <span className="text-[12px] text-zinc-400">
            {models
              ? `${models.usable_shown} 真可用 · 引擎暴露 ${models.free_only ? models.free_shown : models.shown} / 共 ${models.total}`
              : '—'}
          </span>
          <span className="flex-1" />
          <button
            onClick={() => setShowAll((v) => !v)}
            className="px-2.5 py-1 rounded-md text-[12px] text-zinc-600 hover:bg-zinc-100"
          >
            {showAll ? '只看可用' : '显示全部'}
          </button>
        </div>

        {engineRestarting ? (
          <div className="mt-3 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-[12px] text-amber-900">
            <span className="inline-flex items-center gap-1.5">
              <Loader2 size={12} className="animate-spin" />
              引擎重启中，模型列表将在就绪后自动刷新
            </span>
          </div>
        ) : models?.error ? (
          <div className="mt-3 rounded-lg bg-zinc-50 border border-zinc-200 px-3 py-2 text-[12px] text-zinc-600">{models.error}</div>
        ) : !models || models.models.length === 0 ? (
          <div className="mt-3 text-[12px] text-zinc-400">暂无模型数据（引擎未启动或目录尚未刷新）</div>
        ) : (
          <div className="mt-3 grid gap-1.5 [grid-template-columns:repeat(auto-fill,minmax(280px,1fr))]">
            {(showAll ? models.models : models.models.filter((m) => m.free))
              .filter((m) => showAll || m.probe_ok || m.available)
              .slice(0, 200)
              .map((m) => {
                const r = probeResults[m.id]
                const dot = m.probe_ok
                  ? 'bg-green-500'
                  : m.available
                    ? 'bg-amber-400'
                    : 'bg-zinc-300'
                return (
                  <div
                    key={m.id}
                    className="flex items-center gap-2 rounded-lg border border-zinc-100 bg-zinc-50/50 px-3 py-1.5 text-[12px]"
                    title={
                      r?.retryAfterAt
                        ? `额度重置约 ${fmtRel(r.retryAfterAt)}（${r.retryAfterAt}）`
                        : m.retry_after_at
                          ? `额度重置约 ${fmtRel(m.retry_after_at)}`
                          : m.reason
                            ? `最近探测：${m.reason.replace(/^http_/, 'HTTP ')}`
                            : '未探测'
                    }
                  >
                    <span className={clsx('w-1.5 h-1.5 rounded-full flex-none', dot)} />
                    <span className="font-mono text-zinc-800 truncate">{m.id}</span>
                    {m.free ? null : <span className="text-[10px] text-zinc-400 flex-none">付费</span>}
                    {m.deprecated ? <span className="text-[10px] text-amber-600 flex-none">废弃</span> : null}
                    <span className="ml-auto flex-none text-[11px] text-zinc-400 tabular-nums">{fmtCtx(m.context_window)}</span>
                    {r ? (
                      <span
                        className={clsx(
                          'flex-none px-1 rounded text-[10px] font-mono font-medium',
                          r.ok ? 'bg-green-100 text-green-700' : 'bg-amber-100 text-amber-700',
                        )}
                      >
                        {r.status || 'ERR'}
                      </span>
                    ) : null}
                    <button
                      onClick={() => void probeOne(m.id)}
                      disabled={probing.has(m.id) || !status?.healthy}
                      title="对引擎发一次最小请求，看真实状态码"
                      className="flex-none inline-flex items-center justify-center w-6 h-6 rounded text-teal-700 hover:bg-teal-50 disabled:opacity-40"
                    >
                      {probing.has(m.id) ? <Loader2 size={12} className="animate-spin" /> : <Activity size={12} />}
                    </button>
                  </div>
                )
              })}
          </div>
        )}
      </div>
      ) : null}

      <ClashRegModal
        open={clashRegOpen}
        onClose={() => setClashRegOpen(false)}
        onApplied={() => void reload()}
        toast={toast}
      />
    </div>
  )
}

/** 巡检微型柱状图：绿=就绪、橙=冷却占比走势（悬停看时间）。 */
function PoolSparkline({ history }: { history: WarpSample[] }) {
  if (history.length < 2) return null
  const bars = history.slice(-30)
  return (
    <span
      className="inline-flex items-end gap-[2px] ml-2"
      title={`近 ${bars.length} 次巡检：绿=就绪 · 橙=冷却（悬停每柱看数值）`}
    >
      {bars.map((h, i) => {
        const max = Math.max(1, h.size)
        const readyPct = Math.min(100, Math.round((h.active / max) * 100))
        return (
          <span
            key={i}
            title={`${h.at ?? ''} 就绪 ${h.active}/${h.size} · 冷却 ${h.cooling}`}
            className={clsx('w-[4px] rounded-[1px] inline-block', h.active > 0 ? 'bg-green-500' : 'bg-amber-400')}
            style={{ height: `${6 + (readyPct / 100) * 8}px` }}
          />
        )
      })}
    </span>
  )
}
