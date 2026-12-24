// opencode2api 管理器主进程。
//
// v2.0.0 架构（管理进程 + 三个对外/托管服务）：
//
//	40000  本进程 —— 管理面板 + /api/admin/*（控制面，不代理推理）
//	40080  opencode2api 引擎 —— OpenCode 免费层（独立进程，本进程托管）
//	30080  供应商服务 —— 自定义源 + 插件供应商（本进程托管）
//
// 推理请求走 40080 / 30080；40000 只负责配置、启停、健康、日志与统计。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/6Kmfi6HP/opencode2api/core/manager"
	pluginprovider "github.com/6Kmfi6HP/opencode2api/core/manager/pluginprovider"
	"github.com/6Kmfi6HP/opencode2api/core/redaction"
)

// 构建期注入（-ldflags "-X main.version=..."）。
var (
	version = "dev"
	branch  = ""
	commit  = ""
	date    = ""
)

// providerServiceMode 供应商服务模式：只装配自定义源 + 插件供应商。
var providerServiceMode bool

// noPlugins 禁止本进程启动插件子进程。
var noPlugins bool

func versionString() string {
	return fmt.Sprintf("opencode2api %s (branch=%s, commit=%s, built=%s)", version, branch, commit, date)
}

// frontendDistDir 返回前端构建产物目录（缺失返回空串）。
func frontendDistDir() string {
	exeDir := "."
	if p, e := os.Executable(); e == nil {
		exeDir = filepath.Dir(p)
	}
	candidates := []string{
		filepath.Join(exeDir, "dist"),
		filepath.Join(exeDir, "..", "dist"),
		"dist",
	}
	for _, dir := range candidates {
		if fi, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !fi.IsDir() {
			return dir
		}
	}
	return ""
}

// isTopLevelStatic 顶层静态资源放行判定（public/ 产物）。
func isTopLevelStatic(p string) bool {
	switch p {
	case "/app-icon.png", "/favicon.ico", "/robots.txt":
		return true
	}
	return false
}

