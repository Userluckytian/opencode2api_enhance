package main

// 诊断面（v2.1）：四服务自检 + 引擎实时 + 失败聚合 + 手动模型探测。
//
// 为什么单独做一组端点：这些问题此前只能靠翻日志或手工 curl 定位
//（例如「429 是不是我们的 bug」「40080 到底起没起」「某个模型现在能不能用」）。
// 这里把排查动作收口成一次点击。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/6Kmfi6HP/opencode2api/core/manager"
)

// diagHTTPClient 本地探测专用 client：不走系统代理。
//
// 本机 127.0.0.1 的请求若走 HTTP_PROXY 会被转发到外部代理，代理无法连回本机端口，
// 表现为「连接挂住直到超时」。这里显式禁用代理。
var diagHTTPClient = &http.Client{
	Timeout: 65 * time.Second,
	Transport: &http.Transport{
		Proxy:             nil, // 不用任何代理
		MaxIdleConns:      16,
		IdleConnTimeout:   30 * time.Second,
		DisableKeepAlives: false,
	},
}

// ---- 自检 ----

// DiagCheck 单项自检结果。
type DiagCheck struct {
	Name       string `json:"name"`
	Target     string `json:"target"`
	OK         bool   `json:"ok"`
	Detail     string `json:"detail,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// DiagReport 自检总报告。
type DiagReport struct {
	Checks      []DiagCheck `json:"checks"`
	GeneratedAt string      `json:"generated_at"`
}

// diagHandler GET /api/admin/diag → 一次性自检（进程 / 引擎 / 供应商 / 配置 / 二进制）。
func diagHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSONResp(w, runDiag(r.Context(), m))
	}
}

// runDiag 执行全部自检项。
func runDiag(ctx context.Context, m *manager.Manager) DiagReport {
	rep := DiagReport{GeneratedAt: time.Now().Format(time.RFC3339)}

	// 1) 管理进程自身（能跑到这里就说明 HTTP 正常）
	rep.Checks = append(rep.Checks, DiagCheck{
		Name:   "manager",
		Target: "127.0.0.1:" + port,
		OK:     true,
		Detail: versionString(),
	})

	// 2) 免费层引擎（40080）：从状态里拿端口，避免重复推导
	st := m.FreeTierEngineStatus()
	rep.Checks = append(rep.Checks, probeEngineStatus(ctx, st))

	// 3) 供应商服务（30080）
	view := m.ConfigViewOf()
	rep.Checks = append(rep.Checks, probeHealth(ctx, view.ProviderPortEffective))

	// 4) 配置文件
	rep.Checks = append(rep.Checks, checkConfigFile(configPath))

	// 5) 引擎二进制
	rep.Checks = append(rep.Checks, DiagCheck{
		Name:   "engine_binary",
		Target: st.BinPath,
		OK:     st.BinExists,
		Detail: map[bool]string{true: "已安装", false: "未安装（把 opencode2api-win 放到 bin/ 目录）"}[st.BinExists],
	})

	return rep
}

// probeEngineStatus 检查引擎可用状态。直接复用 FreeTierEngineStatus() 的解析结果，
// 区分「进程未运行 / 重启窗口反代 502 / 引擎活着但 WARP 池不可用（503）」，不再只甩一个 HTTP 状态码。
func probeEngineStatus(ctx context.Context, st manager.FreeTierEngineStatus) DiagCheck {
	target := fmt.Sprintf("127.0.0.1:%d", st.Port)
	chk := DiagCheck{Name: "engine", Target: target}
	start := time.Now()
	defer func() { chk.DurationMS = time.Since(start).Milliseconds() }()

	if st.Running {
		chk.OK = st.Healthy
		detail := fmt.Sprintf("运行中 · ready=%v · 模型 %d/%d · WARP 活跃 %d/%d",
			st.Healthy, st.ModelShown, st.ModelTotal, st.WarpActive, st.WarpSize)
		if st.WarpQuotaPausedUntil != "" {
			if t, err := time.Parse(time.RFC3339, st.WarpQuotaPausedUntil); err == nil {
				detail += fmt.Sprintf(" · 上游额度限流冷却至 %s", t.Local().Format("15:04:05"))
			}
		} else if st.Error != "" {
			detail += " · 原因: " + st.Error
		}
		chk.Detail = detail
		return chk
	}
	// st.Running=false：区分端口没人听 vs 反代未通
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, http.MethodGet, "http://"+target+"/healthz", nil)
	resp, err := diagHTTPClient.Do(req)
	if err != nil {
		chk.Detail = "引擎未启动或正在重启（40080 无响应）"
		return chk
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	chk.Detail = fmt.Sprintf("引擎未就绪（HTTP %d；反代在线，若刚点重启请等 WARP 首次注册）", resp.StatusCode)
	if st.Error != "" {
		chk.Detail += " · " + st.Error
	}
	return chk
}

// probeHealth 检查供应商服务 /health。
func probeHealth(ctx context.Context, port uint16) DiagCheck {
	target := fmt.Sprintf("127.0.0.1:%d", port)
	chk := DiagCheck{Name: "provider", Target: target}
	start := time.Now()
	defer func() { chk.DurationMS = time.Since(start).Milliseconds() }()

	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, "http://"+target+"/health", nil)
	if err != nil {
		chk.Detail = err.Error()
		return chk
	}
	resp, err := diagHTTPClient.Do(req)
	if err != nil {
		chk.Detail = "供应商服务未响应（未启动）"
		return chk
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	chk.OK = resp.StatusCode == http.StatusOK
	chk.Detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
	return chk
}

// checkConfigFile 检查配置文件可解析、providers 可读。
func checkConfigFile(path string) DiagCheck {
	chk := DiagCheck{Name: "config", Target: path}
	start := time.Now()
	defer func() { chk.DurationMS = time.Since(start).Milliseconds() }()

	cfg := loadConfig(path)
	chk.OK = true
	if len(cfg.Providers) == 0 {
		chk.Detail = "可读，providers 为空（纯插件供应商模式）"
	} else {
		chk.Detail = fmt.Sprintf("可读，providers=%d", len(cfg.Providers))
	}
	return chk
}

// ---- 模型手动探测 ----

// ModelProbeRequest 单个/全量探测请求。
type ModelProbeRequest struct {
	Model string `json:"model,omitempty"`
}

// ModelProbeResult 单模型探测结果。
type ModelProbeResult struct {
	Model     string `json:"model"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
	Preview   string `json:"preview,omitempty"`
	// RetryAfterSeconds 上游 429 带的 Retry-After（秒）；0 = 没有该头。
	//
	// 免费额度耗尽时上游会明确告诉你要等多久（实测 ~20h）。把它抛到界面，
	// 用户才知道「该等」还是「该换账号」，否则只能反复点探测。
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
	// RetryAfterAt 换算出的重置时刻（RFC3339，空 = 未知）。
	RetryAfterAt string `json:"retry_after_at,omitempty"`
}

