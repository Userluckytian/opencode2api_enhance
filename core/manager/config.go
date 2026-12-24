// 应用级配置（Rust config.rs 移植）：dataDir/config.json。
// 与实例级 gateway 配置（runtime/<name>/opencode2api.json，由 opencodecfg 生成）不同。
package manager

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/6Kmfi6HP/opencode2api/core/redaction"
)

// DefaultPassword 是未配置密码时的生效默认值。
const DefaultPassword = "123456"

// Config 应用级配置（字段与 Rust Config 一一对应，JSON 名一致）。
//
// v2.0.0 精简：免费层（实例池/节点池/订阅/扫描/竞速/sidecar/链路）全部配置项已移除，
// 只剩管理域与服务端口、以及供应商/路由透传（30080 子进程需要）。
type Config struct {
	BaseURL         string `json:"base_url"`
	DefaultPassword string `json:"default_password"`
	// CallLogMax 调用日志读取上限（0 = 全部历史）。
	CallLogMax int64 `json:"call_log_max,omitempty"`
	// UiPollIntervalSec 界面轮询间隔（秒）：nil = 未设置（默认 5），
	// 显式 0 = 关闭轮询，1~60 可配。
	UiPollIntervalSec *int `json:"ui_poll_interval_sec,omitempty"`

	// GatewayKey 本进程管理的 API 密钥（空 = 回退默认 sk-unified-local）。
	GatewayKey string `json:"gateway_key,omitempty"`

	// 服务端口（0 = 未设置，按 env > config > 编译默认 三源读取）：
	// 桌面壳经环境变量按槽位表注入（优先于 config）。
	GatewayPort  uint16 `json:"gateway_port,omitempty"`
	ProviderPort uint16 `json:"provider_port,omitempty"`

	// Providers 厂商注册表（透传主程序 AppConfig 格式）：供应商服务子进程
	// 生成的配置需要带上，才能像核心一样注册多厂商。
	Providers []map[string]any `json:"providers,omitempty"`
	// Routing 模型→厂商路由（透传，供子进程按模型路由到正确厂商）。
	Routing map[string]any `json:"routing,omitempty"`
	// AutoModel auto 虚拟模型配置（与根 AppConfig 双结构共用 auto_model 键）。
	AutoModel *AutoModelCfg `json:"auto_model,omitempty"`
	// Redaction 请求内容脱敏设置（与主程序 AppConfig 共用同一 config.json 键）。
	Redaction *redaction.Config `json:"redaction,omitempty"`

	// ---- 免费层引擎（40080，opencode2api-win）----
	// EngineEnabled 未设置（nil）默认开启：管理进程自动拉起引擎并看护。
	EngineEnabled *bool `json:"engine_enabled,omitempty"`
	// EngineWarpEnabled 引擎的 WARP 出口池开关。
	EngineWarpEnabled *bool `json:"engine_warp_enabled,omitempty"`
	// EngineWarpPoolSize WARP 出口数上限（1~32；0 = 引擎默认 2）。
	EngineWarpPoolSize int `json:"engine_warp_pool_size,omitempty"`
	// EngineWarpSourceIPv6 外层源 IPv6 前缀（通常一个路由到本机的 /64）。
	EngineWarpSourceIPv6 string `json:"engine_warp_source_ipv6,omitempty"`
	// EngineWarpStack 引擎 WARP 出口栈：ipv6（默认）/ ipv4 / dual。
	//
	// 为什么需要：引擎默认 ipv6（每出口一个独享 IPv6，额度桶更细）；
	// 本机没有可用 IPv6 时，部分 Cloudflare 端点会握手失败
	// （wsasendto: unreachable network），此时可改成 ipv4 让出口走 IPv4。
	EngineWarpStack string `json:"engine_warp_stack,omitempty"`
	// EngineWarpRegistrationProxies WARP 注册代理轮换列表。
	//
	// 为什么需要：引擎默认只用 proxies 里第一个非 direct 代理做注册，所有注册从
	// 同一出口 IP 出去，Cloudflare 反复下发同一个 /64，池子被 duplicate 卡住。
	// 配多项后每次注册轮换一个代理，注册源不同，才有机会拿到不同的 /64。
	EngineWarpRegistrationProxies []string `json:"engine_warp_registration_proxies,omitempty"`
	// EngineWarpSocksUDP WARP 外层 UDP 的 SOCKS5 中继（socks5://host:port）。
	//
	// 用途：本机无法直发 UDP（或 IPv6 不可达）时，把 WireGuard 握手交给
	// SOCKS5 代理的 UDP ASSOCIATE 转发。留空则直连。
	EngineWarpSocksUDP string `json:"engine_warp_socks_udp,omitempty"`
	// EngineWarpSocksUDPManual 用户手动指定的 UDP 中继（面板「UDP 中继」输入框）。
	//
	// 与节点池写入的 EngineWarpSocksUDP 分开存：节点池停用会清空后者，
	// 手动值必须保留（否则每次停用农场都要重新手填）。生效优先级：
	// 节点池开启 → 用农场的中继；否则手动值 > 农场残留值。
	EngineWarpSocksUDPManual string `json:"engine_warp_socks_udp_manual,omitempty"`

	// ---- 节点池（WARP 注册源；只服务 OpenCode 免费层）----
	// NodePoolEnabled 节点池开关（未配置默认关闭）。
	NodePoolEnabled *bool `json:"node_pool_enabled,omitempty"`
	// NodePoolLastWarning 最近一次应用的可达性预检结果（空 = 全部可达）。
	NodePoolLastWarning string `json:"node_pool_last_warning,omitempty"`
	// NodePoolSlotMap 上次自动选源结果（指纹，换行分隔）。订阅刷新/重启沿用，
	// 避免把「实测可达的 8 个」又冲回列表前 8 个。
	NodePoolSlotMap string `json:"node_pool_slot_map,omitempty"`
	// NodePoolSubscriptionURL 订阅地址（仅为记录来源，刷新时可重拉）。
	NodePoolSubscriptionURL string `json:"node_pool_subscription_url,omitempty"`
	// NodePoolMihomoPath mihomo 可执行文件路径；留空找 bin 目录。
	NodePoolMihomoPath string `json:"node_pool_mihomo_path,omitempty"`
	// NodePoolPortBase 节点本地端口起始值（默认 25001）。
	NodePoolPortBase int `json:"node_pool_port_base,omitempty"`
	// NodePoolSelected 选中的节点指纹（换行分隔）。
	NodePoolSelected []string `json:"node_pool_selected,omitempty"`
	// NodePoolRefreshMin 订阅自动刷新间隔（分钟，0 = 不自动刷新）。
	NodePoolRefreshMin int `json:"node_pool_refresh_min,omitempty"`
	// NodePoolHealthSec 节点池定时巡检间隔（秒）。nil = 默认 120；0 = 关闭。
	// 巡检只做一件事：出口不足(active<target)且槽位里有死节点时，重新选源；
	// 槽位都健康时不动，交给引擎自己 refill。
	NodePoolHealthSec *int `json:"node_pool_health_sec,omitempty"`
	// EngineProxies 引擎出口代理列表（每项 http/https/socks5/socks5h 或 direct）。
	EngineProxies []string `json:"engine_proxies,omitempty"`
	// 注意：v2.0.9 起移除了 engine_zen_keys / engine_go_keys。
	// 免费层只走匿名通道（WARP / 代理出口），不再有 key 兜底——额度按
	// (session, egress /64, project) 记账，换 key 并不能再生额度
	// （见 docs/FREE-TIER-QUOTA-MODEL.md）。旧配置里的这两个键在加载时被忽略。
	// EngineRetryMaxAttempts 引擎单请求重试上限（0 = 默认 3）。
	EngineRetryMaxAttempts int `json:"engine_retry_max_attempts,omitempty"`
	// EngineAttemptTimeoutSec 引擎单次上游尝试的超时上限（秒，0 = 不设上限，沿用请求级超时）。
	//
	// 为什么需要（实测痛点）：留 0 时单次尝试没有上限，一个坏掉的 WARP 出口能
	// 独自吃掉整个请求预算 —— 日志里 `legs="uatIq:transport:25000ms"` 就是
	// 「耗了 25 秒才判定失败」，用户侧表现为「偶尔卡半分钟然后报错」。
	//
	// 引擎侧依据（internal/config/config.go:258-272 AttemptTimeout）：
	// 「Without that deadline, one hung exit can consume the entire request budget
	// by itself, and the attempts that follow are fired against an already-expired
	// context.」设了正数后，它同时作为 transports 的响应头等待 + 每次推理尝试的
	// context deadline；已建立的流仍受请求级超时保护，不会被这次设置截断。
	//
	// 取值建议：免费层单次尝试通常 2~10s，设 20~30s 既能砍掉卡死的出口，又不会
	// 误杀正常慢响应。0 = 保持现状（不设上限）。
	EngineAttemptTimeoutSec int `json:"engine_attempt_timeout_sec,omitempty"`
	// EngineFirstEventTimeoutSec 引擎等待首个 SSE 事件的超时（秒，0 = 不启用）。
	//
	// 与上面的区别：AttemptTimeout 管「拿到响应头之前」，这个管「已开始流式响应、
	// 但迟迟没有第一个事件」。0 = 不启用该等待（引擎默认）。
	EngineFirstEventTimeoutSec int `json:"engine_first_event_timeout_sec,omitempty"`
	// EngineAnonymousConcurrency 同时进行的匿名模型调用上限（含流式生成）。
	//
	// 为什么需要：2–3 个子代理并发时，每个请求都会在极短时间内消耗一个新 /64
	// 的额度；默认压到 2，让请求排队而不是同时烧出口，429 率通常明显下降。
	// nil = 默认 2；显式 0 = 关闭上限。引擎侧是信号量排队（不是拒绝）：
	// 拿到槽位后才开始 300s 上游计时，流式响应结束才释放；子代理执行本地
	// 命令/工具期间没有请求，不占槽位。
	EngineAnonymousConcurrency *int `json:"engine_anonymous_concurrency,omitempty"`
	// EngineFallbackDirect 所有配置代理都失败后，最后再试一次直连（默认开启）。
	//
	// 解决的是「fallback 只有 Clash 7890 一个出口」：Clash 节点本身被 429 或
	// 挂掉时，匿名 lane 没有任何后备。追加 direct 作为链尾至少能保住一条路。
	// 若本机 IPv6 路由被 TUN 破坏，可把 engine_proxies 显式写成 direct4。
	EngineFallbackDirect *bool `json:"engine_fallback_direct,omitempty"`
	// EngineModelsRefreshSec 引擎模型目录刷新间隔（秒，0 = 默认 300）。
	EngineModelsRefreshSec int `json:"engine_models_refresh_sec,omitempty"`
	// EngineFreeOnly 只暴露/路由免费模型（写引擎 models.free_only）。
	// nil = 默认开启（用户要的就是「只勾选免费模型」这一默认行为）。
	EngineFreeOnly *bool `json:"engine_free_only,omitempty"`
	// EngineChannelOrder 免费通道的顺序档位（warp_first / key_first）。
	// 空 = 默认 warp_first（先走 WARP 出口，失败再用 key）。
	EngineChannelOrder string `json:"engine_channel_order,omitempty"`

	// ---- Clash 外部控制接管 WARP 注册源（见 clashreg.go）----
	// ClashExternalURL Clash/mihomo 外部控制地址（如 http://127.0.0.1:9097）。
	// 只允许本机/局域网地址，防 SSRF。
	ClashExternalURL string `json:"clash_external_url,omitempty"`
	// ClashAuthToken 外部控制 secret（只写不读，任何接口都不回显明文）。
	ClashAuthToken string `json:"clash_auth_token,omitempty"`
	// ClashRegEnabled 是否启用「Clash 一键接管 WARP 注册源」。
	ClashRegEnabled *bool `json:"clash_reg_enabled,omitempty"`
	// ClashRegLastSync 最近一次成功同步的时间（RFC3339）。
	ClashRegLastSync string `json:"clash_reg_last_sync,omitempty"`
	// ClashRegWarning 最近一次巡查/同步的告警（面板展示，空 = 正常）。
	ClashRegWarning string `json:"clash_reg_warning,omitempty"`
	// ClashRegSelected 用户勾选的节点指纹（换行分隔）。空 = 自动选源。
	// 接管应用与巡查换源都优先在该范围内进行，尊重用户取舍（如剔除
	// 「售后邮箱」这类页脚节点）；勾选全部劣化时才回退自动选源并告警。
	ClashRegSelected string `json:"clash_reg_selected,omitempty"`
	// EngineWarpAutoFallback WARP 池起不来时自动降级为直连（默认开启）。
	//
	// 为什么必须有：引擎的 usesWARP() 只看「WARP 池对象是否存在」，不看池里有没有
	// 可用出口（internal/gateway/warp.go:38）。于是 WARP 启用但池空时，**连 zen key
	// 的请求也会被判为必须走 WARP**，拿到 errWARPUnavailable 后直接 break 放弃 key
	// tier（internal/gateway/upstream.go:1041-1045）—— 结果 10 个 key 一个都用不上，
	// 全部 503。
	//
	// 典型触发场景：本机没有可用 IPv6、warp.source_ipv6 为空时，每次注册都拿到同一个
	// /64，被判 duplicate egress，池永远 0 出口（日志 "preload paused for 5m after N
	// duplicate egresses"）。
	//
	// 降级方式：把引擎 config 的 warp.enabled 写成 false，让 g.warp == nil →
	// usesWARP() 恒 false → key 直接走 proxies（直连或配置的代理）。这是唯一能在
	// 不修改引擎的前提下恢复「key 可用」的手段（引擎是 GPL 独立程序，本项目不改它）。
	//
	// 降级后不会自动切回：WARP 池空往往是环境性的（无 IPv6 / 出口被封），反复重试
	// 只会反复烧出口。用户在面板点「重试 WARP」或重新开启 WARP 开关即可再试。
	EngineWarpAutoFallback *bool `json:"engine_warp_auto_fallback,omitempty"`
}

