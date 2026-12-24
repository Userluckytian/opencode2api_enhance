// Tauri 官方 updater 的薄封装：检查 → 下载（带进度）→ 安装 → 重启。
//
// 设计要点：
// - 只在桌面壳（Tauri WebView）里可用；headless Web 版 / 普通浏览器直接降级到「打开发布页」。
// - 下载与安装拆开：先 download() 拿到安装包，再由用户点「立即安装」，期间可关闭弹窗。
//   已下载的数据由 Rust 侧资源持有，仅本次进程有效——退出应用后需重新下载。
// - Windows 的 NSIS 安装是静默的（不弹安装向导），安装前会自动退出应用、装完自动重启；
//   安装包由系统写到 %TEMP%，没有常驻缓存。
import { isDesktop } from './env'
import { updateApi } from './api'
import type { Update } from '@tauri-apps/plugin-updater'

export type UpdatePhase = 'idle' | 'checking' | 'downloading' | 'ready' | 'installing' | 'error'

export type UpdateProgress = {
  phase: UpdatePhase
  downloaded: number
  total: number | null
  percent: number | null
  message?: string
}

export type NativeUpdateInfo = {
  version: string
  currentVersion: string
  date?: string
  body?: string
}

type Pending = { version: string; update: Update }

let pending: Pending | null = null
let downloadedVersion: string | null = null
let downloadPromise: Promise<void> | null = null
let checkPromise: Promise<NativeUpdateInfo | null> | null = null

export function nativeUpdateSupported(): boolean {
  return isDesktop
}

/**
 * 预热本机更新清单缓存（fire-and-forget）：用户点「检查更新」/打开更新弹窗时调用，
 * 让 core 在后台把清单缓存刷热，紧接着的 Tauri check（走 40099）即可秒回。
 * 与 check 并行不冲突：refresh 只是入队后台任务，立即返回。
 */
export function prewarmNativeUpdate(): void {
  if (!isDesktop) return
  void updateApi.refreshManifest().catch(() => {})
}

function isWindows(): boolean {
  return typeof navigator !== 'undefined' && /Windows/i.test(navigator.userAgent)
}

/** 已下载完成、可直接安装的版本（未下载返回 null）。 */
export function downloadedNativeVersion(): string | null {
  return downloadedVersion
}

/** 当前 pending 的版本（可能尚未下载）。 */
export function pendingNativeVersion(): string | null {
  return pending?.version ?? null
}

export function clearPendingNativeUpdate(): void {
  if (pending) {
    const p = pending
    pending = null
    downloadedVersion = null
    void p.update.close().catch(() => {})
  }
}

async function loadPlugin() {
  return import('@tauri-apps/plugin-updater')
}

/**
 * 查询 updater 清单（latest.json）。返回 null 表示当前已是最新，或清单里没有更高版本。
 * 复用已存在的 Update 资源，避免同版本反复 check 造成资源泄漏。
 */
export function checkNativeUpdate(): Promise<NativeUpdateInfo | null> {
  if (!checkPromise) {
    checkPromise = doCheckNativeUpdate().finally(() => {
      checkPromise = null
    })
  }
  return checkPromise
}

async function doCheckNativeUpdate(): Promise<NativeUpdateInfo | null> {
  if (!isDesktop) return null
  const { check } = await loadPlugin()
  const found = await check({ timeout: 30_000 })
  if (!found) return null

  // 同版本：保留已有资源（可能已下载），关掉新句柄。
  if (pending && pending.version === found.version) {
    await found.close().catch(() => {})
    return {
      version: pending.version,
      currentVersion: found.currentVersion,
      date: found.date,
      body: found.body,
    }
  }

  // 版本变化：释放旧版本及其已下载数据。
  if (pending) {
    const old = pending
    pending = null
    downloadedVersion = null
    await old.update.close().catch(() => {})
  }
  pending = { version: found.version, update: found }
  return {
    version: found.version,
    currentVersion: found.currentVersion,
    date: found.date,
    body: found.body,
  }
}

