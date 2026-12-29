package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/masking"
)

const dataMaskSettingKey = "data_mask"

func (c *Console) loadMaskConfig(ctx context.Context) masking.Config {
	if c.board == nil {
		return masking.CurrentConfig()
	}
	raw, ok, err := c.board.GetSetting(ctx, dataMaskSettingKey)
	if err != nil || !ok {
		return masking.CurrentConfig()
	}
	cfg, err := masking.ParseConfig(raw)
	if err != nil {
		return masking.CurrentConfig()
	}
	return cfg
}

func (c *Console) apiDataMaskGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"config":  c.loadMaskConfig(r.Context()),
		"catalog": masking.TypeCatalog(),
	})
}

func (c *Console) apiDataMaskPut(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	cfg, err := masking.ParseConfig(string(body))
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	cfg, err = cfg.Validate()
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	if c.board != nil {
		if err := c.board.SetSetting(r.Context(), dataMaskSettingKey, string(raw)); err != nil {
			writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
			return
		}
	}
	masking.SetConfig(cfg)
	writeJSON(w, map[string]any{
		"ok":      true,
		"config":  cfg,
		"catalog": masking.TypeCatalog(),
	})
}

func (c *Console) apiDataMaskPreview(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	var req struct {
		Text   string          `json:"text"`
		Config *masking.Config `json:"config,omitempty"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+8192))
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: err.Error()})
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "请求不是合法的 JSON"})
		return
	}
	if len(req.Text) > 1<<20 {
		writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: "预览文本超过 1MB 限制"})
		return
	}
	cfg := c.loadMaskConfig(r.Context())
	record := masking.Enabled()
	if req.Config != nil {
		validated, verr := req.Config.Validate()
		if verr != nil {
			writeControlError(w, &ControlError{Status: http.StatusBadRequest, Reason: verr.Error()})
			return
		}
		cfg = validated
		record = false
	}
	out, hits := masking.PreviewWithConfig(req.Text, cfg, record)
	dtos := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		action := h.Action
		if action == "" {
			action = "mask"
		}
		dtos = append(dtos, map[string]any{
			"kind":        h.Kind,
			"by":          h.By,
			"action":      action,
			"head":        c.quiet(h.Head),
			"length":      h.Len,
			"placeholder": h.Placeholder,
			"category":    masking.CategoryOf(h.Kind),
		})
	}
	writeJSON(w, map[string]any{
		"output": c.quiet(out),
		"hits":   dtos,
	})
}

func (c *Console) apiDataMaskHitsGet(w http.ResponseWriter, r *http.Request) {
	if c.board == nil {
		writeJSON(w, map[string]any{"hits": []board.DataMaskHit{}})
		return
	}
	q := r.URL.Query()
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	hits, err := c.board.ListMaskHits(r.Context(), q.Get("kind"), q.Get("q"), q.Get("session"), limit)
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	for i := range hits {
		hits[i].Head = c.quiet(hits[i].Head)
		hits[i].Value = c.quiet(hits[i].Value)
	}
	writeJSON(w, map[string]any{"hits": hits})
}

func (c *Console) apiDataMaskHitsDelete(w http.ResponseWriter, r *http.Request) {
	if reason, ok := fromTheConsole(r); !ok {
		writeControlError(w, &ControlError{Status: http.StatusForbidden, Reason: reason})
		return
	}
	if c.board != nil {
		if err := c.board.ClearMaskHits(r.Context()); err != nil {
			writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
			return
		}
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (c *Console) apiDataMaskSessionsGet(w http.ResponseWriter, r *http.Request) {
	if c.board == nil {
		writeJSON(w, map[string]any{"sessions": []board.DataMaskSession{}})
		return
	}
	sessions, err := c.board.ListMaskSessions(r.Context(), r.URL.Query().Get("placeholder"))
	if err != nil {
		writeControlError(w, &ControlError{Status: http.StatusInternalServerError, Reason: err.Error()})
		return
	}
	writeJSON(w, map[string]any{"sessions": sessions})
}
