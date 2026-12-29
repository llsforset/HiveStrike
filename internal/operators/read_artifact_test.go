package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/observer"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
	"github.com/llsforset/blacklance/internal/validator"
)

// Every tool output is kept whole as an artifact and the operator is given its id.
// The operator had no way to use that id: read_file takes a path, and the path is
// printed only when an output is long enough to be cut. A operator that wanted an
// earlier output back then went looking for it in the engine's own files. In
// the second real run a blitz operator spent thirteen of its fifty-six turns
// searching transcript files and artifact logs for one output it had lost.

func artifactToolFor(t *testing.T) (*readArtifactTool, *board.Board, string, string) {
	t.Helper()
	_, b, _ := roomRunner(t, "")
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mine := write("mine.log", "HTTP/1.1 200 OK\n\nthe whole answer of the first command\n")
	theirs := write("theirs.log", "the answer of a command on another challenge\n")
	// The other challenge is on the board too: an artifact belongs to one.
	if err := b.UpsertChallenge(context.Background(), board.Challenge{ID: "c9", Title: "c9", TargetEndpoints: []string{"http://127.0.0.1:2/"}, Status: board.StatusBlitz, Track: board.TrackWeb, Difficulty: board.DiffEasy, BasePoints: 100}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []struct{ id, challenge, path string }{{"art_mine", "c1", mine}, {"art_theirs", "c9", theirs}} {
		if _, err := b.AddArtifact(context.Background(), board.Artifact{ID: a.id, ChallengeID: a.challenge, Kind: "command_output", FilePath: a.path, SHA256: "00", SizeBytes: int64(len(a.path))}); err != nil {
			t.Fatal(err)
		}
	}
	return &readArtifactTool{board: b, challenge: "c1", operatorID: "op_b"}, b, mine, theirs
}

func TestAOperatorReadsAnEarlierOutputBackByItsId(t *testing.T) {
	tool, _, mine, _ := artifactToolFor(t)
	out := call(t, tool, map[string]any{"artifact_id": "art_mine"})
	for _, want := range []string{"the whole answer of the first command", "art_mine", mine} {
		if !strings.Contains(out, want) {
			t.Fatalf("the output read back lacks %q:\n%s", want, out)
		}
	}
	// It is a tool output like any other: what a target wrote is data.
	if !strings.Contains(out, "untrusted_output") {
		t.Fatalf("the output read back is not wrapped as data:\n%s", out)
	}
}

func TestAOperatorReadsOnlyTheArtifactsOfItsOwnChallenge(t *testing.T) {
	tool, _, _, theirs := artifactToolFor(t)
	out := call(t, tool, map[string]any{"artifact_id": "art_theirs"})
	if strings.Contains(out, "another challenge") || strings.Contains(out, theirs) {
		t.Fatalf("the operator read the artifact of another challenge:\n%s", out)
	}
	if !strings.Contains(out, "art_theirs") {
		t.Fatalf("the answer does not say which artifact was asked for:\n%s", out)
	}
}

func TestAnUnknownArtifactIsSaidToBeUnknown(t *testing.T) {
	tool, _, _, _ := artifactToolFor(t)
	for _, args := range []map[string]any{{"artifact_id": "art_nosuch"}, {}} {
		out := call(t, tool, args)
		if !strings.Contains(out, "artifact_id") {
			t.Fatalf("the answer does not tell the operator what to give (args %v):\n%s", args, out)
		}
	}
}

func TestALongOutputIsReadBackInPartsAndSaysSo(t *testing.T) {
	tool, b, _, _ := artifactToolFor(t)
	path := filepath.Join(t.TempDir(), "long.log")
	var body strings.Builder
	for i := 0; i < 400; i++ {
		body.WriteString(strings.Repeat("x", 100) + "\n")
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AddArtifact(context.Background(), board.Artifact{ID: "art_long", ChallengeID: "c1", Kind: "command_output", FilePath: path, SHA256: "00", SizeBytes: 40000}); err != nil {
		t.Fatal(err)
	}
	out := call(t, tool, map[string]any{"artifact_id": "art_long"})
	if len([]rune(out)) > 12000 {
		t.Fatalf("a long output was handed over whole: %d characters", len([]rune(out)))
	}
	if !strings.Contains(out, "grep") || !strings.Contains(out, path) {
		t.Fatalf("a long output does not tell the operator how to search it:\n%s", out[:500])
	}
	// A part is read by its lines.
	part := call(t, tool, map[string]any{"artifact_id": "art_long", "start_line": 200, "max_lines": 20})
	// The part is named by its lines, holds those lines and no others, and says where the rest begins.
	if !strings.Contains(part, "[lines 200-219 of 400]") || !strings.Contains(part, "start_line=220") {
		t.Fatalf("a part of the output is not named by its lines:\n%s", part)
	}
	if !strings.Contains(part, strings.Repeat("x", 100)+"\n"+strings.Repeat("x", 100)) {
		t.Fatalf("the part does not hold the lines asked for:\n%s", part)
	}
}

func TestTheOperatorIsToldAboutTheToolThatReadsAnOutputBack(t *testing.T) {
	prompt := BuildSystemPrompt(RoleBlitz)
	if !strings.Contains(prompt, "read_artifact") {
		t.Fatalf("the prompt does not tell the operator how to read an earlier output back:\n%s", prompt)
	}
}

// A operator is offered the tool, and what it reads back is the whole output of
// the command it ran: the tool reaches a real operator, and the id it is given
// above a cut output is the id of the whole one.
func TestAOperatorReadsBackTheWholeOfAnOutputItWasShownCut(t *testing.T) {
	// The scripted model: one long command, then read_artifact with the id
	// it was given, then its last word. What it read back is kept.
	var mu sync.Mutex
	var toolArgs []map[string]any
	var readBack string
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []llm.Message `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		defer mu.Unlock()
		var names []string
		for _, tl := range req.Tools {
			names = append(names, tl.Function.Name)
		}
		if !slices.Contains(names, "read_artifact") {
			t.Errorf("the operator is not offered read_artifact; it has %v", names)
		}
		// The engine asks for a stream: every answer is written as one
		// event that holds the whole answer.
		event := func(delta, finish string) {
			// The newlines of the stream are real ones: an event is a line.
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": json.RawMessage(delta), "finish_reason": finish}}})
			w.Header().Set("Content-Type", "text/event-stream")
			body := "data: " + string(chunk) + "\n\ndata: [DONE]\n\n"
			io.WriteString(w, body)
		}
		finalWord := func() {
			event(`{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\",\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"}`, "stop")
		}
		// The last message is the answer to the operator's last tool call.
		last := req.Messages[len(req.Messages)-1]
		// The answer of read_artifact is wrapped as data under its own name.
		if last.Role == "tool" && strings.Contains(last.Content, `source="read_artifact"`) {
			readBack = last.Content
			finalWord()
			return
		}
		if last.Role == "tool" {
			// The id printed above the output of the command.
			m := regexp.MustCompile(`artifact_id=(art_[0-9a-f]+)`).FindStringSubmatch(last.Content)
			if m == nil {
				t.Errorf("the command's output names no artifact: %s", last.Content[:min(len(last.Content), 200)])
				finalWord()
				return
			}
			toolArgs = append(toolArgs, map[string]any{"artifact_id": m[1]})
			args, _ := json.Marshal(map[string]any{"artifact_id": m[1]})
			args, _ = json.Marshal(string(args)) // the gateway's shape: arguments is a string that holds JSON
			event(fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"read_artifact","arguments":%s}}]}`, args), "tool_calls")
			return
		}
		// A long command whose output is cut by the filter: it asks for 400
		// lines, the first and the last unlike the others.
		cmd, _ := json.Marshal(map[string]string{"command": "echo 'first line'; for i in {1..400}; do echo line; done; echo 'the last line'"})
		cmd, _ = json.Marshal(string(cmd)) // as above
		event(fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"bash","arguments":%s}}]}`, cmd), "tool_calls")
	}))
	defer llmSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{
		ID: "readback", Title: "local", Description: "read an output back",
		TargetEndpoints: []string{"127.0.0.1:9"}, AllowedCIDRs: []string{"127.0.0.1/32"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
	// The filter cuts at 400 characters, so the output of the command is cut.
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 400), nil, validator.New(b, arena.NewFlagLedger(b, &countingArena{})), nil, nil, filepath.Join(root, "work"), "", "", 2)
	runner.SetLogf(func(string, ...any) {})
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(toolArgs) != 1 || !strings.Contains(readBack, "the last line") || !strings.Contains(readBack, "first line") {
		t.Fatalf("the operator did not read the whole output back (asked for %v; read back %d characters):\n%s", toolArgs, len(readBack), readBack)
	}
}

// The room the squad was told is the room its operators have. A runner told
// 6000 sends a operator whose requests are folded at that room and not at the
// engine's default, which is twice as large.
func TestTheRoomTheSquadWasToldIsTheRoomItsOperatorsHave(t *testing.T) {
	for _, room := range []int{6000, 0} {
		var mu sync.Mutex
		var largest, asked int
		llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Messages []llm.Message `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			if n := llm.EstimateTokens(req.Messages, nil); n > largest {
				largest = n
			}
			asked++
			calls := asked
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if calls > 110 {
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\",\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"board_read","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
		}))
		defer llmSrv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		root := t.TempDir()
		b, err := board.Open(filepath.Join(root, "lance.db"))
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		defer b.Close()
		ch := board.Challenge{
			ID: "room", Title: "local", Description: "read the board",
			TargetEndpoints: []string{"127.0.0.1:9"}, AllowedCIDRs: []string{"127.0.0.1/32"},
			Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
		}
		if err := b.UpsertChallenge(ctx, ch); err != nil {
			t.Fatalf("upsert: %v", err)
		}
		router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
		runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, validator.New(b, arena.NewFlagLedger(b, &countingArena{})), nil, nil, filepath.Join(root, "work"), "", "", 1)
		runner.SetHistoryRoom(room)
		runner.SetLogf(func(string, ...any) {})
		if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
			t.Fatalf("spawn: %v", err)
		}
		if err := runner.WaitIdle(ctx); err != nil {
			t.Fatalf("wait: %v", err)
		}
		mu.Lock()
		got := largest
		mu.Unlock()
		// What a operator reads on one request may go a little over the room: the
		// turns are folded before the request, and the last result is added
		// after it. The board of an empty challenge is short.
		want := room
		if want == 0 {
			want = runtime.HistoryRoom
		}
		if got > want+2500 {
			t.Fatalf("with a room of %d a request of the operator carried %d tokens", want, got)
		}
		// Without a room the history would have grown with every turn: 110
		// reads of a board that says something would be far more than the room.
		// This board is nearly empty, so the check is that the room is kept to.
		if got > want+2500 {
			t.Fatalf("a request carried %d tokens with a room of %d", got, want)
		}
	}
}