/** 单次下载尝试（pending 的当前清单 URL）。失败上抛供换源重试判断。 */
async function downloadOnce(entry: Pending, onProgress: (p: UpdateProgress) => void): Promise<{ downloaded: number; total: number | null }> {
  let total: number | null = null
  let downloaded = 0
  onProgress({ phase: 'downloading', downloaded: 0, total: null, percent: null })
  await entry.update.download((event) => {
    if (event.event === 'Started') {
      total = event.data.contentLength ?? null
      onProgress({ phase: 'downloading', downloaded, total, percent: total ? 0 : null })
    } else if (event.event === 'Progress') {
      downloaded += event.data.chunkLength
      onProgress({
        phase: 'downloading',
        downloaded,
        total,
        percent: total && total > 0 ? Math.min(99, (downloaded / total) * 100) : null,
      })
    }
  })
  return { downloaded, total }
}

// 下载失败自动换源重试上限：向 core 回报坏镜像 → 重新 check（core 剔除拉黑主机
// 后下发新镜像地址）→ 再下。v2.2.1 实测公益镜像大文件常中断（28MB 要 2 分钟+）。
const DOWNLOAD_SOURCE_RETRIES = 2

/**
 * 下载当前 pending 的安装包；进度通过回调上报。重复调用共用同一个下载。
 * 失败时自动换源重试（≤DOWNLOAD_SOURCE_RETRIES 次）：回报 core 拉黑当前镜像主机，
 * 重新取清单拿新地址后再下。最终仍失败则上抛最后一个错误。
 */
export function downloadNativeUpdate(onProgress: (p: UpdateProgress) => void): Promise<void> {
  if (downloadPromise) return downloadPromise
  if (!pending) return Promise.reject(new Error('尚未获取到可安装的版本，请重新检查更新'))

  downloadPromise = (async () => {
    let entry = pending
    if (!entry) throw new Error('尚未获取到可安装的版本，请重新检查更新')
    let lastErr: unknown = null
    for (let attempt = 0; attempt <= DOWNLOAD_SOURCE_RETRIES; attempt++) {
      try {
        const { downloaded, total } = await downloadOnce(entry, onProgress)
        downloadedVersion = entry.version
        onProgress({ phase: 'ready', downloaded, total, percent: 100 })
        return
      } catch (e) {
        lastErr = e
        if (attempt >= DOWNLOAD_SOURCE_RETRIES) break
        // 坏源换源：先释放旧 pending（含半截下载），回报 core，再 check 新清单。
        const old = entry
        pending = null
        downloadedVersion = null
        void old.update.close().catch(() => {})
        await updateApi.reportMirrorFail().catch(() => {})
        try {
          await doCheckNativeUpdate() // 重建 pending：core 已拉黑坏主机，下发新镜像地址
          if (!pending) break
          entry = pending
        } catch {
          break // 清单都拿不到，不再重试
        }
        onProgress({ phase: 'downloading', downloaded: 0, total: null, percent: null, message: '下载源不可用，正在换源重试…' })
      }
    }
    throw lastErr instanceof Error ? lastErr : new Error('下载失败')
  })().finally(() => {
    downloadPromise = null
  })

  return downloadPromise
}

/**
 * 安装已下载的更新。
 * - Windows：调用后应用会被安装器结束，install() 的 Promise 通常不会返回。
 * - macOS / Linux：安装后需要主动 relaunch 才会运行新版本。
 */
export async function installNativeUpdate(): Promise<void> {
  const entry = pending
  if (!entry) throw new Error('没有待安装的更新，请重新检查')
  if (downloadedVersion !== entry.version) throw new Error('安装包尚未下载完成')

  await entry.update.install()
  if (!isWindows()) {
    const { relaunch } = await import('@tauri-apps/plugin-process')
    await relaunch()
  }
}

/** 手动重启（仅桌面壳可用）。 */
export async function relaunchApp(): Promise<void> {
  const { relaunch } = await import('@tauri-apps/plugin-process')
  await relaunch()
}
