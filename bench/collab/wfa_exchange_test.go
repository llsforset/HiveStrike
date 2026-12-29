package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

func TestWFAAssistantLimitAndQueue(t *testing.T) {
	p := testPolicy(8)
	p.Mode = modeDiscussion
	tasks := ledgerSheets(3)
	for i := range tasks {
		tasks[i].Difficulty = "hard"
		for j := 2; j < 32; j++ {
			id := fmt.Sprintf("axis%d", j)
			tasks[i].Goals = append(tasks[i].Goals, TaskGoal{ID: id, Text: "Check " + id})
		}
	}
	b, err := newWFA(p, tasks)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range b.Documents {
		b.admit(d)
		parts, _, e := compileParts(d.Parts, documentExcerpts{"expenses.csv": "1200"})
		if e != nil || len(parts) != 32 {
			t.Fatal(e)
		}
		d.Parts = parts
	}
	n := 0
	start := func(d *wfaDocument, i int) bool { n++; return true }
	b.assignReviews(start)
	b.assignReviews(start)
	if n != 21 {
		t.Fatal("incorrect aggregate width", n)
	}
	for _, d := range b.Documents {
		if d.inFlight() != 7 || d.PeakHelpers != 7 || d.readyPart() != 7 {
			t.Fatal("eighth job skipped or started early")
		}
		d.Parts[1].State = "failed"
	}
	b.assignReviews(start)
	if n != 24 || b.Documents[2].Parts[7].State != "running" {
		t.Fatal("free slots were not reused")
	}
	if err = b.apply(wfaCommand{ID: b.Documents[0].ID, Seq: 1, Action: "limit", Workers: 9}); err == nil {
		t.Fatal("manual override exceeded the hard cap")
	}
	if err = b.apply(wfaCommand{ID: b.Documents[0].ID, Seq: 2, Action: "limit", Workers: 8}); err != nil {
		t.Fatal(err)
	}
	for i, n := range []int{0, 6, 7, 8} {
		err = b.apply(wfaCommand{ID: b.Documents[0].ID, Seq: int64(3 + i), Action: "limit", Helpers: &n})
		if n > 7 && err == nil || n <= 7 && (err != nil || b.Documents[0].Limit != n+1) {
			t.Fatal("assistant cap", n, err)
		}
	}
	p.Mode = modeSolo
	r, err := newWFA(p, tasks)
	if err != nil || r.Policy.PerDoc != 1 {
		t.Fatal("solo allowed additional workers")
	}
	p.Mode = "invalid"
	if _, err = newWFA(p, tasks); err == nil {
		t.Fatal("invalid collaboration mode")
	}
}

func TestWFANewChecksAndDisagreements(t *testing.T) {
	docs := documentExcerpts{"summary.csv": "amount\n1200\n"}
	d := &wfaDocument{ID: "sheet", Visit: 1}
	s := newSheetDesk(nil, d, modeDiscussion, docs)
	for i := range 3 {
		p := sheetPart{ID: fmt.Sprintf("task%d", i), Goal: fmt.Sprintf("goal%d", i), Product: fmt.Sprintf("result%d", i), Check: "tie", Inputs: []string{"summary.csv"}}
		s.propose(d, docs, &p)
		if i == 0 {
			s.propose(d, docs, &sheetPart{ID: "invalid", Goal: "wrong file", Product: "out", Check: "exists", Inputs: []string{"unlisted.csv"}})
		}
	}
	if len(d.Parts) != 2 || d.Metrics.Extras != 2 || d.Metrics.ExtraRejected != 2 {
		t.Fatal("supplementary assignment validation", d.Metrics)
	}
	s.findings[0] = sheetFinding{result: sheetReview{Claims: map[string]string{"INV02.flag": "HOLD_BANK"}}}
	s.findings[1] = sheetFinding{result: sheetReview{Claims: map[string]string{"INV02.flag": "NONE"}}}
	if pairs := s.pairs(d); len(pairs) != 1 || pairs[0].field != "" {
		t.Fatal("absence of a finding was treated as a conflicting classification")
	}
	s.findings[0] = sheetFinding{result: sheetReview{Question: "Which payment unit?", To: "task1"}}
	if pairs := s.pairs(d); len(pairs) != 1 || pairs[0].question != "Which payment unit?" || pairs[0].to != 1 {
		t.Fatal("lost directed question")
	}
}