func (m *Manager) configPath() string {
	return filepath.Join(m.paths.DataDir, "config.json")
}

// loadConfig 读取应用配置；文件缺失/损坏回退默认值。
func (m *Manager) loadConfig() Config {
	cfg := Config{}
	data, err := os.ReadFile(m.configPath())
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	return cfg
}

// saveConfig 写回应用配置（原子写，防半写损坏）。
// 注意：config.json 由本 Config 与主程序 AppConfig 两个结构共用（同一物理文件）。
// 若整体覆盖写，会抹掉对方结构独有的字段（如 AppConfig 的 model_alias /
// reasoning_effort_map；主程序启动时无条件 saveConfig(AppConfig) 会把
// gateway_key 等本结构字段抹掉）。因此这里用读-合并-写（MergeConfigJSON）保留
// 对方字段，仅覆盖本结构声明的键。
func (m *Manager) saveConfig(cfg Config) error {
	data, err := MergeConfigJSON(m.configPath(), cfg)
	if err != nil {
		return err
	}
	return writeFileAtomic(m.configPath(), data)
}

// MergeConfigJSON 读-合并-写：以现有文件 JSON 为底，把 v 序列化后的字段覆盖
// 合并上去，保留文件中 v 未声明的其它键（解决 Config 与 AppConfig 双结构共用
// config.json 互相覆盖丢字段的问题）。对 v 声明了但序列化为空（omitempty）的键，
// 会从合并结果中删除——保证「清空某字段」语义生效（如 gateway_key 置空重置默认）。
func MergeConfigJSON(path string, v any) ([]byte, error) {
	merged := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &merged) // 损坏 JSON 按空底处理，由本次写覆盖
	}
	declared := declaredJSONKeys(v)
	own, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var ownMap map[string]any
	if err := json.Unmarshal(own, &ownMap); err != nil {
		return nil, err
	}
	for k := range declared {
		if val, ok := ownMap[k]; ok {
			merged[k] = val
		} else {
			delete(merged, k)
		}
	}
	return json.MarshalIndent(merged, "", "  ")
}

