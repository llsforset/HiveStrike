package arena

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

// The coordinator sits between the engine and a range that starts and stops
// its targets. The commander and the sync loop ask it; it alone makes the
// lifecycle calls of the range, so that no two parts of the engine can start
// one target twice or let more targets run than the range allows.
//
// It keeps two things straight:
//
//   - what is started. The range's list is the truth; Sync reads it and
//     corrects what the coordinator believes. This is what lets a process
//     that was restarted find the targets it left running, and what settles
//     a start whose answer was lost.
//   - what is reachable. When a target is started its addresses are handed
//     to SetHosts, and when it is released they are taken back. A range may
//     give the same address to another challenge later, so an address
//     belongs to a challenge only between its start and its stop.
//
// A range without a lifecycle (Capabilities().HasLifecycle is false) is left
// alone by all of this: its list carries the addresses and nothing is ever
// started or stopped.

// Coordinator owns the lifecycle calls of one range.
type Coordinator struct {
	rng   Range
	board *board.Board
	// SetHosts makes the addresses of a challenge reachable for its operators
	// and takes back the ones it held. Nil means the engine keeps no scope,
	// as in a test.
	SetHosts func(challengeID string, hosts []string)
	// Wait is how long a failed start or stop waits before it is made
	// again. The tests make it short.
	Wait time.Duration
	// Logf receives a line for every lifecycle call. Nil means the standard
	// logger.
	Logf func(format string, args ...any)
	// MaxResets is how many times the target of one challenge may be closed
	// so that it is started again from scratch. Zero means never.
	MaxResets int

	// Optional lifecycle persistence hooks (invoked outside Coordinator lock).
	OnStart   func(challengeID string)
	OnReset   func(challengeID string)
	OnRelease func(challengeID string)

	mu sync.Mutex
	// inFlight tracks challenges with an active StartChallenge RPC in flight.
	inFlight map[string]bool
	// resets is how many times each challenge's target was reset.
	resets map[string]int
	// started is the set of challenges whose target the coordinator started
	// and has not released.
	started map[string]bool
	// want is the set of challenges that asked for a target and are waiting
	// for one: a slot, or a start that has not succeeded yet. wantOrder tracks
	// FIFO priority order so Flush starts waiting challenges strictly in the
	// Commander's priority order rather than Go map iteration order.
	want      map[string]bool
	wantOrder map[string]uint64
	wantSeq   uint64
	// nextTry is when a failed start or stop is made again.
	nextTry map[string]time.Time
	// lastErr is the error of the last failed call, per challenge.
	lastErr map[string]error
	// pendingStop holds the challenges whose close failed and is waiting
	// to be made again. They stay in started until the close succeeds.
	pendingStop map[string]bool
	// over is set when the range said the scoring task has ended.
	over bool
	// synced records whether at least one List call has succeeded, and
	// initialOverCount guards against transient startup invalid_state responses
	// before the platform finishes moving a hosted task into running state.
	synced           bool
	initialOverCount int
	// info is what the last Sync read, by challenge id.
	info map[string]ChallengeInfo
}

// NewCoordinator answers a coordinator for the range over the board.
func NewCoordinator(rng Range, b *board.Board) *Coordinator {
	if rng == nil {
		rng = noRange{}
	}
	return &Coordinator{
		rng: rng, board: b,
		started: map[string]bool{}, want: map[string]bool{}, wantOrder: map[string]uint64{}, nextTry: map[string]time.Time{},
		lastErr: map[string]error{}, pendingStop: map[string]bool{}, info: map[string]ChallengeInfo{},
		resets: map[string]int{}, inFlight: map[string]bool{},
	}
}

// noRange is the range of an engine that has none: it lists nothing and
// starts nothing.
type noRange struct{}