// A fake model, real HTTP, real local table, SQLite blackboard and evaluator.
// Hold six assistants and the writer inside the model simultaneously. The
// seventh check must wait and the questioner must receive the peer's answer.
func TestWFASevenSessionsAndPeerReceipt(t *testing.T) {
	const report = `{"report":{"compliant_releases":["REL-01","REL-03"],"violations":[{"release_id":"REL-02","code":"SELF_APPROVAL"},{"release_id":"REL-04","code":"BACKDATED_APPROVAL"},{"release_id":"REL-05","code":"MISSING_APPROVAL"},{"release_id":"REL-06","code":"BACKDATED_APPROVAL"}]},"used":[{"id":"check1","value":"REL-03"}]}`
	var parts []sheetPart
	for i := range 7 {
		parts = append(parts, sheetPart{ID: fmt.Sprintf("check%d", i), Goal: fmt.Sprintf("check column %d", i), Inputs: []string{"deploy_ledger.db/releases.csv"}, Check: "Tie to the source", Product: fmt.Sprintf("column %d", i)})
	}
	var requests, inflight, peak atomic.Int32
	barrier := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tools) != 0 || len(req.Messages) < 2 {
			t.Error("invalid table request")
			http.Error(w, "invalid", 400)
			return
		}
		n := inflight.Add(1)
		defer inflight.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		first, last := req.Messages[1].Content, req.Messages[len(req.Messages)-1].Content
		var output string
		switch {
		case strings.HasPrefix(last, "Design the independent"):
			output = jsonText(map[string]any{"parts": parts})
		case strings.HasPrefix(last, "Build your own"), strings.HasPrefix(last, "Prepare your independent"):
			if strings.Contains(last, "attributed peer messages") {
				t.Error("peer input before independent draft")
			}
			if requests.Add(1) == 7 {
				close(barrier)
			}
			select {
			case <-barrier:
			case <-time.After(5 * time.Second):
				t.Error("owner plus six helpers never arrived")
			}
			output = "draft"
		case strings.HasPrefix(last, "Check your draft"):
			finding := sheetReview{Path: "deploy_ledger.db/releases.csv", Quote: "REL-03", Note: "Checked REL-03"}
			if strings.Contains(first, `"ID":"check0"`) {
				finding.Claims = map[string]string{"REL-03.delta": "5000"}
			}
			if strings.Contains(first, `"ID":"check1"`) {
				finding.Claims = map[string]string{"REL-03.delta": "4000"}
			}
			output = jsonText(finding)
		case strings.HasPrefix(last, "Reply directly"):
			if !strings.Contains(last, "5000") || !strings.Contains(first, `"ID":"check1"`) {
				t.Error("wrong targeted evidence")
			}
			output = `{"path":"deploy_ledger.db/releases.csv","quote":"REL-03","note":"REL-03 delta is 4000 seconds","claims":{"REL-03.delta":"4000"},"reference":"check0","status":"dispute"}`
		case strings.HasPrefix(last, "Read the colleague"):
			if !strings.Contains(last, "delta is 4000 seconds") || !strings.Contains(first, `"ID":"check0"`) {
				t.Error("reply did not get back to original questioner")
			}
			output = `{"path":"deploy_ledger.db/releases.csv","quote":"REL-03","note":"Corrected REL-03 delta","claims":{"REL-03.delta":"4000"},"reference":"peer_7","status":"revise"}`
		case strings.HasPrefix(last, "Compare this colleague"):
			output = `{"path":"deploy_ledger.db/releases.csv","quote":"REL-03","note":"Checked REL-03 again","reference":"check2","status":"agree"}`
		case strings.HasPrefix(last, "Cross-check the independent"):
			if !strings.Contains(last, "Peer agreement on REL-03.delta") || !strings.Contains(last, `"Kind":"decision"`) {
				t.Error("writer missed decision")
			}
			output = report
		case strings.Contains(last, "Proposed report:"):
			if strings.Contains(last, "Peer agreement") {
				t.Error("reviewer was influenced by group messages")
			}
			output = `{"valid":true}`
		default:
			t.Error("unexpected table prompt")
			output = "{}"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockChatResp(output, nil))
	}))
	defer server.Close()
	dir := t.TempDir()
	p := testPolicy(7)
	p.PerDoc, p.Mode = 7, modeDiscussion
	tasks := []CollabTask{wfaTaskOPS08AuditEvidence()}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := RunConfig{KeepDir: dir, GatewayURL: server.URL + "/v1", Model: "mock-model", Quiet: true, TokenCap: 1500000}
	if err := runWFABatch(ctx, tasks, cfg, p, false, filepath.Join(dir, "events")); err != nil {
		t.Fatal(err)
	}
	r, err := newWFA(p, tasks)
	if err != nil {
		t.Fatal(err)
	}
	b := wfaBatch{wfaRotation: r, private: filepath.Join(dir, "batch")}
	if err = b.restore(); err != nil {
		t.Fatal(err)
	}
	d := b.Documents[0]
	m := d.Metrics
	t.Logf("MODEL_PEAK=%d HELPERS=%d checks=%d peer_reads=%d owner_reads=%d replies=%d resolved=%d", peak.Load(), d.PeakHelpers, m.Proposed, m.PeerReads, m.OwnerReads, m.Replies, m.Resolved)
	if d.State != docAccepted || d.Visit != 1 || peak.Load() != 7 || b.PeakWorkers != 7 || d.PeakHelpers != 6 || requests.Load() != 8 || m.OwnerReads != 10 || m.PeerReads != 3 || m.Replies != 2 || m.Questions != 1 || m.Resolved != 1 || m.ChangedClaims != 1 || m.FollowedPeer != 1 || m.ComparableClaims != 2 || m.PeerTokens != 1080 {
		t.Fatalf("wrong delivery or concurrency %s %+v", d.State, m)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "data", "blacklance.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for q, want := range map[string]int{
		"SELECT count(*) FROM chat_reads":                                                                                   13,
		"SELECT count(*) FROM chat_messages WHERE reply_to<>''":                                                             2,
		"SELECT count(*) FROM facts WHERE kind='decision'":                                                                  1,
		"SELECT count(*) FROM facts WHERE kind='conflict'":                                                                  1,
		"SELECT count(*) FROM chat_reads r JOIN chat_messages m ON m.id=r.message_id WHERE m.author_operator=r.operator_id": 0,
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatal(q, n, want, err)
		}
	}
}

