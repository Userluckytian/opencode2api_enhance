package manager

// Clash 外部控制一键接管 WARP 注册源。
//
// 思路：不新建第二套节点管理层，只把 Clash 里的节点「喂」进现有节点池
// （ImportNodePool → ApplyNodePool → 8 个本地槽位 → engine_warp_registration_proxies），
// 后续注册轮换/冷却跳过仍由引擎和现有 nodefarm 负责。
//
// 只读 Clash 外部控制 REST（/version、/proxies、/configs）：
//   - 绝不调用 PUT /proxies/{group} 之类会切换用户业务流量的接口；
//   - secret 只用于当次请求头，任何返回值/日志/错误都不回显；
//   - URL 只允许本机或局域网，防 SSRF 把 secret 发到公网。
//
// 已知限制（如实告知用户）：mihomo 的 /proxies 出于安全不返回 leaf 节点的
// server/port，所以「只用 /proxies 自动生成注册节点」不可行。apply 依次尝试：
//   1) 请求体里的 subscription_content（用户粘贴的订阅 YAML/base64，最可靠）；
//   2) GET {url}/configs 拿 path，在本机可读时直接读该配置文件；
//   3) runtime 目录里上次缓存的订阅内容（0600）。
// 都拿不到就返回 status=need_subscription，提示用户在弹窗粘贴订阅内容。

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	// clashRegPatrolInterval 自动巡查间隔（分钟级）：只在启用时跑。
	clashRegPatrolInterval = 5 * time.Minute
	// clashRegMaxDelayMs 槽位节点延迟超过这个值视为劣化，触发换源。
	clashRegMaxDelayMs = 3000
	// clashRegHTTPTimeout 访问 Clash 外部控制的单次超时（防止卡死巡查/请求）。
	clashRegHTTPTimeout = 4 * time.Second
)

// ClashRegNode 预览接口里的一个 leaf 节点。
type ClashRegNode struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Server string `json:"server"`
	Port   int    `json:"port"`
	UDP    bool   `json:"udp"`
	IP     string `json:"ip"`
	CF     bool   `json:"cf"`
	Delay  int    `json:"delay"`
	Alive  bool   `json:"alive"`
	// Fingerprint 与订阅节点同规则（proxyFingerprint），供 apply 的 selected 勾选；
	// 未补全到 server 时为空（此时勾选无意义，前端禁用）。
	Fingerprint string `json:"fingerprint,omitempty"`
}

// ClashRegSummary 预览汇总。
type ClashRegSummary struct {
	Total    int `json:"total"`
	UniqueIP int `json:"unique_ip"`
	Valid    int `json:"valid"`
	CF       int `json:"cf"`
}

// ClashRegPreview POST /api/admin/clash-reg/preview 响应。
type ClashRegPreview struct {
	Nodes   []ClashRegNode  `json:"nodes"`
	Summary ClashRegSummary `json:"summary"`
	Error   string          `json:"error,omitempty"`
}

// ClashRegApplyRequest POST /api/admin/clash-reg/apply 请求体。
type ClashRegApplyRequest struct {
	URL                 string `json:"url"`
	Secret              string `json:"secret"`
	Count               int    `json:"count"`
	ExcludeCF           *bool  `json:"exclude_cf"`
	UDPOnly             *bool  `json:"udp_only"`
	Restart             *bool  `json:"restart"`
	SubscriptionContent string `json:"subscription_content"`
	// Selected 用户手动勾选的节点指纹（按勾选顺序优先入槽）。
	// 空 = 自动选源（延迟/过滤/去重）；订阅里已不存在的指纹自动跳过。
	Selected []string `json:"selected"`
}

// ClashRegApplySlot apply 响应里的槽位（port/ip/alive）。
type ClashRegApplySlot struct {
	Port  int    `json:"port"`
	IP    string `json:"ip"`
	Alive bool   `json:"alive"`
}

// ClashRegApplyResult POST /api/admin/clash-reg/apply 响应。
type ClashRegApplyResult struct {
	Status          string              `json:"status"`
	Imported        int                 `json:"imported"`
	Slots           []ClashRegApplySlot `json:"slots"`
	EngineRestarted bool                `json:"engine_restarted"`
	Note            string              `json:"note"`
}

// ClashRegStatusSlot status 响应里的槽位（含延迟与失败计数）。
type ClashRegStatusSlot struct {
	Port  int    `json:"port"`
	IP    string `json:"ip"`
	Delay int    `json:"delay"`
	Alive bool   `json:"alive"`
	Fail  int    `json:"fail"`
}

// ClashRegStatus GET /api/admin/clash-reg/status 响应。
type ClashRegStatus struct {
	Enabled   bool                 `json:"enabled"`
	URLSet    bool                 `json:"url_set"`
	LastSync  string               `json:"last_sync"`
	NodeCount int                  `json:"node_count"`
	Slots     []ClashRegStatusSlot `json:"slots"`
	Warning   string               `json:"warning,omitempty"`
}

