// 免费层引擎（40080）托管：opencode2api-win 以独立进程运行，本文件只负责
// 生成配置、启停、健康检查与看门狗。
//
// 为什么是「托管」而不是「内置」：
//   - 引擎是 GPL-3.0 的独立程序（真上游 github.com/jasonxu114514/opencode2api
//     v1.4.7；原分叉 wbi35772/opencode2api-win 已 404），
//     我们以独立进程 + HTTP 通信方式使用（mere aggregation），不链接其代码，
//     因此本项目许可证不受其传染；
//   - 引擎自己实现 OpenCode 免费层的客户端形态伪装、WARP 出口池、会话亲和
//     与两段式 429——这些是本项目**不再自研**的部分。
//
// 运行目录：<dataDir>/runtime/free-tier/
// 引擎会在 config.json 同目录写 models.catalog / rotation / availability 等
// 状态文件，因此必须给它独立可写目录（不能与 dataDir 混用）。
package manager

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// freeTierEngineBinName 引擎可执行文件名（不含平台后缀）。
const freeTierEngineBinName = "opencode2api-win"

// freeTierEnginePortDefault 引擎默认监听端口（统一网关槽位）。
const freeTierEnginePortDefault = 40080

// FreeTierEngineStatus 引擎状态快照（前端契约）。
type FreeTierEngineStatus struct {
	// State: stopped | starting | ready | failed
	State string `json:"state"`
	// Address 引擎 API 基址（如 http://127.0.0.1:40080）。
	Address string `json:"address"`
	// Port 生效端口。
	Port uint16 `json:"port"`
	// Running / Healthy 进程存活 / /healthz 通过。
	Running bool `json:"running"`
	Healthy bool `json:"healthy"`
	// PID 引擎进程 PID（0 = 未运行）。
	PID int `json:"pid"`
	// APIKey 客户端应使用的统一密钥。
	APIKey string `json:"api_key"`
	// Version / Models / Warp 来自引擎 /healthz。
	Version    string `json:"version,omitempty"`
	ModelTotal int    `json:"model_total"`
	ModelShown int    `json:"model_shown"`
	WarpStatus string `json:"warp_status,omitempty"`
	WarpStack  string `json:"warp_stack,omitempty"`
	WarpSize   int    `json:"warp_size"`
	// WarpPoolEffective 管理器按可用注册源计算出的实际池大小（写进引擎的值）。
	// WarpSize 是引擎自己报告的 size，两者在节点池开启时可能不同。
	WarpPoolEffective int `json:"warp_pool_effective,omitempty"`
	WarpPreload       int `json:"warp_preload"`
	WarpStandby       int `json:"warp_standby"`
	WarpActive        int `json:"warp_active"`
	WarpCooling       int `json:"warp_cooling"`
	// 出口池生命周期细分状态（08 补丁起引擎在 /healthz.warp 暴露；旧引擎为
	// 空/零值，面板据此退回原有的粗粒度显示，不能把「字段缺失」当成异常）。
	// WarpState 是 ready/recovering/cooling/unavailable 的池级状态，与
	// WarpStatus（历史 ready/unavailable 就绪门禁契约）并存，互不替代。
	WarpState        string `json:"warp_state,omitempty"`
	WarpRefilling    bool   `json:"warp_refilling,omitempty"`
	WarpPendingRepl  int    `json:"warp_pending_replacements,omitempty"`
	WarpRefillPaused bool   `json:"warp_refill_paused,omitempty"`
	// WarpQuotaPausedUntil 上游匿名额度全局 429 的 Retry-After 截止时间（RFC3339）。
	// 非空且未到期表示引擎已按上游要求暂停注册/重验，到点自动恢复，无需重启。
	WarpQuotaPausedUntil   string `json:"warp_quota_paused_until,omitempty"`
	WarpQuotaPausedSeconds int64  `json:"warp_quota_paused_seconds,omitempty"`
	// EgressMode 当前出口模式："warp"（已 Clash 接管）| "direct"（直连起步）。
	// 面板据此渲染通道 chip；直连模式下 DirectEgressIP 是本机公网出口 IP。
	EgressMode     string `json:"egress_mode,omitempty"`
	DirectEgressIP string `json:"direct_egress_ip,omitempty"`
	// Restarting 管理器正在重启引擎（stop→start→等待健康）。它不是进程状态，
	// 而是「这次重启还没收尾」的标记：面板据此禁用重启按钮，避免用户连点，
	// 也让节点池「应用」触发的重启和工具栏按钮共用同一个状态源。
	Restarting       bool   `json:"restarting"`
	RestartStartedAt string `json:"restart_started_at,omitempty"`
	// WarpSocksUDP 实际下发的 UDP 中继（空 = 直连），用于面板展示来源。
	WarpSocksUDP string `json:"warp_socks_udp,omitempty"`
	// WarpHistory 出口池历史采样（巡检每轮一个点，最多 60 个）。
	WarpHistory []WarpSample `json:"warp_history,omitempty"`
	// WarpRegistrars 每个注册代理的累计成败（引擎 registrar-stats 补丁暴露）。
	// index 与 warp.registration_proxies 顺序一致，也就是节点池槽位顺序。
	WarpRegistrars []WarpRegistrar `json:"warp_registrars,omitempty"`
	// WarpFallback WARP 池空时的自动降级状态（见 freetier_warp_fallback.go）。
	WarpFallback WarpFallbackStatus `json:"warp_fallback"`
	// BinPath / BinExists 引擎二进制位置与是否已安装。
	BinPath   string `json:"bin_path"`
	BinExists bool   `json:"bin_exists"`
	// Error 最近一次失败原因。
	Error string `json:"error,omitempty"`
}