func (noRange) List(context.Context) ([]ChallengeInfo, error) { return []ChallengeInfo{}, nil }
func (noRange) StartChallenge(context.Context, string) ([]string, error) {
	return nil, ErrUnsupported
}
func (noRange) StopChallenge(context.Context, string) error { return ErrUnsupported }
func (noRange) Submit(context.Context, string, string) (Verdict, error) {
	return Verdict{}, ErrUnsupported
}
func (noRange) UnlockHint(context.Context, string) (string, error) { return "", ErrUnsupported }
func (noRange) PollOperatorMessages(context.Context) ([]OperatorMessage, error) {
	return nil, ErrUnsupported
}
func (noRange) Capabilities() Capabilities { return Capabilities{} }

func (c *Coordinator) logf(format string, args ...any) {
	if c.Logf == nil {
		log.Printf(format, args...)
		return
	}
	c.Logf(format, args...)
}

// lifecycle says whether the range starts and stops its targets.
func (c *Coordinator) lifecycle() bool { return c.rng.Capabilities().HasLifecycle }

// Over reports whether the range said the scoring task has ended.
func (c *Coordinator) Over() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.over
}

// Progress answers what the last Sync read about a challenge, and whether
// the range lists it. Nothing is asked of the range.
func (c *Coordinator) Progress(challengeID string) (ChallengeInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ci, ok := c.info[challengeID]
	return ci, ok
}

// Listed is everything the last Sync read, by challenge id. Nothing is asked of
// the range: it is what the page counts a range's progress from, and what a
// test reads.
func (c *Coordinator) Listed() map[string]ChallengeInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]ChallengeInfo, len(c.info))
	for id, ci := range c.info {
		out[id] = ci
	}
	return out
}

// Outstanding reports whether a challenge still holds flags that were not
// captured: the range says so about its progress, and does not say it is
// complete. What the range does not list holds nothing to take.
//
// A range that does not count flags is read as one flag per challenge, which
// is what a range without a lifecycle always meant. This is the question the
// engine asks before a challenge is closed after a flag was accepted.
func (c *Coordinator) Outstanding(challengeID string) bool {
	ci, ok := c.Progress(challengeID)
	if !ok || ci.Completed {
		return false
	}
	total := ci.FlagCount
	if total <= 0 {
		total = 1
	}
	return ci.FlagsAccepted < total
}

