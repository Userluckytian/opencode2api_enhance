package manager

// v2.2.1 更新链修稳的回归用例：磁盘缓存 SWR、后台单飞刷新、镜像主机拉黑换源、
// 下载失败回报。全部确定性实现（注入 fetch / 本地 httptest），不打真实网络。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newMirrorTestManager(t *testing.T) *Manager {
	t.Helper()
	return New(t.TempDir())
}

// ── updateMirrorHost / normalizeUpdArch ────────────────────────────────

func TestUpdateMirrorHost(t *testing.T) {
	h, err := updateMirrorHost("https://gh.example.com/https://github.com/u/r/releases/download/v1/x.exe")
	if err != nil || h != "gh.example.com" {
		t.Fatalf("host = %q err = %v", h, err)
	}
	h, err = updateMirrorHost("https://GH.Example.com:8443/a")
	if err != nil || h != "gh.example.com:8443" {
		t.Fatalf("带端口主机应小写保留端口: %q err=%v", h, err)
	}
	if _, err := updateMirrorHost("://bad url"); err == nil {
		t.Fatal("非法 URL 应报错")
	}
	if normalizeUpdArch("amd64") != "x86_64" || normalizeUpdArch("arm64") != "arm64" {
		t.Fatal("normalizeUpdArch 映射错误")
	}
}

// ── rewriteManifestURLsFiltered 回报下发主机 ───────────────────────────