// clashProxyRaw Clash /proxies 的单个条目（只取需要的字段）。
type clashProxyRaw struct {
	Type    string `json:"type"`
	UDP     bool   `json:"udp"`
	Alive   *bool  `json:"alive"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
	History []struct {
		Delay int `json:"delay"`
	} `json:"history"`
	Extra map[string]struct {
		History []struct {
			Delay int `json:"delay"`
		} `json:"history"`
	} `json:"extra"`
	// All 分组节点才有；叶子节点没有这个键。
	All json.RawMessage `json:"all"`
}

// clashRegEnabled 开关（未配置默认关闭）。
func clashRegEnabled(cfg Config) bool {
	return cfg.ClashRegEnabled != nil && *cfg.ClashRegEnabled
}

// ErrClashRegRequired 仅用于 retry-warp 这类「只对 WARP 模式有意义」的操作：
// 未接管时拒绝。引擎启动本身不再受此门禁约束（直连起步模式）。
var ErrClashRegRequired = errors.New("需先完成 Clash 接管配置")

// ClashRegUnlocked 是否已启用 Clash 接管（= WARP 模式总开关）。
func (m *Manager) ClashRegUnlocked() bool {
	return clashRegEnabled(m.loadConfig())
}

// warpModeOn 引擎侧 WARP 的生效判定（单一出口）：接管开启 且 用户没手动关 WARP。
// 未接管时为 false —— 生成的引擎配置 warp.enabled=false、proxies=["direct"]，
// 匿名流量直接走本机 IP（「直连起步」）。这就是三态阶梯的起点：
// 直连起步 → 接管后 WARP 优先 → WARP 池空时引擎内部再回落 direct 兜底。
func warpModeOn(cfg Config) bool {
	return clashRegEnabled(cfg) && engineWarpEnabled(cfg)
}

// warpOnIf 在 WARP 关闭时把值清零（中继字符串）。
func warpOnIf(on bool, v string) string {
	if on {
		return v
	}
	return ""
}

// egressMode 状态接口的模式字段："warp" | "direct"。
func egressMode(cfg Config) string {
	if warpModeOn(cfg) {
		return "warp"
	}
	return "direct"
}

// 测试接缝：默认走现有节点池与引擎状态，单测里可替换，避免拉起真实 mihomo/引擎。
var (
	clashRegApplyPool  = func(m *Manager, selected []string) (bool, error) { return m.ApplyNodePool(selected) }
	clashRegRegistrars = func(m *Manager) []WarpRegistrar { return m.FreeTierEngineStatus().WarpRegistrars }
)

// cloudflarePrefixes Cloudflare 常见 IPv4/IPv6 段（netip 前缀匹配）。
var cloudflarePrefixes = []netip.Prefix{
	netip.MustParsePrefix("173.245.48.0/20"),
	netip.MustParsePrefix("103.21.244.0/22"),
	netip.MustParsePrefix("103.22.200.0/22"),
	netip.MustParsePrefix("103.31.4.0/22"),
	netip.MustParsePrefix("141.101.64.0/18"),
	netip.MustParsePrefix("108.162.192.0/18"),
	netip.MustParsePrefix("190.93.240.0/20"),
	netip.MustParsePrefix("188.114.96.0/20"),
	netip.MustParsePrefix("197.234.240.0/22"),
	netip.MustParsePrefix("198.41.128.0/17"),
	netip.MustParsePrefix("162.158.0.0/15"),
	netip.MustParsePrefix("104.16.0.0/12"),
	netip.MustParsePrefix("104.24.0.0/14"),
	netip.MustParsePrefix("172.64.0.0/13"),
	netip.MustParsePrefix("131.0.72.0/22"),
	// IPv6 常见段（与 IPv4 列表对应，避免 IPv6 出口被误判为非 CF）
	netip.MustParsePrefix("2400:cb00::/32"),
	netip.MustParsePrefix("2606:4700::/32"),
	netip.MustParsePrefix("2803:f800::/32"),
	netip.MustParsePrefix("2405:b500::/32"),
	netip.MustParsePrefix("2405:8100::/32"),
	netip.MustParsePrefix("2a06:98c0::/29"),
	netip.MustParsePrefix("2c0f:f248::/32"),
}

// isCloudflareIP 判断字符串是否为 Cloudflare 段内的 IP。
func isCloudflareIP(s string) bool {
	s = strings.TrimSpace(strings.Trim(s, "[]"))
	if s == "" {
		return false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range cloudflarePrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// validateClashURL 校验并归一化 Clash 外部控制地址：只允许本机或局域网。
func validateClashURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("需要 Clash 外部控制地址（如 http://127.0.0.1:9097）")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("Clash 外部控制地址格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("Clash 外部控制地址只支持 http/https")
	}
	if u.User != nil {
		return "", fmt.Errorf("地址里不要带用户名密码，secret 请单独填写")
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return strings.TrimRight(u.String(), "/"), nil
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", fmt.Errorf("只允许本机或局域网地址（127.0.0.1 / localhost / 内网 IP）")
	}
	addr = addr.Unmap()
	if !addr.IsLoopback() && !addr.IsPrivate() {
		return "", fmt.Errorf("拒绝公网地址：Clash 外部控制只应指向本机或局域网")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// clashAPIGet 读 Clash 外部控制的一个 GET 端点（只读）。
func clashAPIGet(base, secret, path string, timeout time.Duration) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("Clash 地址无效")
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 Clash 失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("Clash 返回 HTTP %d（检查 secret 是否正确）", resp.StatusCode)
	}
	return raw, nil
}

// clashBuiltinType 内置/策略类型不是可注册节点。
func clashBuiltinType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "direct", "reject", "reject-drop", "pass", "compatible", "dns", "relay":
		return true
	}
	return false
}

// parseClashProxiesJSON 从 /proxies 响应里枚举 leaf 节点。
func parseClashProxiesJSON(raw []byte) ([]ClashRegNode, error) {
	var doc struct {
		Proxies map[string]clashProxyRaw `json:"proxies"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("Clash /proxies 返回格式不正确")
	}
	out := make([]ClashRegNode, 0, len(doc.Proxies))
	for name, p := range doc.Proxies {
		// 有 all 字段的是分组（Selector/URLTest/Fallback/...），不是叶子节点。
		if len(p.All) > 0 && string(p.All) != "null" {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(p.Type))
		if typ == "" || clashBuiltinType(typ) {
			continue
		}
		delay := 0
		if n := len(p.History); n > 0 {
			delay = p.History[n-1].Delay
		}
		if delay <= 0 {
			// 部分 Clash 版本把探测结果放在 extra.<url>.history 里。
			for _, ex := range p.Extra {
				if n := len(ex.History); n > 0 && ex.History[n-1].Delay > 0 {
					delay = ex.History[n-1].Delay
					break
				}
			}
		}
		alive := delay > 0
		if p.Alive != nil {
			alive = *p.Alive
		}
		server := strings.TrimSpace(p.Server)
		ip := ""
		if server != "" {
			if addr, perr := netip.ParseAddr(strings.Trim(server, "[]")); perr == nil {
				ip = addr.Unmap().String()
			}
		}
		out = append(out, ClashRegNode{
			Name: name, Type: p.Type, Server: server, Port: p.Port,
			UDP: p.UDP || udpByProtocol(typ), IP: ip, CF: isCloudflareIP(ip),
			Delay: delay, Alive: alive,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// clashFetchProxies 拉 /proxies 并解析出 leaf 节点。
func clashFetchProxies(base, secret string) ([]ClashRegNode, error) {
	raw, err := clashAPIGet(base, secret, "/proxies", clashRegHTTPTimeout)
	if err != nil {
		return nil, err
	}
	return parseClashProxiesJSON(raw)
}

// ClashRegPreview 预览 Clash 节点（只读，不改任何配置）。
func (m *Manager) ClashRegPreview(rawURL, secret string) ClashRegPreview {
	out := ClashRegPreview{Nodes: []ClashRegNode{}, Summary: ClashRegSummary{}}
	cfg := m.loadConfig()
	// 与 apply 一致：留空沿用已保存的配置（弹窗 placeholder 承诺「留空沿用」，
	// 否则重开弹窗直接点测试会得到空结果，看似接管坏了）。
	if strings.TrimSpace(rawURL) == "" {
		rawURL = strings.TrimSpace(cfg.ClashExternalURL)
	}
	base, err := validateClashURL(rawURL)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if strings.TrimSpace(secret) == "" {
		secret = cfg.ClashAuthToken
	}
	nodes, err := clashFetchProxies(base, secret)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	// /proxies 不返回 server（mihomo 安全设计），summary 会全 0 误导用户。
	// 尽量取订阅原文（verge/configs/缓存）把 server→IP 补进同名节点，
	// 让「去重水源 / CF 剔除」反映真实分布；取不到则维持 API 原样并照实为 0。
	if content, _ := m.grabClashSubscription(base, secret); isClashSubscriptionYAML(content) {
		subNodes, _, _ := parseClashProxies(content)
		byName := make(map[string]PoolNode, len(subNodes))
		for _, n := range subNodes {
			byName[n.Name] = n
		}
		for i := range nodes {
			if sn, ok := byName[nodes[i].Name]; ok && nodes[i].Server == "" {
				nodes[i].Server = sn.Server
				nodes[i].Port = sn.Port
				if nodes[i].Type == "" {
					nodes[i].Type = sn.Type
				}
				nodes[i].IP = clashRegNodeIP(sn)
				nodes[i].CF = isCloudflareIP(nodes[i].IP) || isCloudflareIP(strings.TrimSpace(sn.Server))
				// 与订阅节点同一指纹算法，apply.selected 直接回传即可命中。
				nodes[i].Fingerprint = sn.Fingerprint
				if nodes[i].Fingerprint == "" {
					nodes[i].Fingerprint = proxyFingerprint(sn.Name, sn.Type, sn.Server, sn.Port)
				}
			}
		}
	}
	out.Nodes = nodes
	unique := map[string]bool{}
	for _, n := range nodes {
		key := n.Server
		if key == "" {
			key = n.IP
		}
		if key != "" {
			unique[key] = true
		}
		if n.CF {
			out.Summary.CF++
		}
		if !n.CF && (n.UDP || n.Delay > 0) {
			out.Summary.Valid++
		}
	}
	out.Summary.Total = len(nodes)
	out.Summary.UniqueIP = len(unique)
	// 预览顺序 = 实际选源优先级（valid 在前、其中延迟升序、其余靠后、同级按名），
	// 所见即所得：前 N 行就是即将入槽的候选，不再按名称排序把 CF 系顶到首页。
	// 注意与 selectClashRegNodes 的差异：预览不过滤 udpOnly/excludeCF（要让用户
	// 看见被剔除者及原因），只调整排序；真正的取舍在 apply。
	sort.SliceStable(nodes, func(i, j int) bool {
		vi := !nodes[i].CF && (nodes[i].UDP || nodes[i].Delay > 0)
		vj := !nodes[j].CF && (nodes[j].UDP || nodes[j].Delay > 0)
		if vi != vj {
			return vi
		}
		zi := nodes[i].Delay <= 0
		zj := nodes[j].Delay <= 0
		if vi && zi != zj {
			return !zi // 有效节点里非 0 延迟优先
		}
		if vi && nodes[i].Delay != nodes[j].Delay {
			return nodes[i].Delay < nodes[j].Delay
		}
		return nodes[i].Name < nodes[j].Name
	})
	return out
}

// normalizeSubscriptionContent 兼容 base64 编码的订阅（v2ray 风格），
// 解出来含 proxies: 才采用；否则原样返回。
func normalizeSubscriptionContent(s string) string {
	if strings.Contains(s, "proxies:") {
		return s
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(cleaned); err == nil && strings.Contains(string(b), "proxies:") {
			return string(b)
		}
	}
	return s
}

// clashRegSubPath 粘贴订阅内容的缓存路径（runtime 下，0600，不回显）。
func (m *Manager) clashRegSubPath() string {
	return filepath.Join(m.paths.RuntimeDir, "clash-reg", "subscription.yaml")
}

// saveClashRegSubscription 缓存订阅内容（权限 0600，失败不致命）。
func (m *Manager) saveClashRegSubscription(content string) {
	path := m.clashRegSubPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		slog.Warn("clash-reg: save subscription cache failed", "error", err)
		return
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		slog.Warn("clash-reg: save subscription cache failed", "error", err)
	}
}

// grabClashSubscription 尝试自动取得订阅/配置内容：
//  1. GET {url}/configs 的 path 若在本机可读（Windows 本机 path）则读它；
//  2. 退回 runtime 里的缓存文件。
//
// 返回 (内容, 来源)；拿不到返回空串。绝不把内容写日志或返回给前端。
func (m *Manager) grabClashSubscription(base, secret string) (string, string) {
	// 优先本机运行的 Clash 配置路径（mihomo /configs 暴露的 path）。
	if base != "" {
		if raw, err := clashAPIGet(base, secret, "/configs", clashRegHTTPTimeout); err == nil {
			var cfg struct {
				Path string `json:"path"`
			}
			if json.Unmarshal(raw, &cfg) == nil {
				if content := readClashConfigFile(strings.TrimSpace(cfg.Path)); content != "" {
					return content, "configs"
				}
			}
		}
	}
	// Clash Verge Rev 走命名管道启动，/configs 的 path 常为空 —— 退而从它的
	// 应用数据目录读「当前订阅」原文（含 server 字段，是接管真正需要的）。
	if content := findVergeProfileContent(); content != "" {
		return content, "verge"
	}
	if b, err := os.ReadFile(m.clashRegSubPath()); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return string(b), "cache"
	}
	return "", ""
}

// readClashConfigFile 安全读取一个本机 Clash 配置/订阅文件：仅限普通文件、
// 扩展名合理、≤8MB、含 proxies 段。任何不满足返回空串。内容不外传，仅内部解析用。
func readClashConfigFile(p string) string {
	if p == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(p))
	if ext != ".yaml" && ext != ".yml" && ext != ".conf" && ext != ".txt" && ext != ".json" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > 8<<20 {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s := string(b)
	if isClashSubscriptionYAML(s) {
		return s
	}
	return ""
}

// isClashSubscriptionYAML 粗判是否为含节点服务器字段的 Clash 订阅：必须同时出现
// proxies 段与 server: 字段（/proxies 不含 server，光有 proxies 没用）。
func isClashSubscriptionYAML(s string) bool {
	return strings.Contains(s, "proxies:") && strings.Contains(s, "server:")
}

// findVergeProfileContent 定位 Clash Verge Rev 当前生效订阅的本地原文。
// Verge 把拉取/合并后的完整配置写到 %APPDATA%\io.github.clash-verge-rev.clash-verge-rev\
// profiles\<uid>.yaml，profiles.yaml 的 current 字段指向当前 uid。
// 只读用户自己 AppData 下的普通 yaml，绝不越界；拿不到返回空串。
// clashVergeTestBases 非 nil 时覆盖 Verge 搜索根目录，仅供单测注入
// （TestMain 置为空切片，保证 need_subscription 用例不会读到开发者本机真实订阅）。
// 生产为 nil → 走 APPDATA/LOCALAPPDATA。
var clashVergeTestBases []string

func findVergeProfileContent() string {
	bases := clashVergeTestBases
	if bases == nil {
		bases = make([]string, 0, 2)
		if r := os.Getenv("APPDATA"); r != "" {
			bases = append(bases, r)
		}
		if l := os.Getenv("LOCALAPPDATA"); l != "" {
			bases = append(bases, l)
		}
	}
	const appDir = "io.github.clash-verge-rev.clash-verge-rev"
	for _, b := range bases {
		root := filepath.Join(b, appDir)
		manifest := filepath.Join(root, "profiles.yaml")
		data, err := os.ReadFile(manifest)
		if err != nil {
			continue
		}
		uid := vergeCurrentUID(string(data))
		if uid == "" {
			continue
		}
		// 只保留安全字符，杜绝目录穿越（uid 来自本机 profiles.yaml，仍防御性处理）。
		uid = strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				return r
			}
			return -1
		}, uid)
		if uid == "" {
			continue
		}
		cand := filepath.Join(root, "profiles", uid+".yaml")
		if st, serr := os.Stat(cand); serr == nil && st.Size() > 0 && st.Size() <= 8<<20 {
			if b2, rerr := os.ReadFile(cand); rerr == nil && isClashSubscriptionYAML(string(b2)) {
				return string(b2)
			}
		}
	}
	return ""
}

