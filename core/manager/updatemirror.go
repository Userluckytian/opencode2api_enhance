package manager

// 更新清单镜像加速：桌面壳的 Tauri updater 先向本机 127.0.0.1:40099 取
// latest.json，这里把安装包 URL 改写成「实测最快的公益加速源」；探测/拉取
// 失败时原样返回，壳的第二个 endpoint 仍会直连 GitHub。
//
// 为什么需要：Tauri updater 的安装包 URL 直接取自清单，多配几个镜像
// endpoint 只能加速几百字节的清单，加速不到几十 MB 的安装包。
//
// 安全边界（与 Denia 同一套思路）：
//   - 清单与 signature 原样取自 GitHub，不改一个字节；
//   - 安装包最终由 Tauri 用内置公钥验签（minisign），镜像只能影响下载字节，
//     无法伪造内容；
//   - 只监听 127.0.0.1，非回环请求直接 403，避免被当公网代理。
//
// 镜像表来源：Denia（crates/server/src/update_mirrors.rs）整理的公益源，
// 2026-10-15 实测过一轮；失效的源探测阶段会自然被排除，不需要改代码。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	updateRepo        = "Userluckytian/opencode2api_enhance"
	updateManifestURL = "https://github.com/" + updateRepo + "/releases/download/updater-latest/latest.json"
	// updateMirrorPort 固定本机端口：Tauri 的 endpoint 写死在编译期配置里，
	// 端口必须可预期；被占用时监听失败，壳自动回退到 GitHub 直连。
	updateMirrorPort = 40099
	// updateProbeTimeout 只探首字节，超过这个时间继续等也没有参考价值。
	updateProbeTimeout = 2500 * time.Millisecond
	updateFetchTimeout = 10 * time.Second
	// updateManifestTTL 缓存改写结果：面板每次打开都可能 check，不宜次次探测。
	updateManifestTTL = 5 * time.Minute
	// updateManifestDirectTimeout GitHub 直连首试的短超时（v2.2.1）：github.com 被
	// 连接黑洞的机器上（实测 TCP 握手超时而非拒绝），10s 首试会把冷路径整链拖到
	// 逼近壳 30s 的 check 预算。4s 拿不到即视为直连不可用转镜像链；直连可达时
	// 清单只有几 KB，4s 富余充足。镜像链内单源仍用 updateFetchTimeout。
	updateManifestDirectTimeout = 4 * time.Second
	// updateManifestStaleTTL 磁盘缓存在线兜底上限：壳 check 命中「过期但不超上限」的
	// 缓存时先返回旧清单秒答（Tauri 只比版本号，几分钟的陈旧无碍——发布后清单同步
	// 本来就有分钟级延迟），同时后台单飞刷新换新。超上限按 miss 走冷路径。
	updateManifestStaleTTL = 24 * time.Hour
	// updateManifestWarmupDelay 启动预热延迟：让主服务/引擎先起，再联网刷新缓存，
	// 使桌面常态下壳的 check 永远命中热缓存（实测冷路径 13–15s）。
	updateManifestWarmupDelay = 3 * time.Second
	// updateMirrorBlockTTL 安装包下载失败后，对「上次清单发出的镜像主机」的拉黑时长：
	// 拉黑期内改写候选跳过该主机，重试自然换到下一个可达镜像。
	updateMirrorBlockTTL = 30 * time.Minute
)

type updateMirror struct {
	label  string
	prefix string
}