// modelProbeHandler POST /api/admin/free-tier/probe
//
// 对引擎发起一次最小 chat 请求（max_tokens=32），用真实状态码判定模型是否可用。
//
// 为什么不是更小的值：有些模型（如 crouton-alpha-free）对 max_output_tokens
// 有下限要求（上游报 max_output_tokens must be at least 16），用 8 会被直接
// 400 拒绝 —— 那是**探测参数**的问题、不是模型不可用，会在调用日志里留下
// 一批假的「上游 400」记录，误导排障。32 高于已知下限又不浪费额度。
// 这是引擎自带 availability 探测之外的**手动复核**：点一下就知道当下的真实结果。
func modelProbeHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req ModelProbeRequest
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)

		var targets []string
		if model := strings.TrimSpace(req.Model); model != "" {
			targets = []string{model}
		} else {
			view := m.FreeTierModels(r.Context())
			// 全量探测跟随「只使用免费模型」：开了 free_only 时引擎本来就不会
			// 暴露付费模型，此时挨个去探付费模型既浪费上游配额、又会得到一堆
			// 无意义的失败（引擎按 free_only 直接拒绝），对排障没有帮助。
			for _, it := range view.Models {
				if !it.Available {
					continue
				}
				if view.FreeOnly && !it.Free {
					continue
				}
				targets = append(targets, it.ID)
			}
			// 全量探测上限：避免一次点出几十个上游请求
			const maxBatch = 20
			if len(targets) > maxBatch {
				targets = targets[:maxBatch]
			}
		}
		if len(targets) == 0 {
			writeJSONResp(w, map[string]any{"results": []ModelProbeResult{}, "note": "没有可探测的模型（引擎未就绪）"})
			return
		}

		st := m.FreeTierEngineStatus()
		if !st.Running {
			writeJSONResp(w, map[string]any{
				"results": []ModelProbeResult{},
				"note":    "引擎未运行，无法探测",
			})
			return
		}
		// 引擎「不健康」时（典型：WARP 出口全部冷却）推理请求会挂起等待可用出口，
		// 探测会卡住几十秒。这里先做健康预判，不健康就立刻给出明确原因。
		if st.WarpStatus == "unavailable" && st.WarpActive == 0 {
			writeJSONResp(w, map[string]any{
				"results": []ModelProbeResult{},
				"note": fmt.Sprintf(
					"引擎当前无可用出口（WARP 活跃 0 / 冷却 %d），推理请求会挂起，已跳过探测。请等待出口冷却结束或更换出口配置。",
					st.WarpCooling),
			})
			return
		}

		base := fmt.Sprintf("http://127.0.0.1:%d", st.Port)
		results := make([]ModelProbeResult, len(targets))
		// 先打一发再决定要不要批量：如果这次失败是「引擎层面不可用」
		// （熔断 / 全部出口被封 / 池子空），其余模型必然是同一个 503 ——
		// 让用户看 20 行一样的 503 没有任何信息量，直接早停 + 人话原因。
		first := probeOneModel(r.Context(), base, st.APIKey, targets[0])
		results[0] = first
		m.NoteProbeResult(first.Model, first.OK, first.Status)
		if first.RetryAfterSeconds > 0 {
			m.NoteRetryAfter(first.Model, first.RetryAfterSeconds)
		}
		if note, laneDown := probeLaneDownNote(first, st.WarpCooling); laneDown {
			writeJSONResp(w, map[string]any{"results": results[:1], "note": note})
			return
		}
		// 并发探测：每个模型是一次真实 chat 请求，单模型可能耗时数秒；串行
		// 跑 20 个会把「全量探测」变成等两三分钟。这里限并发 6，既不压垮
		// 引擎（免费层对并发敏感）又把总耗时压到最长的那一个。
		const probeConcurrency = 6
		sem := make(chan struct{}, probeConcurrency)
		var wg sync.WaitGroup
		for i, id := range targets {
			if i == 0 {
				continue // 第一发已经单独跑过
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int, modelID string) {
				defer wg.Done()
				defer func() { <-sem }()
				results[idx] = probeOneModel(r.Context(), base, st.APIKey, modelID)
				m.NoteProbeResult(modelID, results[idx].OK, results[idx].Status)
				// 把 429 的重置提示记下来，供模型列表显示「额度何时重置」。
				// 引擎只写 reason=http_429，不写 Retry-After，所以这里是唯一
				// 能拿到它的地方。
				if r2 := results[idx]; r2.RetryAfterSeconds > 0 {
					m.NoteRetryAfter(modelID, r2.RetryAfterSeconds)
				}
			}(i, id)
		}
		wg.Wait()
		writeJSONResp(w, map[string]any{"results": results})
	}
}