// WarpRegistrar 一个注册代理（节点池槽位）的累计注册结果。
type WarpRegistrar struct {
	Index     int    `json:"index"`
	Proxy     string `json:"proxy"`
	Attempts  int    `json:"attempts"`
	Successes int    `json:"successes"`
	Failures  int    `json:"failures"`
	LastError string `json:"last_error,omitempty"`
	LastAt    string `json:"last_at,omitempty"`
}

// freeTierEngine 引擎托管状态。
type freeTierEngine struct {
	mu          sync.Mutex
	pid         int
	state       string
	lastErr     string
	warpCooling int
	// proxy 是公开网关端口（40080）上的脱敏反代；外部引擎监听内部端口。
	proxyMu sync.Mutex // 串行化 start/stopEngineProxy 全周期；锁顺序 proxyMu → mu
	proxy   *engineProxy
	// restarting / restartAt 标记「重启流程进行中」，供状态接口对外暴露。
	restarting bool
	restartAt  time.Time
}

// FreeTierEngine 返回引擎托管句柄。
func (m *Manager) FreeTierEngine() *freeTierEngine {
	m.depMu.Lock()
	defer m.depMu.Unlock()
	if m.engine == nil {
		m.engine = &freeTierEngine{state: "stopped"}
	}
	return m.engine
}

// managerGatewayPort 引擎端口：优先环境变量 OPCODE2API_GATEWAY_PORT，
// 其次 config.gateway_port，否则默认 40080。
func (m *Manager) managerGatewayPort() uint16 {
	if s := os.Getenv("OPCODE2API_GATEWAY_PORT"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n < 65536 {
			return uint16(n)
		}
	}
	if m != nil {
		if p := m.loadConfig().GatewayPort; p > 0 {
			return p
		}
	}
	return freeTierEnginePortDefault
}

// EngineBinPath 返回引擎二进制完整路径（含平台后缀）。
func (m *Manager) EngineBinPath() string {
	name := freeTierEngineBinName
	if isWindows() {
		name += ".exe"
	}
	return filepath.Join(m.paths.BinDir, name)
}

// engineConfig 引擎 config.json 的生成结构（只声明我们写入的字段；
// 引擎的 DisallowUnknownFields 要求不能出现它不认识的键）。
type engineConfig struct {
	Listen      string            `json:"listen"`
	ServerKeys  []string          `json:"server_keys"`
	Anonymous   bool              `json:"anonymous"`
	Warp        engineWarpConfig  `json:"warp"`
	Proxies     []string          `json:"proxies"`
	ProxyFile   string            `json:"proxyfile"`
	Upstream    engineUpstream    `json:"upstream"`
	Retry       engineRetry       `json:"retry"`
	Models      engineModels      `json:"models"`
	Performance enginePerformance `json:"performance"`
	Logging     engineLogging     `json:"logging"`
	WebUI       engineWebUI       `json:"webui"`
	Prefer      string            `json:"prefer"`
}

type engineWarpConfig struct {
	Enabled    bool   `json:"enabled"`
	PoolSize   int    `json:"pool_size,omitempty"`
	Stack      string `json:"stack,omitempty"`
	SourceIPv6 string `json:"source_ipv6,omitempty"`
	// RegistrationProxies 注册代理轮换（每次注册取下一个）。
	RegistrationProxies []string `json:"registration_proxies,omitempty"`
	// SocksUDP WARP 外层 UDP 的 SOCKS5 中继。
	SocksUDP string `json:"socks_udp,omitempty"`
}

type engineUpstream struct {
	Zen       string `json:"zen"`
	Go        string `json:"go"`
	Anonymous string `json:"anonymous"`
}

type engineRetry struct {
	MaxAttempts    int `json:"max_attempts"`
	TimeoutSeconds int `json:"timeout_seconds"`
}