// updateMirrorTable 公益 GitHub 加速源（前缀 + 官方前缀的剩余路径拼接）。
var updateMirrorTable = []updateMirror{
	{"gh.h233.eu.org", "https://gh.h233.eu.org/https://github.com"},
	{"gh.ddlc.top", "https://gh.ddlc.top/https://github.com"},
	{"gh-proxy", "https://gh-proxy.org/https://github.com"},
	{"gh-proxy Fastly", "https://cdn.gh-proxy.org/https://github.com"},
	{"gh-proxy EdgeOne", "https://edgeone.gh-proxy.org/https://github.com"},
	{"isteed CORS", "https://cors.isteed.cc/github.com"},
	{"ghproxy.it", "https://ghproxy.it/https://github.com"},
	{"boki.moe", "https://github.boki.moe/https://github.com"},
	{"gh.monlor.com", "https://gh.monlor.com/https://github.com"},
	{"ednovas", "https://github.ednovas.xyz/https://github.com"},
	{"geekertao", "https://ghfile.geekertao.top/https://github.com"},
	{"keleyaa", "https://ghp.keleyaa.com/https://github.com"},
	{"gh.chjina.com", "https://gh.chjina.com/https://github.com"},
	{"hwinziej", "https://ghpxy.hwinzniej.top/https://github.com"},
	{"crashmc", "https://cdn.crashmc.com/https://github.com"},
	{"yylx", "https://git.yylx.win/https://github.com"},
	{"mrhjx", "https://gitproxy.mrhjx.cn/https://github.com"},
	{"cxkpro", "https://ghproxy.cxkpro.top/https://github.com"},
	{"gh.idayer.com", "https://gh.idayer.com/https://github.com"},
	{"ghproxy.net", "https://ghproxy.net/https://github.com"},
	{"ghfast.top", "https://ghfast.top/https://github.com"},
	{"wget.la", "https://wget.la/https://github.com"},
}

type updateManifestEntry struct {
	at   time.Time
	body []byte
	// host 本次改写实际下发的安装包镜像主机（github.com 直连或未改写为空）。
	// 下载失败回报时据此拉黑换源。见 UpdateMirrorFailHandler。
	host string
}

// StartUpdateManifestServer 启动本机更新清单中转（失败只记日志，不影响主服务）。
//
// 只服桌面壳的 updater：固定 127.0.0.1:40099，可用
// OPCODE2API_UPDATE_MIRROR_PORT 覆盖（调试多实例时用）。
//
// v2.2.1 起带三层稳态：
//   - 磁盘缓存（runtime/update-cache/manifest.json）：重启不再 13–15s 冷路径；
//   - SWR（serve-stale-revalidate）：过期不超 24h 先秒答旧清单 + 后台单飞刷新；
//   - 换源回报 + 预热：前端下载失败 POST mirror-fail 拉黑镜像主机，启动 3s 后
//     后台刷新本平台的清单，桌面常态下壳的 check 永远命中热缓存。
func (m *Manager) StartUpdateManifestServer() {
	port := updateMirrorPort
	if v := strings.TrimSpace(os.Getenv("OPCODE2API_UPDATE_MIRROR_PORT")); v != "" {
		if n, err := net.LookupPort("tcp", v); err == nil && n > 0 && n < 65536 {
			port = n
		}
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// 端口被占（例如正式版/dev 同时开）：本实例的更新检查回退直连 GitHub。
		slog.Info("update manifest mirror disabled (port busy)", "addr", addr, "error", err)
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/admin/update/manifest", m.updateManifestHandler)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			slog.Warn("update manifest server stopped", "error", err)
		}
	}()
	slog.Info("update manifest mirror listening", "addr", addr)
	go m.warmUpdateManifest()
}

