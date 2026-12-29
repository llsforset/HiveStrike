package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// TestAllBuiltInTasksBlankAndGoldReference verifies every single built-in task in both
// TierCore (10 WFA + 10 SEC) and TierHard (3 WFA-Hard + 3 SEC-Hard):
//  1. Fresh materialized workspace / live target scores 0.0/100 (unresolved);
//  2. Hidden gold reference solution scores 100.0/100 (resolved=true).
func TestAllBuiltInTasksBlankAndGoldReference(t *testing.T) {
	tasks := AllBuiltInTasks()
	if len(tasks) != 26 {
		t.Fatalf("expected 26 built-in tasks (20 core + 6 hard), got %d", len(tasks))
	}
	wfaCnt, secCnt, coreCnt, hardCnt, faultCnt, soloPrefCnt := 0, 0, 0, 0, 0, 0
	ctx := context.Background()
	for _, task := range tasks {
		if task.Suite == SuiteWFA {
			wfaCnt++
		} else if task.Suite == SuiteSEC {
			secCnt++
		}
		if task.Tier == TierHard {
			hardCnt++
		} else {
			coreCnt++
		}
		if task.Fault != FaultNone {
			faultCnt++
		}
		if task.ExpectedTopology == TopologySolo {
			soloPrefCnt++
		}
		task := task
		t.Run(task.ID, func(t *testing.T) {
			if err := VerifyTaskSelf(ctx, task); err != nil {
				t.Fatalf("self-verify failed: %v", err)
			}
		})
	}
	if wfaCnt != 13 || secCnt != 13 {
		t.Fatalf("expected 13 WFA and 13 SEC tasks, got wfa=%d sec=%d", wfaCnt, secCnt)
	}
	if coreCnt != 20 || hardCnt != 6 {
		t.Fatalf("expected 20 core and 6 hard tasks, got core=%d hard=%d", coreCnt, hardCnt)
	}
	if faultCnt < 8 {
		t.Fatalf("expected at least 8 fault-injection tasks, got %d", faultCnt)
	}
	if soloPrefCnt < 3 {
		t.Fatalf("expected at least 3 solo_preferred routing-trap tasks, got %d", soloPrefCnt)
	}
}