// declaredJSONKeys 反射提取结构体全部 json tag 键名（含 omitempty 为空时也会
// 出现在本集合中，供 MergeConfigJSON 判断「声明但未写」→ 删除旧值）。
func declaredJSONKeys(v any) map[string]bool {
	keys := map[string]bool{}
	t := reflect.TypeOf(v)
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return keys
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" {
			name = f.Name
		}
		keys[name] = true
	}
	return keys
}

// SyncCustomProviders 把自定义模型源条目同步进本配置的 providers 透传
// （后续生成的实例/网关子进程配置经 opencodecfg 继承这些源）。
// 仅替换其中 type=custom 的条目，其余原样保留；providers 原本为空时先物化内建条目
// （显式列表语义下防只写 custom 丢掉 opencode）。
// coreConfigPath 与本配置文件相同（同一物理文件）时跳过——核心配置已是唯一事实，避免互覆。
func (m *Manager) SyncCustomProviders(coreConfigPath string, customs []map[string]any) error {
	mp, err1 := filepath.Abs(m.configPath())
	cp, err2 := filepath.Abs(coreConfigPath)
	if err1 == nil && err2 == nil && strings.EqualFold(mp, cp) {
		return nil
	}
	cfg := m.loadConfig()
	cfg.Providers = mergeProviderEntries(cfg.Providers, customs)
	return m.saveConfig(cfg)
}

