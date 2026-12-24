package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/6Kmfi6HP/opencode2api/core/redaction"
)

// engineProxy owns the public free-tier port (40080). The external GPL
// engine listens on an internal loopback port instead, and every request
// from clients passes through core/redaction's pluggable NewProxy adapter.
// That gives 40080 the same masking, SSE restore and records as the provider
// service without touching the external engine binary.
type engineProxy struct {
	srv         *http.Server
	ln          net.Listener
	port        uint16
	backendPort uint16
}

// engineBackendPort is the loopback port the external engine listens on,
// derived deterministically from the public gateway port. Keeping it stable
// means the config fingerprint still detects a drifted/old engine process.
func (m *Manager) engineBackendPort() uint16 {
	pub := m.managerGatewayPort()
	if pub < 2 || pub >= 65535 {
		return 40081
	}
	return pub + 1
}

func (m *Manager) engineProxyRunning() bool {
	e := m.FreeTierEngine()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.proxy != nil
}

// startEngineProxy binds the public gateway port and forwards to the engine
// on its internal port through the shared redaction module.
//
// proxyMu serializes concurrent Start/watchdog callers across the whole
// check → close-old → listen → publish sequence, so two concurrent starts
// cannot race into one failing bind and marking the engine failed. e.mu is
// only held to read/store e.proxy (never across Shutdown/Listen), keeping
// FreeTierEngineStatus non-blocking.
func (m *Manager) startEngineProxy() error {
	return m.startEngineProxyWithRunner(m.Run())
}

func (m *Manager) startEngineProxyWithRunner(runner Runner) error {
	pub := m.managerGatewayPort()
	backend := m.engineBackendPort()
	e := m.FreeTierEngine()

	e.proxyMu.Lock()
	defer e.proxyMu.Unlock()

	e.mu.Lock()
	cur := e.proxy
	e.mu.Unlock()
	if cur != nil {
		if cur.port == pub && cur.backendPort == backend {
			return nil
		}
		e.mu.Lock()
		if e.proxy == cur {
			e.proxy = nil
		}
		e.mu.Unlock()
		closeEngineProxy(cur)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", pub))
	if err != nil {
		// Upgrade compatibility: a pre-redaction engine may still be bound
		// directly to the public port. Only reclaim it if it passes both the
		// /healthz identity gate and the engine binary name gate; foreign
		// processes (and other manager instances) are never touched.
		stopped, serr := m.stopLegacyPublicEngine(pub, runner)
		if serr != nil || !stopped {
			return fmt.Errorf("监听免费层公开端口 %d 失败: %w", pub, err)
		}
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", pub))
		if err != nil {
			return fmt.Errorf("监听免费层公开端口 %d 失败: %w", pub, err)
		}
	}
	upstream := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", backend)}
	handler := redaction.NewProxy(redaction.ProxyOptions{
		Upstream: upstream,
		Service:  redaction.ServiceFreeTier,
	})
	p := &engineProxy{
		srv: &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 15 * time.Second,
			IdleTimeout:       120 * time.Second,
		},
		ln:          ln,
		port:        pub,
		backendPort: backend,
	}

	e.mu.Lock()
	e.proxy = p
	e.mu.Unlock()

	go func() {
		if err := p.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("free-tier redaction proxy stopped", "port", pub, "error", err)
		}
	}()
	slog.Info("free-tier redaction proxy listening", "public_port", pub, "backend_port", backend)
	return nil
}

func closeEngineProxy(p *engineProxy) {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.srv.Shutdown(ctx)
	_ = p.srv.Close()
	_ = p.ln.Close()
}

func (m *Manager) stopEngineProxy() {
	e := m.FreeTierEngine()
	e.proxyMu.Lock()
	defer e.proxyMu.Unlock()
	e.mu.Lock()
	p := e.proxy
	e.proxy = nil
	e.mu.Unlock()
	closeEngineProxy(p)
}

// stopLegacyPublicEngine stops a pre-redaction engine that bound directly to
// the public port. Returns (true, nil) only when such an engine was found and
// stopped; (false, nil) when the port is free or held by anything else.
//
// Safety gates (all required):
//  1. enginePidByPort → /healthz identity check (keys + models shape);
//  2. never our own PID;
//  3. process image must be the external engine binary (opencode2api-win),
//     never opencode2api.exe / opencode2api-manager.exe — those names can be
//     a manager binary whose redaction proxy merely forwards /healthz.
func (m *Manager) stopLegacyPublicEngine(publicPort uint16, runner Runner) (bool, error) {
	if !probePort(publicPort, 300*time.Millisecond) {
		return false, nil
	}
	pid, ok := m.enginePidByPort(publicPort)
	if !ok || pid <= 0 || pid == os.Getpid() {
		return false, nil
	}
	img := strings.ToLower(strings.TrimSpace(processImageName(pid)))
	engineName := strings.ToLower(freeTierEngineBinName)
	if img != engineName && img != engineName+".exe" {
		return false, nil
	}
	if runner == nil {
		runner = m.Run()
	}
	slog.Warn("legacy free-tier engine holds the public port; stopping it", "port", publicPort, "pid", pid)
	if err := m.stopEngineByPort(publicPort, pid, runner); err != nil {
		return false, err
	}
	return true, nil
}