type engineModels struct {
	RefreshSeconds int `json:"refresh_seconds"`
	// Protocols 模型 ID → 上游协议覆盖（chat / responses / anthropic）。
	//
	// 类型必须是 map[string]string，与引擎一致（internal/config/config.go:158）。
	// 写成 map[string]any 的话，引擎用 map[string]string 反序列化时，
	// 一个非字符串值会让整个 config.json 解析失败 —— 而引擎是
	// DisallowUnknownFields 严格解析，失败即启动不了。
	Protocols map[string]string `json:"protocols"`
	FreeOnly  bool              `json:"free_only"`
	// AnonymousBackoff 匿名通道熔断参数。
	//
	// 2.0.14 起刻意留空（不写这个字段）：引擎在缺省时把阈值置 0 =
	// 「熔断关闭」（gateway.go:148 → anonymousBackoffFromConfig(nil)）。
	//
	// 早先写 6/1/24 的理由是「WARP 不可用时别让匿名尝试拖累 key 请求」，
	// 但 v2.0.9 起免费层不再有 key（见下方 zen_keys 注释），匿名是唯一通道：
	// 熔断 = 把唯一通道按时间锁死 1h→24h，且出口恢复了也不解锁
	// （AllowAttempt 只看到期时间，不看池子健康）。2026-11-25 13:10 的事故
	// 就是熔断后 40 分钟全部 503，而 /healthz 仍报 warp ready。
	// 关掉后失败变成快速且真实的上游/池状态（free_tier_ip_blocked /
	// no ready egress），出口一旦恢复立即可用；出口级冷却账本
	// （warp-state.json）仍然阻止对已烧穿的 /64 反复重试。
	AnonymousBackoff *engineAnonymousBackoff `json:"anonymous_backoff,omitempty"`
}

// engineAnonymousBackoff 匿名通道熔断参数（阈值 + 指数退避时长，单位小时）。
type engineAnonymousBackoff struct {
	Threshold int `json:"threshold,omitempty"`
	BaseHours int `json:"base_hours,omitempty"`
	MaxHours  int `json:"max_hours,omitempty"`
}

// 匿名通道熔断：**已停用**（见 engineModels.AnonymousBackoff 的说明）。
// 保留这三个值只用于契约文档与旧配置读取，不再下发。
const (
	// anonymousBackoffThreshold 旧默认阈值；0 = 关闭（现行行为）。
	anonymousBackoffThreshold = 0
	// anonymousBackoffBaseHours 旧默认首次暂停小时数（不再下发）。
	anonymousBackoffBaseHours = 0
	// anonymousBackoffMaxHours 旧默认暂停上限（不再下发）。
	anonymousBackoffMaxHours = 0
)

type enginePerformance struct {
	MaxIdleConns          int `json:"max_idle_conns"`
	MaxIdleConnsPerHost   int `json:"max_idle_conns_per_host"`
	MaxConnsPerHost       int `json:"max_conns_per_host"`
	IdleConnTimeoutSecond int `json:"idle_conn_timeout_seconds"`
	ConnectTimeoutSeconds int `json:"connect_timeout_seconds"`
	FailureCooldownSecond int `json:"failure_cooldown_seconds"`
	AttemptTimeoutSeconds int `json:"attempt_timeout_seconds"`
	FirstEventTimeoutSec  int `json:"first_event_timeout_seconds"`
	MaxAnonymousExits     int `json:"max_anonymous_exits"`
	FreeTierBlockSeconds  int `json:"free_tier_block_seconds"`
	// MaxAnonymousConcurrency 匿名 lane 并发上限（0 = 不限）。
	MaxAnonymousConcurrency int `json:"max_anonymous_concurrency,omitempty"`
}

type engineLogging struct {
	Level             string `json:"level"`
	RingSize          int    `json:"ring_size"`
	DumpRequestBodies bool   `json:"dump_request_bodies"`
}

type engineWebUI struct {
	Enabled           bool   `json:"enabled"`
	Listen            string `json:"listen"`
	Username          string `json:"username"`
	Password          string `json:"password"`
	SessionTTLMinutes int    `json:"session_ttl_minutes"`
}

// EngineConfigPath 引擎配置文件路径。
func (m *Manager) EngineConfigPath() string {
	return filepath.Join(m.paths.FreeTierEngineDir(), "config.json")
}

// WriteEngineConfig 按当前面板配置生成引擎 config.json。
func (m *Manager) WriteEngineConfig() error {
	data, err := m.buildEngineConfigBytes()
	if err != nil {
		return err
	}
	return writeFileAtomic(m.EngineConfigPath(), data)
}