// mergeProviderEntries 把 custom 条目合并进既有 providers 列表：
// 非 custom 原样保留、custom 全量替换。
//
// v2.0.0：不再物化内建 opencode 条目——该厂商实现已随免费层一起删除，
// 注入它只会在装配时刷「unknown vendor type: opencode」并把死条目写进用户配置。
func mergeProviderEntries(existing, customs []map[string]any) []map[string]any {
	kept := make([]map[string]any, 0, len(existing)+len(customs))
	for _, p := range existing {
		if t, _ := p["type"].(string); t != "custom" {
			kept = append(kept, p)
		}
	}
	return append(kept, customs...)
}

// effectiveDefaultPassword 生效默认密码：未设置 → "123456"。
func (m *Manager) effectiveDefaultPassword() string {
	pw := m.loadConfig().DefaultPassword
	if pw == "" {
		return DefaultPassword
	}
	return pw
}

// ConfigGet 返回配置键值（字符串形态，与 Rust get 一致；未知键报错）。
// ConfigGet 读取单个配置键的当前值（字符串形态；布尔为 true/false，端口为十进制）。
// v2.0.0：免费层配置项全部移除，只剩管理域与服务端口、引擎参数。
func (m *Manager) ConfigGet(key string) (string, error) {
	cfg := m.loadConfig()
	switch key {
	case "base_url":
		return cfg.BaseURL, nil
	case "default_password":
		return cfg.DefaultPassword, nil
	case "call_log_max":
		return strconv.FormatInt(cfg.CallLogMax, 10), nil
	case "ui_poll_interval_sec":
		return strconv.Itoa(uiPollIntervalSecOf(cfg)), nil
	case "gateway_key":
		return effectiveGatewayKey(cfg), nil
	case "gateway_port":
		return strconv.Itoa(int(cfg.GatewayPort)), nil
	case "provider_port":
		return strconv.Itoa(int(cfg.ProviderPort)), nil
	case "engine_enabled":
		return strconv.FormatBool(engineEnabled(cfg)), nil
	case "engine_warp_enabled":
		return strconv.FormatBool(engineWarpEnabled(cfg)), nil
	case "engine_warp_auto_fallback":
		return strconv.FormatBool(engineWarpAutoFallback(cfg)), nil
	case "engine_attempt_timeout_sec":
		return strconv.Itoa(cfg.EngineAttemptTimeoutSec), nil
	case "engine_first_event_timeout_sec":
		return strconv.Itoa(cfg.EngineFirstEventTimeoutSec), nil
	case "engine_anonymous_concurrency":
		return strconv.Itoa(engineAnonymousConcurrency(cfg)), nil
	case "engine_fallback_direct":
		return strconv.FormatBool(engineFallbackDirect(cfg)), nil
	case "engine_warp_pool_size":
		return strconv.Itoa(cfg.EngineWarpPoolSize), nil
	case "engine_warp_source_ipv6":
		return cfg.EngineWarpSourceIPv6, nil
	case "engine_warp_stack":
		return engineWarpStack(cfg), nil
	case "engine_warp_registration_proxies":
		return strings.Join(cfg.EngineWarpRegistrationProxies, "\n"), nil
	case "engine_warp_socks_udp":
		return cfg.EngineWarpSocksUDP, nil
	case "engine_warp_socks_udp_manual":
		return cfg.EngineWarpSocksUDPManual, nil
	case "node_pool_last_warning":
		return cfg.NodePoolLastWarning, nil
	case "node_pool_slot_map":
		return cfg.NodePoolSlotMap, nil
	case "node_pool_enabled":
		return strconv.FormatBool(cfg.NodePoolEnabled != nil && *cfg.NodePoolEnabled), nil
	case "node_pool_subscription_url":
		return cfg.NodePoolSubscriptionURL, nil
	case "node_pool_mihomo_path":
		return cfg.NodePoolMihomoPath, nil
	case "node_pool_port_base":
		return strconv.Itoa(cfg.NodePoolPortBase), nil
	case "node_pool_selected":
		return strings.Join(cfg.NodePoolSelected, "\n"), nil
	case "node_pool_refresh_min":
		return strconv.Itoa(cfg.NodePoolRefreshMin), nil
	case "node_pool_health_sec":
		return strconv.Itoa(nodePoolHealthSec(cfg)), nil
	case "engine_proxies":
		return strings.Join(cfg.EngineProxies, "\n"), nil
	case "engine_retry_max_attempts":
		return strconv.Itoa(cfg.EngineRetryMaxAttempts), nil
	case "engine_models_refresh_sec":
		return strconv.Itoa(cfg.EngineModelsRefreshSec), nil
	case "engine_free_only":
		return strconv.FormatBool(engineFreeOnly(cfg)), nil
	case "engine_channel_order":
		return engineChannelOrder(cfg), nil
	case "clash_external_url":
		return cfg.ClashExternalURL, nil
	case "clash_auth_token":
		// secret 绝不回显明文，也不暴露长度：有值只返回固定掩码。
		if cfg.ClashAuthToken != "" {
			return "******", nil
		}
		return "", nil
	case "clash_reg_enabled":
		return strconv.FormatBool(clashRegEnabled(cfg)), nil
	case "clash_reg_last_sync":
		return cfg.ClashRegLastSync, nil
	case "clash_reg_warning":
		return cfg.ClashRegWarning, nil
	case "clash_reg_selected":
		return cfg.ClashRegSelected, nil
	}
	return "", fmt.Errorf("unknown config key: %s", key)
}