// Sync reads the range's list onto the board and corrects what the
// coordinator believes is started. It answers ErrNoTask when the range does
// not know the task; the caller decides whether that ends the run.
//
// The list is the range's truth. A challenge the range says is running is
// running, whether this process started it or an earlier one did; a
// challenge the range says is stopped is not, whatever the coordinator
// believed. So a start whose answer was lost is found, and a process that
// was restarted holds the targets it left running without starting more.
func (c *Coordinator) Sync(ctx context.Context) error {
	chals, err := c.rng.List(ctx)
	if err != nil {
		if errors.Is(err, ErrNoTask) {
			return err
		}
		if errors.Is(err, ErrTaskOver) {
			c.mu.Lock()
			if c.synced {
				c.over = true
			} else {
				c.initialOverCount++
				if c.initialOverCount >= 3 {
					c.over = true
				}
			}
			c.mu.Unlock()
		}
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.synced = true
	c.initialOverCount = 0
	info := make(map[string]ChallengeInfo, len(chals))
	for _, info1 := range chals {
		info[info1.ID] = info1
	}
	c.info = info
	if !c.lifecycle() {
		return c.store(ctx, chals, nil)
	}
	for id, ci := range info {
		switch ci.State {
		case ChRunning, ChPending, ChStopping:
			tookOver := !c.started[id]
			if tookOver {
				// The range started it, or this process did before a restart.
				c.started[id] = true
				delete(c.want, id)
		delete(c.wantOrder, id)
				delete(c.nextTry, id)
				delete(c.lastErr, id)
				c.logf("[range] %s is %s on the range; taking it over", id, ci.State)
			}
			if ci.State == ChRunning && len(ci.Endpoints) > 0 {
				prevAddrs := c.addressesOf(id)
				same := sameList(prevAddrs, ci.Endpoints)
				if tookOver || !same {
					// On takeover the board may already hold these endpoints from
					// a prior process while the in-memory scope is still empty.
					c.setHosts(id, ci.Endpoints)
				}
				if !same {
					// Its addresses are the range's to give: what the range
					// lists now is where the target is.
					_ = c.board.SetTargetEndpoints(context.WithoutCancel(ctx), id, ci.Endpoints)
					if !tookOver && len(prevAddrs) > 0 {
						// Notify currently running operators in the challenge room immediately
						// when a live target rotates ports/addresses (e.g. mid-run reset) so
						// they never waste turns sleeping or port-scanning stale hosts.
						_, _ = c.board.PostMessage(context.WithoutCancel(ctx), board.ChatMessage{
							Channel:        id,
							AuthorOperator: "commander",
							AuthorRole:     "system",
							Kind:           board.MsgCommander,
							Body:           fmt.Sprintf("TARGET ENDPOINTS UPDATED by range: %s (previous endpoint(s) %s closed after reset/rotation; replay proven primitives against the new endpoint immediately).", strings.Join(ci.Endpoints, ", "), strings.Join(prevAddrs, ", ")),
						})
					}
				}
			}
		default:
			if c.started[id] {
				delete(c.started, id)
				c.setHosts(id, nil)
				_ = c.board.SetTargetEndpoints(context.WithoutCancel(ctx), id, nil)
				c.logf("[range] %s is no longer started on the range", id)
			}
		}
	}
	return c.store(ctx, chals, nil)
}

// store writes the list onto the board as metadata, through the board's own
// upsert: runtime columns are not touched, and a challenge that came back
// unchanged is not written.
func (c *Coordinator) store(ctx context.Context, chals []ChallengeInfo, _ []board.Challenge) error {
	for _, ci := range chals {
		endpoints := ci.Endpoints
		if len(endpoints) == 0 {
			endpoints = []string{}
		}
		if err := c.board.UpsertChallenge(ctx, board.Challenge{
			ID: ci.ID, Title: ci.Title, Description: ci.Description, TargetEndpoints: endpoints,
			TaskKind: board.NormalizeTaskKind(ci.TaskKind, false), WorkspaceDir: ci.WorkspaceDir,
			BasePoints: ci.Points, Difficulty: rangeDifficulty(ci.Difficulty),
		}); err != nil {
			c.logf("[range] could not store %s: %v", ci.ID, err)
		}
	}
	return nil
}

// rangeDifficulty is the range's grade of a challenge as the board names
// it, when the range says one of the three grades. It is where a challenge
// starts: the board keeps it only for a challenge that is new on it, and
// what the operators find out later is never written over by it.
func rangeDifficulty(grade string) board.Difficulty {
	switch board.Difficulty(strings.ToLower(strings.TrimSpace(grade))) {
	case board.DiffEasy:
		return board.DiffEasy
	case board.DiffMedium:
		return board.DiffMedium
	case board.DiffHard:
		return board.DiffHard
	}
	return board.DiffUnknown
}

// setHosts hands the addresses of a challenge to the engine, or takes them
// back with an empty list.
func (c *Coordinator) setHosts(id string, endpoints []string) {
	if c.SetHosts == nil {
		return
	}
	c.SetHosts(id, hostsOf(endpoints))
}

// hostsOf reads the host of every address a range hands out. The documented
// form is IP:port; a URL, a bare address and a name must work as well.
func hostsOf(endpoints []string) []string {
	var hosts []string
	for _, ep := range endpoints {
		ep = strings.TrimSpace(ep)
		if u, err := url.Parse(ep); err == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
			continue
		}
		if host, _, err := net.SplitHostPort(ep); err == nil {
			hosts = append(hosts, host)
			continue
		}
		if ep != "" && !strings.ContainsAny(ep, "/ ") && !strings.Contains(ep, "://") {
			hosts = append(hosts, ep)
		}
	}
	return hosts
}