// probeLaneDownNote 判断一次探测是否属于「引擎层面不可用」的 503。
//
// 这类失败的共同点是：引擎根本没走到上游（或者所有出口都被上游按 IP 封了），
// 换成哪个模型结果都一样。返回 true 时调用方应停止批量探测，并把 note 原样
// 交给面板 —— 面板上写「全部 503」对排障毫无帮助，写清楚是哪一种才有人能动手。
func probeLaneDownNote(res ModelProbeResult, cooling int) (string, bool) {
	if res.Status != http.StatusServiceUnavailable {
		return "", false
	}
	p := res.Preview
	switch {
	case strings.Contains(p, "free_tier_lane_paused"):
		return fmt.Sprintf(
			"匿名通道被引擎熔断（free_tier_lane_paused）：熔断期间所有请求立即 503，"+
				"且出口恢复也不会自动解开。重启引擎可清除；冷却中的出口 %d 个。", cooling), true
	case strings.Contains(p, "free_tier_ip_blocked"):
		return fmt.Sprintf(
			"所有出口都被免费层按 IP 封禁（free_tier_ip_blocked）：冷却中 %d 个。"+
				"等冷却到期，或更换出口代理/注册源后重启引擎重新注册。", cooling), true
	case strings.Contains(p, "WARP egress is unavailable") || strings.Contains(p, "no ready egress"):
		return fmt.Sprintf(
			"WARP 池当前没有可用出口（注册中或全部冷却，冷却 %d 个）。"+
				"等注册完成/冷却结束再试；持续为空就换注册源。", cooling), true
	case strings.Contains(p, "free_tier_blocked"):
		return "免费层已阻断当前出口（free_tier_blocked）：换出口代理或等冷却。", true
	}
	return "", false
}