// ConfigSet 设置配置键（int/bool 自动解析；未知键报错）并落盘。
func (m *Manager) ConfigSet(key, value string) error {
	cfg := m.loadConfig()
	parseInt := func() (int64, error) {
		v, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid integer for %s: %s", key, value)
		}
		return v, nil
	}
	parsePort := func() (uint16, error) {
		s := strings.TrimSpace(value)
		if s == "" || s == "0" {
			return 0, nil
		}
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil {
			return 0, fmt.Errorf("invalid port for %s: %s", key, value)
		}
		return uint16(n), nil
	}
	parseBool := func() (bool, error) {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "1", "true", "yes", "on":
			return true, nil
		case "0", "false", "no", "off", "":
			return false, nil
		}
		return false, fmt.Errorf("invalid bool for %s: %s", key, value)
	}

	switch key {
	case "base_url":
		cfg.BaseURL = strings.TrimSpace(value)
	case "default_password":
		cfg.DefaultPassword = strings.TrimSpace(value)
	case "call_log_max":
		v, err := parseInt()
		if err != nil {
			return err
		}
		cfg.CallLogMax = v
	case "ui_poll_interval_sec":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 || v > 60 {
			return fmt.Errorf("ui_poll_interval_sec 需在 0~60 之间")
		}
		n := int(v)
		cfg.UiPollIntervalSec = &n
	case "gateway_key":
		cfg.GatewayKey = strings.TrimSpace(value)
	case "gateway_port":
		p, err := parsePort()
		if err != nil {
			return err
		}
		cfg.GatewayPort = p
	case "provider_port":
		p, err := parsePort()
		if err != nil {
			return err
		}
		cfg.ProviderPort = p
	case "engine_enabled":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.EngineEnabled = &b
	case "engine_warp_enabled":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.EngineWarpEnabled = &b
	case "engine_warp_auto_fallback":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.EngineWarpAutoFallback = &b
	case "engine_attempt_timeout_sec":
		v, err := parseInt()
		if err != nil {
			return err
		}
		// 引擎侧校验区间 0~86400；这里收紧到 0~600，避免误配成「半小时才超时」。
		if v < 0 || v > 600 {
			return fmt.Errorf("engine_attempt_timeout_sec 需在 0~600 之间（0 = 不设上限）")
		}
		cfg.EngineAttemptTimeoutSec = int(v)
	case "engine_first_event_timeout_sec":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 || v > 600 {
			return fmt.Errorf("engine_first_event_timeout_sec 需在 0~600 之间（0 = 不启用）")
		}
		cfg.EngineFirstEventTimeoutSec = int(v)
	case "engine_anonymous_concurrency":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 || v > 64 {
			return fmt.Errorf("engine_anonymous_concurrency 需在 0~64 之间（0 = 不限）")
		}
		n := int(v)
		cfg.EngineAnonymousConcurrency = &n
	case "engine_fallback_direct":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.EngineFallbackDirect = &b
	case "engine_warp_pool_size":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 || v > 32 {
			return fmt.Errorf("engine_warp_pool_size 需在 0~32 之间")
		}
		cfg.EngineWarpPoolSize = int(v)
	case "engine_warp_source_ipv6":
		cfg.EngineWarpSourceIPv6 = strings.TrimSpace(value)
	case "engine_warp_stack":
		s := strings.ToLower(strings.TrimSpace(value))
		switch s {
		case "", "ipv6", "v6":
			cfg.EngineWarpStack = ""
		case "ipv4", "v4":
			cfg.EngineWarpStack = "ipv4"
		case "dual", "both":
			cfg.EngineWarpStack = "dual"
		default:
			return fmt.Errorf("engine_warp_stack 只能是 ipv6 / ipv4 / dual，收到 %q", value)
		}
	case "engine_warp_registration_proxies":
		cfg.EngineWarpRegistrationProxies = splitLinesOrCommas(value)
	case "engine_warp_socks_udp":
		s := strings.TrimSpace(value)
		if s != "" && !strings.Contains(s, ":") {
			return fmt.Errorf("engine_warp_socks_udp 必须是 socks5://host:port 或 host:port")
		}
		cfg.EngineWarpSocksUDP = s
	case "engine_warp_socks_udp_manual":
		s := strings.TrimSpace(value)
		if s != "" && !strings.Contains(s, ":") {
			return fmt.Errorf("engine_warp_socks_udp_manual 必须是 socks5://host:port 或 host:port")
		}
		cfg.EngineWarpSocksUDPManual = s
	case "node_pool_last_warning":
		cfg.NodePoolLastWarning = strings.TrimSpace(value)
	case "node_pool_slot_map":
		cfg.NodePoolSlotMap = strings.TrimSpace(value)
	case "node_pool_enabled":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.NodePoolEnabled = &b
	case "node_pool_subscription_url":
		cfg.NodePoolSubscriptionURL = strings.TrimSpace(value)
	case "node_pool_mihomo_path":
		cfg.NodePoolMihomoPath = strings.TrimSpace(value)
	case "node_pool_port_base":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 1024 || v > 65000 {
			return fmt.Errorf("node_pool_port_base 需在 1024~65000 之间")
		}
		cfg.NodePoolPortBase = int(v)
	case "node_pool_selected":
		cfg.NodePoolSelected = splitLinesOrCommas(value)
	case "node_pool_refresh_min":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 || v > 1440 {
			return fmt.Errorf("node_pool_refresh_min 需在 0~1440 分钟之间")
		}
		cfg.NodePoolRefreshMin = int(v)
	case "node_pool_health_sec":
		v, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || v < 0 {
			return fmt.Errorf("node_pool_health_sec 必须是非负整数（秒，0=关闭）")
		}
		cfg.NodePoolHealthSec = &v
	case "engine_proxies":
		cfg.EngineProxies = splitLinesOrCommas(value)
	case "engine_retry_max_attempts":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 || v > 20 {
			return fmt.Errorf("engine_retry_max_attempts 需在 0~20 之间")
		}
		cfg.EngineRetryMaxAttempts = int(v)
	case "engine_models_refresh_sec":
		v, err := parseInt()
		if err != nil {
			return err
		}
		if v < 0 {
			return fmt.Errorf("engine_models_refresh_sec 不能为负")
		}
		cfg.EngineModelsRefreshSec = int(v)
	case "engine_free_only":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.EngineFreeOnly = &b
	case "engine_channel_order":
		v := strings.TrimSpace(value)
		if v != ChannelOrderWarpFirst && v != ChannelOrderKeyFirst {
			return fmt.Errorf("engine_channel_order 只能是 %s 或 %s", ChannelOrderWarpFirst, ChannelOrderKeyFirst)
		}
		cfg.EngineChannelOrder = v
	case "clash_external_url":
		cfg.ClashExternalURL = strings.TrimSpace(value)
	case "clash_auth_token":
		cfg.ClashAuthToken = strings.TrimSpace(value)
	case "clash_reg_enabled":
		b, err := parseBool()
		if err != nil {
			return err
		}
		cfg.ClashRegEnabled = &b
	case "clash_reg_last_sync":
		cfg.ClashRegLastSync = strings.TrimSpace(value)
	case "clash_reg_warning":
		cfg.ClashRegWarning = strings.TrimSpace(value)
	case "clash_reg_selected":
		cfg.ClashRegSelected = strings.TrimSpace(value)
	default:
		return fmt.Errorf("unknown config key: %s", key)
	}

	if err := m.saveConfig(cfg); err != nil {
		return err
	}
	// 端口变更由主进程看门狗在下一轮（≤30s）应用；此处不主动重启，
	// 避免与看门狗并发启停同一进程。
	return nil
}

