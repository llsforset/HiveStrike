package masking

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/llsforset/blacklance/internal/redact"
)

type sessionCtxKey struct{}

// WithSessionID tags a request context with an operator/chat session ID so
// intercepted sensitive hits are attributed to the originating task/session.
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionCtxKey{}, strings.TrimSpace(sessionID))
}

// SessionIDFrom extracts the session ID attached by WithSessionID.
func SessionIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if s, ok := ctx.Value(sessionCtxKey{}).(string); ok {
		return s
	}
	return ""
}

// ErrBlocked means a value of a kind set to block was found. The request is
// not sent. The sensitive value itself is never included in the error text.
var ErrBlocked = errors.New("data masking blocked this request")

// Store persists intercepted hits so the console Data Masking page can display
// audit records and allow operators to inspect masked values locally.
type Store interface {
	SaveMaskHit(kind, category, byFinder, action, head, placeholder, value, sessionID string, length int) error
}

var (
	storeMu sync.RWMutex
	store   Store
	// restoreArmed is set once masking has been enabled in this process so
	// in-flight or follow-up replies containing placeholders still restore even
	// if the operator toggles masking off mid-run.
	restoreArmed atomic.Bool
)

// SetStore attaches the hit persistence store. Nil disables persistence.
func SetStore(s Store) {
	storeMu.Lock()
	store = s
	storeMu.Unlock()
}

// UseKeyFile keeps deterministic placeholder hashes stable across restarts.
// Call before the first masked request.
func UseKeyFile(path string) { redact.SetKeyPath(path) }

// ApplyRequest rewrites req's JSON body so sensitive values covered by the
// active config leave as placeholders. When disabled, it is a zero-cost no-op.
func ApplyRequest(req *http.Request) error {
	if req == nil || (req.Body == nil && req.GetBody == nil) {
		return nil
	}
	cfg := get()
	if !cfg.Enabled {
		return nil
	}
	restoreArmed.Store(true)
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		return nil
	}
	body, err := readBody(req)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		replaceBody(req, body)
		return nil
	}
	var (
		mu      sync.Mutex
		blocked []string
	)
	sid := maskSession(req)
	out, _ := redact.MaskJSON(body, cfg.Options(func(h redact.Hit) {
		save(h, sid)
		if h.Action == redact.Block {
			mu.Lock()
			blocked = append(blocked, h.Kind)
			mu.Unlock()
		}
	}))
	replaceBody(req, out)
	if len(blocked) > 0 {
		return fmtBlocked(blocked)
	}
	return nil
}

func fmtBlocked(kinds []string) error {
	seen := map[string]bool{}
	var uniq []string
	for _, k := range kinds {
		if k != "" && !seen[k] {
			seen[k] = true
			uniq = append(uniq, k)
		}
	}
	return errors.Join(ErrBlocked, errors.New(strings.Join(uniq, ", ")))
}

func readBody(req *http.Request) ([]byte, error) {
	if req.GetBody != nil {
		rc, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		body, err := io.ReadAll(rc)
		if err != nil {
			return nil, err
		}
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return body, nil
	}
	defer req.Body.Close()
	return io.ReadAll(req.Body)
}

func replaceBody(req *http.Request, body []byte) {
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
}

func maskSession(req *http.Request) string {
	if req == nil {
		return ""
	}
	sid := SessionIDFrom(req.Context())
	if sid == "" || strings.HasPrefix(sid, "conntest-") {
		return ""
	}
	return sid
}

func save(h redact.Hit, sessionID string) {
	if h.Placeholder == "" {
		return
	}
	action := h.Action
	if action == "" {
		action = "mask"
	}
	storeMu.RLock()
	s := store
	storeMu.RUnlock()
	if s == nil {
		return
	}
	value, _ := redact.Value(h.Placeholder)
	_ = s.SaveMaskHit(h.Kind, CategoryOf(h.Kind), h.By, action, h.Head, h.Placeholder, value, sessionID, h.Len)
}

// PreviewWithConfig masks sample text using an explicit Config (useful when
// testing unsaved edits in the Web Console before saving).
func PreviewWithConfig(text string, cfg Config, recordHits bool) (string, []redact.Hit) {
	cfg = cfg.normalized()
	cfg.Enabled = true
	var hits []redact.Hit
	out, _ := redact.MaskJSON([]byte(text), cfg.Options(func(h redact.Hit) {
		hits = append(hits, h)
		if recordHits {
			save(h, "preview")
		}
	}))
	return string(out), hits
}

// RestoreResponse puts masked values back into resp.Body before the caller
// parses JSON or SSE tool-call deltas. Zero-cost no-op until masking is armed.
func RestoreResponse(resp *http.Response) {
	if resp == nil || resp.Body == nil || !restoreArmed.Load() {
		return
	}
	pr, pw := io.Pipe()
	src := resp.Body
	header := resp.Header.Clone()
	if header == nil {
		header = make(http.Header)
	}
	var closeOnce sync.Once
	closeSrc := func() error {
		var err error
		closeOnce.Do(func() { err = src.Close() })
		return err
	}
	go func() {
		w := redact.NewWriter(&bodyWriter{header: header, dst: pw})
		_, err := io.Copy(w, src)
		w.Finish()
		_ = closeSrc()
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()
	resp.Body = &restoreReadCloser{pr: pr, closeSrc: closeSrc}
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
}

// restoreReadCloser closes both the pipe reader and the underlying upstream
// HTTP response body so an early return (e.g. SSE idle timeout) never leaves
// the background restore goroutine blocked in src.Read().
type restoreReadCloser struct {
	pr       *io.PipeReader
	closeSrc func() error
}

func (r *restoreReadCloser) Read(p []byte) (int, error) {
	return r.pr.Read(p)
}

func (r *restoreReadCloser) Close() error {
	err1 := r.pr.Close()
	err2 := r.closeSrc()
	if err1 != nil {
		return err1
	}
	return err2
}

type bodyWriter struct {
	header http.Header
	dst    io.Writer
}

func (b *bodyWriter) Header() http.Header { return b.header }
func (b *bodyWriter) WriteHeader(int)     {}
func (b *bodyWriter) Write(p []byte) (int, error) {
	if b.dst == nil {
		return len(p), nil
	}
	return b.dst.Write(p)
}