func main() {
	// M2 P1-1：父 PID 必须在一切初始化/阻塞之前捕获（第一条语句）。
	// POSIX 上父进程一旦退出，os.Getppid() 会变成 subreaper/init，之后再看护就把
	// init 当父进程、永远不判死（D3 在 POSIX 上漏检）。pluginMgr.Start() 之后再取
	// 会留下「管理面在窗口期死亡」的漏检窗口，因此这里提前捕获并显式传下去。
	startupParentPID := os.Getppid()

	// 子命令：doctor（环境自检）。
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		os.Exit(runDoctor(os.Args[2:]))
	}

	var showVersion bool
	flag.StringVar(&port, "port", "40000", "管理面板端口")
	flag.StringVar(&configPath, "config", "config.json", "配置文件路径")
	flag.StringVar(&adminPassword, "password", "", "管理面板密码（默认空 = 不启用登录验证）")
	flag.BoolVar(&debugMode, "debug", false, "启用调试日志")
	flag.BoolVar(&providerServiceMode, "provider-service", false, "供应商服务模式（只装配自定义源 + 插件供应商）")
	flag.BoolVar(&noPlugins, "no-plugins", false, "不启动插件式供应商子进程")
	flag.BoolVar(&callLogFlag, "call-log", false, "启用调用日志写盘")
	flag.StringVar(&logLevel, "log-level", "info", "日志级别: debug/info/warn/error")
	flag.StringVar(&logFile, "log-file", "", "日志文件路径（留空输出到 stdout）")
	var listenAddr string
	flag.StringVar(&listenAddr, "listen", "", "监听地址（默认 :<port> 全接口）")
	flag.BoolVar(&showVersion, "version", false, "显示版本信息")
	flag.Parse()
	// Normalize the config path once so the provider-service child (different cwd)
	// and this process read the same config.json and redaction.key.
	if abs, err := filepath.Abs(configPath); err == nil {
		configPath = abs
	}

	initLogger()

	if showVersion {
		fmt.Println(versionString())
		return
	}

	// Stable HMAC key for placeholders across restarts; both the manager
	// (preview) and provider service (requests) use the same config folder.
	redaction.SetKeyPath(filepath.Join(filepath.Dir(configPath), "redaction.key"))
	// Shared metadata-only records directory. The manager (40080 proxy) and
	// the provider-service (30080 handlers) append separate daily files here;
	// the manager's records API reads them all.
	recordService := redaction.ServiceFreeTier
	if providerServiceMode {
		recordService = redaction.ServiceProvider
	}
	redaction.ConfigureRecords(filepath.Join(filepath.Dir(configPath), "redaction-records"), recordService)

	cfg := loadConfig(configPath)
	applyConfig(cfg)
	if configStartupRewriteNeeded(configPath) {
		if err := saveConfig(configPath, cfg); err != nil {
			slog.Warn("failed to save config", "path", configPath, "error", err)
		}
	}
	startConfigWatcher(configPath)

	loadTokenStats()
	initCallLog()
	// v2.1：管理进程也必须记录调用日志。
	// 此前只有 -gateway / -provider-service 才开，而 v2.0 之后管理面不再代理推理，
	// 导致「日志页永远空白」。管理面虽然自己不转发请求，但它的日志页要读这份日志，
	// 而且插件/自定义源直连 30080 时管理面也会产生少量记录（鉴权失败、探活等）。
	callLogEnabled = true
	slog.Info("config loaded", "path", configPath)

	globalAgg = newAggregator()
	chatRouterVar = newChatRouter(globalAgg)
	startInitialCatalogRefresh()
	startModelRefresh()

	if providerServiceMode {
		runProviderServiceMode(port, listenAddr, startupParentPID)
		return
	}

	// ---- 管理进程（40000）----
	slog.Info("manager starting", "port", port, "aliases", len(modelAlias))

	managerInst := manager.New("")
	managerInst.SetRunner(manager.NewRealRunner())

	// 供应商服务（30080）：自定义源 + 插件的唯一宿主。
	providerSvc := manager.NewProviderService(managerInst, configPath)
	if err := providerSvc.Start(manager.NewRealRunner()); err != nil {
		slog.Warn("provider service unavailable", "error", err)
	}
	go providerSvc.Watchdog(manager.NewRealRunner())
	defer providerSvc.Close()

	// 节点池：订阅节点 → 本地端口 → 引擎注册代理列表（只服务 OpenCode 免费层）。
	// 必须在引擎之前完成：引擎启动时就读 registration_proxies / socks_udp，
	// 晚写会让它拿到上一轮（可能已失效）的端口。农场启动通常 1~3s；
	// 超时也继续起引擎，避免节点池异常把免费层一起拖死。
	nodePoolReady := make(chan struct{})
	go func() {
		managerInst.AutoStartNodePool()
		close(nodePoolReady)
	}()

	// 免费层引擎（40080）：外部程序，托管启停 + 看门狗。
	// 必须在后台启动：WARP 开启时引擎要等首次出口注册（上游最长 90s）才监听，
	// 同步等待会把管理面板（40000）的监听一起拖后，面板表现为"打不开"。
	engineRunner := manager.NewRealRunner()
	go func() {
		select {
		case <-nodePoolReady:
		case <-time.After(15 * time.Second):
			slog.Warn("node pool autostart timed out; starting engine with the current config")
		}
		// engine_enabled=false 时不要自动拉起引擎：配置注释承诺的是「管理进程
		// 自动拉起引擎并看护」，但这里早先无条件启动 —— 用户手动停了引擎、
		// 重启面板后它又自己起来了（看门狗有判断，启动路径漏了）。
		if v, _ := managerInst.ConfigGet("engine_enabled"); v == "false" {
			slog.Info("engine disabled by config; skip auto start")
			return
		}
		// 三态阶梯：未 Clash 接管时不再跳过自启——引擎以「直连起步」模式
		// 正常拉起（warp.enabled=false、proxies=["direct"]，开箱即用）；
		// 接管后同一路径自动升级为 WARP 优先。engine_enabled 仍是总开关。
		if err := managerInst.StartFreeTierEngine(engineRunner); err != nil {
			slog.Warn("free-tier engine unavailable", "error", err, "hint", "把 opencode2api-win 放到 bin/ 目录")
		} else {
			slog.Info("free-tier engine started")
		}
	}()
	go managerInst.WatchdogFreeTierEngine(engineRunner)
	// 节点池定时巡检：出口不足且槽位里有死节点时重新选源（不重启引擎）。
	go managerInst.WatchNodePoolHealth()
	// Clash 接管：启动时后台恢复一次 + 每 ~5 分钟巡查槽位（不阻断引擎启动）。
	managerInst.AutoStartClashReg()
	go managerInst.WatchClashReg()

	// 更新清单镜像加速：桌面壳的 updater 先取 127.0.0.1:40099，再回退 GitHub。
	// 端口被占或探测失败都不影响主服务（壳会走第二个 endpoint）。
	managerInst.StartUpdateManifestServer()

	// 优雅退出：Ctrl+C / SIGTERM（headless、裸 core 场景）先停节点农场，
	// 否则 mihomo 会变成孤儿继续占着 25001+ 与节点连接。
	// 桌面壳走 Job Object 收尾，不依赖这里。
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		managerInst.StopNodeFarm()
		os.Exit(0)
	}()

	// 调用指标采集：增量消费引擎 stdout，把 request_routed 落成分析用的指标行。
	// 与看门狗一样常驻；指标是旁路，采不到只记 warn，不影响推理。
	go watchCallMetrics(managerInst)

	mux := http.NewServeMux()
	registerHTTPRoutes(mux, managerInst, nil, providerSvc)

	addr := ":" + port
	if listenAddr != "" {
		addr = listenAddr + ":" + port
	}
	slog.Info("listening", "addr", addr)
	if err := http.ListenAndServe(addr, withRecover(mux)); err != nil {
		slog.Error("server terminated", "error", err)
		os.Exit(1)
	}
}

