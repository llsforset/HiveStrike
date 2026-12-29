package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/console"
	"github.com/llsforset/blacklance/internal/egress"
	"github.com/llsforset/blacklance/internal/masking"
)

func TestNonCTFChatMaskingAndEgressEndToEnd(t *testing.T) {
	// Local instant-400 LLM stub so parseChatIntent exercises router error handling
	// and falls back cleanly to heuristic extraction with zero external network calls.
	llmStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"stub"}}`, http.StatusBadRequest)
	}))
	defer llmStub.Close()
	t.Setenv("BLACKLANCE_TEST_KEY", "dummy-key")

	cfg := testConfig(t)
	cfg.Target = config.TargetManual
	cfg.Manual.Dynamic = true
	cfg.Manual.ScopeFile = ""
	cfg.Models = []config.ModelProfile{{
		ID:            "test-fast",
		Tier:          "fast",
		Model:         "test-fast",
		BaseURL:       llmStub.URL,
		APIKeyEnv:     "BLACKLANCE_TEST_KEY",
		ContextWindow: 32000,
		MaxTokens:     2048,
	}}

	const password = "console-test-password"
	a, err := Wire(Options{
		Config:          cfg,
		Console:         true,
		ConsoleAddr:     "127.0.0.1:0",
		ConsolePassword: []byte(password),
		Logf:            func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire dynamic manual ui app: %v", err)
	}
	defer func() { _ = a.Shutdown(context.Background()) }()

	if a.console == nil {
		t.Fatal("expected console to be initialized in ui mode")
	}
	if a.mode != "manual" {
		t.Fatalf("expected mode=manual, got %q", a.mode)
	}
	h := a.console.Handler()

	doReq := func(method, path string, body any, auth string, origin string) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode %s %s: %v", method, path, err)
			}
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:8080"+path, &buf)
		if method != http.MethodGet {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Password gate protects every new read and write endpoint.
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/data-mask"},
		{"GET", "/api/data-mask/hits"},
		{"GET", "/api/servers"},
		{"GET", "/api/egress"},
		{"GET", "/api/egress/profiles"},
		{"GET", "/api/egress/command-lists"},
		{"GET", "/api/chat/sessions"},
		{"GET", "/api/tasks/nonexistent/report.md"},
		{"POST", "/api/chat/sessions"},
		{"PUT", "/api/data-mask"},
		{"POST", "/api/servers"},
	} {
		rec := doReq(ep.method, ep.path, nil, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without password: got %d, want 401", ep.method, ep.path, rec.Code)
		}
	}

	// 2. Cross-origin writes are rejected even with a valid password.
	for _, ep := range []struct{ method, path string }{
		{"PUT", "/api/data-mask"},
		{"POST", "/api/servers"},
		{"POST", "/api/chat/sessions"},
	} {
		rec := doReq(ep.method, ep.path, map[string]any{}, password, "https://evil.example")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s cross-origin: got %d, want 403", ep.method, ep.path, rec.Code)
		}
	}

	// 3. Data Masking API: enable + custom sensitive word + preview + hits + clear.
	maskCfg := masking.DefaultConfig()
	maskCfg.Enabled = true
	maskCfg.Words = []string{"AcmeProjectX"}
	rec := doReq("PUT", "/api/data-mask", maskCfg, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/data-mask: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq("POST", "/api/data-mask/preview", map[string]any{
		"text": "Contact alice@acme.com about AcmeProjectX on 13800138000",
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/data-mask/preview: %d %s", rec.Code, rec.Body.String())
	}
	var prev struct {
		Output string           `json:"output"`
		Hits   []map[string]any `json:"hits"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if strings.Contains(prev.Output, "AcmeProjectX") || strings.Contains(prev.Output, "alice@acme.com") || strings.Contains(prev.Output, "13800138000") {
		t.Fatalf("expected sensitive data masked, got: %q", prev.Output)
	}
	if len(prev.Hits) < 3 {
		t.Fatalf("expected >= 3 mask hits, got %d (%+v)", len(prev.Hits), prev.Hits)
	}
	if rec := doReq("GET", "/api/data-mask/hits", nil, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/data-mask/hits: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq("DELETE", "/api/data-mask/hits", nil, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/data-mask/hits: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Egress & Jump Host CRUD API: secret is encrypted and never echoed back.
	const rawSecret = "super-secret-ssh-pass-999"
	rec = doReq("POST", "/api/servers", console.ServerInput{
		Name:     "JumpBox-1",
		Host:     "10.10.10.2",
		Port:     22,
		Username: "ops",
		AuthType: "password",
		Secret:   rawSecret,
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/servers: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), rawSecret) {
		t.Fatalf("server response must never echo raw secret: %s", rec.Body.String())
	}
	var srvResp struct {
		OK   bool               `json:"ok"`
		Item console.ServerView `json:"item"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &srvResp); err != nil {
		t.Fatalf("decode server resp: %v", err)
	}
	if !srvResp.Item.HasSecret || srvResp.Item.ID == "" {
		t.Fatalf("expected saved server with HasSecret=true: %+v", srvResp.Item)
	}

	rec = doReq("POST", "/api/egress/command-lists", console.CommandListInput{
		Name:     "recon-tools",
		Commands: []string{"nmap", "curl", "ffuf"},
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/egress/command-lists: %d %s", rec.Code, rec.Body.String())
	}
	var clResp struct {
		OK   bool               `json:"ok"`
		Item egress.CommandList `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &clResp)
	if clResp.Item.ID == "" || len(clResp.Item.Commands) != 3 {
		t.Fatalf("unexpected command list: %+v", clResp.Item)
	}

	rec = doReq("POST", "/api/egress/profiles", console.EgressProfileInput{
		Name: "Intranet Profile",
		Config: egress.Config{
			Enabled:       false,
			ServerID:      srvResp.Item.ID,
			RemoteExec:    true,
			CommandListID: clResp.Item.ID,
		},
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/egress/profiles: %d %s", rec.Code, rec.Body.String())
	}
	var profResp struct {
		OK   bool                      `json:"ok"`
		Item console.EgressProfileView `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &profResp)
	if strings.Join(profResp.Item.EffectiveCommands, ",") != "nmap,curl,ffuf" {
		t.Fatalf("expected effective commands [nmap curl ffuf], got %v", profResp.Item.EffectiveCommands)
	}

	// Clean up server & profile & command list.
	if rec := doReq("DELETE", "/api/egress/profiles/"+profResp.Item.ID, nil, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE profile: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq("DELETE", "/api/egress/command-lists/"+clResp.Item.ID, nil, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE command list: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq("DELETE", "/api/servers/"+srvResp.Item.ID, nil, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE server: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Chat Task Launcher API end-to-end: create -> parse -> launch -> directive -> report -> stop -> resume -> delete.
	auditDir := t.TempDir()
	rec = doReq("POST", "/api/chat/sessions", map[string]any{"title": "代码审计对话"}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/chat/sessions: %d %s", rec.Code, rec.Body.String())
	}
	var sessDet console.ChatSessionDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &sessDet); err != nil {
		t.Fatalf("decode chat session: %v", err)
	}
	sessID := sessDet.Session.ID
	if sessID == "" || len(sessDet.Messages) == 0 {
		t.Fatalf("expected welcome message in new session: %+v", sessDet)
	}

	// Send natural-language audit + target request -> heuristic parser extracts workspace_dir + URL + forbidden.
	rec = doReq("POST", "/api/chat/sessions/"+sessID+"/send", map[string]any{
		"message": "帮我审计 " + auditDir + " 目录下的源码并测试 https://10.20.30.40:8443 ，重点排查鉴权绕过，禁止 DoS。",
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST send: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sessDet)
	if sessDet.Draft == nil {
		t.Fatalf("expected parsed draft from chat message, got nil: %+v", sessDet)
	}
	if sessDet.Draft.Kind != "audit" || sessDet.Draft.WorkspaceDir != auditDir {
		t.Fatalf("expected audit draft with workspace %q, got %+v", auditDir, sessDet.Draft)
	}
	if len(sessDet.Draft.Addresses) != 1 || sessDet.Draft.Addresses[0] != "https://10.20.30.40:8443" {
		t.Fatalf("expected extracted address, got %+v", sessDet.Draft.Addresses)
	}

	// Launch the draft.
	rec = doReq("POST", "/api/chat/sessions/"+sessID+"/launch", map[string]any{
		"draft": sessDet.Draft,
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST launch: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sessDet)
	taskID := sessDet.Session.TaskID
	if taskID == "" || sessDet.Session.Status != "running" {
		t.Fatalf("expected running launched task, got %+v", sessDet.Session)
	}

	// Verify Blackboard updated automatically.
	ch, err := a.board.GetChallenge(context.Background(), taskID)
	if err != nil || ch == nil {
		t.Fatalf("expected launched task on blackboard: %v", err)
	}
	if ch.TaskKind != board.TaskAudit || ch.WorkspaceDir != auditDir {
		t.Fatalf("expected challenge TaskKind=audit WorkspaceDir=%q, got kind=%q dir=%q", auditDir, ch.TaskKind, ch.WorkspaceDir)
	}

	// Send follow-up live directive -> posted into the task's discussion room.
	rec = doReq("POST", "/api/chat/sessions/"+sessID+"/send", map[string]any{
		"message": "请优先检查 /api/admin/export 的权限校验",
	}, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST follow-up send: %d %s", rec.Code, rec.Body.String())
	}
	roomMsgs, err := a.board.MessagesOf(context.Background(), taskID, 0)
	if err != nil || len(roomMsgs) == 0 || !strings.Contains(roomMsgs[len(roomMsgs)-1].Body, "/api/admin/export") {
		t.Fatalf("expected live directive in room %s, got %+v (%v)", taskID, roomMsgs, err)
	}

	// Record a verified finding and fetch Markdown report.
	artID, err := a.board.AddArtifact(context.Background(), board.Artifact{
		ChallengeID: taskID,
		Kind:        "http",
		FilePath:    "export_resp.txt",
	})
	if err != nil {
		t.Fatalf("add artifact: %v", err)
	}
	fID, err := a.board.AddFact(context.Background(), board.Fact{
		ChallengeID:        taskID,
		Kind:               "vuln",
		Title:              "Missing auth on /api/admin/export",
		Summary:            "Unauthenticated GET returns full CSV export.",
		EvidenceArtifactID: artID,
		CreatorOperator:    "audit-1",
	})
	if err != nil {
		t.Fatalf("add vuln fact: %v", err)
	}
	vID, err := a.board.AddFact(context.Background(), board.Fact{
		ChallengeID:        taskID,
		Kind:               board.FactKindVerification,
		Title:              "HOLDS: confirmed independently",
		Summary:            "Confirmed independently with curl.",
		EvidenceArtifactID: artID,
		CreatorOperator:    "verifier-1",
	})
	if err != nil {
		t.Fatalf("add verification fact: %v", err)
	}
	if _, err := a.board.AddLink(context.Background(), board.Link{
		ChallengeID: taskID,
		Kind:        board.LinkBasedOn,
		SrcKind:     board.RecFact,
		SrcID:       fID,
		DstKind:     board.RecFact,
		DstID:       vID,
	}); err != nil {
		t.Fatalf("link verification fact: %v", err)
	}
	rec = doReq("GET", "/api/tasks/"+taskID+"/report.md", nil, password, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET report.md: %d %s", rec.Code, rec.Body.String())
	}
	md := rec.Body.String()
	for _, want := range []string{"Missing auth on /api/admin/export", auditDir, "[VERIFIED]"} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected %q in markdown report:\n%s", want, md)
		}
	}

	// Stop -> Resume -> Delete lifecycle.
	if rec := doReq("POST", "/api/chat/sessions/"+sessID+"/stop", map[string]any{}, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("POST stop: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := a.board.GetChallenge(context.Background(), taskID); got.Status != board.StatusParked {
		t.Fatalf("expected parked status after stop, got %s", got.Status)
	}
	if rec := doReq("POST", "/api/chat/sessions/"+sessID+"/resume", map[string]any{}, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("POST resume: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := a.board.GetChallenge(context.Background(), taskID); got.Status != board.StatusSquad {
		t.Fatalf("expected squad status after resume, got %s", got.Status)
	}
	if rec := doReq("DELETE", "/api/chat/sessions/"+sessID, nil, password, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE session: %d %s", rec.Code, rec.Body.String())
	}

	// 6. CTF zero-regression invariant: headless mode (Console=false) on the SAME DB
	// MUST keep data masking disabled even though the UI run above persisted Enabled=true.
	a2, err := Wire(Options{
		Config:  cfg,
		Console: false,
		Logf:    func(format string, args ...any) {},
	})
	if err != nil {
		t.Fatalf("wire headless app: %v", err)
	}
	defer func() { _ = a2.Shutdown(context.Background()) }()
	if masking.Enabled() {
		t.Fatal("headless CTF mode must keep data masking disabled regardless of persisted UI config")
	}
}
