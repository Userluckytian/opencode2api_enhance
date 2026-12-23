package manager

// 直连起步模式下的「本机出口 IP」探测（面板展示 + 引导卡自检）。
//
// 背景：三态阶梯的起点是直连——未 Clash 接管时匿名流量直接用本机 IP。
// 用户需要一眼看清"我现在是从哪个 IP 出去的"，以及"这台电脑不挂代理
// 到底能不能摸到 opencode.ai"。两条都必须**绕开环境代理/系统代理**
// （http.Transport Proxy=nil），否则测的就不是直连。
//
// 探测目标全部可注入（测试用 httptest），生产默认公网端点；任何失败
// 只留空字段，绝不影响引擎与状态接口。

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// 注入点：单测替换，避免真实外网。
var (
	directIPServices = []string{
		"https://api.ipify.org",
		"https://ifconfig.me/ip",
	}
	directReachURLs = []string{
		"https://opencode.ai/zen/v1/models",
	}
)

// directTransport 显式禁用一切代理（环境变量、系统配置都不作数），
// 这就是「直连」二字的实现。连接超时收紧到 5s，整体 8s。
var directTransport = &http.Transport{
	Proxy: nil,
	DialContext: (&net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 5 * time.Second,
	}).DialContext,
	TLSHandshakeTimeout: 5 * time.Second,
	MaxIdleConns:        2,
	DisableKeepAlives:   true,
}

func directClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: directTransport}
}

// probeDirectEgressCached 返回缓存的本机直连出口 IP（≥10 分钟内的结果直接用，
// 过期惰性刷新）。失败时返回旧缓存（哪怕过期）与空串，不报错。
func (m *Manager) probeDirectEgressCached() (ip string, at time.Time) {
	m.directEgressMu.Lock()
	cached, cachedAt := m.directEgressIP, m.directEgressAt
	m.directEgressMu.Unlock()
	if cached != "" && time.Since(cachedAt) < 10*time.Minute {
		return cached, cachedAt
	}
	ip = probeDirectIPNow()
	if ip == "" {
		// 探测失败：保留旧值展示（可能过期），但不刷新时间戳。
		return cached, cachedAt
	}
	now := time.Now()
	m.directEgressMu.Lock()
	m.directEgressIP, m.directEgressAt = ip, now
	m.directEgressMu.Unlock()
	return ip, now
}

// probeDirectIPNow 依次试 IP 回显服务，5s 超时。任何一家先出结果算谁。
func probeDirectIPNow() string {
	client := directClient(5 * time.Second)
	for _, u := range directIPServices {
		resp, err := client.Get(u)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		if err != nil {
			continue
		}
		ip := strings.TrimSpace(string(body))
		if ip != "" && len(ip) <= 45 && !strings.ContainsAny(ip, " \n<\"") {
			return ip
		}
	}
	return ""
}

// DirectProbeResult GET /api/admin/free-tier/direct-probe 响应。
type DirectProbeResult struct {
	Reachable bool   `json:"reachable"`
	EgressIP  string `json:"egress_ip,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// directEgressForStatus 状态接口专用：只读缓存，过期时后台刷新，绝不阻塞调用方
// （status 面板 5s 轮询，同步探测会拖垮接口）。首次为空串，几秒后自然有值。
func (m *Manager) directEgressForStatus() string {
	m.directEgressMu.Lock()
	ip, at := m.directEgressIP, m.directEgressAt
	fetching := m.directEgressFetching
	need := ip == "" || time.Since(at) >= 10*time.Minute
	if need && !fetching {
		m.directEgressFetching = true
	}
	m.directEgressMu.Unlock()
	if need && !fetching {
		go func() {
			got := probeDirectIPNow()
			m.directEgressMu.Lock()
			m.directEgressFetching = false
			if got != "" {
				m.directEgressIP, m.directEgressAt = got, time.Now()
			}
			m.directEgressMu.Unlock()
		}()
	}
	return ip
}

// ProbeDirectReachability 实时自检：直连 GET 上游 models 端点 + 出口 IP。
// 供引导卡渲染「直连可达 · 你的出口 x.x.x.x」或「直连不可达」。
func (m *Manager) ProbeDirectReachability() DirectProbeResult {
	res := DirectProbeResult{}
	client := directClient(8 * time.Second)
	started := time.Now()
	ok := false
	var lastErr string
	for _, u := range directReachURLs {
		resp, err := client.Get(u)
		if err != nil {
			lastErr = err.Error()
			continue
		}
		// 401/403 也算可达：TCP+TLS+HTTP 都走通了，只是未带 key。
		resp.Body.Close()
		if resp.StatusCode < 500 {
			ok = true
			break
		}
		lastErr = fmt.Sprintf("上游返回 %d", resp.StatusCode)
	}
	res.Reachable = ok
	res.LatencyMs = time.Since(started).Milliseconds()
	if !ok && lastErr != "" {
		res.Error = lastErr
	}
	ip, _ := m.probeDirectEgressCached()
	res.EgressIP = ip
	return res
}
