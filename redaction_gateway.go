package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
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

// maskUpstreamBody masks an OpenAI-Chat-shaped outbound body using the
// saved settings. It returns the masked body, the number of replaced
// places, grouped hit summaries (no raw values), and a BlockedError when a
// value's action is "block".
func maskUpstreamBody(body []byte) ([]byte, int, []redaction.Hit, error) {
	out, raw, err := redaction.MaskJSON(body)
	if err != nil {
		return nil, 0, nil, err
	}
	return out, redaction.MaskedPlaces(raw), redaction.GroupHits(raw), nil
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
	var blocked *redaction.BlockedError
	if errors.As(err, &blocked) {
		hint := blocked.Kind
		if blocked.Head != "" {
			hint += "（" + blocked.Head + "…，" + strconv.Itoa(blocked.Len) + " 字符）"
		}
		return "请求被隐私脱敏拦截：命中 " + hint + "，未发送到上游。"
	}
	return "隐私脱敏处理失败，请求未发送到上游。"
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