// withRecover 全局 panic 兜底：记录堆栈并返回 500 JSON。
func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("handler panic", "panic", rec, "path", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"internal error: handler panic"}`))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// runProviderServiceMode 供应商服务进程（-provider-service）：
// 只注册模型端点 + 插件管理 API，不装配管理器/实例/引擎。
// parentPID 是 main() 第一条语句捕获的父进程 PID（M2 P1-1），不得在此重新获取。
func runProviderServiceMode(port, listenAddr string, parentPID int) {
	mux := http.NewServeMux()
	// v2.0.0: 插件厂商必须绑定全局引用，否则 syncPlugins 直接 return，
	// 插件供应商永远不会注册进聚合器（表现为 /v1/models 无插件模型）。
	pluginMgr := bindPluginMgr(pluginprovider.New(pluginprovider.Config{
		OnChange:       syncPlugins,
		OnModelRefresh: onPluginModelRefresh,
	}))
	pluginMgr.Start()
	// 退出路径统一闸：所有 Close 经 closePlugins（sync.Once）。Once.Do 对并发调用
	// 会阻塞到首次执行完成——看护 selfExit 与 shutdown 同时到达时，后到者必须等
	// 插件回收结束才 os.Exit，不会打断回收留下半杀状态（复核 P1）。
	var closeOnce sync.Once
	closePlugins := func() { closeOnce.Do(func() { pluginMgr.Close() }) }
	defer closePlugins()

	// M2 T2 —— 父进程自检（缺陷 D3 止血）：管理面被强杀/崩溃后，本进程若存活，
	// 其插件管理器会持续拉起插件、整棵子树沦为孤儿。看护协程每 5s 校验父进程
	// （PID + 启动时间，防 PID 复用；连续 3 次查询失败才判死，保守），父进程消失
	// 则回收全部插件并退出本进程。
	//   - watchCtx 在一切正常退出路径（shutdown 接口、ListenAndServe 返回）取消，
	//     看护不得干扰它们；
	//   - 看护触发的 selfExit 与 shutdown 路径共用 closePlugins 闸：只 Close 一次，
	//     且后到者阻塞等到回收完成再退出（先 Close 杀完全部插件，再 os.Exit）。
	//   - 逃生开关：OPCODE2API_NO_PARENT_WATCH=1 关闭看护（手工独立运行/调试用，
	//     此时本进程脱离管理面生命周期，须自行负责插件回收）。仅精确值 "1" 生效，
	//     "0" / 其它值不关闭（与注释语义一致）。
	watchCtx, cancelWatch := context.WithCancel(context.Background())
	defer cancelWatch()
	selfExit := func() {
		closePlugins()
		os.Exit(0)
	}
	if os.Getenv("OPCODE2API_NO_PARENT_WATCH") == "1" {
		slog.Warn("parent watch disabled by OPCODE2API_NO_PARENT_WATCH")
	} else {
		manager.StartParentWatch(watchCtx, parentPID, selfExit)
	}

	// 本进程是真正服务自定义源的一方：定时目录刷新与活性探测都必须在这里跑，
	// 否则管理面板的 key 冷却/熔断徽标永远停在「全部可用」。
	startModelRefresh()
	startCustomProbeLoop()

	mux.HandleFunc("/v1/chat/completions", loggingMiddleware(apiKeyAuthMiddleware(chatCompletionsHandler)))
	mux.HandleFunc("/v1/responses", loggingMiddleware(apiKeyAuthMiddleware(responsesHandler)))
	mux.HandleFunc("/v1/messages", loggingMiddleware(apiKeyAuthMiddleware(claudeMessagesHandler)))
	mux.HandleFunc("/v1/models", loggingMiddleware(apiKeyAuthMiddleware(listModelsHandler)))
	mux.HandleFunc("/api/reset-stats", loggingMiddleware(apiKeyAuthMiddleware(resetStatsHandler)))
	mux.HandleFunc("/api/clear-call-log", loggingMiddleware(apiKeyAuthMiddleware(clearCallLogHandler)))
	mux.HandleFunc("/api/admin/shutdown", loggingMiddleware(apiKeyAuthMiddleware(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		go func() {
			time.Sleep(100 * time.Millisecond)
			cancelWatch() // 正常退出路径：先停看护，避免与 Close 并发竞争
			closePlugins()
			os.Exit(0)
		}()
	})))
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("/api/admin/plugins", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.ListHandler())))
	mux.HandleFunc("/api/admin/plugins/rescan", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.RescanHandler())))
	mux.HandleFunc("/api/admin/plugins/{id}/config", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.ConfigSaveHandler())))
	mux.HandleFunc("/api/admin/plugins/{id}/toggle", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.ToggleHandler())))
	mux.HandleFunc("/api/admin/plugins/{id}/exposed-models", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.ExposedModelsHandler())))
	mux.HandleFunc("/api/admin/plugins/{id}/refresh-models", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.RefreshModelsHandler())))
	mux.HandleFunc("/api/admin/plugins/{id}/logs", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.LogsHandler())))
	mux.HandleFunc("/api/admin/plugins/{id}", loggingMiddleware(apiKeyAuthMiddleware(pluginMgr.DeleteHandler())))

	addr := ":" + port
	if listenAddr != "" {
		addr = listenAddr + ":" + port
	}
	slog.Info("provider service listening", "addr", addr)
	if err := http.ListenAndServe(addr, withRecover(mux)); err != nil {
		cancelWatch() // 退出路径统一：先停看护
		// 先记日志再 closePlugins：回收期间若看护 selfExit 抢先赢得 once 并
		// os.Exit，日志已落盘/输出，不会因进程退出而丢失。
		slog.Error("provider service terminated", "error", err)
		closePlugins() // 再同步回收插件（os.Exit 不走 defer，必须显式）
		os.Exit(1)
	}
	cancelWatch()
}

func providerServiceStatusHandler(p *manager.ProviderService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.Status())
	}
}

func providerServiceModelsRefreshHandler(p *manager.ProviderService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.ForceRefreshModels())
	}
}

func providerServiceStartHandler(p *manager.ProviderService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := p.Start(manager.NewRealRunner()); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.Status())
	}
}

func providerServiceStopHandler(p *manager.ProviderService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = p.Stop(manager.NewRealRunner())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.Status())
	}
}

// nodePoolStatusHandler 节点池状态。
func nodePoolStatusHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, m.NodePoolStatusOf())
	}
}

// nodePoolImportHandler 导入订阅（URL 或粘贴内容），只保存不启动。
func nodePoolImportHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var req struct {
			URL     string `json:"url"`
			Content string `json:"content"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeErrResp(w, http.StatusBadRequest, "请求体需含 url 或 content")
			return
		}
		cache, bad, err := m.ImportNodePool(req.URL, req.Content)
		if err != nil {
			writeErrResp(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(req.URL) != "" {
			_ = m.ConfigSet("node_pool_subscription_url", req.URL)
		}
		writeJSONResp(w, map[string]any{
			"status": "ok", "node_count": len(cache.Nodes), "bad": bad, "fetched_at": cache.FetchedAt,
		})
	}
}