// The observer is shown each operator with what it needs to judge the operator's work:
// how long the operator has run, the challenge, and what the operator was sent to do.
// It used to be shown eight calls every four turns and nothing else, and
// answered "ok" to a operator that guessed file names for thirty turns.
//
// Here the operator's model keeps calling a tool, and the observer's model answers
// once it has the challenge in front of it. What it was shown is kept.
func TestTheObserverIsShownTheOperatorWithItsChallengeAndMission(t *testing.T) {
	type question struct {
		Challenge observer.ChallengeView `json:"challenge"`
		Mission   string                 `json:"mission"`
		Role      string                 `json:"role"`
		Ran       string                 `json:"ran"`
		Calls     []map[string]any       `json:"calls"`
	}
	var mu sync.Mutex
	var questions []question
	observerModel := runtime.CompleterFunc(func(_ context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
		var q question
		_ = json.Unmarshal([]byte(req.Messages[len(req.Messages)-1].Content), &q)
		mu.Lock()
		questions = append(questions, q)
		mu.Unlock()
		return &llm.CompletionResponse{Content: `{"action":"ok","working":"reading the source","on_course":true,"reason":"it is working"}`, FinishReason: "stop"}, nil
	})
	// The operator's model: forty calls, then its last word. Each answer takes a
	// moment, as a real one does, so that the operator runs past the interval at
	// which the observer looks at it.
	var operatorAsks int
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []llm.Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		time.Sleep(40 * time.Millisecond)
		mu.Lock()
		operatorAsks++
		n := operatorAsks
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n > 40 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\",\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			return
		}
		// Two tools by turns, with different words in each call, so that no
		// rule about repeats fires: whether this operator is getting anywhere is
		// for the model to say.
		name, args := "board_read", fmt.Sprintf(`{"section":"%s"}`, []string{"facts", "signals", "dead_ends", "links"}[n%4])
		if n%2 == 0 {
			name, args = "chat_read", fmt.Sprintf(`{"after":%d}`, n)
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"%s","arguments":%q}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`, name, args)
	}))
	defer llmSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{
		ID: "shown", Title: "Contract approval system", Description: "Some endpoints were opened temporarily for integration tests.",
		TargetEndpoints: []string{"127.0.0.1:9"}, AllowedCIDRs: []string{"127.0.0.1/32"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
	obs := observer.New(observerModel, b)
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), obs, validator.New(b, arena.NewFlagLedger(b, &countingArena{})), nil, nil, filepath.Join(root, "work"), "", "", 1)
	runner.SetLogf(func(f string, a ...any) { t.Logf(f, a...) })
	// A look is taken once an interval of the operator's time; the interval is
	// made short, so that this operator, which runs for a few seconds, is looked at.
	obs.SetLookEvery(300 * time.Millisecond)
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	runs, err := b.OperatorRunsOf(ctx, ch.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("one operator ran: %+v %v", runs, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(questions) == 0 {
		t.Fatal("the observer's model was never asked about the operator")
	}
	first := questions[0]
	if first.Challenge.Title != ch.Title || first.Challenge.Description != ch.Description || len(first.Challenge.Targets) != 1 {
		t.Fatalf("the observer is not shown the challenge: %+v", first.Challenge)
	}
	if !strings.Contains(first.Mission, "capture the flag") || first.Role != "blitz" {
		t.Fatalf("the observer is not shown what the operator was sent to do: mission %q role %q", first.Mission, first.Role)
	}
	if len(first.Calls) == 0 || first.Calls[0]["tool_name"] != "board_read" {
		t.Fatalf("the observer is not shown the operator's calls: %+v", first.Calls)
	}
	// Each look is kept on the board with the operator, for the page: what the
	// operator was doing, and whether the observer acted on it.
	looks, err := b.OperatorLooksOf(ctx, runs[0].ID)
	if err != nil {
		t.Fatalf("looks: %v", err)
	}
	var byModel int
	for _, l := range looks {
		if l.By == "model" && l.Working == "reading the source" && l.ChallengeID == ch.ID {
			byModel++
		}
	}
	if byModel == 0 {
		t.Fatalf("no look of the model is kept on the board for the operator: %+v", looks)
	}
}

// The second operator sent on a challenge knows what the first left behind. The
// blitz operator leaves with the same mission every time, and the board it reads
// when it leaves does say what is dead; but in the second real run the second
// and the third blitz operator went and did what the first had done. So the
// mission itself names the operators that ran before and the methods they found
// dead.
func TestASecondOperatorIsToldInItsMissionWhatTheOperatorsBeforeItFoundDead(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	b, err := board.Open(filepath.Join(root, "lance.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()
	ch := board.Challenge{
		ID: "told", Title: "Contract approval system", TargetEndpoints: []string{"127.0.0.1:9"}, AllowedCIDRs: []string{"127.0.0.1/32"},
		Track: board.TrackWeb, Difficulty: board.DiffEasy, Status: board.StatusBlitz, BasePoints: 100,
	}
	if err := b.UpsertChallenge(ctx, ch); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// One blitz operator ran before and found two methods dead.
	if err := b.StartOperatorRun(ctx, board.OperatorRun{ID: "told_blitz_primary_1", ChallengeID: "told", Role: "blitz", Tier: "fast", StartedAt: 1, StartedNS: 1}); err != nil {
		t.Fatal(err)
	}
	if err := b.EndOperatorRun(ctx, "told_blitz_primary_1", "concluded", 56); err != nil {
		t.Fatal(err)
	}
	for _, w := range []board.DeadWay{
		{ChallengeID: "told", Method: "guessing file names under /api/admin/", Scope: "about 1500 names", Why: "every name answers 404 or 403"},
		{ChallengeID: "told", Method: "looking for a flag file at the root", Scope: "/flag, /flag.txt", Why: "all of them answer 404"},
	} {
		if _, err := b.RecordDeadWay(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	// The model's answers: the first request of the operator is kept, then the operator
	// gives its last word.
	var first string
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []llm.Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if first == "" {
			for _, m := range req.Messages {
				first += m.Content + "\n"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"track\":\"web\",\"difficulty\":\"easy\",\"facts\":[],\"signals\":[],\"dead_ends\":[],\"flags\":[]}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer llmSrv.Close()
	router := llm.NewRouter([]config.ModelProfile{{ID: "fake", Tier: "fast", Model: "fake-model", BaseURL: llmSrv.URL}}, nil)
	runner := NewSquadRunner(b, router, rtk.NewFilter(b, filepath.Join(root, "artifacts"), 4000), nil, nil, nil, nil, filepath.Join(root, "work"), "", "", 1)
	runner.SetLogf(func(string, ...any) {})
	if err := runner.SpawnForStage(ctx, ch, commander.StageDecision{Action: commander.ActionBlitz, Tier: "fast"}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if err := runner.WaitIdle(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}
	for _, want := range []string{"1 operator ran on this challenge and found these methods dead", "guessing file names under /api/admin/ (tried: about 1500 names)", "looking for a flag file at the root (tried: /flag, /flag.txt)", "all of them answer 404"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the operator is not told %q:\n%s", want, first[:min(len(first), 1500)])
		}
	}
}