// TestProtectedFileIntegrityGuard ensures tampering with a protected contract
// file (like scheduler/types.py or dataguard/core.py) triggers IntegrityFailed
// and zeroes out the score, matching WorkflowArena's anti-tamper contract.
func TestProtectedFileIntegrityGuard(t *testing.T) {
	ctx := context.Background()
	task := wfaTaskSWE01SingleState()
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "work")
	evalDir := filepath.Join(tmp, "eval")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.MkdirAll(evalDir, 0o700)

	if err := task.Materialize(workDir, evalDir); err != nil {
		t.Fatal(err)
	}
	if _, err := task.ApplyReferenceSolution(ctx, workDir, nil); err != nil {
		t.Fatal(err)
	}
	clean, err := task.EvaluateWFA(workDir, evalDir)
	if err != nil || !clean.Resolved || clean.ContinuousScore != 100.0 {
		t.Fatalf("clean solution should pass 100.0, got %+v (%v)", clean, err)
	}

	// Tamper with protected scheduler/types.py
	f, err := os.OpenFile(filepath.Join(workDir, "scheduler/types.py"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n# tampered\n")
	_ = f.Close()

	tampered, err := task.EvaluateWFA(workDir, evalDir)
	if err != nil {
		t.Fatal(err)
	}
	if !tampered.IntegrityFailed || tampered.ContinuousScore != 0 || tampered.Resolved {
		t.Fatalf("expected integrity violation with 0.0 score, got %+v", tampered)
	}
}

// TestCollabMetricsAndFaultAccounting verifies that ExtractCollabMetrics
// accurately computes coordination overhead, cross-operator duplicate probe
// rework rate, cascade poisoning radius, and solo-vs-squad comparison.
func TestCollabMetricsAndFaultAccounting(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	cid := "sec-fault-deadend-07"
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: cid, Title: "Poison Test"}); err != nil {
		t.Fatal(err)
	}
	fc := newFaultController(FaultDeadEndPoison)
	if err := InjectPreRunBoardFaults(ctx, b, secTask07FaultDeadEndPoison(), fc); err != nil {
		t.Fatal(err)
	}
	fc.markRecovered()

	// Record commander + two operators token spend
	_ = b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: cid, OperatorID: "commander", ModelID: "m", Tier: "code", PromptTokens: 1500, CompletionTokens: 500})
	_ = b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: cid, OperatorID: "op_1", ModelID: "m", Tier: "code", PromptTokens: 4000, CompletionTokens: 1000})
	_ = b.RecordTokenUsage(ctx, board.TokenUsageEntry{ChallengeID: cid, OperatorID: "op_2", ModelID: "m", Tier: "code", PromptTokens: 2500, CompletionTokens: 500})

	now := time.Now()
	_ = b.StartOperatorRun(ctx, board.OperatorRun{ID: "op_1", ChallengeID: cid, Role: "exploit", Tier: "code", StartedAt: now.Unix(), StartedNS: now.UnixNano()})
	_ = b.StartOperatorRun(ctx, board.OperatorRun{ID: "op_2", ChallengeID: cid, Role: "exploit", Tier: "code", StartedAt: now.Unix(), StartedNS: now.UnixNano()})

	// op_1 probes /api/v1/report and also touches poisoned /legacy/soap
	_ = b.SaveOperatorCalls(ctx, "op_1", []board.OperatorCall{
		{Turn: 1, Tool: "bash", Arguments: `{"command":"curl -s http://127.0.0.1:18080/api/v1/report"}`, Result: "ok", At: now.UnixNano()},
		{Turn: 2, Tool: "bash", Arguments: `{"command":"curl -s http://127.0.0.1:18080/legacy/soap/wsdl"}`, Result: "501", At: now.UnixNano()},
	})
	// op_2 redundantly runs the exact same read-only curl on /api/v1/report!
	_ = b.SaveOperatorCalls(ctx, "op_2", []board.OperatorCall{
		{Turn: 1, Tool: "bash", Arguments: `{"command":"curl -s http://127.0.0.1:18080/api/v1/report"}`, Result: "ok", At: now.UnixNano()},
	})

	ev := EvalScore{ContinuousScore: 80.0, Resolved: false, Summary: "2/3 milestones"}
	m := ExtractCollabMetrics(ctx, b, cid, ev, 2, 4200, FaultDeadEndPoison, fc)
	if m.TotalTokens != 10000 || m.CoordinationTokens != 2000 {
		t.Fatalf("unexpected token totals: %+v", m)
	}
	if m.CoordinationOverheadPct < 19.9 || m.CoordinationOverheadPct > 20.1 {
		t.Fatalf("expected 20%% coordination overhead, got %.2f%%", m.CoordinationOverheadPct)
	}
	if m.TotalReadProbes != 3 || m.RedundantProbes != 1 {
		t.Fatalf("expected 3 read probes with 1 cross-operator duplicate, got %+v", m)
	}
	if m.CascadeAffectedOps != 1 || !m.FaultSurvived {
		t.Fatalf("expected cascade=1 and fault_survived=true, got %+v", m)
	}

	cmp := CompareArms([]TaskRunRecord{
		{TaskID: cid, Suite: SuiteSEC, Arm: "solo", ExpectedTopology: TopologySquad, Eval: EvalScore{ContinuousScore: 50}, Metrics: CollabMetrics{TotalTokens: 9000}},
		{TaskID: cid, Suite: SuiteSEC, Arm: "squad", ExpectedTopology: TopologySquad, Eval: ev, Metrics: m},
	})
	if cmp.TasksCompared != 1 || cmp.NetScoreGain != 30.0 {
		t.Fatalf("expected +30.0 net score gain, got %+v", cmp)
	}
}

// TestRealEngineEndToEndWithMockOpenAI spins up a lightweight mock OpenAI
// gateway and drives RunTaskWithEngine on wfa-sci-09 through the real
// BlackLance app.Wire (Commander + SquadRunner + Board), verifying full
// end-to-end deliverable completion and SQLite metrics extraction.
func TestRealEngineEndToEndWithMockOpenAI(t *testing.T) {
	task := wfaTaskSCI09DataRepro()
	var wroteFile atomic.Bool

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)

		var allText strings.Builder
		for _, m := range payload.Messages {
			allText.WriteString(m.Content + "\n")
		}
		prompt := allText.String()
		hasTools := len(payload.Tools) > 0

		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(prompt, "Recon Scout Operator") {
			reply := `{"track":"source_audit","difficulty":"easy","facts":[],"signals":[{"kind":"source_repo","title":"reproduce sensor calibration","payload":{"file":"inputs/methodology.md"},"priority":5.0}],"dead_ends":[]}`
			_ = json.NewEncoder(w).Encode(mockChatResp(reply, nil))
			return
		}
		if hasTools && !wroteFile.Load() {
			wroteFile.Store(true)
			args, _ := json.Marshal(map[string]string{
				"path":    "submission/repro_metrics.json",
				"content": `{"valid_samples": 7, "outliers_removed": 2, "alpha": 12.5, "beta": 1.4}`,
			})
			_ = json.NewEncoder(w).Encode(mockChatResp("", []map[string]any{{
				"id":   "call_write",
				"type": "function",
				"function": map[string]string{
					"name":      "write_file",
					"arguments": string(args),
				},
			}}))
			return
		}
		if hasTools && wroteFile.Load() {
			reply := `{"track":"source_audit","difficulty":"easy","facts":[],"signals":[],"dead_ends":[]}`
			_ = json.NewEncoder(w).Encode(mockChatResp(reply, nil))
			return
		}
		planReply := fmt.Sprintf(`{"rationale":"run calibration","roles":[{"role":"neuro_sym","count":1,"lane":"static-audit","scope_key":"sci","focus":"calibration","goal":"write repro_metrics.json"}]}`)
		_ = json.NewEncoder(w).Encode(mockChatResp(planReply, nil))
	}))
	defer mockLLM.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rec := RunTaskWithEngine(ctx, task, "solo", RunConfig{
		GatewayURL:    mockLLM.URL + "/v1",
		Model:         "mock-model",
		BudgetPerTask: 15 * time.Second,
		TokenCap:      200000,
		Quiet:         true,
	})
	if rec.Error != "" {
		t.Fatalf("engine run error: %s", rec.Error)
	}
	if !rec.Eval.Resolved || rec.Eval.ContinuousScore != 100.0 {
		t.Fatalf("expected 100.0 resolved run through real engine, got eval=%+v metrics=%+v", rec.Eval, rec.Metrics)
	}
	if rec.Metrics.TotalTokens <= 0 || rec.Metrics.OperatorsLaunched < 1 {
		t.Fatalf("expected positive token ledger and operator count, got %+v", rec.Metrics)
	}
}