func (m *Manager) updateManifestHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	if !isLoopbackRemote(r.RemoteAddr) {
		http.Error(w, "loopback only", http.StatusForbidden)
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))

	body, err := m.updateManifest(r.Context(), target, arch)
	if err != nil {
		// 502 → Tauri 会继续尝试下一个 endpoint（GitHub 直连）。
		slog.Warn("update manifest unavailable", "error", err)
		http.Error(w, "manifest unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// normalizeUpdArch Tauri 清单的 windows 平台键用 x86_64（GOARCH 是 amd64）。
func normalizeUpdArch(arch string) string {
	if arch == "amd64" {
		return "x86_64"
	}
	return arch
}

// ── 40000 管理面入口（面板同源调用；与 40099 的壳专用清单服务分开） ──────

// UpdateManifestRefreshHandler POST /api/admin/update/manifest/refresh：
// 面板「检查更新」时的后台预热，立即返回，刷新单飞进行——把冷路径的十几秒
// 挪到用户看不见的地方，随后壳的 check 命中热缓存。
func (m *Manager) UpdateManifestRefreshHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		queued := m.revalidateManifest(runtime.GOOS, normalizeUpdArch(runtime.GOARCH))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "queued": queued})
	}
}

// UpdateMirrorFailHandler POST /api/admin/update/mirror-fail：安装包下载失败
// 回报。拉黑本平台上一次清单实际下发的镜像主机（30 分钟）并失效该缓存键，
// 下一次改写自然换源。无需前端传 URL——失败用的就是刚下发的地址，服务器有记录。
func (m *Manager) UpdateMirrorFailHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		host, blocked := m.reportMirrorFailure()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "blocked": host, "blocked_applied": blocked})
	}
}

// reportMirrorFailure 返回（被拉黑的主机, 是否真的拉黑）。主机为空 = 上次下发
// 的是官方直连（没有镜像可换）或无缓存，此时只失效缓存键让下次重新改写。
func (m *Manager) reportMirrorFailure() (string, bool) {
	key := runtime.GOOS + "/" + normalizeUpdArch(runtime.GOARCH)
	m.loadUpdateManifestDisk()
	m.updateManifestMu.Lock()
	e, ok := m.updateManifestCache[key]
	if ok {
		delete(m.updateManifestCache, key)
	}
	m.updateManifestMu.Unlock()
	m.saveUpdateManifestDisk() // 同步磁盘：陈旧坏源不再复活
	if !ok || e.host == "" {
		return "", false
	}
	m.blockUpdateMirror(e.host)
	slog.Info("update mirror host blocked after download failure", "host", e.host, "ttl", updateMirrorBlockTTL.String())
	return e.host, true
}

// updateManifest 取清单并把目标平台的 url 改写成最快镜像。
//
// 缓存三层（v2.2.1）：内存热缓存（5 分钟 TTL）→ 磁盘缓存（SWR：过期不超 24h
// 先返回旧值、后台刷新）→ 冷路径（直连短超时 4s + 镜像链）。实测冷路径在这台
// github.com 被黑洞的机器上要 13–15s，逼近壳 30s 的 check 预算；稳态下壳应命中
// 热/陈旧缓存，毫秒级返回。
//
// 整条冷链路（探测 + 拉取 + 改写）仍用 20s 上限收口：极端网络下逐个尝试
// 23 个来源可能拖过壳的 30s 检查超时，超时后壳会直接回退 GitHub。
func (m *Manager) updateManifest(ctx context.Context, target, arch string) ([]byte, error) {
	key := target + "/" + arch

	m.loadUpdateManifestDisk()
	m.updateManifestMu.Lock()
	if e, ok := m.updateManifestCache[key]; ok {
		age := time.Since(e.at)
		if age < updateManifestTTL {
			body := e.body
			m.updateManifestMu.Unlock()
			return body, nil
		}
		if age < updateManifestStaleTTL {
			// SWR：陈旧但可用——先秒答，后台单飞换新（发布后清单同步本有
			// 分钟级延迟，且 Tauri 只比版本号，几分钟的陈旧不影响可用性）。
			body := e.body
			m.updateManifestMu.Unlock()
			m.revalidateManifest(target, arch)
			return body, nil
		}
	}
	m.updateManifestMu.Unlock()

	return m.manifestFetchFn()(ctx, target, arch)
}