// probeOneModel 对单个模型发一次最小请求。
func probeOneModel(ctx context.Context, base, apiKey, model string) ModelProbeResult {
	res := ModelProbeResult{Model: model}
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": 32,
		"stream":     false,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	})
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		res.Error = err.Error()
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	start := time.Now()
	resp, err := diagHTTPClient.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	res.Status = resp.StatusCode
	res.OK = resp.StatusCode >= 200 && resp.StatusCode < 300
	// 429 时把上游的「还要等多久」带出来。引擎会把上游的 Retry-After 原样
	// 透传（实测 /v1/chat/completions 429 响应带 Retry-After: 72815）。
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if sec, err := strconv.Atoi(ra); err == nil && sec > 0 {
			res.RetryAfterSeconds = sec
			res.RetryAfterAt = time.Now().Add(time.Duration(sec) * time.Second).UTC().Format(time.RFC3339)
		}
	}
	preview := strings.TrimSpace(string(raw))
	if len(preview) > 240 {
		preview = preview[:240] + "…"
	}
	res.Preview = preview
	if !res.OK && res.Error == "" {
		res.Error = http.StatusText(resp.StatusCode)
	}
	return res
}

// ---- 失败聚合（按厂商 × 错误码，从调用日志现算） ----

// FailBucket 一个失败聚合桶。
type FailBucket struct {
	Vendor string `json:"vendor"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
	LastAt string `json:"last_at,omitempty"`
}

// failAggregateHandler GET /api/admin/fail-aggregate → 按「厂商 × 错误类别」现算失败分布。
//
// 与 /api/admin/fail-stats 的区别：fail-stats 是进程内存态（重启清零、只统计本进程
// 见过的失败）；这里直接读磁盘日志，跨重启都有数据。
//
// 两个来源合并（与调用日志页保持同一口径）：
//   - 本进程 callLog（供应商服务/管理面写盘的 call_log.jsonl）；
//   - manager.ReadCallLog：供应商服务 JSONL + OpenCode 引擎 stdout 事件。
//
// 只有合并引擎侧，失败分布才反映真实流量 —— 免费层推理全在引擎进程里，
// 管理面自己几乎不产生失败记录。
func failAggregateHandler(m *manager.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		limit := 5000
		if s := r.URL.Query().Get("limit"); s != "" {
			if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 20000 {
				limit = n
			}
		}

		type key struct{ vendor, reason string }
		agg := map[key]*FailBucket{}
		total := 0
		scanned := 0
		bump := func(vendor, reason, ts string) {
			vendor = strings.TrimSpace(vendor)
			if vendor == "" {
				vendor = "(unknown)"
			}
			k := key{vendor, reason}
			b := agg[k]
			if b == nil {
				b = &FailBucket{Vendor: vendor, Reason: reason}
				agg[k] = b
			}
			b.Count++
			if ts > b.LastAt {
				b.LastAt = ts
			}
			total++
		}
		// 来源一：本进程内存 callLog（启动时已从磁盘加载历史）。
		var records []CallRecord
		if callLog != nil {
			records = callLog.ReadAll()
		}
		if len(records) > limit {
			records = records[len(records)-limit:]
		}
		scanned += len(records)
		for _, rec := range records {
			if rec.Status == "ok" || rec.Status == "" {
				continue
			}
			bump(failVendorOf(rec), failReasonOf(rec), rec.TS)
		}

		// 来源二：磁盘侧（供应商服务 JSONL + OpenCode 引擎 stdout 事件）。
		// 记录类型是 manager.CallLogRecord，与 main.CallRecord 不同，需用配套的判定函数。
		if m != nil {
			extra := m.ReadCallLog(limit)
			scanned += len(extra)
			for _, rec := range extra {
				if rec.Status == "ok" || rec.Status == "" {
					continue
				}
				bump(failLogVendorOf(rec), failLogReasonOf(rec), rec.TS)
			}
		}

		out := make([]FailBucket, 0, len(agg))
		for _, b := range agg {
			out = append(out, *b)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Count != out[j].Count {
				return out[i].Count > out[j].Count
			}
			if out[i].Vendor != out[j].Vendor {
				return out[i].Vendor < out[j].Vendor
			}
			return out[i].Reason < out[j].Reason
		})

		writeJSONResp(w, map[string]any{
			"buckets":     out,
			"total_fails": total,
			"scanned":     scanned,
		})
	}
}

// failLogVendorOf 取磁盘日志记录的厂商归属（优先 Vendor，回退模型前缀）。
func failLogVendorOf(rec manager.CallLogRecord) string {
	if v := strings.TrimSpace(rec.Vendor); v != "" {
		return v
	}
	if prefix, _, ok := strings.Cut(rec.Model, "/"); ok && prefix != "" {
		return prefix
	}
	if strings.TrimSpace(rec.Model) != "" {
		return "(unknown)"
	}
	return ""
}

// failLogReasonOf 从磁盘日志记录判定错误类别（结构化字段优先，再回退文本匹配）。
//
// 引擎侧记录由 calllog_engine.go 映射，ErrorClass 已归一为同一套取值；
// 供应商服务侧可能只有 err_msg，故保留文本兜底。
func failLogReasonOf(rec manager.CallLogRecord) string {
	switch cls := strings.TrimSpace(rec.ErrorClass); cls {
	case FailReasonRateLimit, FailReasonQuota, FailReasonAuth,
		FailReasonUpstream, FailReasonTransport, FailReasonProtocol,
		FailReasonTimeout, FailReasonOther:
		return cls
	}
	// 状态码兜底（旧记录或上游未给结构化错误时）。
	switch rec.UpstreamStatus {
	case 429:
		return FailReasonRateLimit
	case 402:
		return FailReasonQuota
	case 401, 403:
		return FailReasonAuth
	case 408, 499, 504:
		return FailReasonTimeout
	}
	var sb strings.Builder
	sb.WriteString(strings.ToLower(rec.ErrMsg))
	for _, ev := range rec.Events {
		sb.WriteByte(' ')
		sb.WriteString(strings.ToLower(ev.Type))
		sb.WriteByte(' ')
		sb.WriteString(strings.ToLower(ev.Detail))
	}
	blob := sb.String()
	switch {
	case strings.Contains(blob, "429"), strings.Contains(blob, "rate limit"):
		return FailReasonRateLimit
	case strings.Contains(blob, "quota"), strings.Contains(blob, "额度"):
		return FailReasonQuota
	case strings.Contains(blob, "401"), strings.Contains(blob, "403"), strings.Contains(blob, "unauthorized"):
		return FailReasonAuth
	case strings.Contains(blob, "timeout"), strings.Contains(blob, "deadline"), strings.Contains(blob, "超时"):
		return FailReasonTimeout
	case strings.Contains(blob, "connect"), strings.Contains(blob, "dial"), strings.Contains(blob, "refused"):
		return FailReasonTransport
	case strings.Contains(blob, "503"), strings.Contains(blob, "502"), strings.Contains(blob, "upstream"):
		return FailReasonUpstream
	default:
		return FailReasonOther
	}
}