// vergeCurrentUID 从 profiles.yaml 里取顶层 current 标量（简单行扫描，不引 yaml 依赖）。
func vergeCurrentUID(text string) string {
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimRight(line, "\r")
		if !strings.HasPrefix(t, "current:") {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(t, "current:"))
		v = strings.Trim(v, `"'`)
		return v
	}
	return ""
}

// clashRegNodeIP 节点 IP：server 是 IP 字面量时返回它，否则空串。
func clashRegNodeIP(n PoolNode) string {
	s := strings.TrimSpace(strings.Trim(n.Server, "[]"))
	if s == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().String()
	}
	return ""
}

// pickSelectedNodes 按用户勾选顺序取节点（指纹优先、名字兜底），行为与
// selectClashRegNodes 的「同 server 只占一槽」一致：勾选里同服务器的后续项
// 记为 dup 跳过，订阅里找不到的记为 missing。count<=0 不额外截断。
func pickSelectedNodes(nodes []PoolNode, fps []string, count int) (picked []PoolNode, dup, missing int) {
	byFP := make(map[string]PoolNode, len(nodes))
	byName := make(map[string]PoolNode, len(nodes))
	for _, n := range nodes {
		if n.Fingerprint != "" {
			byFP[n.Fingerprint] = n
		}
		if _, ok := byName[n.Name]; !ok {
			byName[n.Name] = n
		}
	}
	seen := map[string]bool{}
	usedServer := map[string]bool{}
	for _, raw := range fps {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		n, ok := byFP[key]
		if !ok {
			n, ok = byName[key]
		}
		if !ok {
			missing++
			continue
		}
		if seen[n.Fingerprint] {
			continue
		}
		seen[n.Fingerprint] = true
		sk := strings.ToLower(strings.TrimSpace(n.Server))
		if sk != "" && usedServer[sk] {
			dup++
			continue
		}
		if sk != "" {
			usedServer[sk] = true
		}
		picked = append(picked, n)
	}
	// 全量扫描后再截断：每个勾选的缺位/重复都如实计数，超出 count 的尾部
	// 不会被提前 break 静默吞掉（否则 note 与实选不一致）。
	if count > 0 && len(picked) > count {
		picked = picked[:count]
	}
	return picked, dup, missing
}