// manifestFetchFn 生产用 fetchRewriteManifest；测试里替换 m.updateManifestFetch。
func (m *Manager) manifestFetchFn() manifestFetch {
	if m.updateManifestFetch != nil {
		return m.updateManifestFetch
	}
	return m.fetchRewriteManifest
}

// fetchRewriteManifest 冷路径：拉清单 → 改写安装包 URL → 写内存 + 磁盘缓存。
func (m *Manager) fetchRewriteManifest(ctx context.Context, target, arch string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	key := target + "/" + arch
	raw, source, err := fetchManifest(ctx)
	if err != nil {
		return nil, err
	}
	body, host, err := m.rewriteManifestURLs(ctx, raw, target, arch)
	if err != nil {
		return nil, err
	}
	slog.Info("update manifest rewritten", "source", source, "platform", key, "mirror_host", host)
	m.putUpdateManifest(key, body, host)
	return body, nil
}

// putUpdateManifest 写内存缓存并同步磁盘（重启不再冷路径）。
// 先确保磁盘已并入内存（幂等、带标志去重）：后台预热可能先于任何请求落盘，
// 不加载就整表回写会把磁盘上其它平台的键丢掉。
func (m *Manager) putUpdateManifest(key string, body []byte, host string) {
	m.loadUpdateManifestDisk()
	m.updateManifestMu.Lock()
	if m.updateManifestCache == nil {
		m.updateManifestCache = map[string]updateManifestEntry{}
	}
	m.updateManifestCache[key] = updateManifestEntry{at: time.Now(), body: body, host: host}
	m.updateManifestMu.Unlock()
	m.saveUpdateManifestDisk()
}

// revalidateManifest 后台单飞刷新指定平台（生产入口，走真实冷链路）。
func (m *Manager) revalidateManifest(target, arch string) bool {
	return m.revalidateManifestWith(target, arch, m.manifestFetchFn())
}

