package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/6Kmfi6HP/opencode2api/core/redaction"
)

// wrapRedactionWriter replaces the handler's ResponseWriter with magpie's
// restoring writer when privacy masking is on. Callers must defer the
// returned finish function so a buffered whole response or a held SSE tail
// is flushed.
func wrapRedactionWriter(w http.ResponseWriter) (http.ResponseWriter, func()) {
	if !redaction.Active() {
		return w, func() {}
	}
	return redaction.WrapWriter(w)
}

// setupRedaction wraps w when privacy masking is enabled and reports
// whether masking is on for this request. The returned finish flushes the
// restoring writer when the handler returns.
func setupRedaction(w http.ResponseWriter) (http.ResponseWriter, func(), bool) {
	if !redaction.Active() {
		return w, func() {}, false
	}
	rw, finish := redaction.WrapWriter(w)
	return rw, finish, true
}

// maskUpstreamBodyFor masks an OpenAI-Chat-shaped outbound body through the
// shared redaction module and records a metadata-only entry (service
// "provider", endpoint, model). Shared by the three protocol handlers.
func maskUpstreamBodyFor(endpoint, model string, body []byte) ([]byte, int, []redaction.Hit, error) {
	meta := redaction.RequestMeta{
		Service:  redaction.ServiceProvider,
		Endpoint: endpoint,
		Model:    model,
	}
	return redaction.MaskJSONRequest(body, meta)
}

// redactionEventDetail is what the call log records for a masked request:
// kinds and actions only, never values.
func redactionEventDetail(n int, hits []redaction.Hit) string {
	if len(hits) == 0 {
		return ""
	}
	parts := make([]string, 0, len(hits))
	for _, h := range hits {
		act := h.Action
		if act == "" {
			act = "mask"
		}
		parts = append(parts, fmt.Sprintf("%s:%s×%d", h.Kind, act, h.Count))
	}
	return fmt.Sprintf("masked %d place(s): %s", n, strings.Join(parts, ", "))
}

// redactionErrorMessage is safe to show to the caller: it names the kind and
// a short hint, never the masked value.
func redactionErrorMessage(err error) string {
	return redaction.SafeErrorMessage(err)
}

// writeRedactionError writes the protocol-native error response for a
// blocked or failed masking pass.
func writeRedactionError(w http.ResponseWriter, err error, protocol string) {
	status := http.StatusServiceUnavailable
	errType := "server_error"
	if redaction.IsBlocked(err) {
		status = http.StatusBadRequest
		errType = "invalid_request_error"
	}
	msg := redactionErrorMessage(err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if protocol == "claude" {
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

// redactionCallEvent appends a metadata-only event to a call record.
func redactionCallEvent(rec *CallRecord, n int, hits []redaction.Hit) {
	if rec == nil || len(hits) == 0 {
		return
	}
	rec.Events = append(rec.Events, CallEvent{
		Type:   "redaction",
		Detail: redactionEventDetail(n, hits),
		At:     time.Now(),
	})
}
