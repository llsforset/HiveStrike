package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/testbed"
)

// rehearsalTSecBench puts a TSecBench-shaped range in front of the built-in
// testbed, so that the whole engine can be rehearsed against a range that
// starts and closes its targets, without a platform and without a model
// key.
//
// The testbed's targets are up all along; what the engine is told is what
// this range answers. A challenge is reachable only between its start and
// its close, and no more than maxStarted may be started at once, as on the
// real platform. The list answers progress from what submissions were
// accepted, as the document describes.
type rehearsalTSecBench struct {
	tb        *testbed.Testbed
	maxStarts int
	// flagsPerChallenge is how many flags each challenge is listed with.
	// A challenge still has the one flag of the testbed; the rest are
	// "flag{<track>_part_<n>}" and are never found by the scripted operators.
	// It lets a test see a challenge that is not complete after its first
	// flag.
	flagsPer map[string]int
	// accepted counts, per challenge, the flags the range took.
	accepted map[string]int
	started  map[string]bool
	// startedNS is when each challenge's target was started, in nanoseconds
	// of the same clock the operators' runs are stamped with.
	startedNS map[string]int64
	// wrong counts refused submissions, and dupes the repeats.
	mu      sync.Mutex
	wrong   int
	dupes   int
	starts  map[string]int
	stops   map[string]int
	orders  []string
	hintFor map[string]int
	// noStop makes a close fail once, as a range that does not answer.
	failStop int
	// over makes every call answer invalid_state.
	over bool
	// lists is how many times the range was asked for its list.
	lists int
	// stubborn holds challenges that refuse every flag, right or wrong: no
	// operator solves them, and the ladder comes to park them.
	stubborn map[string]bool
}

func newRehearsalTSecBench(tb *testbed.Testbed, maxStarts int) *rehearsalTSecBench {
	return &rehearsalTSecBench{
		tb: tb, maxStarts: maxStarts,
		accepted: map[string]int{}, started: map[string]bool{}, startedNS: map[string]int64{},
		starts: map[string]int{}, stops: map[string]int{}, hintFor: map[string]int{}, stubborn: map[string]bool{},
	}
}

var _ arena.Range = (*rehearsalTSecBench)(nil)
var _ arena.Penalises = (*rehearsalTSecBench)(nil)

// WrongSubmissionsCost is the TSecBench platform's rule, and so the stand-in's:
// a wrong or repeated flag is written as costing score. The engine then
// submits nothing on sight, and the rehearsal runs with the capture path off,
// as a scoring run on the platform does.
func (r *rehearsalTSecBench) WrongSubmissionsCost() bool { return true }

func (r *rehearsalTSecBench) Capabilities() arena.Capabilities {
	return arena.Capabilities{HasLifecycle: true, MultiFlag: true, HasHints: true, MaxStarted: r.maxStarts, Timed: true}
}

// endpointsOf is what a start and the list answer for a challenge: the
// addresses the testbed gives it, all of them. A binary challenge has two,
// an HTTP port and a native service, as a range may give a challenge several
// addresses.
func (r *rehearsalTSecBench) endpointsOf(tg testbed.Target) []string {
	endpoints := []string{fmt.Sprintf("http://127.0.0.1:%d/", tg.Ports[0])}
	if len(tg.Ports) > 1 && tg.Track == "binary_pwn" {
		endpoints = append(endpoints, fmt.Sprintf("nc://127.0.0.1:%d", tg.Ports[1]))
	}
	return endpoints
}

func (r *rehearsalTSecBench) flagsOf(id string) int {
	if n, ok := r.flagsPer[id]; ok && n > 0 {
		return n
	}
	return 1
}

func (r *rehearsalTSecBench) List(context.Context) ([]arena.ChallengeInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lists++
	if r.over {
		return nil, arena.ErrTaskOver
	}
	out := make([]arena.ChallengeInfo, 0, len(r.tb.Challenges()))
	for _, tg := range r.tb.Challenges() {
		n := r.flagsOf(tg.ID)
		state, endpoints := arena.ChStopped, []string{}
		if r.started[tg.ID] {
			state, endpoints = arena.ChRunning, r.endpointsOf(tg)
		}
		out = append(out, arena.ChallengeInfo{
			ID: tg.ID, Title: tg.Title, Description: tg.Description, Points: tg.Points,
			FlagCount: n, FlagsAccepted: r.accepted[tg.ID], Completed: r.accepted[tg.ID] >= n,
			State: state, Endpoints: endpoints,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *rehearsalTSecBench) startedCount() int {
	n := 0
	for _, on := range r.started {
		if on {
			n++
		}
	}
	return n
}

func (r *rehearsalTSecBench) StartChallenge(_ context.Context, id string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over {
		return nil, arena.ErrTaskOver
	}
	tg, ok := r.tb.Target(id)
	if !ok {
		return nil, fmt.Errorf("challenge_not_found: %s", id)
	}
	r.starts[id]++
	r.orders = append(r.orders, "start "+id)
	if !r.started[id] && r.startedCount() >= r.maxStarts {
		return nil, arena.ErrQueueFull
	}
	if !r.started[id] {
		r.startedNS[id] = time.Now().UnixNano()
	}
	r.started[id] = true
	return r.endpointsOf(tg), nil
}

// startedAt is when the target of each challenge was started, on the clock
// the operators' runs are stamped with (board.OperatorRun.StartedNS).
func (r *rehearsalTSecBench) startedAt() map[string]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]int64, len(r.startedNS))
	for id, at := range r.startedNS {
		out[id] = at
	}
	return out
}

