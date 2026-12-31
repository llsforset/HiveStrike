package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/config"
)

func TestEncodeMessagesForMultimodalAndPlainText(t *testing.T) {
	msgs := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "plain text"},
		{
			Role:    "user",
			Content: "see image",
			Images:  []ImageBlock{{MimeType: "image/png", Data: "iVBORw0KGgo="}},
		},
	}

	encoded := encodeMessagesFor(msgs, false)
	if s, ok := encoded[1]["content"].(string); !ok || s != "plain text" {
		t.Fatalf("plain message must stay string content, got %#v", encoded[1]["content"])
	}
	parts, ok := encoded[2]["content"].([]map[string]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("multimodal message should encode 2 content parts, got %#v", encoded[2]["content"])
	}
	if parts[0]["type"] != "text" || parts[1]["type"] != "image_url" {
		t.Fatalf("unexpected parts: %#v", parts)
	}
	imgObj, _ := parts[1]["image_url"].(map[string]any)
	if url, _ := imgObj["url"].(string); url != "data:image/png;base64,iVBORw0KGgo=" {
		t.Fatalf("unexpected image_url data URI: %q", url)
	}

	// Token estimation should include Pi's 1200-token image estimate.
	estPlain := EstimateTokens(msgs[:2], nil)
	estWithImg := EstimateTokens(msgs, nil)
	if estWithImg-estPlain < 1200 {
		t.Fatalf("expected >=1200 estimated tokens for attached image, delta=%d", estWithImg-estPlain)
	}
}

func TestRouterTierSupportsVisionAndHTTPPayload(t *testing.T) {
	var seenBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		seenBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`))
	}))
	defer srv.Close()

	router := NewRouter([]config.ModelProfile{
		{ID: "txt", Tier: "fast", Model: "m-fast", BaseURL: srv.URL},
		{ID: "vis", Tier: "code", Model: "m-vis", BaseURL: srv.URL, SupportsVision: true},
	}, nil)

	if router.TierSupportsVision("fast", "") {
		t.Fatalf("fast profile should not report vision support")
	}
	if !router.TierSupportsVision("code", "") {
		t.Fatalf("code profile should report vision support")
	}

	_, err := router.Complete(context.Background(), CompletionRequest{
		Tier: "code",
		Messages: []Message{{
			Role:    "user",
			Content: "check",
			Images:  []ImageBlock{{MimeType: "image/jpeg", Data: "/9j/4AAQ"}},
		}},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if !strings.Contains(seenBody, "data:image/jpeg;base64,/9j/4AAQ") {
		t.Fatalf("expected OpenAI image_url payload over HTTP, got:\n%s", seenBody)
	}
}