// splitLinesOrCommas 把多行/逗号（中英文）混排文本切成有序去重列表。
func splitLinesOrCommas(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';' || r == '，' || r == '；'
	})
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		k := strings.TrimSpace(f)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// engineEnabled 引擎总开关（nil = 默认开启）。
// effectiveSocksUDP 决定下发给引擎的 warp.socks_udp：
//   - 节点池开启：用农场写入的值（槽位 0 的端口）；
//   - 节点池关闭：手填值优先，其次才是农场残留值（停用后会清空）。
//
// nodePoolHealthSec 巡检间隔：未设置默认 120s，0 = 关闭。
func nodePoolHealthSec(cfg Config) int {
	if cfg.NodePoolHealthSec == nil {
		return 120
	}
	return *cfg.NodePoolHealthSec
}

// effectiveSocksUDP 决定下发给引擎的 warp.socks_udp。
//
// 手动值永远优先：注册源（节点池）和握手 UDP 中继是两件事——实测过
// 「节点 TCP 能注册、UDP 转发不通」的订阅；这时应保留节点池做注册轮换，
// 同时把握手交给能用的本地代理（如 Clash 的 socks5）。
// 手动留空时才用农场槽位 0（或停用后的残留值）。
func effectiveSocksUDP(cfg Config, nodePoolOn bool) string {
	_ = nodePoolOn // 保留参数：调用点语义清晰，将来若要按模式切换再启用
	// 手动值支持多行候选（每行一个 socks5），第一行是当前生效值；
	// 巡检/应用会把「实测能转发 UDP 的那个」提到第一行。
	if manual := firstNonEmptyLine(cfg.EngineWarpSocksUDPManual); manual != "" {
		return manual
	}
	return strings.TrimSpace(cfg.EngineWarpSocksUDP)
}

// firstNonEmptyLine 取多行文本里第一个非空行。
func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if v := strings.TrimSpace(line); v != "" {
			return v
		}
	}
	return ""
}

