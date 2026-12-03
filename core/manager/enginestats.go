package manager

// 引擎稳定性计数（429 / fallback / 流失败）。
//
// 数据来自引擎 stdout 的结构化事件，与 call-metrics 共用同一次增量扫描：
// 这样不会为了一个面板数字再读一遍几十 MB 的日志。计数按“今天”保存到
// runtime/free-tier/stability.json，管理器重启后仍能看到当天累计值。
//
// 注意：引擎日志被清空/轮转时，消费端会从头重扫；这时计数也一起归零，
// 避免同一批事件被重复累加。面板文案写明“今日（自上次日志重置）”。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// EngineStabilityStats 今日稳定性事件计数。
type EngineStabilityStats struct {
	Date            string `json:"date"`
	Requests        int64  `json:"requests"`
	Quota429        int64  `json:"quota_429"`
	Fallbacks       int64  `json:"fallbacks"`
	WarpUnavailable int64  `json:"warp_unavailable"`
	StreamFailed    int64  `json:"stream_failed"`
	RequestFailed   int64  `json:"request_failed"`
	Rotations       int64  `json:"rotations"`
	QueueWaits      int64  `json:"queue_waits"`
	QueueWaitMS     int64  `json:"queue_wait_ms"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// EngineStabilityView 带比率的只读视图（前端直接展示）。
type EngineStabilityView struct {
	EngineStabilityStats
	// QuotaRate / FallbackRate / StreamFailRate 均为事件数 / 请求数（0~1）。
	QuotaRate      float64 `json:"quota_rate"`
	FallbackRate   float64 `json:"fallback_rate"`
	StreamFailRate float64 `json:"stream_fail_rate"`
	QueueAvgMS     float64 `json:"queue_avg_ms"`
}

var engineStabilityMu sync.Mutex

func (m *Manager) engineStabilityPath() string {
	return filepath.Join(m.paths.FreeTierEngineDir(), "stability.json")
}

func todayString() string { return time.Now().Format("2006-01-02") }

// loadEngineStabilityLocked 读计数；跨天或文件损坏时从今天重新开始。
func (m *Manager) loadEngineStabilityLocked() EngineStabilityStats {
	out := EngineStabilityStats{Date: todayString()}
	raw, err := os.ReadFile(m.engineStabilityPath())
	if err != nil {
		return out
	}
	var saved EngineStabilityStats
	if json.Unmarshal(raw, &saved) != nil || saved.Date != out.Date {
		return out
	}
	return saved
}

// saveEngineStabilityLocked 落盘；失败只影响观测，不影响推理。
func (m *Manager) saveEngineStabilityLocked(st EngineStabilityStats) {
	if st.Date == "" {
		st.Date = todayString()
	}
	st.UpdatedAt = time.Now().Format(time.RFC3339)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.engineStabilityPath()), 0o755); err != nil {
		return
	}
	_ = writeFileAtomic(m.engineStabilityPath(), data)
}

// recordEngineStabilityEvent 把一条引擎事件累加进今日计数。
func (st *EngineStabilityStats) recordEngineStabilityEvent(line engineLogLine) bool {
	if st.Date == "" {
		st.Date = todayString()
	}
	// 只统计今天的事件：首次扫描历史日志时不要把前几天的 429 算进来。
	if line.Time != "" {
		if t, err := time.Parse(time.RFC3339, line.Time); err == nil && t.Local().Format("2006-01-02") != st.Date {
			return false
		}
	}
	switch line.Event {
	case "request_routed":
		st.Requests++
	case "free_tier_429_body":
		st.Quota429++
	case "warp_proxy_fallback":
		st.Fallbacks++
		if line.WarpStatus == 0 || strings.Contains(strings.ToLower(line.WarpError), "unavailable") {
			st.WarpUnavailable++
		}
	case "stream_failed":
		st.StreamFailed++
	case "request_failed":
		st.RequestFailed++
	case "session_identity_rotated":
		st.Rotations++
	case "anonymous_concurrency_acquired":
		st.QueueWaits++
		st.QueueWaitMS += line.WaitedMS
	default:
		return false
	}
	return true
}

// EngineStabilityStatsOf 返回今日计数与比率。
func (m *Manager) EngineStabilityStatsOf() EngineStabilityView {
	engineStabilityMu.Lock()
	st := m.loadEngineStabilityLocked()
	engineStabilityMu.Unlock()
	return stabilityViewOf(st)
}

func stabilityViewOf(st EngineStabilityStats) EngineStabilityView {
	view := EngineStabilityView{EngineStabilityStats: st}
	if st.Requests > 0 {
		view.QuotaRate = float64(st.Quota429) / float64(st.Requests)
		view.FallbackRate = float64(st.Fallbacks) / float64(st.Requests)
		view.StreamFailRate = float64(st.StreamFailed) / float64(st.Requests)
	}
	if st.QueueWaits > 0 {
		view.QueueAvgMS = float64(st.QueueWaitMS) / float64(st.QueueWaits)
	}
	return view
}

// consumeEngineStability 在 callmetric 的同一遍扫描里累加事件。
// rewound 表示日志被截断/轮转，调用方应把今日计数归零后再扫。
func (m *Manager) consumeEngineStability(lines []engineLogLine, rewound bool) {
	engineStabilityMu.Lock()
	defer engineStabilityMu.Unlock()
	st := m.loadEngineStabilityLocked()
	if rewound {
		st = EngineStabilityStats{Date: todayString()}
	}
	changed := rewound
	for _, line := range lines {
		if st.recordEngineStabilityEvent(line) {
			changed = true
		}
	}
	if changed {
		m.saveEngineStabilityLocked(st)
	}
}