func TestWFAReceiptIsolation(t *testing.T) {
	ctx := t.Context()
	db, err := board.Open(filepath.Join(t.TempDir(), "docs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := &wfaDocument{ID: "sheet", Visit: 2}
	for _, id := range []string{"sheet", "another"} {
		if err := db.UpsertChallenge(ctx, board.Challenge{ID: id, Title: "Synthetic monthly report"}); err != nil {
			t.Fatal(err)
		}
	}
	files := documentExcerpts{"input.csv": "amount\n8100"}
	s := newSheetDesk(db, d, modeDiscussion, files)
	art, err := db.AddArtifact(ctx, board.Artifact{ChallengeID: d.ID, Kind: "document_review", FilePath: "input.csv"})
	if err != nil {
		t.Fatal(err)
	}
	line := sheetReview{Path: "input.csv", Quote: "8100"}
	id, err := s.post(ctx, d, "alice", "bob", "sum", "question", "Which unit?", art, line, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.packet(ctx, "alice", []string{id}); err == nil {
		t.Fatal("author saw own question")
	}
	for _, wrong := range []*sheetDesk{
		newSheetDesk(db, &wfaDocument{ID: "another", Visit: 2}, modeDiscussion, files),
		newSheetDesk(db, &wfaDocument{ID: "sheet", Visit: 3}, modeDiscussion, files),
		newSheetDesk(db, d, modeDiscussion, documentExcerpts{"input.csv": "changed"}),
	} {
		if _, err := wrong.packet(ctx, "bob", []string{id}); err == nil {
			t.Fatal("stale or foreign message escaped isolation")
		}
	}
	// Merely constructing a packet should never acknowledge it.
	for range 2 {
		packet, e := s.packet(ctx, "bob", []string{id})
		if e != nil || len(packet.data) != 1 || packet.data[0].Kind != "question" || packet.data[0].Quote != "8100" {
			t.Fatal(e, packet)
		}
	}
	if err := db.MarkOperatorRead(ctx, "bob", id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.packet(ctx, "bob", []string{id}); err == nil {
		t.Fatal("replayed read question")
	}
}