// EnsureStarted answers the addresses of a challenge's target, starting the
// target first if it is not running. A challenge whose target runs is not
// started again: what the coordinator started and was not told to release
// is running, whatever its last list said.
//
// It answers ErrQueueFull when the range's every slot is taken: the
// challenge then waits, and nothing is started. The coordinator remembers
// that the challenge wanted a target, so a later Flush starts it as soon as
// a slot is free. A start that failed for another reason is made again
// after Wait, and the same error is answered until then.
func (c *Coordinator) EnsureStarted(ctx context.Context, id string) ([]string, error) {
	c.mu.Lock()
	if !c.lifecycle() {
		addrs := c.addressesOf(id)
		c.mu.Unlock()
		return addrs, nil
	}
	if ci, ok := c.info[id]; ok && ci.Completed {
		c.mu.Unlock()
		return nil, ErrCompleted
	}
	if c.started[id] {
		addrs := c.addressesOf(id)
		if len(addrs) > 0 {
			// Re-apply to the in-memory scope in case this target was taken over
			// from a prior process whose endpoints were already persisted.
			c.setHosts(id, addrs)
			c.mu.Unlock()
			return addrs, nil
		}
		if t, ok := c.nextTry[id]; ok && time.Now().Before(t) {
			err := c.lastErr[id]
			c.mu.Unlock()
			if err == nil {
				err = errors.New("target container starting; awaiting endpoint")
			}
			return nil, err
		}
		if c.inFlight[id] {
			c.mu.Unlock()
			return nil, errors.New("target container start in flight")
		}
		c.inFlight[id] = true
		c.mu.Unlock()
		// Started, but the answer that carried its address was lost. The
		// range answers the addresses of a running target to a start, and
		// the start is idempotent: one more call finds them.
		addrs, err := c.rng.StartChallenge(ctx, id)
		return c.afterStart(ctx, id, addrs, err)
	}
	if !c.want[id] {
		c.want[id] = true
		c.wantSeq++
		c.wantOrder[id] = c.wantSeq
	}
	if c.inFlight[id] {
		c.mu.Unlock()
		return nil, errors.New("target container start in flight")
	}
	if t, ok := c.nextTry[id]; ok && time.Now().Before(t) {
		err := c.lastErr[id]
		c.mu.Unlock()
		return nil, err
	}
	free := c.slotsLocked() > 0
	if !free {
		c.mu.Unlock()
		return nil, ErrQueueFull
	}
	c.inFlight[id] = true
	c.mu.Unlock()
	addrs, err := c.rng.StartChallenge(ctx, id)
	return c.afterStart(ctx, id, addrs, err)
}

// ErrCompleted is EnsureStarted on a challenge the range says is complete:
// it has no target to start.
var ErrCompleted = errors.New("the challenge is complete on the range")

// slotsLocked is how many targets may still be started. The caller holds
// the lock.
func (c *Coordinator) slotsLocked() int {
	max := c.rng.Capabilities().MaxStarted
	if max <= 0 {
		return 1
	}
	return max - len(c.started) - len(c.inFlight)
}

// afterStart records what a start came to.
func (c *Coordinator) afterStart(ctx context.Context, id string, addrs []string, err error) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inFlight, id)
	switch {
	case err == nil:
		delete(c.nextTry, id)
		delete(c.lastErr, id)
		wasStarted := c.started[id]
		c.started[id] = true
		delete(c.want, id)
		delete(c.wantOrder, id)
		c.setHosts(id, addrs)
		_ = c.board.SetTargetEndpoints(context.WithoutCancel(ctx), id, addrs)
		if len(addrs) == 0 {
			// The range started the target but has no address yet: the
			// next Sync brings it.
			c.nextTry[id] = time.Now().Add(c.wait())
		}
		c.logf("[range] started %s at %s", id, strings.Join(addrs, " "))
		if !wasStarted && c.OnStart != nil {
			onStart := c.OnStart
			go onStart(id)
		}
		return addrs, nil
	case errors.Is(err, ErrQueueFull):
		// Nothing was started. The challenge stays in want; a later call
		// finds a free slot.
		c.lastErr[id] = err
		return nil, err
	case errors.Is(err, ErrTaskOver):
		c.over = true
		c.lastErr[id] = err
		return nil, err
	default:
		c.lastErr[id] = err
		c.nextTry[id] = time.Now().Add(c.wait())
		c.logf("[range] could not start %s: %v (trying again in %s)", id, err, c.wait())
		return nil, err
	}
}

func (c *Coordinator) wait() time.Duration {
	if c.Wait <= 0 {
		return 5 * time.Second
	}
	return c.Wait
}