// selectClashRegNodes 自动选源：过滤 udpOnly/excludeCF、剔除实测不可达、
// 按延迟升序，同 server 去重：第一轮每个 server 只取一个，不够 count 再用剩余节点补。
func selectClashRegNodes(nodes []PoolNode, infos map[string]ClashRegNode, count int, excludeCF, udpOnly bool, exclude map[string]bool) []PoolNode {
	if count <= 0 {
		return nil
	}
	type cand struct {
		node  PoolNode
		delay int
	}
	cands := make([]cand, 0, len(nodes))
	for _, n := range nodes {
		if exclude[n.Name] {
			continue
		}
		if udpOnly && !n.UDP {
			continue
		}
		info, hasInfo := infos[n.Name]
		ip := clashRegNodeIP(n)
		if ip == "" && hasInfo {
			ip = info.IP
		}
		if excludeCF && (isCloudflareIP(ip) || (hasInfo && info.CF)) {
			continue
		}
		delay := 0
		if hasInfo {
			delay = info.Delay
			if !info.Alive && delay <= 0 {
				continue // 实测不可达
			}
		}
		cands = append(cands, cand{node: n, delay: delay})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		zi, zj := cands[i].delay <= 0, cands[j].delay <= 0
		if zi != zj {
			return !zi // 非 0 延迟优先
		}
		if cands[i].delay != cands[j].delay {
			return cands[i].delay < cands[j].delay
		}
		return cands[i].node.Name < cands[j].node.Name
	})
	keyOf := func(n PoolNode) string {
		if n.Server != "" {
			return strings.ToLower(n.Server)
		}
		return n.Fingerprint
	}
	out := make([]PoolNode, 0, count)
	used := map[string]bool{}
	rest := make([]PoolNode, 0, len(cands))
	for _, c := range cands {
		k := keyOf(c.node)
		if used[k] {
			rest = append(rest, c.node)
			continue
		}
		if len(out) < count {
			used[k] = true
			out = append(out, c.node)
		} else {
			rest = append(rest, c.node)
		}
	}
	// 同 server 去重后不够槽位时，用剩余节点补满（保持槽位映射不空）。
	for _, n := range rest {
		if len(out) >= count {
			break
		}
		out = append(out, n)
	}
	return out
}