// nodePoolApplyHandler 保存选中项 → 启动农场 → 同步到引擎。
func nodePoolApplyHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var req struct {
			Selected []string `json:"selected"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeErrResp(w, http.StatusBadRequest, "请求体需含 selected")
			return
		}
		hot, err := m.ApplyNodePool(req.Selected)
		if err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, map[string]any{
			"status": "ok",
			// hot=true：只热重载了 mihomo 槽位映射，引擎没有重启（下一次注册生效）
			"hot":       hot,
			"node_pool": m.NodePoolStatusOf(),
		})
	}
}

// nodePoolStopHandler 停用节点池并回退单代理注册。
func nodePoolStopHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if err := m.DisableNodePool(); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, m.NodePoolStatusOf())
	}
}

// nodePoolRemoveHandler 从缓存里移除节点（或清空），并记入屏蔽名单。
func nodePoolRemoveHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var req struct {
			Fingerprints []string `json:"fingerprints"`
			All          bool     `json:"all"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeErrResp(w, http.StatusBadRequest, "请求体需含 fingerprints 或 all=true")
			return
		}
		removed, remain, err := m.RemoveNodePoolNodes(req.Fingerprints, req.All)
		if err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, map[string]any{
			"status": "ok", "removed": removed, "remain": remain,
			"node_pool": m.NodePoolStatusOf(),
		})
	}
}