// revalidateManifestWith 单飞刷新核心：同键已有刷新在途则跳过并返回 false。
// fetch 可注入（测试用确定性实现）。用脱离请求生命周期的 context——请求返回后
// 刷新要继续活着，上限取冷链路同款 20s。
func (m *Manager) revalidateManifestWith(target, arch string, fetch func(ctx context.Context, target, arch string) ([]byte, error)) bool {
	if target == "" || arch == "" {
		return false
	}
	key := target + "/" + arch
	m.updateManifestMu.Lock()
	if m.updateManifestRefreshing == nil {
		m.updateManifestRefreshing = map[string]bool{}
	}
	if m.updateManifestRefreshing[key] {
		m.updateManifestMu.Unlock()
		return false
	}
	m.updateManifestRefreshing[key] = true
	m.updateManifestMu.Unlock()
	go func() {
		defer func() {
			m.updateManifestMu.Lock()
			delete(m.updateManifestRefreshing, key)
			m.updateManifestMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := fetch(ctx, target, arch); err != nil {
			slog.Warn("update manifest background refresh failed", "platform", key, "error", err)
		}
	}()
	return true
}

// warmUpdateManifest 启动预热：主服务起来一会儿后，按本机平台刷新一次清单缓存，
// 使桌面常态下壳的 check 命中热缓存。此后每小时保活刷新一次（管理器进程常开数天，
// SWR 的 5 分钟 TTL 若无新请求触发会一路陈旧到 24h 上限）。失败静默：下次请求
// 自然走冷路径，或一小时后再试。
func (m *Manager) warmUpdateManifest() {
	time.Sleep(updateManifestWarmupDelay)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	m.revalidateManifest(runtime.GOOS, normalizeUpdArch(runtime.GOARCH))
	for range ticker.C {
		m.revalidateManifest(runtime.GOOS, normalizeUpdArch(runtime.GOARCH))
	}
}

// ── 磁盘缓存：runtime/update-cache/manifest.json ────────────────────────
//
// 只存「改写后的 body + 时间戳 + 镜像主机」，无凭据，明文即可；跨重启共享，
// 多平台键并存。读写失败全部静默降级为纯内存（磁盘缓存是加速器不是真相源）。

type updateManifestDiskEntry struct {
	At   time.Time `json:"at"`
	Body []byte    `json:"body"`
	Host string    `json:"host,omitempty"`
}

func (m *Manager) updateManifestDiskPath() string {
	return filepath.Join(m.paths.RuntimeDir, "update-cache", "manifest.json")
}

func (m *Manager) loadUpdateManifestDisk() {
	m.updateManifestMu.Lock()
	loaded := m.updateManifestDiskLoaded
	if !loaded {
		m.updateManifestDiskLoaded = true
	}
	m.updateManifestMu.Unlock()
	if loaded {
		return
	}
	data, err := os.ReadFile(m.updateManifestDiskPath())
	if err != nil {
		return
	}
	var disk map[string]updateManifestDiskEntry
	if err := json.Unmarshal(data, &disk); err != nil {
		return
	}
	m.updateManifestMu.Lock()
	defer m.updateManifestMu.Unlock()
	if m.updateManifestCache == nil {
		m.updateManifestCache = map[string]updateManifestEntry{}
	}
	for k, e := range disk {
		// 内存已有更新鲜的同键结果（本进程刚写过）时不被磁盘旧值倒灌。
		if cur, ok := m.updateManifestCache[k]; ok && cur.at.After(e.At) {
			continue
		}
		m.updateManifestCache[k] = updateManifestEntry{at: e.At, body: e.Body, host: e.Host}
	}
}

func (m *Manager) saveUpdateManifestDisk() {
	m.updateManifestMu.Lock()
	snapshot := make(map[string]updateManifestDiskEntry, len(m.updateManifestCache))
	for k, e := range m.updateManifestCache {
		if time.Since(e.at) > updateManifestStaleTTL {
			continue // 超 24h 的键不值得再带过重启
		}
		snapshot[k] = updateManifestDiskEntry{At: e.at, Body: e.body, Host: e.host}
	}
	m.updateManifestMu.Unlock()

	dir := filepath.Dir(m.updateManifestDiskPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	_ = WriteFileAtomic(m.updateManifestDiskPath(), data, 0o644)
}

// ── 镜像主机拉黑（下载失败换源回报） ────────────────────────────────────

func (m *Manager) blockUpdateMirror(host string) {
	m.updateMirrorBlockMu.Lock()
	defer m.updateMirrorBlockMu.Unlock()
	if m.updateMirrorBlocked == nil {
		m.updateMirrorBlocked = map[string]time.Time{}
	}
	m.updateMirrorBlocked[strings.ToLower(host)] = time.Now().Add(updateMirrorBlockTTL)
}

func (m *Manager) isUpdateMirrorBlockedLocked(host string) bool {
	until, ok := m.updateMirrorBlocked[strings.ToLower(host)]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(m.updateMirrorBlocked, strings.ToLower(host))
		return false
	}
	return true
}

// filterBlockedURLs 剔除主机在 blocked 判定中的候选 URL（纯函数，便于测试）。
func filterBlockedURLs(urls []string, blocked func(host string) bool) []string {
	if blocked == nil {
		return urls
	}
	kept := make([]string, 0, len(urls))
	for _, u := range urls {
		if h, err := updateMirrorHost(u); err == nil && blocked(h) {
			continue
		}
		kept = append(kept, u)
	}
	return kept
}

// rankReachableFn 包一层主机过滤的排序函数：剔除拉黑期内的镜像主机候选。
// 全部被拉黑时 ordered 为空 → 保留官方 GitHub 地址（安全兜底）。
func (m *Manager) rankReachableFn() manifestRank {
	return func(ctx context.Context, urls []string) []string {
		m.updateMirrorBlockMu.Lock()
		filtered := urls
		if len(m.updateMirrorBlocked) > 0 {
			filtered = filterBlockedURLs(urls, m.isUpdateMirrorBlockedLocked)
		}
		m.updateMirrorBlockMu.Unlock()
		return rankReachable(ctx, filtered)
	}
}

// rewriteManifestURLs 管理器视角的改写：候选排序剔除拉黑主机，并回报下发主机。
func (m *Manager) rewriteManifestURLs(ctx context.Context, raw []byte, target, arch string) ([]byte, string, error) {
	return rewriteManifestURLsFiltered(ctx, raw, target, arch, m.rankReachableFn())
}

// fetchManifest 取 latest.json：**优先 GitHub 直连**，失败才退回镜像。
//
// 为什么不优先走镜像：镜像会缓存清单（实测发布 2.0.12 后仍返回 2.0.11），
// 而清单只有几 KB，直连代价很小。镜像只用来改写**安装包**地址。
//
// v2.2.1：直连首试改用 updateManifestDirectTimeout（4s）——github.com 被连接
// 黑洞的机器上 TCP 握手要拖满 10s 才被放弃，整条冷路径因此逼近壳的 30s 预算。
func fetchManifest(ctx context.Context) ([]byte, string, error) {
	dctx, cancel := context.WithTimeout(ctx, updateManifestDirectTimeout)
	body, err := httpGetLimited(dctx, updateManifestURL, 1<<20)
	cancel()
	if err == nil && json.Valid(body) {
		return body, updateManifestURL, nil
	}
	// 直连拿不到（被墙/超时）：退回镜像，但宁可失败也不让壳拿到过期清单。
	return fetchFirstReachable(ctx, updateManifestCandidates())
}

// updateManifestCandidates 清单地址的候选：各镜像 + GitHub 直连兜底。
func updateManifestCandidates() []string {
	out := make([]string, 0, len(updateMirrorTable)+1)
	for _, mirror := range updateMirrorTable {
		if url, ok := buildMirrorURL(mirror.prefix, updateManifestURL); ok {
			out = append(out, url)
		}
	}
	out = append(out, updateManifestURL)
	return out
}

// buildMirrorURL 把官方 github.com 地址套到镜像前缀上。
func buildMirrorURL(prefix, canonical string) (string, bool) {
	rest, ok := strings.CutPrefix(canonical, "https://github.com")
	if !ok || !strings.HasSuffix(prefix, "github.com") {
		return "", false
	}
	return prefix + rest, true
}

// fetchFirstReachable 并发探测候选并按延迟排序，逐个拉取直到拿到合法 JSON。
func fetchFirstReachable(ctx context.Context, candidates []string) ([]byte, string, error) {
	ordered := rankReachable(ctx, candidates)
	var lastErr error
	for _, url := range ordered {
		body, err := httpGetLimited(ctx, url, 1<<20)
		if err != nil {
			lastErr = err
			continue
		}
		if !json.Valid(body) {
			lastErr = fmt.Errorf("%s: 返回的不是 JSON", url)
			continue
		}
		return body, url, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的清单来源")
	}
	return nil, "", lastErr
}

// rankReachable 并发探测（Range 0-0），返回「能连上的按延迟升序 + 连不上的」。
// 输入最后一个元素约定是官方直连，永远保留在结果尾部兜底。
func rankReachable(ctx context.Context, urls []string) []string {
	if len(urls) == 0 {
		return nil
	}
	type probe struct {
		idx     int
		latency time.Duration
		ok      bool
	}
	client := &http.Client{Timeout: updateProbeTimeout}
	results := make([]probe, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			results[i] = probe{idx: i}
			started := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				return
			}
			// 只要首字节：拿到响应头就断开，不拉整个安装包。
			req.Header.Set("Range", "bytes=0-0")
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
				return
			}
			results[i] = probe{idx: i, latency: time.Since(started), ok: true}
		}(i, u)
	}
	wg.Wait()

	reachable := make([]probe, 0, len(results))
	unreachable := make([]probe, 0, len(results))
	for _, p := range results {
		if p.ok {
			reachable = append(reachable, p)
		} else {
			unreachable = append(unreachable, p)
		}
	}
	sort.Slice(reachable, func(i, j int) bool { return reachable[i].latency < reachable[j].latency })
	ordered := make([]string, 0, len(urls))
	for _, p := range reachable {
		ordered = append(ordered, urls[p.idx])
	}
	// 探测超时≠一定下不动：把剩余候选按原顺序（镜像在前、官方直连在后）追加。
	for _, p := range unreachable {
		ordered = append(ordered, urls[p.idx])
	}
	return ordered
}