func (r *rehearsalTSecBench) StopChallenge(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over {
		return arena.ErrTaskOver
	}
	r.stops[id]++
	r.orders = append(r.orders, "stop "+id)
	if r.failStop > 0 {
		r.failStop--
		return arena.ErrRangeDown
	}
	r.started[id] = false
	return nil
}

func (r *rehearsalTSecBench) Submit(_ context.Context, id, flag string) (arena.Verdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over {
		return arena.Verdict{}, arena.ErrTaskOver
	}
	tg, ok := r.tb.Target(id)
	if !ok {
		return arena.Verdict{Code: arena.VerdictRefused, Note: "challenge_not_found"}, nil
	}
	if flag != tg.Flag || r.stubborn[id] {
		r.wrong++
		return arena.Verdict{Code: arena.VerdictRefused, Note: "correct=false"}, nil
	}
	if r.accepted[id] >= 1 {
		r.dupes++
		return arena.Verdict{Code: arena.VerdictDuplicate, Note: "duplicate"}, nil
	}
	r.accepted[id]++
	return arena.Verdict{Code: arena.VerdictAccepted, Points: tg.Points / r.flagsOf(id), Note: "correct"}, nil
}

func (r *rehearsalTSecBench) UnlockHint(_ context.Context, id string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over {
		return "", arena.ErrTaskOver
	}
	r.hintFor[id]++
	tg, ok := r.tb.Target(id)
	if !ok {
		return "", fmt.Errorf("challenge_not_found: %s", id)
	}
	return tg.Hint, nil
}

func (r *rehearsalTSecBench) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, arena.ErrUnsupported
}

// The engine's ledger speaks to a platform through arena.Client. The range
// is that platform as well, through the same Submit: one state answers both.

var _ arena.Client = (*rehearsalTSecBench)(nil)

func (r *rehearsalTSecBench) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	chals, err := r.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]board.Challenge, 0, len(chals))
	for _, ci := range chals {
		endpoints := ci.Endpoints
		if endpoints == nil {
			endpoints = []string{}
		}
		out = append(out, board.Challenge{
			ID: ci.ID, Title: ci.Title, Description: ci.Description,
			TargetEndpoints: endpoints, BasePoints: ci.Points,
		})
	}
	return out, nil
}

func (r *rehearsalTSecBench) SubmitFlag(ctx context.Context, id, flag string) (bool, string, error) {
	v, err := r.Submit(ctx, id, flag)
	if err != nil {
		return false, v.Note, err
	}
	switch v.Code {
	case arena.VerdictAccepted, arena.VerdictDuplicate:
		return true, v.Note, nil
	}
	return false, v.Note, nil
}

// SetTargets is told the built-in targets a rehearsal runs against. The
// engine starts them and hands them to the range it was given; the range
// answers about them from then on.
func (r *rehearsalTSecBench) SetTargets(tb *testbed.Testbed) { r.tb = tb }

// ScriptedTracks is the table the scripted model solves by: the track of
// every challenge the range lists. The built-in model only knows the
// challenges of the built-in testbed, which is what this range puts in
// front of it.
func (r *rehearsalTSecBench) ScriptedTracks() map[string]string {
	tracks := map[string]string{}
	for _, tg := range r.tb.Challenges() {
		tracks[tg.ID] = tg.Track
	}
	return tracks
}

// counters is a copy of what the range was asked and what it answered.
func (r *rehearsalTSecBench) counters() (starts, stops, wrong, dupes int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range r.starts {
		starts += n
	}
	for _, n := range r.stops {
		stops += n
	}
	return starts, stops, r.wrong, r.dupes
}

// atMostStarted says whether the range ever held more than n targets at once.
// It is read off the order of the calls the range saw.
func (r *rehearsalTSecBench) atMostStarted(n int) (held int, over bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	running := map[string]bool{}
	for _, o := range r.orders {
		kind, id, _ := strings.Cut(o, " ")
		if kind == "start" {
			running[id] = true
		} else {
			delete(running, id)
		}
		if len(running) > held {
			held = len(running)
		}
	}
	return held, held > n
}

// listCount is how many times the range was asked for its list.
func (r *rehearsalTSecBench) listCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lists
}

// callsFor is how many times one challenge's target was started and stopped.
func (r *rehearsalTSecBench) callsFor(id string) (starts, stops int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts[id], r.stops[id]
}

// hintsRead is how many times the hint of one challenge was read.
func (r *rehearsalTSecBench) hintsRead(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hintFor[id]
}
