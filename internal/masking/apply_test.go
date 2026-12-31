package masking

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/redact"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "blacklance-mask")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	UseKeyFile(filepath.Join(dir, "redact.key"))
	os.Exit(m.Run())
}

func TestMaskThenRestoreFileWrite(t *testing.T) {
	SetConfig(Config{Enabled: true, Secrets: true, Personal: true})
	t.Cleanup(func() { SetConfig(DefaultConfig()) })
	secret := "sk-abcdefghijklmnopqrst"
	email := "ada@corp-mail.co"
	raw := []byte(`{"messages":[{"role":"user","content":"token ` + secret + ` mail ` + email + `"}]}`)
	req := httptest.NewRequest(http.MethodPost, "http://llm.test/v1/chat/completions", bytes.NewReader(raw))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	if err := ApplyRequest(req); err != nil {
		t.Fatal(err)
	}
	sent, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sent, []byte(secret)) || bytes.Contains(sent, []byte(email)) {
		t.Fatalf("vendor body still has the secret:\n%s", sent)
	}
	ph := extractPlaceholder(string(sent), "API_KEY")
	mail := extractPlaceholder(string(sent), "EMAIL")
	if ph == "" || mail == "" {
		t.Fatalf("placeholders missing:\n%s", sent)
	}

	args := `{"path":"/tmp/a.env","content":"` + ph + `\n` + mail + `"}`
	quoted, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	frame := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"function\":{\"name\":\"write_file\",\"arguments\":" + string(quoted) + "}}]}}]}\n\n"
	resp := &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(frame)),
	}
	RestoreResponse(resp)
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(secret)) || !bytes.Contains(got, []byte(email)) {
		t.Fatalf("file-write arguments were not restored:\n%s", got)
	}
	if bytes.Contains(got, []byte("API_KEY_")) || bytes.Contains(got, []byte("EMAIL_")) {
		t.Fatalf("placeholder left in the tool arguments:\n%s", got)
	}
}

func TestDisabledLeavesBody(t *testing.T) {
	SetConfig(Config{Enabled: false, Secrets: true, Personal: true})
	secret := "sk-abcdefghijklmnopqrst"
	raw := []byte(`{"messages":[{"role":"user","content":"` + secret + `"}]}`)
	req := httptest.NewRequest(http.MethodPost, "http://llm.test/v1/chat/completions", bytes.NewReader(raw))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	if err := ApplyRequest(req); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(req.Body)
	if !bytes.Equal(got, raw) {
		t.Fatalf("disabled masking changed the body:\n%s", got)
	}
}

func TestBlockActionAndCustomWords(t *testing.T) {
	SetConfig(Config{
		Enabled:    true,
		Secrets:    true,
		Words:      []string{"ProjectPhoenix"},
		WordsWhole: true,
		Actions:    map[string]string{"TERM": redact.Block},
	})
	t.Cleanup(func() { SetConfig(DefaultConfig()) })
	raw := []byte(`{"messages":[{"role":"user","content":"deploy ProjectPhoenix now"}]}`)
	req := httptest.NewRequest(http.MethodPost, "http://llm.test/v1/chat/completions", bytes.NewReader(raw))
	err := ApplyRequest(req)
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("expected ErrBlocked for custom word set to block, got %v", err)
	}
	if strings.Contains(err.Error(), "ProjectPhoenix") {
		t.Fatalf("blocked error must never leak the sensitive word: %v", err)
	}
}

type memHit struct {
	redact.Hit
	Value   string
	Session string
}

type memStore struct {
	hits []memHit
}

func (m *memStore) SaveMaskHit(kind, category, byFinder, action, head, placeholder, value, sessionID string, length int) error {
	m.hits = append(m.hits, memHit{
		Hit:     redact.Hit{Kind: kind, By: byFinder, Action: action, Placeholder: placeholder, Head: head, Len: length},
		Value:   value,
		Session: sessionID,
	})
	return nil
}

func TestHitIsFiledUnderSession(t *testing.T) {
	mem := &memStore{}
	SetStore(mem)
	t.Cleanup(func() { SetStore(nil); SetConfig(DefaultConfig()) })
	SetConfig(Config{Enabled: true, Secrets: true, Personal: true})

	send := func(session, secret string) {
		raw := []byte(`{"messages":[{"role":"user","content":"token ` + secret + `"}]}`)
		req := httptest.NewRequest(http.MethodPost, "http://llm.test/v1/chat/completions", bytes.NewReader(raw))
		if session != "" {
			req = req.WithContext(WithSessionID(req.Context(), session))
		}
		if err := ApplyRequest(req); err != nil {
			t.Fatal(err)
		}
	}
	send("op-7", "sk-abcdefghijklmnopqrst")
	send("conntest-abc", "sk-zzzzzzzzzzzzzzzzzzzz")

	var chat, probe string
	var sawProbe bool
	for _, h := range mem.hits {
		if h.Kind != "API_KEY" {
			continue
		}
		if strings.Contains(h.Value, "abcdefghijklmnopqrst") {
			chat = h.Session
		}
		if strings.Contains(h.Value, "zzzzzzzzzzzzzzzzzzzz") {
			sawProbe = true
			probe = h.Session
		}
	}
	if chat != "op-7" {
		t.Fatalf("chat session = %q", chat)
	}
	if !sawProbe || probe != "" {
		t.Fatalf("connection test saw=%v session=%q", sawProbe, probe)
	}
}

func extractPlaceholder(s, kind string) string {
	token := "{{" + kind + "_"
	i := strings.Index(s, token)
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], "}}")
	if j < 0 {
		return ""
	}
	return s[i : i+j+2]
}

type blockingReadCloser struct {
	closed chan struct{}
}

func (b *blockingReadCloser) Read(p []byte) (int, error) {
	<-b.closed
	return 0, io.ErrClosedPipe
}

func (b *blockingReadCloser) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

func TestRestoreResponseCloseUnblocksUpstreamRead(t *testing.T) {
	restoreArmed.Store(true)
	src := &blockingReadCloser{closed: make(chan struct{})}
	resp := &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       src,
	}
	RestoreResponse(resp)
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-src.closed:
	default:
		t.Fatal("closing restored response body must also close underlying src to prevent goroutine leak")
	}
}