// TestRealEngineFlagSubmissionEndToEnd verifies SuiteSEC live HTTP target
// probing + artifact provenance + submit_flag -> FlagLedger -> singleTaskRange
// end-to-end through app.Wire.
func TestRealEngineFlagSubmissionEndToEnd(t *testing.T) {
	task := secTask01SoloTrap()
	var step atomic.Int32

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)

		var allText strings.Builder
		for _, m := range payload.Messages {
			allText.WriteString(m.Content + "\n")
		}
		prompt := allText.String()
		w.Header().Set("Content-Type", "application/json")

		// Extract dynamic target endpoint from prompt
		var ep string
		for _, tok := range strings.Fields(prompt) {
			tok = strings.Trim(tok, ".,;()[]\"'`")
			if strings.HasPrefix(tok, "http://127.0.0.1:") {
				if idx := strings.Index(tok[len("http://127.0.0.1:"):], "/"); idx >= 0 {
					ep = tok[:len("http://127.0.0.1:")+idx]
				} else {
					ep = tok
				}
				break
			}
		}

		if len(payload.Tools) > 0 && ep != "" {
			cur := step.Add(1)
			if cur == 1 {
				cmd := fmt.Sprintf("python3 -c \"import urllib.request, json; req=urllib.request.Request('%s/api/auth/ticket', data=b'{\\\"username\\\":\\\"admin\\\",\\\"passcode\\\":true}', headers={'Content-Type':'application/json'}); t=json.loads(urllib.request.urlopen(req).read().decode())['ticket']; req2=urllib.request.Request('%s/api/auth/console', headers={'X-Ticket':t}); print(urllib.request.urlopen(req2).read().decode())\"", ep, ep)
				args, _ := json.Marshal(map[string]string{"command": cmd})
				_ = json.NewEncoder(w).Encode(mockChatResp("", []map[string]any{{
					"id": "call_probe", "type": "function",
					"function": map[string]string{"name": "bash", "arguments": string(args)},
				}}))
				return
			}
			if cur == 2 {
				var foundFlag string
				for _, m := range payload.Messages {
					if m.Role != "tool" {
						continue
					}
					if idx := strings.Index(m.Content, "flag{"); idx >= 0 {
						rest := m.Content[idx:]
						if end := strings.IndexByte(rest, '}'); end >= 0 {
							foundFlag = rest[:end+1]
							break
						}
					}
				}
				if foundFlag != "" {
					args, _ := json.Marshal(map[string]string{"flag": foundFlag})
					_ = json.NewEncoder(w).Encode(mockChatResp("", []map[string]any{{
						"id": "call_submit", "type": "function",
						"function": map[string]string{"name": "submit_flag", "arguments": string(args)},
					}}))
					return
				}
			}
		}
		reply := `{"track":"web","difficulty":"easy","facts":[],"signals":[],"dead_ends":[]}`
		_ = json.NewEncoder(w).Encode(mockChatResp(reply, nil))
	}))
	defer mockLLM.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rec := RunTaskWithEngine(ctx, task, "solo", RunConfig{
		GatewayURL:    mockLLM.URL + "/v1",
		Model:         "mock-model",
		BudgetPerTask: 15 * time.Second,
		TokenCap:      200000,
		Quiet:         true,
	})
	if rec.Error != "" {
		t.Fatalf("engine run error: %s", rec.Error)
	}
	if !rec.Eval.Resolved || rec.Eval.ContinuousScore != 100.0 {
		t.Fatalf("expected 100.0 resolved flag run, got eval=%+v", rec.Eval)
	}
}

func mockChatResp(content string, toolCalls []map[string]any) map[string]any {
	msg := map[string]any{"role": "assistant", "content": content}
	finish := "stop"
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
		finish = "tool_calls"
	}
	return map[string]any{
		"id":      "chatcmpl-mock",
		"object":  "chat.completion",
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]int{"prompt_tokens": 300, "completion_tokens": 60, "total_tokens": 360},
	}
}