// clashRegPreviewHandler 预览 Clash 外部控制里的节点（只读，不改配置）。
func clashRegPreviewHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var req struct {
			URL    string `json:"url"`
			Secret string `json:"secret"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeErrResp(w, http.StatusBadRequest, "请求体需含 url 和 secret")
			return
		}
		writeJSONResp(w, m.ClashRegPreview(req.URL, req.Secret))
	}
}

// clashRegApplyHandler 一键接管：导入节点 → 选优 → 映射 8 槽位 → 同步引擎。
func clashRegApplyHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var req manager.ClashRegApplyRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeErrResp(w, http.StatusBadRequest, "请求体格式不正确")
			return
		}
		res, err := m.ClashRegApply(req)
		if err != nil {
			writeErrResp(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONResp(w, res)
	}
}

// clashRegStopHandler 关闭接管开关（保留现有节点池，不破坏映射）。
func clashRegStopHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrResp(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if err := m.ClashRegStop(); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, m.ClashRegStatusOf())
	}
}

// clashRegStatusHandler 接管状态（开关、最近同步、槽位延迟/存活/失败计数）。
func clashRegStatusHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, m.ClashRegStatusOf())
	}
}

// freeTierEngineHandlers 免费层引擎（40080）状态与启停。
func freeTierEngineStatusHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, m.FreeTierEngineStatus())
	}
}

func freeTierEngineStartHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 三态阶梯：未接管也可启动（直连起步模式），不再 409。
		if err := m.StartFreeTierEngine(manager.NewRealRunner()); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, m.FreeTierEngineStatus())
	}
}

func freeTierEngineStopHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := m.StopFreeTierEngine(manager.NewRealRunner()); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, m.FreeTierEngineStatus())
	}
}

// freeTierDirectProbeHandler 直连起步自检：本机不经任何代理能否访问上游，
// 以及直连出口 IP。引导卡据此告诉用户「直连可用，点直连启动」还是
// 「这台电脑直连不通，必须 Clash 接管」。全程显式绕开系统/环境代理。
func freeTierDirectProbeHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrResp(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		writeJSONResp(w, m.ProbeDirectReachability())
	}
}

// freeTierEngineRestartHandler 重启引擎。
//
// ?async=1 时立刻返回（状态为 starting），重启在后台跑完。
// 为什么需要：开了 WARP 后 StartFreeTierEngine 内部的 waitForPort 最长等 95s
// （首次出口注册），同步等待会让前端按钮转圈一分半 —— 用户点一个勾选框
// 不该付出这个代价。异步模式下前端靠 /free-tier/status 轮询观察进度。
func freeTierEngineRestartHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 三态阶梯：重启对两种模式都可用（直连↔WARP 切换也走这里）。
		async := r.URL.Query().Get("async") == "1"
		if async {
			go func() {
				_ = m.RestartFreeTierEngine(manager.NewRealRunner())
			}()
			// 给 Stop 一点时间把状态切成 starting，前端拿到的就不是旧的 ready
			time.Sleep(150 * time.Millisecond)
			writeJSONResp(w, m.FreeTierEngineStatus())
			return
		}
		if err := m.RestartFreeTierEngine(manager.NewRealRunner()); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, m.FreeTierEngineStatus())
	}
}

func freeTierModelsHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, m.FreeTierModels(r.Context()))
	}
}

// freeTierStabilityHandler 今日稳定性计数与比率。
func freeTierStabilityHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, m.EngineStabilityStatsOf())
	}
}

func freeTierEngineConfigHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := m.WriteEngineConfig(); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, map[string]string{"status": "ok", "path": m.EngineConfigPath()})
	}
}

// freeTierWarpCooldownHandler 查 WARP 出口冷却状态。
//
// 为什么要单独暴露：引擎没在 WARP 模式运行时，/healthz 里压根没有 warp
// 字段（health.go 只在 g.warp != nil 时写它），于是面板的「冷却中」恒为 0，
// 而账本里其实压着几十个已烧掉的出口前缀 —— 用户看不到真正的原因。
func freeTierWarpCooldownHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONResp(w, m.WarpCooldown())
	}
}

// freeTierResetWarpCooldownHandler 清空 WARP 出口冷却状态。
//
// 只清本地出口账本（config.json.warp-state.json），**不影响上游账号额度**。
// 清完需要重启引擎才会重新注册出口（引擎只在启动时读该文件），所以这里
// 不自动重启 —— 重启最长要等 95s（首次出口注册），不该让接口同步等。
func freeTierResetWarpCooldownHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := m.ResetWarpCooldown()
		if err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSONResp(w, map[string]any{"status": "ok", "cleared": st.Cooling})
	}
}

// freeTierRetryWarpHandler 重试 WARP：清除自动降级判定 + 重新打开 WARP 并重启引擎。
//
// 场景：WARP 池空时看门狗会自动降级为直连（否则 key 全废）。用户后来接上了
// 可用 IPv6、或想再试一次时，点面板「重试 WARP」走这里 —— 重新把
// engine_warp_enabled 置 true 并重启引擎，让引擎重新注册出口。
//
// 不清冷却账本：那些 /64 确实被上游拒过，清了也是白清（同一批 /64 大概率还在
// 黑名单周期内）。用户若确认环境已变，可再单独点「重置出口冷却」。
func freeTierRetryWarpHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 重试 WARP 只对已接管的 WARP 模式有意义：未接管时引擎在直连态，
		// 没有 WARP 池可重试，给一句人话引导。
		if !m.ClashRegUnlocked() {
			writeErrResp(w, http.StatusConflict, "当前为直连模式，无需重试 WARP；请先在 OpenCode 页完成 Clash 接管")
			return
		}
		if err := m.ConfigSet("engine_warp_enabled", "true"); err != nil {
			writeErrResp(w, http.StatusInternalServerError, err.Error())
			return
		}
		m.ResetWarpFallback()
		// 重启走异步：首次出口注册最长 90s，不该让按钮转一分半。
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					slog.Error("retry warp: engine restart panic", "panic", rec)
				}
			}()
			if err := m.RestartFreeTierEngine(manager.NewRealRunner()); err != nil {
				slog.Warn("retry warp: engine restart failed", "error", err)
			}
		}()
		writeJSONResp(w, map[string]any{
			"status": "restarting",
			"hint":   "已重新启用 WARP，引擎正在重启并注册出口（最长约 90s）",
		})
	}
}

func writeJSONResp(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErrResp(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// registerHTTPRoutes 注册 40000 管理面全部路由（不代理推理）。
func registerHTTPRoutes(mux *http.ServeMux, managerInst *manager.Manager, pluginMgr *pluginprovider.Manager, providerSvc *manager.ProviderService) {
	mux.HandleFunc("/login", loggingMiddleware(loginHandler))
	mux.HandleFunc("/logout", loggingMiddleware(logoutHandler))
	mux.HandleFunc("/api/reset-stats", loggingMiddleware(apiKeyAuthMiddleware(resetStatsHandler)))
	mux.HandleFunc("/api/clear-call-log", loggingMiddleware(apiKeyAuthMiddleware(clearCallLogHandler)))

	// 管理域基础
	mux.HandleFunc("/api/admin/config", loggingMiddleware(requireAuth(managerInst.ConfigGetHandler())))
	mux.HandleFunc("/api/admin/config/set", loggingMiddleware(requireAuth(managerInst.ConfigSetHandler())))
	mux.HandleFunc("/api/admin/redaction", loggingMiddleware(requireAuth(managerInst.RedactionHandler())))
	mux.HandleFunc("/api/admin/redaction/preview", loggingMiddleware(requireAuth(managerInst.RedactionPreviewHandler())))
	mux.HandleFunc("/api/admin/redaction/records", loggingMiddleware(requireAuth(managerInst.RedactionRecordsHandler())))
	mux.HandleFunc("/api/admin/stats", loggingMiddleware(requireAuth(managerInst.StatsHandler())))
	mux.HandleFunc("/api/admin/stats/by-day", loggingMiddleware(requireAuth(managerInst.StatsByDayHandler())))
	mux.HandleFunc("/api/admin/stats/reset", loggingMiddleware(requireAuth(managerInst.ResetStatsHandler())))
	mux.HandleFunc("/api/admin/call-log", loggingMiddleware(requireAuth(managerInst.CallLogHandler())))
	mux.HandleFunc("/api/admin/call-log/clear", loggingMiddleware(requireAuth(managerInst.ClearCallLogHandler())))
	mux.HandleFunc("/api/admin/call-log/filtered", loggingMiddleware(requireAuth(managerInst.CallLogFilteredHandler())))
	mux.HandleFunc("/api/admin/call-log/aggregate", loggingMiddleware(requireAuth(managerInst.CallLogAggregateHandler())))
	// 阶段 O：OpenCode 引擎通道分布（WARP 匿名 / key），只读现算
	mux.HandleFunc("/api/admin/channel-stats", loggingMiddleware(requireAuth(managerInst.ChannelStatsHandler())))
	// 失败原因分布（厂商 × 错误类别 · 进程内存态，重启清零）
	mux.HandleFunc("/api/admin/fail-stats", loggingMiddleware(requireAuth(failStatsHandler)))
	mux.HandleFunc("/api/logs", loggingMiddleware(requireAuth(managerInst.LogsHandler())))
	mux.HandleFunc("/api/admin/binaries", loggingMiddleware(apiKeyAuthMiddleware(managerInst.BinariesHandler())))
	mux.HandleFunc("/api/admin/port/suggest", loggingMiddleware(requireAuth(managerInst.PortSuggestHandler())))
	mux.HandleFunc("/api/admin/port/check", loggingMiddleware(requireAuth(managerInst.PortCheckHandler())))
	mux.HandleFunc("/api/admin/autostart", loggingMiddleware(requireAuth(managerInst.AutostartGetHandler())))
	mux.HandleFunc("/api/admin/autostart/set", loggingMiddleware(requireAuth(managerInst.AutostartSetHandler())))
	mux.HandleFunc("/api/admin/data/clean", loggingMiddleware(requireAuth(managerInst.DataCleanHandler())))
	mux.HandleFunc("/api/admin/open-url", loggingMiddleware(requireAuth(managerInst.OpenURLHandler())))
	// 残留进程清理（M1）：扫描/清理「其它目录」父进程已退出的插件子进程；
	// 本目录孤儿由插件管理器 reapOrphans 自动回收，不走此端点
	mux.HandleFunc("/api/admin/processes/orphans", loggingMiddleware(requireAuth(managerInst.OrphanScanHandler())))
	mux.HandleFunc("/api/admin/processes/orphans/kill", loggingMiddleware(requireAuth(managerInst.OrphanKillHandler())))
	mux.HandleFunc("/api/config/history", loggingMiddleware(requireAuth(configHistoryHandler)))
	mux.HandleFunc("/api/config/effective", loggingMiddleware(requireAuth(configEffectiveHandler)))

	// 免费层引擎（40080）
	mux.HandleFunc("/api/admin/free-tier/status", loggingMiddleware(requireAuth(freeTierEngineStatusHandler(managerInst))))
	mux.HandleFunc("/api/admin/free-tier/start", loggingMiddleware(requireAuth(freeTierEngineStartHandler(managerInst))))
	mux.HandleFunc("/api/admin/free-tier/stop", loggingMiddleware(requireAuth(freeTierEngineStopHandler(managerInst))))
	mux.HandleFunc("/api/admin/free-tier/restart", loggingMiddleware(requireAuth(freeTierEngineRestartHandler(managerInst))))
	mux.HandleFunc("/api/admin/free-tier/config", loggingMiddleware(requireAuth(freeTierEngineConfigHandler(managerInst))))
	// WARP 出口冷却账本：查 + 清空（清空只动本地账本，不影响账号额度）
	mux.HandleFunc("/api/admin/free-tier/warp-cooldown", loggingMiddleware(requireAuth(freeTierWarpCooldownHandler(managerInst))))
	mux.HandleFunc("/api/admin/free-tier/retry-warp", loggingMiddleware(requireAuth(freeTierRetryWarpHandler(managerInst))))
	mux.HandleFunc("/api/admin/free-tier/reset-warp-cooldown", loggingMiddleware(requireAuth(freeTierResetWarpCooldownHandler(managerInst))))
	// 免费层可用模型清单：合并引擎 /v1/models 与它自写的 availability 探测结果
	mux.HandleFunc("/api/admin/free-tier/models", loggingMiddleware(requireAuth(freeTierModelsHandler(managerInst))))
	// 今日稳定性计数：429 / fallback / 流失败（来自引擎 stdout，增量扫描）
	mux.HandleFunc("/api/admin/free-tier/stability", loggingMiddleware(requireAuth(freeTierStabilityHandler(managerInst))))

	// 手动探测：对引擎发一次最小请求，用真实状态码判定模型可用性
	mux.HandleFunc("/api/admin/free-tier/probe", loggingMiddleware(requireAuth(modelProbeHandler(managerInst))))
	// WARP 注册节点池（订阅 → 本地端口 → registration_proxies）
	mux.HandleFunc("/api/admin/node-pool/status", loggingMiddleware(requireAuth(nodePoolStatusHandler(managerInst))))
	mux.HandleFunc("/api/admin/node-pool/import", loggingMiddleware(requireAuth(nodePoolImportHandler(managerInst))))
	mux.HandleFunc("/api/admin/node-pool/apply", loggingMiddleware(requireAuth(nodePoolApplyHandler(managerInst))))
	mux.HandleFunc("/api/admin/node-pool/stop", loggingMiddleware(requireAuth(nodePoolStopHandler(managerInst))))
	mux.HandleFunc("/api/admin/node-pool/remove", loggingMiddleware(requireAuth(nodePoolRemoveHandler(managerInst))))
	// Clash 外部控制一键接管 WARP 注册源（只读 Clash，不切业务分组）
	mux.HandleFunc("/api/admin/clash-reg/preview", loggingMiddleware(requireAuth(clashRegPreviewHandler(managerInst))))
	mux.HandleFunc("/api/admin/clash-reg/apply", loggingMiddleware(requireAuth(clashRegApplyHandler(managerInst))))
	mux.HandleFunc("/api/admin/clash-reg/stop", loggingMiddleware(requireAuth(clashRegStopHandler(managerInst))))
	mux.HandleFunc("/api/admin/clash-reg/status", loggingMiddleware(requireAuth(clashRegStatusHandler(managerInst))))
	// 直连起步自检：本机能否不经代理访问上游 + 出口 IP（引导卡渲染用）。
	mux.HandleFunc("/api/admin/free-tier/direct-probe", loggingMiddleware(requireAuth(freeTierDirectProbeHandler(managerInst))))
	// 诊断：四服务自检 + 配置/二进制检查
	mux.HandleFunc("/api/admin/diag", loggingMiddleware(requireAuth(diagHandler(managerInst))))
	// 更新清单加速（v2.2.1）：面板「检查更新」后台预热 + 安装包下载失败换源回报。
	// 走面板同源 40000（requireAuth 会话鉴权），与 40099 的壳专用清单服务分开，
	// 避免 WebView 跨源 CORS；Tauri 插件仍只从 40099 取清单。
	mux.HandleFunc("/api/admin/update/manifest/refresh", loggingMiddleware(requireAuth(managerInst.UpdateManifestRefreshHandler())))
	mux.HandleFunc("/api/admin/update/mirror-fail", loggingMiddleware(requireAuth(managerInst.UpdateMirrorFailHandler())))
	// 失败聚合：从调用日志现算「厂商 × 错误码」
	mux.HandleFunc("/api/admin/fail-aggregate", loggingMiddleware(requireAuth(failAggregateHandler(managerInst))))

	// 调用指标分析（v2.0.0 增补）：只读，数据来自 <runtime>/call-metrics/*.jsonl
	mux.HandleFunc("/api/admin/call-metrics/summary", loggingMiddleware(requireAuth(callMetricSummaryHandler(managerInst))))
	mux.HandleFunc("/api/admin/call-metrics/matrix", loggingMiddleware(requireAuth(callMetricMatrixHandler(managerInst))))
	mux.HandleFunc("/api/admin/call-metrics/keys", loggingMiddleware(requireAuth(callMetricKeysHandler(managerInst))))
	mux.HandleFunc("/api/admin/call-metrics/suggestions", loggingMiddleware(requireAuth(callMetricSuggestionsHandler(managerInst))))

	// 自定义模型源
	mux.HandleFunc("/api/admin/custom-providers", loggingMiddleware(requireAuth(customProvidersHandler())))
	mux.HandleFunc("/api/admin/custom-providers/save", loggingMiddleware(requireAuth(customProvidersSaveHandler(managerInst))))
	mux.HandleFunc("/api/admin/custom-providers/test", loggingMiddleware(requireAuth(customProvidersTestHandler())))
	mux.HandleFunc("/api/admin/custom-providers/probe", loggingMiddleware(requireAuth(customProvidersProbeHandler())))
	mux.HandleFunc("/api/admin/custom-providers/reset-keys", loggingMiddleware(requireAuth(customProvidersResetKeysHandler())))
	mux.HandleFunc("/api/admin/custom-providers/keys", loggingMiddleware(requireAuth(customProvidersKeysHandler())))
	mux.HandleFunc("/api/admin/custom-providers/clear", loggingMiddleware(requireAuth(customProvidersClearHandler(managerInst))))

	// 插件式供应商：由供应商服务（30080）唯一托管，管理进程只做反代。
	if pluginMgr != nil {
		mux.HandleFunc("/api/admin/plugins", loggingMiddleware(requireAuth(pluginMgr.ListHandler())))
		mux.HandleFunc("/api/admin/plugins/rescan", loggingMiddleware(requireAuth(pluginMgr.RescanHandler())))
		mux.HandleFunc("/api/admin/plugins/{id}/config", loggingMiddleware(requireAuth(pluginMgr.ConfigSaveHandler())))
		mux.HandleFunc("/api/admin/plugins/{id}/toggle", loggingMiddleware(requireAuth(pluginMgr.ToggleHandler())))
		mux.HandleFunc("/api/admin/plugins/{id}/exposed-models", loggingMiddleware(requireAuth(pluginMgr.ExposedModelsHandler())))
		mux.HandleFunc("/api/admin/plugins/{id}/refresh-models", loggingMiddleware(requireAuth(pluginMgr.RefreshModelsHandler())))
		mux.HandleFunc("/api/admin/plugins/{id}/logs", loggingMiddleware(requireAuth(pluginMgr.LogsHandler())))
		mux.HandleFunc("/api/admin/plugins/{id}", loggingMiddleware(requireAuth(pluginMgr.DeleteHandler())))
	} else if providerSvc != nil {
		proxy := providerSvc.ProxyHandler()
		mux.Handle("/api/admin/plugins", loggingMiddleware(requireAuth(proxy.ServeHTTP)))
		mux.Handle("/api/admin/plugins/", loggingMiddleware(requireAuth(proxy.ServeHTTP)))
	}

	// 供应商服务状态 / 启停
	if providerSvc != nil {
		mux.HandleFunc("/api/admin/provider-service", loggingMiddleware(requireAuth(providerServiceStatusHandler(providerSvc))))
		mux.HandleFunc("/api/admin/provider-service/start", loggingMiddleware(requireAuth(providerServiceStartHandler(providerSvc))))
		mux.HandleFunc("/api/admin/provider-service/stop", loggingMiddleware(requireAuth(providerServiceStopHandler(providerSvc))))
		mux.HandleFunc("/api/admin/provider-service/models/refresh", loggingMiddleware(requireAuth(providerServiceModelsRefreshHandler(providerSvc))))
	}

	mux.HandleFunc("/api/admin/auto-model", loggingMiddleware(requireAuth(managerInst.AutoModelConfigHandler())))

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})

	// 前端静态托管
	if distDir := frontendDistDir(); distDir != "" {
		// 缓存策略（2026-11-20 事故）：此前两者都不发 Cache-Control，WebView2/浏览器会按
		// 启发式规则（Last-Modified 之后经过时长的 10%）长期缓存 index.html。于是升级到
		// 新版本后，外壳仍加载缓存里的旧 bundle —— 表现为「设置页还显示旧版本号」且
		// 「已删除的页面（如 Kilo）还在」。
		//   · /assets/*（文件名带内容 hash）→ 长期强缓存，内容一变文件名就变
		//   · index.html 与顶层静态        → 每次重新校验（304 很便宜）
		assetServer := http.StripPrefix("/assets/", http.FileServer(http.Dir(filepath.Join(distDir, "assets"))))
		mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			assetServer.ServeHTTP(w, r)
		})
		fileServer := http.FileServer(http.Dir(distDir))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			switch {
			case r.URL.Path == "/" || r.URL.Path == "/index.html":
				http.ServeFile(w, r, filepath.Join(distDir, "index.html"))
			case isTopLevelStatic(r.URL.Path):
				fileServer.ServeHTTP(w, r)
			default:
				http.NotFound(w, r)
			}
		})
		slog.Info("frontend dist served", "dir", distDir)
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				http.Error(w, "前端资源缺失：请确保 dist/ 存在（Web/Docker 需打包前端）", http.StatusNotFound)
				return
			}
			http.NotFound(w, r)
		})
	}
}

// runDoctor 环境自检（子命令 doctor）。
func runDoctor(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	_ = fs.Parse(args)

	type check struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail,omitempty"`
	}
	checks := []check{
		{Name: "go_runtime", OK: true, Detail: runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH},
	}
	// 免费层引擎二进制
	binName := "opencode2api-win"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	mgr := manager.New("")
	binPath := mgr.EngineBinPath()
	if fi, err := os.Stat(binPath); err == nil && !fi.IsDir() {
		checks = append(checks, check{Name: "free_tier_engine", OK: true, Detail: binPath})
	} else {
		checks = append(checks, check{Name: "free_tier_engine", OK: false, Detail: "未安装: " + binPath})
	}
	// 配置文件
	if _, err := os.Stat(configPath); err == nil {
		checks = append(checks, check{Name: "config", OK: true, Detail: configPath})
	} else {
		checks = append(checks, check{Name: "config", OK: false, Detail: "缺失: " + configPath})
	}

	if *asJSON {
		data, _ := json.MarshalIndent(checks, "", "  ")
		fmt.Println(string(data))
	} else {
		for _, c := range checks {
			mark := "OK  "
			if !c.OK {
				mark = "FAIL"
			}
			fmt.Printf("[%s] %-20s %s\n", mark, c.Name, c.Detail)
		}
	}
	for _, c := range checks {
		if !c.OK {
			return 1
		}
	}
	return 0
}

// drainAndClose 读完并关闭响应体（复用连接）。
func drainAndClose(r io.ReadCloser) {
	if r == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 1<<20))
	_ = r.Close()
}

// runCommand 执行外部命令并返回合并输出（供调试/诊断使用）。
func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var sb strings.Builder
	cmd.Stdout = &sb
	cmd.Stderr = &sb
	err := cmd.Run()
	return sb.String(), err
}

// scanLines 逐行扫描字符串（供日志解析复用）。
func scanLines(s string, fn func(line string)) {
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		fn(sc.Text())
	}
}