// splitRelayCandidates 把手动中继按行拆成候选列表（去重、去空）。
func splitRelayCandidates(s string) []string {
	out := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, line := range strings.Split(s, "\n") {
		v := strings.TrimSpace(line)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func engineEnabled(cfg Config) bool {
	if cfg.EngineEnabled == nil {
		return true
	}
	return *cfg.EngineEnabled
}

// engineWarpEnabled 引擎 WARP 开关（nil = 默认开启）。
func engineWarpEnabled(cfg Config) bool {
	if cfg.EngineWarpEnabled == nil {
		return true
	}
	return *cfg.EngineWarpEnabled
}

// engineWarpAutoFallback WARP 池起不来时是否自动降级为直连（nil = 默认开启）。
func engineWarpAutoFallback(cfg Config) bool {
	if cfg.EngineWarpAutoFallback == nil {
		return true
	}
	return *cfg.EngineWarpAutoFallback
}

// engineFallbackDirect 代理全失败后是否直连兜底（nil = 默认开启）。
func engineFallbackDirect(cfg Config) bool {
	if cfg.EngineFallbackDirect == nil {
		return true
	}
	return *cfg.EngineFallbackDirect
}

// engineAnonymousConcurrency 匿名 lane 生效的并发上限：nil = 默认 2，
// 显式 0 = 关闭上限。负数按 0 处理。
func engineAnonymousConcurrency(cfg Config) int {
	if cfg.EngineAnonymousConcurrency == nil {
		return 2
	}
	if *cfg.EngineAnonymousConcurrency < 0 {
		return 0
	}
	return *cfg.EngineAnonymousConcurrency
}

// engineWarpStack 引擎 WARP 出口栈（ipv6 默认；ipv4 走 Cloudflare NAT 公网地址；dual 双栈）。
func engineWarpStack(cfg Config) string {
	switch strings.ToLower(strings.TrimSpace(cfg.EngineWarpStack)) {
	case "ipv4", "v4":
		return "ipv4"
	case "dual", "both":
		return "dual"
	default:
		return "ipv6"
	}
}

// engineFreeOnly 只暴露/路由免费模型（nil = 默认开启）。
//
// 默认开：本项目免费层存在的意义就是「不花钱用模型」。开着它，即使配了
// zen/go key，引擎也不会把付费模型列进 /v1/models，更不会路由过去 ——
// 避免客户端误选 claude-opus 之类把额度打光。用户确实想用付费模型时，
// 关掉这个勾选即可（付费 key 仍然保留，随时可切回）。
func engineFreeOnly(cfg Config) bool {
	if cfg.EngineFreeOnly == nil {
		return true
	}
	return *cfg.EngineFreeOnly
}

// 免费通道的顺序档位。
const (
	// ChannelOrderWarpFirst：先走 WARP 出口（引擎匿名通道），不通再用 key。
	//
	// 这是默认档。用户要的是「优先 warp，warp 完再用 key」——把 key 的额度
	// 留给 WARP 兜不住的场景，而不是让 key 先把额度烧光。
	ChannelOrderWarpFirst = "warp_first"
	// ChannelOrderKeyFirst：只用 key（v2.1 之前的行为），保留作回退档。
	//
	// 注意这一档**没有**「key 失败再降级到匿名」的路径：引擎在
	// anonymous=false 时压根不建匿名路由（internal/models/catalog.go:283-291），
	// key 全挂就是全挂。只有一个例外 —— 一个 key 都没配时，引擎不能既没有
	// key 又没有匿名路由，所以会强制开匿名。
	ChannelOrderKeyFirst = "key_first"
)

// engineChannelOrder 生效的通道顺序（空/非法值 = 默认 warp_first）。//
// 为什么不把非法值当错误：配置文件可能被手改过，一个手滑的值不该让整个
// 免费层起不来。回落默认值 + 面板显示实际生效值，比启动失败友好。
func engineChannelOrder(cfg Config) string {
	switch strings.TrimSpace(cfg.EngineChannelOrder) {
	case ChannelOrderKeyFirst:
		return ChannelOrderKeyFirst
	default:
		return ChannelOrderWarpFirst
	}
}

// ConfigView 是前端 /api/admin/config 的响应形态（密码脱敏）。
// ConfigView 前端视图（v2.0.0 精简：免费层配置项已移除）。
type ConfigView struct {
	BaseURL           string            `json:"base_url"`
	Redaction         *redaction.Config `json:"redaction,omitempty"`
	DefaultPassword   string            `json:"default_password"`
	HasPassword       bool              `json:"has_password"`
	CallLogMax        int64             `json:"call_log_max"`
	UiPollIntervalSec int               `json:"ui_poll_interval_sec"`
	HasGatewayKey     bool              `json:"has_gateway_key"`
	GatewayKey        string            `json:"gateway_key"`

	// 服务端口
	GatewayPort  uint16 `json:"gateway_port"`
	ProviderPort uint16 `json:"provider_port"`
	// 生效值（含环境槽位/默认值），供设置页「端口占用」展示
	GatewayPortEffective  uint16 `json:"gateway_port_effective"`
	ProviderPortEffective uint16 `json:"provider_port_effective"`

	// 免费层引擎（40080）
	EngineEnabled        bool   `json:"engine_enabled"`
	EngineWarpEnabled    bool   `json:"engine_warp_enabled"`
	EngineWarpPoolSize   int    `json:"engine_warp_pool_size"`
	EngineWarpSourceIPv6 string `json:"engine_warp_source_ipv6"`
	// EngineWarpSocksUDPManual 面板手填的 UDP 中继；节点池开启时以农场为准。
	EngineWarpSocksUDPManual string `json:"engine_warp_socks_udp_manual"`
	// NodePoolEnabled 节点池是否在管理注册/中继（面板据此锁定手填中继）。
	NodePoolEnabled        bool     `json:"node_pool_enabled"`
	EngineProxies          []string `json:"engine_proxies"`
	EngineRetryMaxAttempts int      `json:"engine_retry_max_attempts"`
	EngineModelsRefreshSec int      `json:"engine_models_refresh_sec"`
	// EngineFreeOnly 只暴露/路由免费模型（默认 true）。
	EngineFreeOnly bool `json:"engine_free_only"`
	// EngineChannelOrder 生效的通道顺序（warp_first / key_first，默认 warp_first）。
	EngineChannelOrder string `json:"engine_channel_order"`
	// EngineAnonymousBackoffThreshold 匿名通道熔断阈值；0 = 关闭（默认）。
	//
	// 下发给前端是为了让面板文案与真实参数同源 —— 否则后端改成关闭、
	// 前端还写着「连续失败达 6 次熔断」，面板就会开始说谎。
	EngineAnonymousBackoffThreshold int `json:"engine_anonymous_backoff_threshold"`
	// EngineWarpAutoFallback WARP 池空时自动降级为直连（默认 true）。
	EngineWarpAutoFallback bool `json:"engine_warp_auto_fallback"`
	// EngineAttemptTimeoutSec 单次上游尝试超时上限（秒，0 = 不设上限）。
	EngineAttemptTimeoutSec int `json:"engine_attempt_timeout_sec"`
	// EngineFirstEventTimeoutSec 首个 SSE 事件等待上限（秒，0 = 不启用）。
	EngineFirstEventTimeoutSec int `json:"engine_first_event_timeout_sec"`
	// EngineAnonymousConcurrency 匿名模型调用并发上限（默认 2；0 = 不限）。
	EngineAnonymousConcurrency int `json:"engine_anonymous_concurrency"`
	// EngineFallbackDirect 代理全失败后是否直连兜底（默认 true）。
	EngineFallbackDirect bool `json:"engine_fallback_direct"`
}

// ConfigViewOf 生成前端视图（密码脱敏为掩码）。
func (m *Manager) ConfigViewOf() ConfigView {
	cfg := m.loadConfig()
	callLogMax := cfg.CallLogMax
	if callLogMax <= 0 {
		callLogMax = 5000
	}
	return ConfigView{
		BaseURL:           cfg.BaseURL,
		Redaction:         cfg.Redaction,
		DefaultPassword:   maskSecret(cfg.DefaultPassword),
		HasPassword:       cfg.DefaultPassword != "",
		CallLogMax:        callLogMax,
		UiPollIntervalSec: uiPollIntervalSecOf(cfg),
		HasGatewayKey:     cfg.GatewayKey != "",
		GatewayKey:        maskSecret(cfg.GatewayKey),

		GatewayPort:              cfg.GatewayPort,
		ProviderPort:             cfg.ProviderPort,
		GatewayPortEffective:     m.managerGatewayPort(),
		ProviderPortEffective:    m.managerProviderPort(),
		EngineEnabled:            engineEnabled(cfg),
		EngineWarpEnabled:        engineWarpEnabled(cfg),
		EngineWarpPoolSize:       cfg.EngineWarpPoolSize,
		EngineWarpSourceIPv6:     cfg.EngineWarpSourceIPv6,
		EngineWarpSocksUDPManual: cfg.EngineWarpSocksUDPManual,
		NodePoolEnabled:          m.nodePoolOn(cfg),
		EngineProxies:            cfg.EngineProxies,
		EngineRetryMaxAttempts:   cfg.EngineRetryMaxAttempts,
		EngineModelsRefreshSec:   cfg.EngineModelsRefreshSec,
		EngineFreeOnly:           engineFreeOnly(cfg),
		EngineChannelOrder:       engineChannelOrder(cfg),
		// 熔断阈值同源下发：前端文案直接用它，不另写一份常量。
		EngineAnonymousBackoffThreshold: anonymousBackoffThreshold,
		EngineWarpAutoFallback:          engineWarpAutoFallback(cfg),
		EngineAttemptTimeoutSec:         cfg.EngineAttemptTimeoutSec,
		EngineFirstEventTimeoutSec:      cfg.EngineFirstEventTimeoutSec,
		EngineAnonymousConcurrency:      engineAnonymousConcurrency(cfg),
		EngineFallbackDirect:            engineFallbackDirect(cfg),
	}
}

// defaultUiPollIntervalSec 界面轮询间隔默认值（秒，U3）。
const defaultUiPollIntervalSec = 5

// uiPollIntervalSecOf 生效的界面轮询间隔（秒）：nil（未设置）与非法值
// （负数或 >60）回退默认 5；显式 0 = 关闭轮询，1~60 直接用。
func uiPollIntervalSecOf(cfg Config) int {
	if cfg.UiPollIntervalSec == nil {
		return defaultUiPollIntervalSec
	}
	if *cfg.UiPollIntervalSec < 0 || *cfg.UiPollIntervalSec > 60 {
		return defaultUiPollIntervalSec
	}
	return *cfg.UiPollIntervalSec
}

// effectiveGatewayKey 生效的统一网关密钥：优先环境变量 OPCODE2API_GATEWAY_KEY
// （systemd EnvironmentFile / 自定义部署注入，与 OPCODE2API_GATEWAY_PORT 同级），
// 其次 config.gateway_key，否则回退默认 unifiedGatewayKey（"sk-unified-local"）。
func effectiveGatewayKey(cfg Config) string {
	if s := strings.TrimSpace(os.Getenv("OPCODE2API_GATEWAY_KEY")); s != "" {
		return s
	}
	if cfg.GatewayKey != "" {
		return cfg.GatewayKey
	}
	return unifiedGatewayKey
}

// maskSecret 非空秘密展示为 ***。
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	return strings.Repeat("*", len(s))
}

// FirstEgressProxy 从出口代理列表里取第一个可用代理（跳过空项与 direct）。
//
// 用途：设置页的「出口代理」是全局唯一维护入口；自定义源勾选「使用代理」时
// 只存布尔标记，出站装配时再用本函数解析具体地址。返回空串 = 直连。
func FirstEgressProxy(proxies []string) string {
	for _, p := range proxies {
		p = strings.TrimSpace(p)
		if p == "" || strings.EqualFold(p, "direct") {
			continue
		}
		return p
	}
	return ""
}
