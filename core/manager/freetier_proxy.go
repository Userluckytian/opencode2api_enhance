package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/6Kmfi6HP/opencode2api/core/redaction"
)

// engineProxy owns the public free-tier port (40080). The external GPL
// engine listens on an internal loopback port instead, and every request
// from clients passes through core/redaction's pluggable NewProxy adapter.
// That gives 40080 the same masking, SSE restore and records as 30080 without
// touching the external engine binary.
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
	if pub >= 65535 {
		if pub <= 1 {
			return 40081
		}
		return pub - 1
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
func (m *Manager) startEngineProxy() error {
	pub := m.managerGatewayPort()
	backend := m.engineBackendPort()
	e := m.FreeTierEngine()

	e.mu.Lock()
	cur := e.proxy
	if cur != nil {
		if cur.port == pub && cur.backendPort == backend {
			e.mu.Unlock()
			return nil
		}
		e.proxy = nil
	}
	e.mu.Unlock()
	if cur != nil {
		closeEngineProxy(cur)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", pub))
	if err != nil {
		return fmt.Errorf("监听免费层公开端口 %d 失败: %w", pub, err)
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
	if e.proxy != nil && e.proxy.port == pub && e.proxy.backendPort == backend {
		// Another concurrent Start won; keep its proxy.
		e.mu.Unlock()
		closeEngineProxy(p)
		return nil
	}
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
	e.mu.Lock()
	p := e.proxy
	e.proxy = nil
	e.mu.Unlock()
	closeEngineProxy(p)
}