// manifestRank 是可注入的排序函数，测试里替换成确定性实现。
type manifestRank func(ctx context.Context, urls []string) []string

// manifestFetch 是可注入的冷路径拉取函数（签名同 fetchRewriteManifest），
// 测试里替换成确定性实现，避免单测打真实网络。
type manifestFetch func(ctx context.Context, target, arch string) ([]byte, error)

// rewriteManifestURLs 把清单里目标平台的 url 换成最快镜像。
//
// 只改 `platforms[*].url`，version / notes / pub_date / signature 原样保留；
// 目标平台没匹配到或没有可用镜像时保持 GitHub 原地址。没带 target/arch
// 时直接原样返回（避免一次请求探测几十个源）。
func rewriteManifestURLs(ctx context.Context, raw []byte, target, arch string, rank manifestRank) ([]byte, error) {
	body, _, err := rewriteManifestURLsFiltered(ctx, raw, target, arch, rank)
	return body, err
}

// rewriteManifestURLsFiltered 同 rewriteManifestURLs，并额外回报本次实际下发的
// 安装包镜像主机（未改写／保持官方地址时为空），供下载失败后按主机拉黑换源。
//
// 候选排序交给注入的 rank（可能是 m.rankReachableFn(true)，剔除拉黑主机），
// 因此「rank 返回空」= 全部候选被过滤掉，此时保留官方 GitHub 地址。
func rewriteManifestURLsFiltered(ctx context.Context, raw []byte, target, arch string, rank manifestRank) ([]byte, string, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", fmt.Errorf("清单不是合法 JSON: %w", err)
	}
	platforms, ok := doc["platforms"].(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("清单缺少 platforms")
	}
	wanted := ""
	if target != "" && arch != "" {
		wanted = target + "-" + arch
	}
	if wanted == "" {
		return raw, "", nil
	}
	host := ""
	for key, value := range platforms {
		if key != wanted && !strings.HasPrefix(key, wanted+"-") {
			continue
		}
		entry, ok := value.(map[string]any)
		if !ok {
			continue
		}
		original, _ := entry["url"].(string)
		if original == "" || !strings.HasPrefix(original, "https://github.com/") {
			continue
		}
		candidates := make([]string, 0, len(updateMirrorTable))
		for _, mirror := range updateMirrorTable {
			if u, ok := buildMirrorURL(mirror.prefix, original); ok {
				candidates = append(candidates, u)
			}
		}
		if len(candidates) == 0 {
			continue
		}
		ordered := rank(ctx, candidates)
		if len(ordered) > 0 && ordered[0] != original {
			entry["url"] = ordered[0]
			if h, err := updateMirrorHost(ordered[0]); err == nil {
				host = h
			}
		}
	}
	body, err := json.Marshal(doc)
	return body, host, err
}

// updateMirrorHost 取 URL 的主机名（小写）。镜像 URL = 前缀 + 官方地址，
// 主机即前缀的 authority。
func updateMirrorHost(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	return strings.ToLower(u.Host), nil
}

// httpGetLimited GET 并限制响应体大小（清单只有几 KB）。
func httpGetLimited(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: updateFetchTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// isLoopbackRemote 判断请求是否来自本机（endpoint 只服务桌面壳）。
func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
