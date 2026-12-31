package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
)

func TestPiLLMCompactionStructuredAndIterativeUpdate(t *testing.T) {
	var mu sync.Mutex
	var compCalls []llm.CompletionRequest

	compCompleter := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		mu.Lock()
		compCalls = append(compCalls, req)
		n := len(compCalls)
		mu.Unlock()
		if !req.DisableThinking || !req.SkipCircuit {
			t.Errorf("compaction call must disable thinking and skip main circuit breaker: %+v", req)
		}
		if n == 1 {
			return &llm.CompletionResponse{
				Content: "## Goal\nAudit monthly reports\n\n## Constraints & Preferences\n- Preserve originals\n\n## Progress\n### Done\n- [x] Inspected input.csv\n\n### In Progress\n- [ ] Writing summary\n\n### Blocked\n- (none)\n\n## Key Decisions\n- **Use decimal rounding**: Avoid float drift\n\n## Next Steps\n1. Finish report.md\n\n## Critical Context\n- Verified checksums",
				FinishReason: "stop",
			}, nil
		}
		return &llm.CompletionResponse{
			Content: "## Goal\nAudit monthly reports\n\n## Constraints & Preferences\n- Preserve originals\n\n## Progress\n### Done\n- [x] Inspected input.csv\n- [x] Edited report.md\n\n### In Progress\n- [ ] Final check\n\n### Blocked\n- (none)\n\n## Key Decisions\n- **Use decimal rounding**: Avoid float drift\n\n## Next Steps\n1. Submit final JSON\n\n## Critical Context\n- Updated summary iteration 2",
			FinishReason: "stop",
		}, nil
	})

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "input.csv"), []byte("a,b\n1,2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "report.md"), []byte("draft\n"), 0o644)

	turnCount := 0
	mainModel := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		turnCount++
		switch turnCount {
		case 1:
			return &llm.CompletionResponse{
				ToolCalls: []llm.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"input.csv"}`}},
			}, nil
		case 2:
			return &llm.CompletionResponse{
				ToolCalls: []llm.ToolCall{{ID: "c2", Name: "edit_file", Arguments: `{"path":"report.md","old_text":"draft","new_text":"final"}`}},
			}, nil
		default:
			if turnCount > 14 {
				return &llm.CompletionResponse{Content: `{"done":true}`, FinishReason: "stop"}, nil
			}
			return &llm.CompletionResponse{
				ToolCalls: []llm.ToolCall{{ID: "cx", Name: "artifact_tool", Arguments: `{}`}},
			}, nil
		}
	})

	txPath := filepath.Join(dir, "transcript.jsonl")
	s := NewSession(SessionConfig{
		ChallengeID:         "wb1",
		OperatorID:          "op1",
		Tier:                "code",
		SystemPrompt:        "sys",
		HistoryRoom:         5000,
		ContextWindow:       128000,
		RunBudget:           20 * time.Second,
		ConcludeBudget:      2 * time.Second,
		Completer:           mainModel,
		CompactionCompleter: compCompleter,
		CompactionTier:      "fast",
		TranscriptPath:      txPath,
		Tools:               []Tool{NewReadFileTool(dir), NewEditFileTool(dir), idTool{}},
	})

	res, err := s.Run(context.Background(), "mission")
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Compactions < 2 || res.LLMCompactions < 2 {
		t.Fatalf("expected >=2 LLM compactions, got compactions=%d llm=%d", res.Compactions, res.LLMCompactions)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(compCalls[0].Messages[1].Content, "<conversation>") {
		t.Fatalf("first compaction prompt should wrap serialized conversation")
	}
	if !strings.Contains(compCalls[1].Messages[1].Content, "<previous-summary>") {
		t.Fatalf("second compaction should pass previous summary for iterative Pi update:\n%s", compCalls[1].Messages[1].Content)
	}

	// Verify active compacted message preserves Pi XML tags, file tracking, and artifact IDs.
	var foundComp string
	for _, m := range s.messages {
		if strings.Contains(m.Content, compactionSummaryPrefix) {
			foundComp = m.Content
		}
	}
	if foundComp == "" {
		t.Fatalf("expected compaction summary message in active context")
	}
	for _, want := range []string{
		"## Goal",
		"<read-files>\ninput.csv\n</read-files>",
		"<modified-files>\nreport.md\n</modified-files>",
		"art_1a2b3c4d5e6f",
	} {
		if !strings.Contains(foundComp, want) {
			t.Fatalf("compaction summary missing %q:\n%s", want, foundComp)
		}
	}

	// Append-only tree JSONL must keep original messages intact alongside compaction entries.
	entries := s.TreeEntries()
	compEntries := 0
	msgEntries := 0
	for _, e := range entries {
		if e.Type == entryTypeCompaction {
			compEntries++
			if e.FirstKeptEntryID == "" || e.Details == nil {
				t.Fatalf("compaction entry missing firstKeptEntryID or file details: %+v", e)
			}
		} else if e.Type == entryTypeMessage {
			msgEntries++
		}
	}
	if compEntries < 2 || msgEntries < 20 {
		t.Fatalf("expected append-only tree preserving all messages + compactions, got msgs=%d comp=%d", msgEntries, compEntries)
	}

	// Reloading the tree JSONL from disk must restore the exact compacted active view.
	reloaded := NewSessionTree()
	if err := reloaded.LoadFromFile(txPath); err != nil {
		t.Fatalf("reload tree: %v", err)
	}
	reloadedMsgs, _ := reloaded.BuildMessages("")
	if len(reloadedMsgs) != len(s.messages) {
		t.Fatalf("reloaded context length %d != active length %d", len(reloadedMsgs), len(s.messages))
	}
}

func TestPiCompactionFallsBackSafelyOnTruncatedOrFailedLLM(t *testing.T) {
	failCases := []struct {
		name string
		fn   CompleterFunc
	}{
		{
			name: "length_truncated",
			fn: func(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
				return &llm.CompletionResponse{Content: "## Goal\npartial...", FinishReason: "length"}, nil
			},
		},
		{
			name: "tool_call_attempted",
			fn: func(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
				return &llm.CompletionResponse{
					Content:   "trying tool",
					ToolCalls: []llm.ToolCall{{ID: "bad", Name: "bash", Arguments: `{}`}},
				}, nil
			},
		},
		{
			name: "gateway_error",
			fn: func(_ context.Context, _ llm.CompletionRequest) (*llm.CompletionResponse, error) {
				return nil, errors.New("upstream 503")
			},
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			model := &measuringModel{turns: 25, tool: "artifact_tool"}
			s := NewSession(SessionConfig{
				ChallengeID:         "c1",
				OperatorID:          "op1",
				Tier:                "fast",
				SystemPrompt:        "sys",
				HistoryRoom:         5000,
				RunBudget:           20 * time.Second,
				ConcludeBudget:      time.Second,
				Completer:           model,
				CompactionCompleter: tc.fn,
				Tools:               []Tool{idTool{}},
			})
			res, err := s.Run(context.Background(), "go")
			if err != nil {
				t.Fatalf("run should succeed via fallback: %v", err)
			}
			if res.Compactions == 0 {
				t.Fatalf("expected fallback compaction to trigger")
			}
			if res.LLMCompactions != 0 {
				t.Fatalf("rejected LLM summary must not count as LLM compaction, got %d", res.LLMCompactions)
			}
		})
	}
}

func TestPiSessionTreeBranchRewindWithSummary(t *testing.T) {
	dir := t.TempDir()
	txPath := filepath.Join(dir, "tree.jsonl")

	var branchPromptSeen string
	compCompleter := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		branchPromptSeen = req.Messages[1].Content
		return &llm.CompletionResponse{
			Content:      "## Goal\nTest dead-end path\n\n## Progress\n### Blocked\n- /admin returned 404\n\n## Next Steps\n1. Pivot to /api/v2",
			FinishReason: "stop",
		}, nil
	})

	s := NewSession(SessionConfig{
		ChallengeID:         "c1",
		OperatorID:          "op1",
		SystemPrompt:        "sys",
		TranscriptPath:      txPath,
		CompactionCompleter: compCompleter,
	})
	s.appendMsg(llm.Message{Role: "system", Content: "sys"})
	s.appendMsg(llm.Message{Role: "user", Content: "initial mission"})
	cp := s.MarkCheckpoint()

	// Explore a dead-end branch.
	s.appendMsg(llm.Message{
		Role:      "assistant",
		Content:   "checking /admin",
		ToolCalls: []llm.ToolCall{{ID: "t1", Name: "read_file", Arguments: `{"path":"dead.txt"}`}},
	})
	s.appendMsg(llm.Message{Role: "tool", ToolCallID: "t1", Content: "artifact_id=art_dead01\n404 not found"})

	ok, summary := s.BranchWithSummary(context.Background(), cp, "dead end on /admin")
	if !ok {
		t.Fatalf("expected BranchWithSummary to succeed")
	}
	if !strings.Contains(branchPromptSeen, "dead end on /admin") {
		t.Fatalf("expected custom abandon reason in branch prompt:\n%s", branchPromptSeen)
	}
	if !strings.Contains(summary, "Pivot to /api/v2") || !strings.Contains(summary, "<read-files>\ndead.txt\n</read-files>") {
		t.Fatalf("unexpected branch summary:\n%s", summary)
	}

	// Active messages should now be [system, initial mission, branch_summary] (dead-end turns pruned).
	if len(s.messages) != 3 {
		t.Fatalf("expected 3 active messages after rewind, got %d: %+v", len(s.messages), s.messages)
	}
	if !strings.Contains(s.messages[2].Content, branchSummaryPrefix) || !strings.Contains(s.messages[2].Content, "Pivot to /api/v2") {
		t.Fatalf("expected Pi branch summary message at leaf, got:\n%s", s.messages[2].Content)
	}

	// Legacy flat JSONL compatibility check: message lines still unmarshal directly into llm.Message.
	raw, err := os.ReadFile(txPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var firstMsg llm.Message
	if err := json.Unmarshal([]byte(lines[0]), &firstMsg); err != nil || firstMsg.Role != "system" {
		t.Fatalf("first JSONL line broke llm.Message compatibility: %v %+v", err, firstMsg)
	}
}

func TestLegacyFlatTranscriptLoadsAndMigrates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.jsonl")
	legacy := strings.Join([]string{
		`{"role":"system","content":"sys"}`,
		`{"role":"user","content":"go"}`,
		`{"role":"assistant","content":"hi","tool_calls":[{"id":"c1","name":"bash","arguments":"{}"}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSession(SessionConfig{TranscriptPath: path})
	s.loadTranscript()
	if len(s.messages) != 4 {
		t.Fatalf("expected interrupted tool result synthesized on load, got %d msgs", len(s.messages))
	}
	if s.messages[3].Role != "tool" || s.messages[3].ToolCallID != "c1" {
		t.Fatalf("unexpected synthesized tool message: %+v", s.messages[3])
	}
	if s.LeafID() == "" {
		t.Fatalf("expected migrated tree entries to carry generated IDs")
	}
}

func TestCompactionTargetTokensAndKeepRounds(t *testing.T) {
	// Simulate a 120K history room compacting down to ~48K while keeping up to 8 recent turns.
	s := NewSession(SessionConfig{
		ChallengeID:            "c-ctf",
		OperatorID:             "op1",
		SystemPrompt:           "sys",
		ContextWindow:          1048576,
		HistoryRoom:            120000,
		CompactionTargetTokens: 48000,
		CompactionKeepRounds:   8,
	})
	s.appendMsg(llm.Message{Role: "system", Content: "sys"})
	s.appendMsg(llm.Message{Role: "user", Content: "initial mission"})
	// Append 55 turns (~2.7K tokens each -> ~148K total, well past 120K trigger).
	payload := strings.Repeat("x", 10500)
	for i := 0; i < 55; i++ {
		cid := fmt.Sprintf("call_%d", i)
		s.appendMsg(llm.Message{
			Role:      "assistant",
			Content:   fmt.Sprintf("step %d", i),
			ToolCalls: []llm.ToolCall{{ID: cid, Name: "bash", Arguments: `{"command":"echo ok"}`}},
		})
		s.appendMsg(llm.Message{
			Role:       "tool",
			ToolCallID: cid,
			Content:    fmt.Sprintf("artifact_id=art_%03d\n%s", i, payload),
		})
	}

	before := llm.EstimateTokens(s.messages, nil)
	if before < 120000 {
		t.Fatalf("expected >120K tokens before compaction, got %d", before)
	}
	s.compactIfNeeded()
	if s.compactions != 1 {
		t.Fatalf("expected 1 compaction, got %d", s.compactions)
	}
	after := llm.EstimateTokens(s.messages, nil)
	if after > 56000 || after < 20000 {
		t.Fatalf("expected post-compaction total near ~48K (20K..56K), got %d", after)
	}
	assistantKept := 0
	for _, m := range s.messages {
		if m.Role == "assistant" {
			assistantKept++
		}
	}
	// With CompactionKeepRounds=8 and ~2.7K/turn, >4 recent turns must survive (unlike default compactRounds=4).
	if assistantKept <= compactRounds || assistantKept > 8 {
		t.Fatalf("expected 5..8 recent assistant turns kept under CompactionKeepRounds=8, got %d", assistantKept)
	}
}

func TestSessionBreakthroughExtensionExtendsTurnsAndBudget(t *testing.T) {
	calls := 0
	model := CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		if len(req.Tools) == 0 {
			return &llm.CompletionResponse{Content: `{"facts":[],"signals":[],"dead_ends":[],"flags":[]}`, FinishReason: "stop"}, nil
		}
		calls++
		return &llm.CompletionResponse{
			Content:   "working",
			ToolCalls: []llm.ToolCall{{ID: fmt.Sprintf("c%d", calls), Name: "id_tool", Arguments: `{}`}},
		}, nil
	})
	extChecks := 0
	s := NewSession(SessionConfig{
		ChallengeID:    "c-ctf",
		OperatorID:     "op-ext",
		SystemPrompt:   "sys",
		RunBudget:      5 * time.Second,
		ConcludeBudget: 2 * time.Second,
		MaxTurns:       3,
		Completer:      model,
		Tools:          []Tool{idTool{}},
		OnBreakthroughCheck: func(turn int, _ time.Duration) (int, time.Duration) {
			if turn == 2 || turn == 5 {
				extChecks++
				return 3, time.Second
			}
			return 0, 0
		},
	})
	res, err := s.Run(context.Background(), "go")
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	// Base 3 turns + 2 extensions of +3 turns each = 9 tool turns before conclude.
	if res.Turns != 9 || res.Extensions != 2 || extChecks != 2 {
		t.Fatalf("expected 9 turns and 2 extensions, got turns=%d ext=%d checks=%d", res.Turns, res.Extensions, extChecks)
	}
}