// setClashRegDelays 记录最近一次从 Clash 读到的节点延迟（供 status 展示）。
func (m *Manager) setClashRegDelays(nodes []ClashRegNode) {
	m.clashRegMu.Lock()
	defer m.clashRegMu.Unlock()
	if m.clashRegDelays == nil {
		m.clashRegDelays = map[string]int{}
	}
	for _, n := range nodes {
		m.clashRegDelays[n.Name] = n.Delay
	}
}

func (m *Manager) clashRegDelayOf(name string) int {
	m.clashRegMu.Lock()
	defer m.clashRegMu.Unlock()
	return m.clashRegDelays[name]
}

func (m *Manager) setClashRegWarning(msg string) {
	msg = strings.TrimSpace(msg)
	if m.loadConfig().ClashRegWarning == msg {
		return
	}
	_ = m.ConfigSet("clash_reg_warning", msg)
}

// clashRegSlotsFromFarm 回读节点池当前端口映射（apply 响应用）。
func (m *Manager) clashRegSlotsFromFarm() []ClashRegApplySlot {
	info := m.NodeFarmInfo()
	nodes := m.farmNodes()
	out := make([]ClashRegApplySlot, 0, len(info.Ports))
	for i, p := range info.Ports {
		ip := ""
		if i < len(nodes) {
			ip = nodes[i].Server
		}
		out = append(out, ClashRegApplySlot{
			Port:  p,
			IP:    ip,
			Alive: info.Running && probePort(uint16(p), 250*time.Millisecond),
		})
	}
	return out
}