// addressesOf is what the board holds for a challenge's target. The caller
// holds the lock.
func (c *Coordinator) addressesOf(id string) []string {
	ch, err := c.board.GetChallenge(context.Background(), id)
	if err != nil {
		return nil
	}
	return ch.TargetEndpoints
}

// Release closes the target of a challenge, takes its addresses back and
// frees its slot. It is for a challenge that is complete, out of time, or
// whose target has to be started again.
//
// A close that failed is made again after Wait, and the challenge keeps its
// slot until it succeeds: the range may still be running the target, and
// starting another one in its place would exceed the range's limit.
func (c *Coordinator) Release(ctx context.Context, id string) error {
	c.mu.Lock()
	if !c.lifecycle() || !c.started[id] {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	err := c.rng.StopChallenge(ctx, id)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.lastErr[id] = err
		c.nextTry[id] = time.Now().Add(c.wait())
		if errors.Is(err, ErrTaskOver) {
			c.over = true
		}
		if errors.Is(err, ErrUnsupported) {
			// Nothing to close on this range: the slot is not held either.
			delete(c.started, id)
			delete(c.want, id)
		delete(c.wantOrder, id)
			return nil
		}
		c.pendingStop[id] = true
		c.logf("[range] could not close %s: %v (trying again in %s)", id, err, c.wait())
		return err
	}
	delete(c.pendingStop, id)
	delete(c.started, id)
	delete(c.nextTry, id)
	delete(c.lastErr, id)
	c.setHosts(id, nil)
	_ = c.board.SetTargetEndpoints(context.WithoutCancel(ctx), id, nil)
	onRelease := c.OnRelease
	c.logf("[range] closed %s", id)
	if onRelease != nil {
		go onRelease(id)
	}
	return nil
}

