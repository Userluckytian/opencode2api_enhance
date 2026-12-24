package redaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxProxyBodyBytes matches the 10 MiB request limit used by the provider
// handlers. A larger body is refused before it can be buffered in memory.
const maxProxyBodyBytes = 10 << 20

var errProxyBodyTooLarge = errors.New("request body exceeds 10 MiB")

// proxyActiveKey carries the per-request active snapshot from the handler
// into ReverseProxy.Rewrite so hot-reloads cannot disagree mid-request.
type proxyActiveKey struct{}

// ProxyOptions configures NewProxy.
type ProxyOptions struct {
	Upstream  *url.URL
	Service   string
	Transport http.RoundTripper
}

// NewProxy wraps an HTTP backend with the redaction module. When masking is
// active, JSON request bodies are masked before they reach the upstream,
// SSE/JSON responses are restored on the way back, blocked requests never
// reach the upstream, and a metadata-only record is written for every request
// that changed. When masking is off, requests pass through untouched.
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
		var tr *http.Transport
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			tr = base.Clone()
		} else {
			tr = &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          100,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			}
		}
		tr.DisableCompression = true
		transport = tr
	}

	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Header.Del("X-Forwarded-For")
			pr.Out.Header.Del("X-Forwarded-Host")
			pr.Out.Header.Del("X-Forwarded-Proto")
			pr.SetURL(opts.Upstream)
			pr.SetXForwarded()
			if active, _ := pr.In.Context().Value(proxyActiveKey{}).(bool); active {
				pr.Out.Header.Del("Accept-Encoding")
			}
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("redaction proxy upstream unavailable", "service", service, "path", r.URL.Path, "error", err)
			writeJSONError(w, http.StatusBadGateway, "upstream_unavailable", "上游服务不可达")
		},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active := Active()
		if !active {
			rp.ServeHTTP(w, r)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), proxyActiveKey{}, true))

		wrap := false
		if methodCanCarryBody(r) && r.Body != nil {
			if enc := strings.TrimSpace(r.Header.Get("Content-Encoding")); enc != "" && !strings.EqualFold(enc, "identity") {
				writeJSONError(w, http.StatusUnsupportedMediaType, "invalid_request_error", "隐私脱敏开启时不支持压缩请求体（Content-Encoding），请关闭压缩后重试")
				return
			}
			body, err := readLimitedBody(r.Body, maxProxyBodyBytes)
			_ = r.Body.Close()
			if err != nil {
				if errors.Is(err, errProxyBodyTooLarge) {
					writeJSONError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "请求体超过 10MB 上限")
				} else {
					writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
				}
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			r.TransferEncoding = nil
			r.Header.Del("Transfer-Encoding")
			r.Header.Set("Content-Length", strconv.Itoa(len(body)))

			trimmed := bytes.TrimSpace(body)
			if len(trimmed) > 0 {
				wrap = true
				ct := strings.ToLower(r.Header.Get("Content-Type"))
				isJSON := strings.Contains(ct, "json") || trimmed[0] == '{' || trimmed[0] == '['
				if !isJSON {
					writeJSONError(w, http.StatusUnsupportedMediaType, "invalid_request_error", "隐私脱敏开启时仅支持 JSON 请求体，未发送到上游")
					return
				}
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
					r.Body = io.NopCloser(bytes.NewReader(out))
					r.ContentLength = int64(len(out))
					r.Header.Set("Content-Length", strconv.Itoa(len(out)))
				}
			}
		}

		if wrap {
			rw, finish := WrapWriter(w)
			defer finish()
			rp.ServeHTTP(rw, r)
			return
		}
		rp.ServeHTTP(w, r)
	})
}

func methodCanCarryBody(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch
}

func readLimitedBody(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errProxyBodyTooLarge
	}
	return b, nil
}

func writeJSONError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"type": errType, "message": msg},
	})
}

func isAnthropicMessagesPath(path string) bool {
	return path == "/v1/messages" || path == "/messages" || strings.HasSuffix(path, "/v1/messages")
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
	if isAnthropicMessagesPath(path) {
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