// ClashRegApply 把 Clash 节点接管为 WARP 注册源。
//
// 返回 error 仅表示请求/输入本身不合法或导入失败；「缺订阅内容」以
// status=need_subscription + note 返回，前端据此提示用户粘贴订阅。
func (m *Manager) ClashRegApply(req ClashRegApplyRequest) (ClashRegApplyResult, error) {
	res := ClashRegApplyResult{Status: "error", Slots: []ClashRegApplySlot{}}
	cfg := m.loadConfig()

	excludeCF := true
	if req.ExcludeCF != nil {
		excludeCF = *req.ExcludeCF
	}
	udpOnly := true
	if req.UDPOnly != nil {
		udpOnly = *req.UDPOnly
	}
	count := req.Count
	if count <= 0 {
		count = nodeFarmSlots
	}
	if count > nodeFarmMaxNodes {
		count = nodeFarmMaxNodes
	}

	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		rawURL = strings.TrimSpace(cfg.ClashExternalURL)
	}
	secret := strings.TrimSpace(req.Secret)
	if secret == "" {
		secret = cfg.ClashAuthToken
	}
	base := ""
	if rawURL != "" {
		var err error
		base, err = validateClashURL(rawURL)
		if err != nil {
			return res, err
		}
	}

	// 读 Clash /proxies 拿延迟/alive（拿不到不致命：有订阅内容仍可按订阅顺序选）。
	var clashNodes []ClashRegNode
	infos := map[string]ClashRegNode{}
	clashErr := ""
	if base != "" {
		nodes, err := clashFetchProxies(base, secret)
		if err != nil {
			clashErr = err.Error()
		} else {
			clashNodes = nodes
			for _, n := range nodes {
				infos[n.Name] = n
			}
			m.setClashRegDelays(nodes)
		}
	}

	// 取订阅内容：粘贴内容 > /configs 本机 path > runtime 缓存。
	content := ""
	source := ""
	if strings.TrimSpace(req.SubscriptionContent) != "" {
		content = normalizeSubscriptionContent(req.SubscriptionContent)
		source = "pasted"
		m.saveClashRegSubscription(content)
	} else {
		content, source = m.grabClashSubscription(base, secret)
	}
	if strings.TrimSpace(content) == "" {
		// 记住地址/secret，方便用户下次粘贴后直接应用；但不启用。
		if base != "" {
			_ = m.ConfigSet("clash_external_url", base)
		}
		if secret != "" {
			_ = m.ConfigSet("clash_auth_token", secret)
		}
		res.Status = "need_subscription"
		res.Note = "Clash /proxies 出于安全不返回节点 server/port，无法直接生成注册节点；请在弹窗粘贴订阅内容（Clash YAML 或 base64 订阅）后再点应用"
		if clashErr != "" {
			res.Note = "连接 Clash 失败（" + clashErr + "）；" + res.Note
		}
		return res, nil
	}

	cache, _, err := m.ImportNodePool("", content)
	if err != nil {
		return res, err
	}
	res.Imported = len(cache.Nodes)
	if len(clashNodes) == 0 && base == "" {
		clashErr = "未提供 Clash 外部控制地址，按订阅顺序选源（无延迟排序）"
	}

	// 用户勾选 = 白名单 + 替补池：全量持久化（巡查劣化换源只在其中进行），
	// 槽位只取勾选顺序的前 count 个——勾得比 8 多是「备胎」语义，不是浪费。
	// 空勾选 = 自动选源（此时白名单不写入，行为回退旧语义）。
	selected := req.Selected
	if len(selected) == 0 {
		selected = splitLinesOrCommas(cfg.ClashRegSelected)
	}
	var chosen []PoolNode
	whitelist := []string{}
	selNote := ""
	if len(selected) > 0 {
		var dupSel, missSel int
		picked, dupSel, missSel := pickSelectedNodes(cache.Nodes, selected, 0)
		if len(picked) == 0 {
			return res, fmt.Errorf("勾选的节点都不在当前订阅里（可能已被订阅刷新移除）；请重新预览并勾选")
		}
		for _, n := range picked {
			whitelist = append(whitelist, n.Fingerprint)
		}
		chosen = picked
		if len(chosen) > count {
			chosen = chosen[:count]
		}
		selNote = fmt.Sprintf("白名单 %d 个节点（槽位取前 %d，其余为劣化替补）", len(picked), len(chosen))
		if missSel > 0 {
			selNote += fmt.Sprintf("；%d 个勾选已不在订阅中，跳过", missSel)
		}
		if dupSel > 0 {
			selNote += fmt.Sprintf("；%d 个勾选因同服务器去重", dupSel)
		}
	} else {
		chosen = selectClashRegNodes(cache.Nodes, infos, count, excludeCF, udpOnly, nil)
	}
	if len(chosen) == 0 {
		return res, fmt.Errorf("没有满足条件的节点（已过滤 Cloudflare/UDP 或全部不可达）；可尝试关闭 exclude_cf/udp_only 或换订阅")
	}
	// 唯一源上报：槽位由农场循环填满（preferredSlotNodes 的 i%len 设计，空槽会让
	// 注册请求直接失败，比重复更糟），但同 server 的槽位注册回来的 /64 高度重复——
	// 这是「注册成功却不见出口」的隐形原因，必须在面板说破而不是显示 8 槽全绿。
	// 归一化：server 是 IP 字面量用 IP，域名小写；空值不计。
	uniq := map[string]bool{}
	for _, n := range chosen {
		key := strings.ToLower(strings.TrimSpace(n.Server))
		if key == "" {
			continue
		}
		if addr, perr := netip.ParseAddr(strings.Trim(key, "[]")); perr == nil {
			key = addr.Unmap().String()
		}
		uniq[key] = true
	}
	uniqSrc := len(uniq)
	fps := make([]string, 0, len(chosen))
	for _, n := range chosen {
		fps = append(fps, n.Fingerprint)
	}
	// 先解锁再应用节点池：ApplyNodePool 内部的异步重启会走 buildEngineConfigBytes，
	// 那里用 warpModeOn 判定生成 WARP 配置还是直连配置——不先置 enabled=true，
	// 这次重启会按「未接管」写出直连配置，接管白做。应用失败则回滚，保持「成功才解锁」。
	wasUnlocked := m.ClashRegUnlocked()
	if !wasUnlocked {
		if err := m.ConfigSet("clash_reg_enabled", "true"); err != nil {
			return res, err
		}
	}
	rollbackUnlock := func() {
		if !wasUnlocked {
			_ = m.ConfigSet("clash_reg_enabled", "false")
		}
	}
	hot, err := clashRegApplyPool(m, fps)
	if err != nil {
		rollbackUnlock()
		return res, err
	}

	// 持久化接管配置（secret 只写不读）。
	if base != "" {
		if err := m.ConfigSet("clash_external_url", base); err != nil {
			rollbackUnlock()
			return res, err
		}
	}
	if secret != "" {
		if err := m.ConfigSet("clash_auth_token", secret); err != nil {
			rollbackUnlock()
			return res, err
		}
	}
	if err := m.ConfigSet("clash_reg_enabled", "true"); err != nil {
		rollbackUnlock()
		return res, err
	}
	now := time.Now().Format(time.RFC3339)
	_ = m.ConfigSet("clash_reg_last_sync", now)
	_ = m.ConfigSet("clash_reg_warning", "")
	// 持久化白名单 = 全量勾选（替补池），不是只有 8 槽：巡查劣化换源在这批里
	// 挑，前 count 之外的勾选节点作为备胎生效——这正是「勾得多」的意义。
	// 自动模式（whitelist 空）清空该键，巡查回退全订阅选源（旧语义）。
	_ = m.ConfigSet("clash_reg_selected", strings.Join(whitelist, "\n"))

	res.Status = "ok"
	res.Slots = m.clashRegSlotsFromFarm()
	res.EngineRestarted = !hot
	restartWanted := true
	if req.Restart != nil {
		restartWanted = *req.Restart
	}
	srcLabel := map[string]string{
		"pasted":  "粘贴的订阅内容",
		"configs": "Clash 运行配置（/configs path）",
		"cache":   "上次缓存的订阅内容",
	}[source]
	if srcLabel == "" {
		srcLabel = source
	}
	if res.EngineRestarted {
		res.Note = fmt.Sprintf("已接管：从%s导入 %d 个节点，选出 %d 个映射到 %d 个槽位；首次生效已触发引擎重启",
			srcLabel, res.Imported, len(chosen), len(res.Slots))
	} else {
		res.Note = fmt.Sprintf("已接管：从%s导入 %d 个节点，选出 %d 个映射到 %d 个槽位；仅热重载节点映射，引擎未重启",
			srcLabel, res.Imported, len(chosen), len(res.Slots))
	}
	if !restartWanted && res.EngineRestarted {
		res.Note += "（首次接管必须重启引擎才能写入注册源；之后更换节点不会再重启）"
	}
	if selNote != "" {
		res.Note += "；" + selNote
	}
	if uniqSrc > 0 && uniqSrc < len(chosen) {
		res.Note += fmt.Sprintf("；注意：%d 个槽位实际只有 %d 个不同服务器——同服务器注册回来的 /64 高度重复，多余注册会被去重丢弃。建议向 Clash 添加不同供应商/不同地区（不同 ASN）的节点，接管会自动采用",
			len(chosen), uniqSrc)
	} else if uniqSrc > 0 {
		res.Note += fmt.Sprintf("；%d 个槽位全部来自不同服务器", len(chosen))
	}
	if clashErr != "" && source != "pasted" {
		res.Note += "；" + clashErr
	}
	return res, nil
}

