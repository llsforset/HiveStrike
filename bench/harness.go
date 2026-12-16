package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/llsforset/HiveStrike/internal/arsenal"
	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/observer"
	"github.com/llsforset/HiveStrike/internal/rtk"
	"github.com/llsforset/HiveStrike/internal/runtime"
)

type fixture struct {
	ID      string `json:"id"`
	Track   string `json:"track"`
	Flag    string `json:"flag"`
	Product string `json:"product"`
	Version string `json:"version"`
}

// EvaluateFixtures runs the offline fixtures through RTK, Observer, and the flag file gate.
// It does not call a model. Turning a feature off changes the measured counters.
func EvaluateFixtures(ctx context.Context, targetRoot, catalogPath string, features config.Features) ([]ChallengeRun, error) {
	entries, err := os.ReadDir(targetRoot)
	if err != nil {
		return nil, err
	}
	var cat *arsenal.Catalog
	if features.Arsenal && catalogPath != "" {
		cat, err = arsenal.LoadCatalog(catalogPath)
		if err != nil {
			return nil, err
		}
	}
	var loaded []fixture
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		metaPath := filepath.Join(targetRoot, ent.Name(), "meta.json")
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			return nil, err
		}
		var fx fixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			return nil, err
		}
		loaded = append(loaded, fx)
	}
	srv, hits := startTrackServer(loaded)
	defer srv.Close()
	liveRequests.Store(0)
	var runs []ChallengeRun
	for _, fx := range loaded {
		body, err := fetchTrack(ctx, srv.URL, fx.ID)
		if err != nil {
			return nil, err
		}
		run, err := evaluateOne(ctx, fx, cat, features, body)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	liveRequests.Store(int64(hits.Load()))
	return runs, nil
}

var liveRequests atomic.Int64

func startTrackServer(fxs []fixture) (*httptest.Server, *atomic.Int32) {
	byID := map[string]fixture{}
	for _, fx := range fxs {
		byID[fx.ID] = fx
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/")
		fx, ok := byID[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		_, _ = io.WriteString(w, noisyOutput(fx.Flag))
	}))
	return srv, &hits
}

func fetchTrack(ctx context.Context, baseURL, id string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/"+id, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("track %s returned %s", id, resp.Status)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func AblationReport(ctx context.Context, targetRoot, catalogPath string) (string, error) {
	full, err := EvaluateFixtures(ctx, targetRoot, catalogPath, config.DefaultFeatures())
	if err != nil {
		return "", err
	}
	off := config.DefaultFeatures()
	off.RTK = false
	off.Observer = false
	off.DeadEnds = false
	off.Arsenal = false
	bare, err := EvaluateFixtures(ctx, targetRoot, catalogPath, off)
	if err != nil {
		return "", err
	}
	return RenderAblationMarkdown(map[string]Summary{
		"04_hivestrike": ComputeSummary(full),
		"01_baseline":   ComputeSummary(bare),
	}), nil
}

func evaluateOne(ctx context.Context, fx fixture, cat *arsenal.Catalog, features config.Features, noisy string) (ChallengeRun, error) {
	dir, err := os.MkdirTemp("", "hivestrike-bench-*")
	if err != nil {
		return ChallengeRun{}, err
	}
	defer os.RemoveAll(dir)
	b, err := board.Open(filepath.Join(dir, "hive.db"))
	if err != nil {
		return ChallengeRun{}, err
	}
	defer b.Close()
	if err := b.UpsertChallenge(ctx, board.Challenge{ID: fx.ID, Title: fx.Track, Track: board.Track(fx.Track), Status: board.StatusSwarm}); err != nil {
		return ChallengeRun{}, err
	}
	run := ChallengeRun{ChallengeID: fx.ID, Track: fx.Track, RTKRawBytes: int64(len(noisy))}
	var kept string
	if features.RTK {
		filter := rtk.NewFilter(b, filepath.Join(dir, "artifacts"), 4000)
		res, err := filter.Process(ctx, fx.ID, "bash", "ffuf -u http://127.0.0.1/FUZZ", noisy)
		if err != nil {
			return ChallengeRun{}, err
		}
		kept = res.Compressed
		run.Solved = containsFlag(res.DetectedFlags, fx.Flag)
	} else {
		kept = noisy
		path := filepath.Join(dir, "raw.log")
		if err := os.WriteFile(path, []byte(noisy), 0o644); err != nil {
			return ChallengeRun{}, err
		}
		if _, err := b.AddArtifact(ctx, board.Artifact{ChallengeID: fx.ID, Kind: "command_output", FilePath: path, SHA256: "raw", SizeBytes: int64(len(noisy))}); err != nil {
			return ChallengeRun{}, err
		}
		run.Solved = strings.Contains(noisy, fx.Flag)
	}
	run.RTKKeptBytes = int64(len(kept))

	// Eight probes that differ only in a number: manual enumeration run amok,
	// which the observer stops from the sixth repeat on.
	trace := make([]runtime.TraceEvent, 0, 8)
	for i := 1; i <= 8; i++ {
		trace = append(trace, runtime.TraceEvent{Turn: i, ToolName: "bash", Arguments: fmt.Sprintf(`{"command":"curl http://127.0.0.1/item?id=%d"}`, i)})
	}
	if features.Observer {
		obs := observer.New(nil, b)
		// The fixture has no description of its own; the repeat rule, which is
		// what is measured here, reads none.
		view := observer.BeeView{Ran: time.Minute, Challenge: observer.ChallengeView{Title: fx.ID}, Role: "exploit", Trace: trace}
		if dec := obs.Inspect(ctx, fx.ID, "bench", view); dec.Action == "steer" {
			run.ObserverSteers++
		}
	}
	if features.DeadEnds {
		if _, err := b.RecordDeadEnd(ctx, board.DeadEnd{ChallengeID: fx.ID, Fingerprint: fx.Track + ":repeat:/item", Reason: "same 404", CreatorBee: "bench"}); err != nil {
			return ChallengeRun{}, err
		}
		deads, err := b.ListDeadEnds(ctx, fx.ID)
		if err != nil {
			return ChallengeRun{}, err
		}
		if len(deads) > 0 {
			run.DeadEndsReused++
		}
	}
	if features.Arsenal && cat != nil {
		out, err := cat.LookupTool().Execute(ctx, fmt.Sprintf(`{"product":%q,"version":%q}`, fx.Product, fx.Version))
		if err != nil {
			return ChallengeRun{}, err
		}
		if strings.Contains(out, "NO_EXACT_MATCH") {
			run.FlagsRejected++
		}
	}
	run.ElapsedSec = 1
	return run, nil
}

func noisyOutput(flag string) string {
	var b strings.Builder
	for i := 0; i < 400; i++ {
		b.WriteString("[Status: 404, Size: 153, Words: 12, Lines: 5] /noise_path\n")
	}
	b.WriteString("[Status: 200, Size: 20, Words: 1, Lines: 1] /secret\n")
	b.WriteString("leaked: " + flag + "\n")
	return b.String()
}

func containsFlag(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}
	return false
}
