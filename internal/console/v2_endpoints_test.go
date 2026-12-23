package console

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type stubTranslator struct {
	calls atomic.Int32
	fn    func(ctx context.Context, texts map[string]string, lang string) (map[string]string, error)
}

func (s *stubTranslator) TranslateBatch(ctx context.Context, texts map[string]string, lang string) (map[string]string, error) {
	s.calls.Add(1)
	if s.fn != nil {
		return s.fn(ctx, texts, lang)
	}
	out := make(map[string]string, len(texts))
	for k, v := range texts {
		out[k] = "[ZH] " + v
	}
	return out, nil
}

type stubModelStore struct {
	mu      sync.Mutex
	models  map[string]ModelProfileView
	secrets map[string]string
}

func (s *stubModelStore) ListModels() []ModelProfileView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ModelProfileView, 0, len(s.models))
	for _, m := range s.models {
		m.HasAPIKey = s.secrets[m.ID] != "" || m.APIKeyEnv != ""
		out = append(out, m)
	}
	return out
}

func (s *stubModelStore) SaveModels(inputs []ModelProfileInput) (string, error) {
	for _, in := range inputs {
		if _, err := s.UpsertModel(in.ID, in); err != nil {
			return "", err
		}
	}
	return "models.yaml", nil
}

func (s *stubModelStore) UpsertModel(id string, in ModelProfileInput) (string, error) {
	if strings.EqualFold(strings.TrimSpace(in.APIKeyEnv), "ARENA_TOKEN") {
		return "", errors.New("api_key_env ARENA_TOKEN is forbidden")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		id = in.ID
	}
	if in.ClearAPIKey {
		delete(s.secrets, id)
	} else if in.APIKey != "" {
		s.secrets[id] = in.APIKey
	}
	s.models[id] = ModelProfileView{
		ID: id, Tier: in.Tier, Model: in.Model, BaseURL: in.BaseURL, APIKeyEnv: in.APIKeyEnv,
	}
	return "models.yaml", nil
}

func (s *stubModelStore) DeleteModel(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.models, id)
	delete(s.secrets, id)
	return "models.yaml", nil
}

func (s *stubModelStore) TestModel(context.Context, string, *ModelProfileInput) (int64, error) {
	return 42, nil
}

type allowlistOperator struct {
	fakeOperator
	list []string
}

func (a *allowlistOperator) Allowlist() []string { return append([]string(nil), a.list...) }
func (a *allowlistOperator) SetAllowlist(ids []string) error {
	a.list = append([]string(nil), ids...)
	return nil
}

func doJSON(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestTranslateCachePassThroughAndOffline(t *testing.T) {
	c := New(consoleBoard(t), fakeState{})
	base := startConsoleWith(t, c)

	// Without translator configured -> graceful unavailable response.
	code, body := doJSON(t, "POST", base+"/api/rooms/translate", `{"lang":"zh","items":[{"key":"m1","text":"Found SQL injection"}]}`)
	if code != http.StatusOK || !strings.Contains(body, `"unavailable":true`) {
		t.Fatalf("expected unavailable fallback, got %d %s", code, body)
	}

	tr := &stubTranslator{}
	c.SetTranslator(tr)

	// Chinese text passes through without invoking translator; English is cached.
	payload := `{"lang":"zh","items":[{"key":"m1","text":"Found SQL injection"},{"key":"m2","text":"已经拿到管理后台权限"}]}`
	code, body = doJSON(t, "POST", base+"/api/rooms/translate", payload)
	if code != http.StatusOK {
		t.Fatalf("translate 1: %d %s", code, body)
	}
	var out struct {
		Translations map[string]string `json:"translations"`
		Cached       int               `json:"cached"`
		Translated   int               `json:"translated"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Translations["m1"] != "[ZH] Found SQL injection" || out.Translations["m2"] != "已经拿到管理后台权限" || out.Translated != 1 {
		t.Fatalf("unexpected translate 1 output: %+v", out)
	}

	// Second call hits SQLite cache -> translator call count stays 1.
	code, body = doJSON(t, "POST", base+"/api/rooms/translate", `{"lang":"zh","items":[{"key":"m1","text":"Found SQL injection"}]}`)
	if code != http.StatusOK || tr.calls.Load() != 1 {
		t.Fatalf("expected cache hit (calls=1), got code=%d calls=%d body=%s", code, tr.calls.Load(), body)
	}
}

func TestModelsCRUDAndAllowlist(t *testing.T) {
	store := &stubModelStore{models: map[string]ModelProfileView{}, secrets: map[string]string{}}
	op := &allowlistOperator{}
	c := New(consoleBoard(t), fakeState{}).withOperator(op)
	c.SetModelStore(store)
	base := startConsoleWith(t, c)

	secretKey := "sk-super-secret-value-999"
	code, body := doJSON(t, "POST", base+"/api/models", `{"id":"ds-fast","tier":"fast","model":"deepseek-v4.1-flash-1017-a","base_url":"https://example.com/v1","api_key":"`+secretKey+`"}`)
	if code != http.StatusOK || strings.Contains(body, secretKey) {
		t.Fatalf("POST /api/models failed or leaked secret: %d %s", code, body)
	}

	// Blank api_key preserves existing inline key.
	code, body = doJSON(t, "PUT", base+"/api/models/ds-fast", `{"tier":"fast","model":"deepseek-v4.1-flash-1017-a","base_url":"https://example.com/v1","api_key":""}`)
	if code != http.StatusOK || store.secrets["ds-fast"] != secretKey {
		t.Fatalf("PUT with blank api_key must preserve key: %d %s", code, body)
	}

	// GET never leaks raw secret.
	code, body = doJSON(t, "GET", base+"/api/models", "")
	if code != http.StatusOK || strings.Contains(body, secretKey) || !strings.Contains(body, `"has_api_key":true`) {
		t.Fatalf("GET /api/models invalid: %d %s", code, body)
	}

	// Forbidden env var rejected.
	code, _ = doJSON(t, "POST", base+"/api/models", `{"id":"bad","tier":"fast","model":"m","base_url":"https://example.com/v1","api_key_env":"ARENA_TOKEN"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for ARENA_TOKEN, got %d", code)
	}

	// Delete succeeds.
	code, _ = doJSON(t, "DELETE", base+"/api/models/ds-fast", "")
	if code != http.StatusOK || len(store.models) != 0 {
		t.Fatalf("DELETE /api/models failed: %d", code)
	}

	// Allowlist endpoint.
	code, body = doJSON(t, "POST", base+"/api/control/allowlist", `{"challenges":["c-03","b-02"]}`)
	if code != http.StatusOK {
		t.Fatalf("allowlist POST failed: %d %s", code, body)
	}
	code, body = doJSON(t, "GET", base+"/api/allowlist", "")
	if code != http.StatusOK || !strings.Contains(body, "c-03") || !strings.Contains(body, "b-02") {
		t.Fatalf("allowlist GET failed: %d %s", code, body)
	}
}
