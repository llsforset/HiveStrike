package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/arena/tsecbench"
	"github.com/llsforset/HiveStrike/internal/config"
)

// Which range the engine talks to is one setting. The engine is the same for
// every range; what changes is built here, once, from the configuration.

// a TSecBench-shaped platform that only counts what it is asked.
func countingPlatform(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Value) {
	var asks atomic.Int32
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asks.Add(1)
		auth.Store(r.Header.Get("BENCHMARK_TOKEN"))
		_, _ = io.WriteString(w, `[]`)
	}))
	t.Cleanup(srv.Close)
	return srv, &asks, &auth
}

func TestTheTSecBenchRangeIsBuiltFromTheBenchmarkSettings(t *testing.T) {
	srv, asks, auth := countingPlatform(t)
	cfg := &config.Config{Target: config.TargetTSecBench, BenchmarkBaseURL: srv.URL, BenchmarkToken: "TOKEN-1"}
	rng, client := rangeFor(cfg)
	if rng == nil || client == nil {
		t.Fatalf("the TSecBench range and its ledger client must both be built: rng=%v client=%v", rng, client)
	}
	adapter, ok := rng.(*tsecbench.Client)
	if !ok {
		t.Fatalf("the TSecBench range is built from the TSecBench adapter, got %T", rng)
	}
	if client != arena.Client(adapter) {
		t.Fatal("the ledger's platform must be the range itself")
	}
	caps := rng.Capabilities()
	if !caps.HasLifecycle || !caps.MultiFlag || caps.MaxStarted != 3 {
		t.Fatalf("TSecBench starts targets, counts several flags and allows three at once: %+v", caps)
	}
	if _, err := rng.List(context.Background()); err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := auth.Load(); got != "TOKEN-1" {
		t.Fatalf("the token of the platform must be sent, got %v", got)
	}
	if asks.Load() != 1 {
		t.Fatalf("one call to the platform, got %d", asks.Load())
	}
}

// The competition platform is a range with nothing to start, as before.
func TestTheCompetitionRangeIsTheClientItAlwaysWas(t *testing.T) {
	cfg := &config.Config{Target: config.TargetAliCTF, ArenaBaseURL: "http://127.0.0.1:1", ArenaToken: "ARENA-1"}
	rng, client := rangeFor(cfg)
	if rng == nil || client == nil {
		t.Fatalf("the competition range must be built: rng=%v client=%v", rng, client)
	}
	clientHTTP, ok := rng.(*arena.HTTPClient)
	if !ok {
		t.Fatalf("the competition range is the client it always was, got %T", rng)
	}
	if client != arena.Client(clientHTTP) {
		t.Fatal("the ledger's platform must be the range itself")
	}
	if rng.Capabilities().HasLifecycle {
		t.Fatal("the competition platform starts nothing")
	}
}

// No range chosen and no address named: there is nothing to talk to. The
// engine then runs as a local rehearsal does, without a platform.
func TestNoAddressMeansNoPlatform(t *testing.T) {
	rng, client := rangeFor(&config.Config{})
	if rng != nil || client != nil {
		t.Fatalf("without an address there is no range and no platform, got %T and %T", rng, client)
	}
}

// A run can be told to work on some challenges of the Tencent range only:
// the first run on a range of dozens is made on one challenge, to see how
// the swarm behaves on a real target. The list then holds those, the ledger
// submits to those only, and the range is still one where a wrong submission
// costs score.
func TestTheTSecBenchRangeCanBeSeenThroughSelectedChallenges(t *testing.T) {
	srv, asks, auth := countingPlatform(t)
	cfg := &config.Config{Target: config.TargetTSecBench, BenchmarkBaseURL: srv.URL, BenchmarkToken: "TOKEN-1"}
	cfg.TSecBench.Only = []string{"a-05"}
	rng, client := rangeFor(cfg)
	if rng == nil || client == nil {
		t.Fatalf("the range and its ledger client must both be built: rng=%v client=%v", rng, client)
	}
	if _, err := rng.List(context.Background()); err != nil {
		t.Fatalf("list: %v", err)
	}
	if p, ok := rng.(arena.Penalises); !ok || !p.WrongSubmissionsCost() {
		t.Fatal("through the selection the range still says a wrong submission costs score")
	}
	if _, err := rng.StartChallenge(context.Background(), "a-01"); !errors.Is(err, arena.ErrNotSelected) {
		t.Fatalf("an unselected challenge is not started: %v", err)
	}
	if _, _, err := client.SubmitFlag(context.Background(), "a-01", "flag{x}"); !errors.Is(err, arena.ErrNotSelected) {
		t.Fatalf("a flag of an unselected challenge is not submitted on the ledger's way: %v", err)
	}
	if got := auth.Load(); got != "TOKEN-1" || asks.Load() != 1 {
		t.Fatalf("the selection adds no call to the platform and keeps its token: asks=%d auth=%v", asks.Load(), got)
	}
	// What was refused never reached the platform.
	if asks.Load() != 1 {
		t.Fatalf("nothing of an unselected challenge reaches the platform, which was asked %d times", asks.Load())
	}
}