func TestRewriteManifestFilteredReportsHost(t *testing.T) {
	pickFirst := func(_ context.Context, urls []string) []string { return urls }
	body, host, err := rewriteManifestURLsFiltered(context.Background(), testManifest(), "windows", "x86_64", pickFirst)
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if host == "" {
		t.Fatal("改写成功时应回报镜像主机")
	}
	var doc struct {
		Platforms map[string]struct {
			URL string `json:"url"`
		} `json:"platforms"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	u := doc.Platforms["windows-x86_64"].URL
	if !strings.Contains(u, host) {
		t.Fatalf("url %q 应包含回报主机 %q", u, host)
	}
	// rank 返回空（全部被拉黑）→ 保留官方地址、host 为空。
	none := func(_ context.Context, _ []string) []string { return nil }
	body, host, err = rewriteManifestURLsFiltered(context.Background(), testManifest(), "windows", "x86_64", none)
	if err != nil {
		t.Fatalf("rewrite(none): %v", err)
	}
	if host != "" {
		t.Fatalf("未改写时 host 应为空, got %q", host)
	}
	_ = body
}

// ── filterBlockedURLs（纯函数） ───────────────────────────────────────

func TestFilterBlockedURLs(t *testing.T) {
	urls := []string{"https://a.example/x", "https://b.example/y", "not-a-url"}
	got := filterBlockedURLs(urls, func(h string) bool { return h == "b.example" })
	if len(got) != 2 || got[0] != urls[0] || got[1] != "not-a-url" {
		t.Fatalf("过滤结果错误: %v", got)
	}
	if len(filterBlockedURLs(urls, nil)) != len(urls) {
		t.Fatal("blocked==nil 应原样返回")
	}
}

// rankReachableFn 剔除拉黑主机（本地 httptest，无外网）。
func TestRankReachableFnSkipsBlockedHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()
	m := newMirrorTestManager(t)
	live := srv.URL + "/setup.exe"
	dead := "http://127.0.0.1:1/setup.exe" // 连接拒绝，未拉黑时也会排在尾部
	m.blockUpdateMirror("127.0.0.1:1")
	ordered := m.rankReachableFn()(context.Background(), []string{live, dead})
	for _, u := range ordered {
		if u == dead {
			t.Fatalf("拉黑主机不应出现在候选: %v", ordered)
		}
	}
	// 全部拉黑 → 空候选（改写层保留官方地址兜底）。
	if got := m.rankReachableFn()(context.Background(), []string{dead}); len(got) != 0 {
		t.Fatalf("全拉黑应返回空: %v", got)
	}
}

// ── 磁盘缓存：保存 → 新实例加载 ──────────────────────────────────────

func TestUpdateManifestDiskRoundTrip(t *testing.T) {
	dir := t.TempDir()
	m1 := New(dir)
	body := []byte(`{"version":"9.9.9"}`)
	m1.putUpdateManifest("windows/x86_64", body, "gh.example.com")
	if _, err := os.Stat(filepath.Join(dir, "runtime", "update-cache", "manifest.json")); err != nil {
		t.Fatalf("磁盘缓存未写出: %v", err)
	}
	m2 := New(dir)
	m2.loadUpdateManifestDisk()
	m2.updateManifestMu.Lock()
	e, ok := m2.updateManifestCache["windows/x86_64"]
	m2.updateManifestMu.Unlock()
	if !ok || string(e.body) != string(body) || e.host != "gh.example.com" {
		t.Fatalf("磁盘缓存未加载回: %+v ok=%v", e, ok)
	}
	// 内存更新鲜时不被磁盘旧值倒灌。
	m2.putUpdateManifest("windows/x86_64", []byte(`{"version":"9.9.10"}`), "")
	m3 := New(dir)
	m3.loadUpdateManifestDisk() // 读盘，但 m3 内存空 → 装载磁盘旧值
	m3.updateManifestMu.Lock()
	e3 := m3.updateManifestCache["windows/x86_64"]
	m3.updateManifestMu.Unlock()
	if string(e3.body) != `{"version":"9.9.10"}` {
		t.Fatalf("磁盘最新值应胜出: %s", e3.body)
	}
}

// 磁盘损坏（非 JSON）时静默忽略，不影响请求。
func TestUpdateManifestDiskCorruptIgnored(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "runtime", "update-cache", "manifest.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(dir)
	m.loadUpdateManifestDisk()
	m.updateManifestMu.Lock()
	n := len(m.updateManifestCache)
	m.updateManifestMu.Unlock()
	if n != 0 {
		t.Fatalf("损坏磁盘缓存应忽略, got %d", n)
	}
}

// ── SWR：热命中 / 陈旧秒答+后台刷新 / 超上限走冷路径 ─────────────────

func TestUpdateManifestSWR(t *testing.T) {
	m := newMirrorTestManager(t)
	key := "windows/x86_64"
	var fetches int32
	fake := make(chan struct{}, 8)
	m.updateManifestFetch = func(ctx context.Context, target, arch string) ([]byte, error) {
		atomic.AddInt32(&fetches, 1)
		m.putUpdateManifest(target+"/"+arch, []byte(`{"version":"fetched"}`), "gh.example.com")
		select {
		case fake <- struct{}{}:
		default:
		}
		return []byte(`{"version":"fetched"}`), nil
	}

	// 1) 无缓存 → 冷路径 fetch。
	got, err := m.updateManifest(context.Background(), "windows", "x86_64")
	if err != nil || string(got) != `{"version":"fetched"}` {
		t.Fatalf("冷路径: %s %v", got, err)
	}
	if atomic.LoadInt32(&fetches) != 1 {
		t.Fatalf("应恰一次 fetch, got %d", fetches)
	}

	// 2) 热命中（TTL 内）：不再 fetch。
	got, err = m.updateManifest(context.Background(), "windows", "x86_64")
	if err != nil || string(got) != `{"version":"fetched"}` {
		t.Fatalf("热命中: %s %v", got, err)
	}
	if atomic.LoadInt32(&fetches) != 1 {
		t.Fatalf("热命中不应 fetch, got %d", fetches)
	}

	// 3) 陈旧（超 TTL 不超 24h）：秒答旧值 + 后台单飞刷新。
	for { // 清空步骤 1 可能残留的信号，确保接下来收到的是后台刷新
		select {
		case <-fake:
			continue
		default:
		}
		break
	}
	m.updateManifestMu.Lock()
	e := m.updateManifestCache[key]
	e.at = time.Now().Add(-6 * time.Minute) // TTL=5min
	m.updateManifestCache[key] = e
	m.updateManifestMu.Unlock()
	start := time.Now()
	got, err = m.updateManifest(context.Background(), "windows", "x86_64")
	if err != nil {
		t.Fatalf("SWR 返回: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("SWR 应秒答, took %v", time.Since(start))
	}
	select {
	case <-fake: // 后台刷新已发生
	case <-time.After(3 * time.Second):
		t.Fatal("陈旧命中未触发后台刷新")
	}
	if atomic.LoadInt32(&fetches) != 2 {
		t.Fatalf("后台刷新应 fetch, got %d", fetches)
	}

	// 4) 超 24h → 冷路径同步 fetch。
	m.updateManifestMu.Lock()
	e = m.updateManifestCache[key]
	e.at = time.Now().Add(-25 * time.Hour)
	m.updateManifestCache[key] = e
	m.updateManifestMu.Unlock()
	if _, err := m.updateManifest(context.Background(), "windows", "x86_64"); err != nil {
		t.Fatalf("超上限: %v", err)
	}
	if atomic.LoadInt32(&fetches) != 3 {
		t.Fatalf("超上限应同步 fetch, got %d", fetches)
	}
}

// 同键并发陈旧刷新只起一个（单飞）。
func TestRevalidateSingleFlight(t *testing.T) {
	m := newMirrorTestManager(t)
	block := make(chan struct{})
	var fetches int32
	m.updateManifestFetch = func(ctx context.Context, target, arch string) ([]byte, error) {
		if atomic.AddInt32(&fetches, 1) == 1 {
			<-block // 首次刷新挂起，第二次应被单飞闸挡住
		}
		return nil, nil
	}
	if !m.revalidateManifest("windows", "x86_64") {
		t.Fatal("首次刷新应入队")
	}
	if m.revalidateManifest("windows", "x86_64") {
		t.Fatal("同键在途时不应重复入队")
	}
	close(block)
	// 闸释放后应能再次入队。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.revalidateManifest("windows", "x86_64") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("前次刷新结束后应可再次刷新")
}

// ── 下载失败回报：拉黑上次下发主机 + 失效缓存 ─────────────────────────

func TestReportMirrorFailureBlocksLastHost(t *testing.T) {
	m := newMirrorTestManager(t)
	key := runtime.GOOS + "/" + normalizeUpdArch(runtime.GOARCH)
	m.putUpdateManifest(key, []byte(`{"version":"1"}`), "gh.example.com")

	host, blocked := m.reportMirrorFailure()
	if host != "gh.example.com" || !blocked {
		t.Fatalf("回报应拉黑上次主机: %q %v", host, blocked)
	}
	m.updateMirrorBlockMu.Lock()
	expired := m.isUpdateMirrorBlockedLocked("gh.example.com")
	m.updateMirrorBlockMu.Unlock()
	if !expired {
		t.Fatal("主机未进入拉黑表")
	}
	// 缓存键已失效：下次 updateManifest 走冷路径（fetch 未注入则失败，
	// 但这里只断言键不在内存/磁盘）。
	m.updateManifestMu.Lock()
	_, ok := m.updateManifestCache[key]
	m.updateManifestMu.Unlock()
	if ok {
		t.Fatal("回报后缓存键应失效")
	}
	// 无镜像（官方直连）时只失效缓存、不拉黑。
	m.putUpdateManifest(key, []byte(`{"version":"2"}`), "")
	host, blocked = m.reportMirrorFailure()
	if host != "" || blocked {
		t.Fatalf("官方直连不应回报拉黑: %q %v", host, blocked)
	}
}

// 管理面 handler：POST-only + 返回 JSON。
func TestUpdateAdminHandlers(t *testing.T) {
	m := newMirrorTestManager(t)
	m.updateManifestFetch = func(ctx context.Context, target, arch string) ([]byte, error) {
		return []byte(`{"version":"1"}`), nil
	}
	rr := httptest.NewRecorder()
	m.UpdateManifestRefreshHandler()(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("refresh GET 应 405, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	m.UpdateManifestRefreshHandler()(rr, httptest.NewRequest(http.MethodPost, "/", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("refresh POST 应 200, got %d", rr.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out["ok"] != true {
		t.Fatalf("refresh 响应异常: %s", rr.Body.String())
	}
	rr = httptest.NewRecorder()
	m.UpdateMirrorFailHandler()(rr, httptest.NewRequest(http.MethodPost, "/", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("mirror-fail 应 200, got %d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out["ok"] != true {
		t.Fatalf("mirror-fail 响应异常: %s", rr.Body.String())
	}
}