// ClashRegStop 关闭接管开关；不停止/不破坏现有节点池。
//
// 运行中的引擎不动（停/杀只来自用户操作），但开关关闭后免费层重新上锁：
// 下次引擎自然停止后不会再自启，需重新完成 Clash 接管。
func (m *Manager) ClashRegStop() error {
	if err := m.ConfigSet("clash_reg_enabled", "false"); err != nil {
		return err
	}
	_ = m.ConfigSet("clash_reg_warning", "接管已停用，引擎重启后回到直连模式")
	// 停用后让运行中的引擎立刻落回直连（异步，配置指纹变了会自动重启）。
	m.restartEngineAsync()
	return nil
}

// ClashRegStatusOf 汇总接管状态（槽位回读节点池 + 引擎注册器失败计数）。
func (m *Manager) ClashRegStatusOf() ClashRegStatus {
	cfg := m.loadConfig()
	info := m.NodeFarmInfo()
	nodes := m.farmNodes()
	st := ClashRegStatus{
		Enabled:   clashRegEnabled(cfg),
		URLSet:    strings.TrimSpace(cfg.ClashExternalURL) != "",
		LastSync:  cfg.ClashRegLastSync,
		NodeCount: len(m.LoadNodePoolCache().Nodes),
		Slots:     []ClashRegStatusSlot{},
		Warning:   strings.TrimSpace(cfg.ClashRegWarning),
	}
	fails := map[int]int{}
	if regs := clashRegRegistrars(m); len(regs) > 0 {
		for _, r := range regs {
			fails[r.Index] = r.Failures
		}
	}
	for i, p := range info.Ports {
		ip, delay, name := "", 0, ""
		if i < len(nodes) {
			ip = nodes[i].Server
			name = nodes[i].Name
		}
		delay = m.clashRegDelayOf(name)
		st.Slots = append(st.Slots, ClashRegStatusSlot{
			Port:  p,
			IP:    ip,
			Delay: delay,
			Alive: info.Running && probePort(uint16(p), 200*time.Millisecond),
			Fail:  fails[i],
		})
	}
	if st.Warning == "" && info.LastError != "" && st.Enabled {
		st.Warning = info.LastError
	}
	return st
}

// WatchClashReg 后台巡查：启用时每 ~5 分钟评估一次槽位节点。
func (m *Manager) WatchClashReg() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var last time.Time
	for range ticker.C {
		cfg := m.loadConfig()
		if !clashRegEnabled(cfg) {
			continue
		}
		if !last.IsZero() && time.Since(last) < clashRegPatrolInterval {
			continue
		}
		last = time.Now()
		m.patrolClashReg()
	}
}

