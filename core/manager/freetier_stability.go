package manager

// 免费层稳定性相关的配置推导。
//
// 这里的三件事都遵循同一个原则：用户配置保留“目标值”，真正写给引擎的是
// “当前环境下可用的生效值”。这样环境恢复（节点变多、引擎升级）后，下一次
// 启动/应用会自动回到用户的目标，而不是像旧 clamp 那样把目标永久改小。

import (
	"log"
	"strings"
)

// clampPoolSize 返回出口池在当前注册源数量下的生效上限。
//
// 目标值小于 2 时保持原值（引擎允许 1）；只有目标超过可用源时才压到源数量，
// 且最少保留 2，避免只剩 1 个源时把池压成 1 个出口、没有任何替代空间。
func clampPoolSize(desired, sources int) int {
	if desired <= 0 || sources <= 0 {
		return desired
	}
	if sources < 2 {
		sources = 2
	}
	if desired > sources {
		return sources
	}
	return desired
}

// effectiveWarpPoolSize 引擎实际使用的出口池大小。
//
// 旧实现把 clamp 结果写回 config，导致「目标 16 → 实际 8」之后永远回不到 16，
// 即使后来节点变多；这里只算不写，用户目标值保留在 engine_warp_pool_size。
func (m *Manager) effectiveWarpPoolSize(cfg Config) int {
	desired := cfg.EngineWarpPoolSize
	if desired <= 0 {
		desired = defaultWarpPoolSize
	}
	if !m.nodePoolOn(cfg) {
		return desired
	}
	nodes := dedupeNodes(m.farmNodes())
	if len(nodes) == 0 {
		return desired
	}
	return clampPoolSize(desired, len(nodes))
}

// effectiveAnonymousConcurrency 引擎实际写入的匿名模型调用并发上限。
//
// 旧引擎不认识这个字段，写了会因 DisallowUnknownFields 启动失败；能力探测
// 不到时按 0（不限）下发，保持向后兼容。
func (m *Manager) effectiveAnonymousConcurrency(cfg Config) int {
	value := engineAnonymousConcurrency(cfg)
	if value <= 0 {
		return 0
	}
	if !m.engineSupportsAnonymousConcurrency() {
		return 0
	}
	return value
}

// isDirectProxyEntry 判断一项是否是直连路由（direct / direct4 / direct6）。
func isDirectProxyEntry(entry string) bool {
	switch strings.ToLower(strings.TrimSpace(entry)) {
	case "direct", "direct4", "direct6":
		return true
	default:
		return false
	}
}

// engineProxies 生成写进引擎 config 的出口代理链。
//
// 规则：
//  1. 用户列表为空 → 只写 direct（保持旧行为）；
//  2. 引擎不支持 direct4/direct6 → 降级成 direct，避免旧引擎启动失败；
//  3. engine_fallback_direct 开启、引擎支持 fallback-last（补丁 06）且列表里
//     没有直连项 → 在链尾追加 direct。旧引擎没有游标约束，追加的直连可能被
//     首先选中，所以不追加；
//  4. 去重，保留用户顺序。
func (m *Manager) engineProxies(cfg Config) []string {
	supportDirect := m.engineSupportsDirectRoutes()
	out := make([]string, 0, len(cfg.EngineProxies)+1)
	seen := map[string]bool{}
	add := func(entry string) {
		entry = strings.TrimSpace(entry)
		if entry == "" || seen[entry] {
			return
		}
		seen[entry] = true
		out = append(out, entry)
	}
	for _, entry := range cfg.EngineProxies {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if !supportDirect && isDirectProxyEntry(entry) && strings.ToLower(entry) != "direct" {
			log.Printf("engine does not support %s; falling back to direct", entry)
			entry = "direct"
		}
		add(entry)
	}
	if len(out) == 0 {
		add("direct")
	} else if engineFallbackDirect(cfg) && m.engineSupportsFallbackLast() {
		hasDirect := false
		for _, entry := range out {
			if isDirectProxyEntry(entry) {
				hasDirect = true
				break
			}
		}
		if !hasDirect {
			add("direct")
		}
	}
	return out
}
