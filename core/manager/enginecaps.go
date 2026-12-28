package manager

// 引擎能力探测。
//
// 为什么需要：上游 fork 的 tag（1a208ac，v1.5.1-win.1）与本地补丁链并不
// 总是同源——开发机 bin/ 里的引擎可能带 registration_proxies，正式版引擎
// 却没有。管理器如果照常把新字段写进 config.json，引擎会按「未知字段」
// 直接退出（DisallowUnknownFields），表现为 OpenCode 起不来。
//
// 为什么不用版本号：同一 tag 的自编译产物里有没有这些字段完全取决于是否
// 打了补丁，版本号区分不了。Go 会把 struct tag 编进二进制，直接搜字符串
// 是这里最可靠的判据。

import (
	"bytes"
	"log/slog"
	"os"
	"sync"
)

// engineCapabilityKey 缓存的键：路径 + 大小 + 修改时间。
type engineCapabilityKey struct {
	path    string
	size    int64
	modNano int64
	support bool
}

// engineCapabilityMarkers 每个能力在二进制里的唯一标记（JSON tag 或函数名）。
const (
	engineMarkerRegistrationProxies  = "registration_proxies"
	engineMarkerAnonymousConcurrency = "max_anonymous_concurrency"
	engineMarkerDirectRoutes         = "DirectNetwork"
	engineMarkerFallbackLast         = "primaryCandidate"
	engineMarkerWarpCooldownConfig   = "quota_cooldown_seconds"
)

var (
	engineCapMu    sync.Mutex
	engineCapCache = map[string]engineCapabilityKey{}
)

// engineHasMarker 判断当前引擎二进制是否包含某个能力标记。读不到文件时
// 按「不支持」处理（保守）。
func (m *Manager) engineHasMarker(marker string) bool {
	path := m.EngineBinPath()
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	key := engineCapabilityKey{path: path, size: st.Size(), modNano: st.ModTime().UnixNano()}
	cacheKey := marker + "\x00" + path

	engineCapMu.Lock()
	if cached, ok := engineCapCache[cacheKey]; ok && cached == key {
		engineCapMu.Unlock()
		return true
	}
	engineCapMu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	support := bytes.Contains(raw, []byte(marker))

	key.support = support
	engineCapMu.Lock()
	engineCapCache[cacheKey] = key
	engineCapMu.Unlock()

	if !support {
		slog.Info("engine does not support a stability feature; manager will omit it",
			"engine", path, "marker", marker)
	}
	return support
}

// engineSupportsRegistrationProxies 判断当前引擎二进制是否支持
// warp.registration_proxies。
func (m *Manager) engineSupportsRegistrationProxies() bool {
	return m.engineHasMarker(engineMarkerRegistrationProxies)
}

// engineSupportsAnonymousConcurrency 判断当前引擎二进制是否支持
// performance.max_anonymous_concurrency。
func (m *Manager) engineSupportsAnonymousConcurrency() bool {
	return m.engineHasMarker(engineMarkerAnonymousConcurrency)
}

// engineSupportsDirectRoutes 判断当前引擎二进制是否支持 direct4 / direct6。
func (m *Manager) engineSupportsDirectRoutes() bool {
	return m.engineHasMarker(engineMarkerDirectRoutes)
}

// engineSupportsFallbackLast 判断当前引擎是否支持「直连只在最后」的匿名游标。
// 旧引擎没有这个约束，追加的 direct 可能按 affinity 哈希被首先选中。
func (m *Manager) engineSupportsFallbackLast() bool {
	return m.engineHasMarker(engineMarkerFallbackLast)
}

// engineSupportsWarpCooldownConfig 判断当前引擎二进制是否支持
// warp.quota_cooldown_seconds / warp.recheck_seconds（补丁 09）。
// 管理器当前尚未下发这两个字段；将来下发前必须先过此门，否则
// DisallowUnknownFields 会让旧引擎直接启动失败。
func (m *Manager) engineSupportsWarpCooldownConfig() bool {
	return m.engineHasMarker(engineMarkerWarpCooldownConfig)
}