// buildEngineConfigBytes 生成引擎配置字节（不落盘）。
//
// 单独拆出来是为了让 Start 能在写盘之前算出配置指纹，用它判断端口上
// 那个正在跑的引擎是不是用当前配置启动的（P0 配置漂移修复）。
func (m *Manager) buildEngineConfigBytes() ([]byte, error) {
	cfg := m.loadConfig()
	dir := m.paths.FreeTierEngineDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建引擎目录失败: %w", err)
	}

	// 外部 GPL 引擎监听内部回环端口；公开端口（40080）由本进程的脱敏反代
	// 接管（freetier_proxy.go），这样 40080 与供应商服务（默认 30080，可配置）走同一个 redaction 模块。
	port := m.engineBackendPort()
	// WARP 出口池大小：用户目标值受当前可用注册源数量约束，但**不回写**
	// config。旧实现把 clamp 结果写回 engine_warp_pool_size，导致节点变多后
	// 也无法恢复用户目标（只降不升的棘轮）。
	poolSize := m.effectiveWarpPoolSize(cfg)
	retryMax := cfg.EngineRetryMaxAttempts
	if retryMax <= 0 {
		retryMax = 3
	}
	refreshSec := cfg.EngineModelsRefreshSec
	if refreshSec <= 0 {
		refreshSec = 300
	}
	proxies := m.engineProxies(cfg)
	// 引擎不支持 registration_proxies 时必须丢掉这个键：正式版引擎用
	// DisallowUnknownFields 解析，多一个字段就整份配置加载失败
	// （OpenCode 直接起不来）。详见 enginecaps.go。
	registrationProxies := cfg.EngineWarpRegistrationProxies
	if len(registrationProxies) > 0 && !m.engineSupportsRegistrationProxies() {
		registrationProxies = nil
	}
	// 直连起步（三态阶梯的起点）：未完成 Clash 接管（或用户手动关 WARP）时，
	// 强制 warp.enabled=false 且 proxies=["direct"] —— 忽略用户配的出口代理列表，
	// 匿名流量直接用本机 IP。这样引擎起来快（无 90s 首注册等待）、开箱即用；
	// Clash 接管后本判定变 true，warp/registration_proxies/中继随之生效。
	warpOn := warpModeOn(cfg)
	if !warpOn {
		proxies = []string{"direct"}
		registrationProxies = nil
	}

	ec := engineConfig{
		Listen:     fmt.Sprintf("127.0.0.1:%d", port),
		ServerKeys: []string{effectiveGatewayKey(cfg)},
		// 注意：v2.0.9 起不再写 zen_keys / go_keys——免费层只走匿名通道。
		// Anonymous 决定引擎是否启用匿名（无 key）通道，也就是「WARP 优先」
		// 这档能不能成立。
		//
		// 引擎的路由语义（internal/models/catalog.go:282-291）：只有
		// anonymous=true 才建匿名路由，否则直接建密钥路由 —— 所以配了 key
		// 再把 anonymous 关掉，WARP 出口就完全不参与请求。
		//
		// 引擎的降级语义（internal/gateway/upstream.go:232-257）：匿名路由
		// 先走 doAnonymousUpstream（WARP 出口），失败后 entering preferred key
		// tiers 再按 KeyTiers 顺序打 key。**开 anonymous 不会让 key 白费**，
		// 只会把 key 排到 WARP 之后 —— 这正是 v2.2 要的顺序。
		//
		// 但别把「匿名失败必落 key」说得太满：引擎对**请求级确定性拒绝**
		// （400/422 这类 invalid_request_error，internal/gateway/abuse.go:110-122）
		// 会直接把 4xx 透传给客户端、**不进 key 段** —— 因为这种拒绝换条 lane
		// 也一样会被拒（例：单请求超 tpm 上限的
		// request_exceeds_token_rate_limit，重试无意义）。
		//
		// （旧注释说「配了 key 还留 anonymous=true，引擎仍会优先走匿名通道，
		// 继续 429」——那是引擎更早版本的行为，在当前上游 9964407 已不成立。）
		Anonymous: engineAnonymousEnabled(cfg),
		Warp: engineWarpConfig{
			Enabled:             warpOn,
			PoolSize:            poolSize,
			Stack:               engineWarpStack(cfg),
			SourceIPv6:          cfg.EngineWarpSourceIPv6,
			RegistrationProxies: registrationProxies,
			// 手动中继 vs 节点池中继的优先级见 effectiveSocksUDP；
			// 直连起步时中继无意义（没有 WARP 隧道），必须为空。
			SocksUDP: warpOnIf(warpOn, effectiveSocksUDP(cfg, m.nodePoolOn(cfg))),
		},
		Proxies:   proxies,
		ProxyFile: "",
		Upstream: engineUpstream{
			Zen:       "https://opencode.ai/zen",
			Go:        "https://opencode.ai/zen/go",
			Anonymous: "https://opencode.ai/inference",
		},
		Retry: engineRetry{MaxAttempts: retryMax, TimeoutSeconds: 300},
		Models: engineModels{
			RefreshSeconds: refreshSec,
			Protocols:      map[string]string{},
			// FreeOnly 只暴露/路由免费模型（面板「只使用免费模型」勾选）。
			//
			// 引擎的 free_only 语义（internal/models/catalog.go:158）：
			// 路由入口一律拒绝非免费模型，/v1/models 与轮换别名由 routes 派生，
			// 因此也一并隐藏 —— 三条路径口径一致。
			//
			// 「免费」判定（pricing.go:256 Decide）：模型 ID 含 "free"，
			// 或元数据显示 input/output 成本均为 0 且未废弃。
			FreeOnly: engineFreeOnly(cfg),
			// 匿名通道熔断：不再下发（nil = 引擎关闭熔断）。
			// 免费层没有 key，匿名是唯一通道，熔断只会把整条链路按时间锁死；
			// 详见 engineModels.AnonymousBackoff 的说明。
			AnonymousBackoff: nil,
		},
		Performance: enginePerformance{
			MaxIdleConns:            2048,
			MaxIdleConnsPerHost:     256,
			MaxConnsPerHost:         0,
			IdleConnTimeoutSecond:   120,
			ConnectTimeoutSeconds:   5,
			FailureCooldownSecond:   15,
			AttemptTimeoutSeconds:   cfg.EngineAttemptTimeoutSec,
			FirstEventTimeoutSec:    cfg.EngineFirstEventTimeoutSec,
			MaxAnonymousExits:       8,
			FreeTierBlockSeconds:    900,
			MaxAnonymousConcurrency: m.effectiveAnonymousConcurrency(cfg),
		},
		Logging: engineLogging{Level: "info", RingSize: 2000, DumpRequestBodies: false},
		// 引擎自带 WebUI 关闭：管理面板统一在 40000。
		WebUI:  engineWebUI{Enabled: false, Listen: "127.0.0.1:0", SessionTTLMinutes: 60},
		Prefer: "go",
	}

	return json.MarshalIndent(ec, "", "  ")
}