// ReleaseAll closes every target the coordinator still holds. It is what a
// run calls when it ends: whatever is still started, solved or not, is
// given back to the range.
//
// The list is read first, when anything is held, so that a target this
// process started whose answer was lost is found and closed as well. A list
// that does not come through is no reason to leave a target running: what
// the coordinator holds is closed either way. When nothing is held and
// nothing is waiting, the range is asked for nothing: there is no list to
// read a target off.
//
// Every close is made, whatever the others came to. The errors are joined
// and answered, and a target whose close failed stays started: a caller that
// tries again finds it, and the next list sets the record right.
func (c *Coordinator) ReleaseAll(ctx context.Context) error {
	if !c.lifecycle() {
		return nil
	}
	c.mu.Lock()
	held := len(c.started) + len(c.want)
	c.mu.Unlock()
	if held == 0 {
		return nil
	}
	if err := c.Sync(ctx); err != nil && !errors.Is(err, ErrNoTask) && !errors.Is(err, ErrTaskOver) {
		c.logf("[range] the last list did not come through, closing what is held: %v", err)
	}
	c.mu.Lock()
	ids := make([]string, 0, len(c.started))
	for id := range c.started {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	sort.Strings(ids)
	var errs []error
	for _, id := range ids {
		if err := c.Release(ctx, id); err != nil {
			if errors.Is(err, ErrTaskOver) {
				// The task is over: nothing more can be closed. The range
				// has already taken its targets down.
				c.mu.Lock()
				c.started = map[string]bool{}
				c.want = map[string]bool{}
				c.wantOrder = map[string]uint64{}
				c.pendingStop = map[string]bool{}
				c.mu.Unlock()
				return nil
			}
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// Started is the set of challenges whose target is running, and Wanted is
// the set of those that asked for a target and have none. Both are for the
// page and the tests.
func (c *Coordinator) Started() (started, wanted []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.started {
		started = append(started, id)
	}
	for id := range c.want {
		wanted = append(wanted, id)
	}
	sort.Strings(started)
	sort.Strings(wanted)
	return started, wanted
}

// LoadResets seeds persisted per-challenge reset counts from the blackboard on
// startup so restarting the engine does not grant extra resets.
func (c *Coordinator) LoadResets(counts map[string]int) {
	if len(counts) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, n := range counts {
		if n > c.resets[id] {
			c.resets[id] = n
		}
	}
}

// CanReset reports whether id currently holds a started target with resets left.
func (c *Coordinator) CanReset(challengeID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lifecycle() && c.started[challengeID] && c.resets[challengeID] < c.MaxResets
}

// ResetsLeft is how many more times the target of a challenge may be reset.
func (c *Coordinator) ResetsLeft(challengeID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return max(0, c.MaxResets-c.resets[challengeID])
}

// Reset closes the target of a challenge so that it is started again from
// its beginning: it is for a challenge whose operators left the target worse than
// they found it, and that is about to be given up on. The next operator sent at
// the challenge starts it afresh.
//
// It answers whether a reset was made. False, and no error, when there is
// nothing to reset: the challenge holds no target, or it has had every
// reset it is allowed (MaxResets). A close that failed answers its error and
// does not count: the target is still held, and the reset is tried again.
//
// Only a target this engine holds is reset. A target the range runs on its
// own, by an earlier run, is left to it.
func (c *Coordinator) Reset(ctx context.Context, id string) (bool, error) {
	c.mu.Lock()
	if !c.lifecycle() || !c.started[id] || c.resets[id] >= c.MaxResets {
		c.mu.Unlock()
		return false, nil
	}
	c.mu.Unlock()
	if err := c.Release(ctx, id); err != nil {
		return false, err
	}
	c.mu.Lock()
	c.resets[id]++
	n := c.resets[id]
	onReset := c.OnReset
	c.mu.Unlock()
	if onReset != nil {
		onReset(id)
	}
	c.logf("[range] reset %s: its target is closed and will be started again (%d of %d)", id, n, c.MaxResets)
	return true, nil
}

// Flush makes the starts and stops that waited for their next attempt, and
// starts what was waiting for a slot. The engine calls it once per tick.
// It answers the errors of the calls that failed again, joined, so a caller
// can log them; a queue that is still full is not an error.
func (c *Coordinator) Flush(ctx context.Context) error {
	if !c.lifecycle() {
		return nil
	}
	c.mu.Lock()
	type pending struct {
		id   string
		stop bool
	}
	var queue []pending
	queued := map[string]bool{}
	now := time.Now()
	for id, t := range c.nextTry {
		if now.Before(t) || !c.pendingStop[id] {
			continue
		}
		queue = append(queue, pending{id, true})
		queued[id] = true
	}
	for id, t := range c.nextTry {
		if now.Before(t) || c.pendingStop[id] || queued[id] {
			continue
		}
		queue = append(queue, pending{id, false})
		queued[id] = true
	}
	if slots := c.slotsLocked(); slots > 0 {
		var wantIDs []string
		for id := range c.want {
			if c.started[id] || c.inFlight[id] || queued[id] {
				continue
			}
			if ci, ok := c.info[id]; ok && ci.Completed {
				delete(c.want, id)
				delete(c.wantOrder, id)
				continue
			}
			if t, ok := c.nextTry[id]; ok && now.Before(t) {
				continue
			}
			wantIDs = append(wantIDs, id)
		}
		sort.Slice(wantIDs, func(i, j int) bool {
			oi, oj := c.wantOrder[wantIDs[i]], c.wantOrder[wantIDs[j]]
			if oi != oj {
				return oi < oj
			}
			return wantIDs[i] < wantIDs[j]
		})
		if len(wantIDs) > slots {
			wantIDs = wantIDs[:slots]
		}
		for _, id := range wantIDs {
			queue = append(queue, pending{id, false})
			queued[id] = true
		}
	}
	c.mu.Unlock()
	var errs []error
	for _, p := range queue {
		if p.stop {
			if err := c.Release(ctx, p.id); err != nil && !errors.Is(err, ErrTaskOver) {
				errs = append(errs, err)
			}
			continue
		}
		if _, err := c.EnsureStarted(ctx, p.id); err != nil && !errors.Is(err, ErrQueueFull) && !errors.Is(err, ErrCompleted) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sameList says whether two address lists hold the same addresses in the
// same order.
func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
