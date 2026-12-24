package redaction

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
)

// ProxyOptions configures NewProxy.
type ProxyOptions struct {
	// Upstream is the backend service (for the free-tier gateway: the
	// engine on its internal port). Required.
	Upstream *url.URL
	// Service labels records produced through this proxy ("free-tier",
	// "provider", or any future module's own name).
	Service string
	// Transport lets a caller share an HTTP transport; nil uses
	// http.DefaultTransport.
	Transport http.RoundTripper
}

// NewProxy wraps an HTTP backend with the redaction module. It is the
// plug-in adapter for transparent reverse-proxy gateways (the 40080
// free-tier port uses it): when masking is active, JSON request bodies are
// masked before they reach the upstream, SSE/JSON responses are restored on
// the way back, blocked requests never reach the upstream, and a metadata-
// only record is written for every request that changed. When masking is
// off, requests pass through untouched.
func NewProxy(opts ProxyOptions) http.Handler {
	if opts.Upstream == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSONError(w, http.StatusBadGateway, "upstream_unavailable", "redaction proxy: upstream is not configured")
		})
	}
	service := strings.TrimSpace(opts.Service)
	if service == "" {
		service = "proxy"
	}

	transport := opts.Transport
	if transport == nil {
		// Disable automatic gzip so restored placeholders are always read as
		// plain bytes, and so SSE streams are not delayed by a gzip reader.
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			tr := base.Clone()
			tr.DisableCompression = true
			transport = tr
		} else {
			transport = http.DefaultTransport
		}
	}

	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(opts.Upstream)
			pr.SetXForwarded()
			if Active() {
				// Ask the upstream for a plain body while masking is on; otherwise
				// a gzip response could not have its placeholders restored.
				pr.Out.Header.Del("Accept-Encoding")
			}
		},
		Transport: transport,
		// Flush every write so SSE streams keep streaming while placeholders
		// spanning chunks are restored by WrapWriter.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("redaction proxy upstream unavailable", "service", service, "path", r.URL.Path, "error", err)
			writeJSONError(w, http.StatusBadGateway, "upstream_unavailable", "上游服务不可达")
		},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !Active() {
			rp.ServeHTTP(w, r)
			return
		}

		changed := false
		if requestCanCarryJSON(r) {
			body, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			r.TransferEncoding = nil
			r.Header.Del("Transfer-Encoding")

			trimmed := bytes.TrimSpace(body)
			if len(trimmed) > 0 && (strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "json") || trimmed[0] == '{' || trimmed[0] == '[') {
				var probe struct {
					Model string `json:"model"`
				}
				_ = json.Unmarshal(body, &probe)
				meta := RequestMeta{Service: service, Endpoint: r.URL.Path, Model: probe.Model}
				out, n, _, merr := MaskJSONRequest(body, meta)
				if merr != nil {
					writeRedactionError(w, r.URL.Path, merr)
					return
				}
				if n > 0 {
					changed = true
					r.Body = io.NopCloser(bytes.NewReader(out))
					r.ContentLength = int64(len(out))
					r.Header.Set("Content-Length", strconv.Itoa(len(out)))
				}
			}
		}

		if changed {
			rw, finish := WrapWriter(w)
			defer finish()
			rp.ServeHTTP(rw, r)
			return
		}
		rp.ServeHTTP(w, r)
	})
}

func requestCanCarryJSON(r *http.Request) bool {
	if r == nil || r.Body == nil {
		return false
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch {
		return false
	}
	// Do not try to parse compressed bodies; the gateway receives plain JSON.
	return strings.TrimSpace(r.Header.Get("Content-Encoding")) == ""
}

func writeJSONError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"type": errType, "message": msg},
	})
}

func writeRedactionError(w http.ResponseWriter, path string, err error) {
	status := http.StatusServiceUnavailable
	errType := "server_error"
	if IsBlocked(err) {
		status = http.StatusBadRequest
		errType = "invalid_request_error"
	}
	msg := SafeErrorMessage(err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// Anthropic's Messages endpoint uses a typed envelope; plain OpenAI
	// endpoints (and the free-tier engine) use {"error":{...}}.
	if strings.Contains(path, "/messages") {
		if status == http.StatusServiceUnavailable {
			errType = "api_error"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":  "error",
			"error": map[string]string{"type": errType, "message": msg},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"type": errType, "message": msg},
	})
}
