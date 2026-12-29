package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/config"
)

// -check reads the range's list once, before a run is left alone on it. What
// it finds decides how the command ends: a range that cannot be reached, a
// token the range does not know, or a task that is over ends the command as
// a configuration that cannot run, and is never restarted by the watchdog;
// a range that answers ends it well, whatever the challenges say.

// rangeCheck wires an engine on the TSecBench range at a platform that
// answers the list with status and body, and answers what CheckRange says
// about it. One model profile is named so that the wiring is complete; no
// request is ever sent to it.
func rangeCheck(t *testing.T, status int, body string, token string) (*RangeStatus, *App, error) {
	t.Helper()
	var asked int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		if status < 500 && asked > 1 {
			t.Errorf("a look at a range that answers asks for its list once, it was asked %d times", asked)
		}
	})
	cfg := testConfig(t)
	cfg.Target, cfg.BenchmarkBaseURL, cfg.BenchmarkToken = config.TargetTSecBench, srv.URL, token
	cfg.Models = []config.ModelProfile{{ID: "fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "BLACKLANCE_TEST_KEY"}}
	app, err := Wire(Options{Config: cfg, CatalogPath: "../../arsenal/no-catalog.yaml",
		Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	st, err := app.CheckRange(context.Background())
	return st, app, err
}

func TestCheckRangeReadsTheListAndItsProgress(t *testing.T) {
	body := `[{"unique_code":"c1","description":"a web challenge","difficulty":"easy","level":1,
		"total_score":100,"flag_count":2,"correct_flag_count":1,"is_completed":false,
		"container_status":"stopped","container_addr":[]},
	{"unique_code":"c2","description":"a binary challenge","difficulty":"hard","level":3,
		"total_score":200,"flag_count":1,"correct_flag_count":0,"is_completed":false,
		"container_status":"stopped","container_addr":[]}]`
	st, _, err := rangeCheck(t, 200, body, "TOKEN-1")
	if err != nil {
		t.Fatalf("a range that answers is checked fine: %v", err)
	}
	if st.Challenges != 2 || st.Completed != 0 || st.Flags != 3 || st.FlagsTaken != 1 || st.Slots != 3 {
		t.Fatalf("what the list says, read once: %+v", st)
	}
	if st.Started != 0 {
		t.Fatalf("nothing is started on a range that is only looked at: %+v", st)
	}
}

// The task_not_found code is the platform's word for a token it does not
// know. It must come back as ErrNoTask, not as an outage to be retried.
func TestCheckRangeTellsATokenItDoesNotKnow(t *testing.T) {
	st, _, err := rangeCheck(t, 400, `{"code":"task_not_found","message":"no such task","detail":{}}`, "TOKEN-2")
	if !errors.Is(err, arena.ErrNoTask) || st != nil {
		t.Fatalf("an unknown token is ErrNoTask: st=%+v err=%v", st, err)
	}
}

// A task that already ended is told from a token that is not known: both
// end the command as one that cannot run, and the operator needs to know
// which of the two it was.
func TestCheckRangeTellsATaskThatIsOver(t *testing.T) {
	st, _, err := rangeCheck(t, 400, `{"code":"invalid_state","message":"task is finished","detail":{}}`, "TOKEN-3")
	if !errors.Is(err, arena.ErrTaskOver) || st != nil {
		t.Fatalf("an ended task is ErrTaskOver: st=%+v err=%v", st, err)
	}
}

// Nothing answered: an address that is wrong is not a range that is quiet.
// It is an error, and not either of the two codes the platform answers.
func TestCheckRangeTellsARangeThatDoesNotAnswer(t *testing.T) {
	_, _, err := rangeCheck(t, 503, `{"code":"resource_unavailable","message":"no response","detail":{}}`, "TOKEN-4")
	if err == nil || errors.Is(err, arena.ErrNoTask) || errors.Is(err, arena.ErrTaskOver) {
		t.Fatalf("a range that does not answer is neither an unknown token nor an ended task: %v", err)
	}
}

// On a range where a wrong submission costs score, the capture path is off
// unless the YAML chose otherwise. The wiring is where that rule reaches the
// operators, so it is asserted on the wired runner: a run on the TSecBench range
// that submitted what a tool output merely looked like would pay for every
// guess. The operator's own submit_flag is not touched by this.
func TestTheCapturePathIsOffOnARangeThatPenalises(t *testing.T) {
	_, app, err := rangeCheck(t, 200, `[]`, "TOKEN-5")
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if app.Runner().CapturePath() {
		t.Fatal("on the TSecBench range the capture path is off unless it is chosen")
	}
	// Chosen on in the YAML: what was chosen goes.
	cfg := *app.cfg
	on := true
	cfg.AutoSubmitFlags = &on
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	chosen, err := Wire(Options{Config: &cfg, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = chosen.Shutdown(context.Background()) })
	if !chosen.Runner().CapturePath() {
		t.Fatal("the YAML says on: the capture path is on")
	}
}

// On the built-in testbed, and on the competition platform, nothing is
// penalised: the capture path is on as it always was.
func TestTheCapturePathStaysOnWhereNothingIsPenalised(t *testing.T) {
	app, err := Wire(Options{Config: testConfig(t), Local: true, Scripted: true,
		CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	if !app.Runner().CapturePath() {
		t.Fatal("on the built-in testbed the capture path is on")
	}
}

// A rehearsal with the built-in model has no gateway, so what the warnings
// say about model profiles is not meant for it. What they say about the
// range is: -check on the TSecBench range runs on the built-in model, and a
// missing token or a flag shape left to guess must reach the operator there
// as on any run.
func TestARehearsalKeepsTheWarningsAboutItsRange(t *testing.T) {
	cfg := testConfig(t)
	cfg.Target, cfg.BenchmarkBaseURL, cfg.BenchmarkToken = config.TargetTSecBench, "", ""
	app, err := Wire(Options{Config: cfg, Local: true, Scripted: true,
		CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	var sawToken, sawShape, sawModel bool
	for _, w := range app.Warnings() {
		if strings.Contains(w, "BENCHMARK_TOKEN") {
			sawToken = true
		}
		if strings.Contains(w, "flag_regex") {
			sawShape = true
		}
		if strings.Contains(w, "model profile") {
			sawModel = true
		}
	}
	if !sawToken || !sawShape {
		t.Fatalf("the warnings about the range must be kept on a rehearsal, got %q", app.Warnings())
	}
	if sawModel {
		t.Fatalf("what is said about model profiles is not for a rehearsal: %q", app.Warnings())
	}
}