// patrolClashReg 评估 8 个槽位对应节点，劣化则用 Clash 里更优的节点热重载替换。
// 只在确实需要时热重载；槽位端口集合不变，引擎不重启（除非中继配置变化，
// 由 ApplyNodePool → syncRegistrationAfterApply 自行判断）。
func (m *Manager) patrolClashReg() {
	cfg := m.loadConfig()
	if !clashRegEnabled(cfg) {
		return
	}
	info := m.NodeFarmInfo()
	if !info.Running || len(info.Ports) == 0 {
		m.setClashRegWarning("节点农场未运行，暂不评估槽位")
		return
	}
	base, err := validateClashURL(cfg.ClashExternalURL)
	if err != nil {
		m.setClashRegWarning("Clash 地址无效：" + err.Error())
		return
	}
	clashNodes, err := clashFetchProxies(base, cfg.ClashAuthToken)
	if err != nil {
		msg := "Clash 不可达：" + err.Error() + "；沿用上次节点映射"
		m.setClashRegWarning(msg)
		slog.Warn("clash-reg patrol: fetch proxies failed", "error", err)
		return
	}
	m.setClashRegDelays(clashNodes)
	byName := make(map[string]ClashRegNode, len(clashNodes))
	for _, n := range clashNodes {
		byName[n.Name] = n
	}
	slotNodes := m.farmNodes()
	badNames := map[string]bool{}
	for _, n := range slotNodes {
		bad := false
		cn, ok := byName[n.Name]
		switch {
		case !ok:
			bad = true
		case !cn.Alive && cn.Delay <= 0:
			bad = true
		case cn.Delay > clashRegMaxDelayMs:
			bad = true
		}
		if bad {
			badNames[n.Name] = true
		}
	}
	// 连续失败：该槽位注册器失败次数 >= 3 且失败多于成功，视为劣化。
	for _, r := range clashRegRegistrars(m) {
		if r.Index < 0 || r.Index >= len(slotNodes) {
			continue
		}
		if r.Failures >= 3 && r.Failures > r.Successes {
			badNames[slotNodes[r.Index].Name] = true
		}
	}
	if len(badNames) == 0 {
		// 槽位都健康：不打扰（引擎自己 refill）。
		m.setClashRegWarning("")
		return
	}
	content, source := m.grabClashSubscription(base, cfg.ClashAuthToken)
	if strings.TrimSpace(content) == "" {
		msg := fmt.Sprintf("%d 个槽位节点劣化（%s），但无法自动取得订阅内容；请在弹窗重新粘贴订阅内容",
			len(badNames), strings.Join(sortedKeys(badNames), "、"))
		m.setClashRegWarning(msg)
		slog.Warn("clash-reg patrol: degraded but no subscription content", "degraded", len(badNames))
		return
	}
	cache, _, ierr := m.ImportNodePool("", normalizeSubscriptionContent(content))
	if ierr != nil {
		msg := "自动换源导入订阅失败：" + ierr.Error()
		m.setClashRegWarning(msg)
		slog.Warn("clash-reg patrol: import failed", "error", ierr)
		return
	}
	// 白名单语义：apply 勾过选则巡查只从勾选范围内找替补（用户明确剔除的
	// 页脚节点不会被塞回来）；勾选全部劣化时告警并保持，不越权自动扩选。
	poolNodes := cache.Nodes
	whitelist := splitLinesOrCommas(m.loadConfig().ClashRegSelected)
	if len(whitelist) > 0 {
		inList := make(map[string]bool, len(whitelist))
		for _, fp := range whitelist {
			inList[fp] = true
		}
		filtered := make([]PoolNode, 0, len(whitelist))
		for _, n := range cache.Nodes {
			if inList[n.Fingerprint] {
				filtered = append(filtered, n)
			}
		}
		if len(filtered) == 0 {
			m.setClashRegWarning("勾选的节点都不在当前订阅中（订阅可能已更新），巡查暂停换源；请在 Clash 接管弹窗重新预览并应用")
			slog.Warn("clash-reg patrol: whitelist empty after subscription refresh", "whitelist", len(whitelist))
			return
		}
		poolNodes = filtered
	}
	chosen := selectClashRegNodes(poolNodes, byName, nodeFarmSlots, true, true, badNames)
	if len(chosen) == 0 {
		msg := "检测到劣化节点但没有可替换的健康节点，保留当前映射"
		m.setClashRegWarning(msg)
		return
	}
	// 与当前槽位映射相同就不必重载。
	if sameSlotSet(chosen, slotNodes) {
		m.setClashRegWarning("检测到劣化节点但无更优替代，保留当前映射")
		return
	}
	fps := make([]string, 0, len(chosen))
	for _, n := range chosen {
		fps = append(fps, n.Fingerprint)
	}
	hot, aerr := clashRegApplyPool(m, fps)
	if aerr != nil {
		msg := "自动换源应用失败：" + aerr.Error()
		m.setClashRegWarning(msg)
		slog.Warn("clash-reg patrol: apply failed", "error", aerr)
		return
	}
	_ = m.ConfigSet("clash_reg_last_sync", time.Now().Format(time.RFC3339))
	m.setClashRegWarning("")
	slog.Info("clash-reg patrol: swapped degraded slot nodes",
		"degraded", len(badNames), "source", source, "hot", hot)
}

// sameSlotSet 比较两组槽位节点的指纹集合是否相同。
func sameSlotSet(a, b []PoolNode) bool {
	sa := map[string]bool{}
	sb := map[string]bool{}
	for _, n := range a {
		sa[n.Fingerprint] = true
	}
	for _, n := range b {
		sb[n.Fingerprint] = true
	}
	if len(sa) != len(sb) {
		return false
	}
	for k := range sa {
		if !sb[k] {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// AutoStartClashReg 启动恢复：启用时后台用持久化的地址/secret（或缓存订阅）
// 重新同步一次。Clash 不可达则沿用上次映射并写 warning，不阻断引擎启动。
func (m *Manager) AutoStartClashReg() {
	cfg := m.loadConfig()
	if !clashRegEnabled(cfg) {
		return
	}
	go func() {
		// 等节点池农场就绪（AutoStartNodePool 并行在跑），最多 15s；
		// 避免和首次引擎启动抢着重启。
		for i := 0; i < 30; i++ {
			if m.NodeFarmInfo().Running {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		res, err := m.ClashRegApply(ClashRegApplyRequest{
			URL:    cfg.ClashExternalURL,
			Secret: cfg.ClashAuthToken,
		})
		if err != nil {
			msg := "启动自动同步失败：" + err.Error()
			m.setClashRegWarning(msg)
			slog.Warn("clash-reg autostart sync failed", "error", err)
			return
		}
		if res.Status != "ok" {
			m.setClashRegWarning(res.Note)
			slog.Warn("clash-reg autostart incomplete", "status", res.Status, "note", res.Note)
			return
		}
		slog.Info("clash-reg autostart synced", "imported", res.Imported, "slots", len(res.Slots))
	}()
}