// Start 启动引擎（幂等：已在运行则直接返回）。
//
// 重要：锁只保护状态字段，**长等待（waitForPort 最长 95s）必须在锁外做**。
// 早先整个函数 defer Unlock，导致重启期间任何 FreeTierEngineStatus() 调用
// 都排队等满 95s，前端表现为「点勾选框后转圈一分半」甚至请求超时。
func (m *Manager) StartFreeTierEngine(runner Runner) error {
	e := m.FreeTierEngine()
	setState := func(state, lastErr string, pid int) {
		e.mu.Lock()
		e.state = state
		e.lastErr = lastErr
		if pid >= 0 {
			e.pid = pid
		}
		e.mu.Unlock()
	}

	publicPort := m.managerGatewayPort()
	port := m.engineBackendPort()

	// 升级兼容：旧版本把外部引擎直接绑在公开端口（40080）。若它还在跑，
	// 先按 /healthz 身份确认并停掉，脱敏反代才能接管公开端口。
	if !m.engineProxyRunning() {
		if _, err := m.stopLegacyPublicEngine(publicPort, runner); err != nil {
			msg := fmt.Sprintf("公开端口 %d 被旧引擎占用且无法停止: %v", publicPort, err)
			setState("failed", msg, -1)
			return fmt.Errorf("%s", msg)
		}
	}

	// P0：端口活着不等于「配置已生效」。先用配置指纹判断端口上那个进程
	// 是不是用当前配置启动的；无法证明就重启它——否则「改配置 / 点重启」
	// 都是空操作（2026-11-11 的孤儿事故：进程从 11-06 起没加载过新配置）。
	desired, buildErr := m.buildEngineConfigBytes()
	if buildErr != nil {
		setState("failed", buildErr.Error(), -1)
		return buildErr
	}
	desiredFP := engineConfigFingerprint(desired)

	portAlive := probePort(port, 300*time.Millisecond)
	ownerPID := 0
	if portAlive {
		ownerPID, _ = m.enginePidByPort(port)
	}
	applied, appliedOK := m.readEngineApplied()
	switch decideEngineStart(portAlive, ownerPID, applied, appliedOK, desiredFP) {
	case engineReuseRunning:
		if err := m.startEngineProxyWithRunner(runner); err != nil {
			setState("failed", err.Error(), -1)
			return err
		}
		setState("ready", "", ownerPID)
		return nil
	case engineRestartStale:
		slog.Warn("engine holds a stale config; restarting it",
			"port", port, "pid", ownerPID,
			"applied_fingerprint", shortFP(applied.Fingerprint),
			"desired_fingerprint", shortFP(desiredFP))
		m.stopEngineProxy()
		if err := m.stopEngineByPort(port, ownerPID, runner); err != nil {
			msg := "端口已被占用且无法确认是本项目引擎: " + err.Error()
			setState("failed", msg, -1)
			return fmt.Errorf("%s", msg)
		}
	}

	binPath := m.EngineBinPath()
	if _, err := os.Stat(binPath); err != nil {
		msg := "引擎未安装: " + binPath
		setState("failed", msg, -1)
		return fmt.Errorf("%s", msg)
	}
	if err := writeFileAtomic(m.EngineConfigPath(), desired); err != nil {
		setState("failed", err.Error(), -1)
		return err
	}
	// 先绑定公开端口并启动脱敏反代；若公开端口被其它程序占用，直接失败，
	// 不去拉起一个客户端根本连不上的引擎。
	if err := m.startEngineProxyWithRunner(runner); err != nil {
		setState("failed", err.Error(), -1)
		return err
	}

	setState("starting", "", -1)
	dir := m.paths.FreeTierEngineDir()
	pid, err := runner.Start(ExecSpec{
		Bin:      binPath,
		Args:     []string{"-config", m.EngineConfigPath()},
		Dir:      dir,
		LogOut:   filepath.Join(dir, "stdout.log"),
		LogErr:   filepath.Join(dir, "stderr.log"),
		NoWindow: true,
		Env:      traceEnvKV(),
	})
	if err != nil {
		m.stopEngineProxy()
		setState("failed", err.Error(), -1)
		return err
	}
	// pid 先落库：这样等待期间状态接口也能看到进程已在跑
	setState("starting", "", pid)

	// 指纹与 pid 一起落盘：下次 Start 只有「指纹一致 + pid 一致」才复用。
	// 必须落盘，否则管理器重启后又会把旧进程当成就绪（漂移死锁）。
	if err := m.writeEngineApplied(engineApplied{
		Fingerprint: desiredFP,
		PID:         pid,
		At:          time.Now().Format(time.RFC3339),
	}); err != nil {
		slog.Warn("write engine applied marker failed", "error", err)
	}

	// WARP 生效时引擎会先完成首次出口注册再监听端口（上游最长 90s），
	// 因此等待窗口要覆盖这段：否则会误判「启动超时」并把状态打成 failed。
	// 判定用 warpModeOn（接管且未手动关），不是单独的 engineWarpEnabled：
	// 直连起步模式下 engineWarpEnabled 默认仍为 true，但写出的配置 warp.enabled
	// =false、无首注册等待，必须走 20s 快窗口，否则直连启动会被误判 slow。
	warpActive := warpModeOn(m.loadConfig())
	waitTimeout := 20 * time.Second
	if warpActive {
		waitTimeout = 95 * time.Second
	}
	if err := waitForPort(port, waitTimeout); err != nil {
		// 仍在启动（WARP 注册未完成）：保持 starting，让面板/看门狗继续观察，
		// 不返回错误——引擎稍后会自行监听。
		if warpActive {
			setState("starting", "等待 WARP 首次出口注册", -1)
			return nil
		}
		m.stopEngineProxy()
		setState("failed", "引擎启动超时: "+err.Error(), -1)
		return err
	}
	setState("ready", "", -1)
	return nil
}

