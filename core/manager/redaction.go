package manager

import (
	"encoding/json"
	"net/http"

	"github.com/6Kmfi6HP/opencode2api/core/redaction"
)

// RedactionHandler serves GET/POST /api/admin/redaction.
//
// GET returns the saved configuration with effective category defaults;
// POST validates the whole configuration, merges it into config.json and
// updates this process's snapshot. The provider service (30080) watches the
// same config.json and applies it within a few seconds.
func (m *Manager) RedactionHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			cfg := redaction.DefaultConfig()
			if cur := m.loadConfig().Redaction; cur != nil {
				cfg = *cur
			}
			writeJSON(w, redaction.ViewOf(cfg))
		case http.MethodPost:
			var in redaction.Config
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid redaction config JSON")
				return
			}
			norm, err := redaction.Normalize(in)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			cfg := m.loadConfig()
			cfg.Redaction = &norm
			if err := m.saveConfig(cfg); err != nil {
				writeErr(w, http.StatusInternalServerError, "save redaction config: "+err.Error())
				return
			}
			redaction.SetConfig(&norm)
			writeJSON(w, redaction.ViewOf(norm))
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	}
}

// RedactionPreviewHandler serves POST /api/admin/redaction/preview.
// It masks the posted text with the posted draft config (or the saved one
// when omitted) and never remembers any value or creates a placeholder entry.
func (m *Manager) RedactionPreviewHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var in struct {
			Text   string            `json:"text"`
			Config *redaction.Config `json:"config,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid preview request JSON")
			return
		}
		cfg := redaction.DefaultConfig()
		if in.Config != nil {
			norm, err := redaction.Normalize(*in.Config)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			cfg = norm
		} else if cur := m.loadConfig().Redaction; cur != nil {
			cfg = *cur
		}
		masked, hits, err := redaction.Preview(in.Text, cfg)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		writeJSON(w, map[string]any{
			"masked": masked,
			"hits":   redaction.GroupHits(hits),
			"n":      redaction.MaskedPlaces(hits),
		})
	}
}