// Stop 停止引擎。
//
// 锁只保护状态字段的读写，**不在锁内做等待** —— 早先 defer Unlock + 锁内
// waitPortClosed（最长 5s）会让并发的 FreeTierEngineStatus() 一起阻塞，
// 表现为面板状态接口卡住、异步重启也「点了没反应」。
func (m *Manager) StopFreeTierEngine(runner Runner) error {
	e := m.FreeTierEngine()
	e.mu.Lock()
	pid := e.pid
	e.pid = 0
	e.state = "stopping"
	e.mu.Unlock()

	publicPort := m.managerGatewayPort()
	port := m.engineBackendPort()
	// 先关公开端口上的脱敏反代，再停引擎。
	m.stopEngineProxy()
	// pid 未跟踪时按内部端口认领；升级前的旧引擎可能仍绑在公开端口。
	if pid <= 0 {
		if owner, ok := m.enginePidByPort(port); ok {
			pid = owner
			slog.Warn("engine pid was untracked; claimed by port", "port", port, "pid", pid)
		} else if owner, ok := m.enginePidByPort(publicPort); ok {
			pid = owner
			slog.Warn("legacy engine pid was untracked; claimed by public port", "port", publicPort, "pid", pid)
		}
	}
	if pid > 0 {
		_ = runner.Kill(pid)
	}
	err := waitPortClosed(port, 5*time.Second)
	if err != nil {
		// 二次收口：端口仍未释放时再认领一次（stop/start 竞态）。
		if owner, ok := m.enginePidByPort(port); ok && owner != pid {
			_ = runner.Kill(owner)
			err = waitPortClosed(port, 3*time.Second)
		}
	}
	// 旧版引擎若还占着公开端口，也一并确认停止（只认 /healthz 属于本项目的进程）。
	if owner, ok := m.enginePidByPort(publicPort); ok && owner != pid {
		_ = runner.Kill(owner)
		_ = waitPortClosed(publicPort, 3*time.Second)
	}
	m.clearEngineApplied()
	e.mu.Lock()
	if err != nil {
		e.lastErr = err.Error()
	}
	e.state = "stopped"
	e.mu.Unlock()
	return nil
}

// Restart 重启引擎。
//
// restarting 标记覆盖整个 stop→start→等待健康 的过程：节点池「应用」、看门狗、
// 工具栏按钮都会走到这里，面板只需要看这一个字段就知道「现在别点重启」。
func (m *Manager) RestartFreeTierEngine(runner Runner) error {
	e := m.FreeTierEngine()
	e.mu.Lock()
	e.restarting = true
	e.restartAt = time.Now()
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.restarting = false
		e.restartAt = time.Time{}
		e.mu.Unlock()
	}()
	_ = m.StopFreeTierEngine(runner)
	return m.StartFreeTierEngine(runner)
}

// Watchdog 每 30s 检查引擎存活与健康，异常则重启。
//
// 除了「端口不通」这种硬故障，还处理一种功能性故障：引擎活着、端口在听，但 WARP
// 池 0 出口 —— 此时引擎会把 key 请求也判成必须走 WARP 并直接 503（见
// freetier_warp_fallback.go 顶部说明）。连续多轮观测到就自动降级为直连。
func (m *Manager) WatchdogFreeTierEngine(runner Runner) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		cfg := m.loadConfig()
		if !engineEnabled(cfg) {
			continue
		}
		// 尊重用户在面板上的显式停止：state=stopped 时不自动拉起
		// （直连起步模式下引擎常态运行，这条守卫避免「停止」按钮被看门狗架空）。
		eng := m.FreeTierEngine()
		eng.mu.Lock()
		userStopped := eng.state == "stopped"
		eng.mu.Unlock()
		if userStopped {
			continue
		}
		publicPort := m.managerGatewayPort()
		port := m.engineBackendPort()
		if !probePort(port, 2*time.Second) {
			// 先显式关掉公开端口反代再重启引擎，避免重启窗口里残留旧反代或并发补拉。
			m.stopEngineProxy()
			_ = m.RestartFreeTierEngine(runner)
			continue
		}
		// 引擎活着，但公开端口上的脱敏反代可能没起来/挂了：补拉起来。
		if !m.engineProxyRunning() || !probePort(publicPort, 2*time.Second) {
			m.stopEngineProxy()
			if err := m.startEngineProxyWithRunner(runner); err != nil {
				slog.Warn("free-tier redaction proxy unavailable", "port", publicPort, "error", err)
			}
		}
		// 内部端口活着：再查一次 /healthz，判断是不是「WARP 池空导致 key 全废」。
		if health, ok := fetchEngineHealth(port); ok {
			if m.maybeAutoFallbackWarp(runner, health) {
				slog.Warn("WARP pool has no usable egress; auto-fallback to direct so keys stay usable",
					"active", health.Active, "cooling", health.Cooling, "status", health.Status)
			}
		}
	}
}

// Status 返回引擎状态（读进程 + /healthz）。
func (m *Manager) FreeTierEngineStatus() FreeTierEngineStatus {
	e := m.FreeTierEngine()
	e.mu.Lock()
	pid, state, lastErr := e.pid, e.state, e.lastErr
	restarting, restartAt, warpCooling := e.restarting, e.restartAt, e.warpCooling
	e.mu.Unlock()

	cfg := m.loadConfig()
	port := m.managerGatewayPort()
	enginePort := m.engineBackendPort()
	st := FreeTierEngineStatus{
		State:             state,
		Address:           fmt.Sprintf("http://127.0.0.1:%d/v1", port),
		Port:              port,
		PID:               pid,
		APIKey:            effectiveGatewayKey(cfg),
		BinPath:           m.EngineBinPath(),
		Error:             lastErr,
		WarpCooling:       warpCooling,
		WarpPoolEffective: m.effectiveWarpPoolSize(cfg),
		WarpSocksUDP:      effectiveSocksUDP(cfg, m.nodePoolOn(cfg)),
		WarpHistory:       m.WarpHistory(),
		Restarting:        restarting,
		WarpFallback:      m.WarpFallbackStatusOf(),
		EgressMode:        egressMode(cfg),
	}
	if !warpModeOn(cfg) {
		st.DirectEgressIP = m.directEgressForStatus()
	}
	if restarting && !restartAt.IsZero() {
		st.RestartStartedAt = restartAt.Format(time.RFC3339)
	}
	if _, err := os.Stat(st.BinPath); err == nil {
		st.BinExists = true
	}

	// /healthz 探活先查引擎内部端口；公开端口是脱敏反代，反代状态在下面单独确认。
	// 200 与 503 都解析 body：503 degraded 仍带完整状态（模型数、warp 不可用原因），
	// 旧实现非 200 直接 return，面板因此显示「模型 0/0 / 引擎未运行」。
	status, body, err := httpGetJSON(enginePort, "/healthz", 3*time.Second, "")
	if err != nil || (status != 200 && status != 503) {
		st.Running = probePort(enginePort, time.Second)
		if st.State == "ready" && !st.Running {
			st.State = "failed"
		}
		return st
	}
	st.Running = true
	st.Healthy = status == 200
	st.State = "ready"
	if status == 503 {
		st.State = "degraded"
	}
	proxyOK := true
	if !m.engineProxyRunning() || !probePort(port, 500*time.Millisecond) {
		// Running 表示客户端实际可用的公开服务在运行；反代挂了就不能报 Running=true。
		proxyOK = false
		st.Running = false
		st.Healthy = false
		st.State = "failed"
		if st.Error == "" {
			st.Error = fmt.Sprintf("公开端口 %d 的脱敏反代未运行", port)
		}
	}

	var hz struct {
		Status  string   `json:"status"`
		Ready   bool     `json:"ready"`
		Version string   `json:"version"`
		Issues  []string `json:"issues"`
		Models  struct {
			Total   int `json:"total"`
			Exposed int `json:"exposed"`
		} `json:"models"`
		Warp *struct {
			Status       string          `json:"status"`
			Stack        string          `json:"stack"`
			Size         int             `json:"size"`
			Preload      int             `json:"preload"`
			Standby      int             `json:"standby"`
			Active       int             `json:"active"`
			Cooling      int             `json:"cooling"`
			State        string          `json:"state"`
			Refilling    bool            `json:"refilling"`
			PendingRepl  int             `json:"pending_replacements"`
			RefillPaused bool            `json:"refill_paused"`
			Registrars   []WarpRegistrar `json:"registrars"`
			LastError    string          `json:"last_error"`
			// 兼容引擎输出的 UTC（无时区偏移的小数秒或标准 RFC3339），统一用 string 接收再归一化。
			QuotaPausedUntil string `json:"quota_paused_until"`
			QuotaPausedSecs  int64  `json:"quota_paused_seconds"`
		} `json:"warp"`
	}
	if json.Unmarshal(body, &hz) != nil {
		if status == 503 && proxyOK {
			st.Healthy = false
			st.State = "degraded"
			if st.Error == "" {
				st.Error = "引擎健康检查返回 503（响应无法解析）"
			}
		}
		return st
	}
	st.Version = hz.Version
	st.ModelTotal = hz.Models.Total
	st.ModelShown = hz.Models.Exposed
	if status == 503 && proxyOK {
		st.Healthy = false
		st.State = "degraded"
		if st.Error == "" {
			if hz.Warp != nil && hz.Warp.LastError != "" {
				st.Error = hz.Warp.LastError
			} else if len(hz.Issues) > 0 {
				st.Error = strings.Join(hz.Issues, ", ")
			}
		}
	}
	if hz.Warp != nil {
		st.WarpStatus = hz.Warp.Status
		st.WarpStack = hz.Warp.Stack
		st.WarpSize = hz.Warp.Size
		st.WarpPreload = hz.Warp.Preload
		st.WarpStandby = hz.Warp.Standby
		st.WarpActive = hz.Warp.Active
		st.WarpCooling = hz.Warp.Cooling
		st.WarpRegistrars = hz.Warp.Registrars
		st.WarpState = hz.Warp.State
		st.WarpRefilling = hz.Warp.Refilling
		st.WarpPendingRepl = hz.Warp.PendingRepl
		st.WarpRefillPaused = hz.Warp.RefillPaused
		if hz.Warp.QuotaPausedUntil != "" {
			if t, err := time.Parse(time.RFC3339Nano, hz.Warp.QuotaPausedUntil); err == nil && t.After(time.Now()) {
				st.WarpQuotaPausedUntil = t.UTC().Format(time.RFC3339)
				st.WarpQuotaPausedSeconds = int64(time.Until(t).Seconds())
			}
		} else if hz.Warp.QuotaPausedSecs > 0 {
			st.WarpQuotaPausedUntil = time.Now().Add(time.Duration(hz.Warp.QuotaPausedSecs) * time.Second).UTC().Format(time.RFC3339)
			st.WarpQuotaPausedSeconds = hz.Warp.QuotaPausedSecs
		}
		if hz.Warp.LastError != "" && st.Error == "" {
			st.Error = hz.Warp.LastError
		}
		e.mu.Lock()
		e.warpCooling = hz.Warp.Cooling
		e.mu.Unlock()
	} else if warpModeOn(cfg) {
		// 旧引擎在 WARP 初始化失败时省略 warp 字段；配置要求 WARP 却拿不到
		// 状态时不能静默显示成健康：标 unavailable 并给出原因。
		st.WarpState = "unavailable"
		st.WarpStatus = "unavailable"
		if st.Error == "" {
			st.Error = "引擎未上报 WARP 状态（可能未初始化）"
		}
		st.WarpCooling = m.WarpCooldown().Cooling
	}
	return st
}

// waitPortClosed 等待端口不再监听（或超时）。
func waitPortClosed(port uint16, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !probePort(port, 300*time.Millisecond) {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("端口 %d 未在 %v 内释放", port, timeout)
}

// defaultWarpPoolSize 未配置时的出口池大小。
//
// 额度主要绑 session id，而不是出口 IP（见引擎 sessions.go：同一对话耗尽后
// 换任何新出口都仍 429，反而把整池烧掉 24h）。所以出口多不等于额度多，
// 盲目开大只会拖慢启动（每个出口注册 10~90s）并加速冷却消耗。
// v2.0.9 起没有 key 兜底，出口池是唯一的旋钮，但起点仍要小：不够时由面板调大。
const defaultWarpPoolSize = 4

// engineAnonymousEnabled 引擎匿名通道开关。
//
// v2.0.9 起免费层不再有 key，匿名通道是**唯一**通道，所以恒为 true。
// 保留函数是为了单一出口，便于将来若有需要再加回分档。
//
// 注意：WARP 开关本身（engine_warp_enabled）与本函数正交。开匿名通道但
// 关掉 WARP 时，引擎会走「出口代理」列表的匿名通道（不是 WARP）。
func engineAnonymousEnabled(cfg Config) bool {
	return true
}
