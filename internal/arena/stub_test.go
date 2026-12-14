package arena

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// stubRange is a range with a lifecycle that a test drives by hand. Its
// clock never moves unless the test moves it, so waiting for a retry is
// never a test's wait. Everything it answers is read from its fields, which
// a test sets.
type stubRange struct {
	mu    sync.Mutex
	chals map[string]*stubChallenge
	// max is the most targets that run at once. Zero means no limit.
	max int
	// failNext makes the next start or stop fail once with the given error.
	failNext map[string]error
	// listErr makes List fail.
	listErr error
	// timed makes Capabilities say the scoring task ends at a deadline.
	timed bool
	// noLifecycle makes Capabilities say the range starts no targets.
	noLifecycle bool

	starts, stops int
	lists         int
	// next numbers the addresses.
	next int
}

type stubChallenge struct {
	// info is what List answers for the challenge, except its state and
	// addresses, which follow started.
	info ChallengeInfo
	// addr is what a start answers.
	addr    []string
	started bool
	// startsN and stopsN count the calls this challenge has had.
	startsN int
	stopsN  int
}

func newStubRange(max int) *stubRange {
	return &stubRange{chals: map[string]*stubChallenge{}, max: max, failNext: map[string]error{}}
}

// add registers a challenge with one flag and an address of its own. The
// last part of the address is a number that counts up, so that every
// challenge has a different address and a test can read it from the id.
func (s *stubRange) add(id string) *stubChallenge {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	c := &stubChallenge{addr: []string{fmt.Sprintf("10.0.0.%d:80", s.next)}}
	c.info = ChallengeInfo{ID: id, Title: "challenge " + id, FlagCount: 1, Points: 100}
	s.chals[id] = c
	return c
}

// addr is the address a challenge's start answers.
func (s *stubRange) addr(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chals[id].addr[0]
}

func (s *stubRange) startedLocked() int {
	n := 0
	for _, c := range s.chals {
		if c.started {
			n++
		}
	}
	return n
}

func (s *stubRange) List(context.Context) ([]ChallengeInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lists++
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := make([]ChallengeInfo, 0, len(s.chals))
	for _, c := range s.chals {
		info := c.info
		info.State = ChStopped
		if c.started {
			info.State, info.Endpoints = ChRunning, c.addr
		} else if s.noLifecycle {
			// A range without a lifecycle lists its targets as running.
			info.State = ChRunning
		}
		out = append(out, info)
	}
	return out, nil
}

func (s *stubRange) StartChallenge(_ context.Context, id string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	if err := s.failNext["start"]; err != nil {
		delete(s.failNext, "start")
		return nil, err
	}
	c := s.chals[id]
	if c == nil {
		return nil, errors.New("unknown challenge")
	}
	c.startsN++
	if !c.started && s.max > 0 && s.startedLocked() >= s.max {
		return nil, ErrQueueFull
	}
	c.started = true
	return c.addr, nil
}

func (s *stubRange) StopChallenge(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stops++
	if err := s.failNext["stop"]; err != nil {
		delete(s.failNext, "stop")
		return err
	}
	c := s.chals[id]
	if c == nil {
		return errors.New("unknown challenge")
	}
	c.stopsN++
	c.started = false
	return nil
}

func (s *stubRange) Submit(context.Context, string, string) (Verdict, error) {
	return Verdict{Code: VerdictRefused, Note: "the stub judges nothing"}, nil
}

func (s *stubRange) UnlockHint(context.Context, string) (string, error) {
	return "", ErrUnsupported
}

func (s *stubRange) PollOperatorMessages(context.Context) ([]OperatorMessage, error) {
	return nil, ErrUnsupported
}

func (s *stubRange) Capabilities() Capabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Capabilities{HasLifecycle: !s.noLifecycle, MaxStarted: s.max, Timed: s.timed}
}

// counters is a copy of the call counts.
func (s *stubRange) counters() (starts, stops, lists int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts, s.stops, s.lists
}

var _ Range = (*stubRange)(nil)

// calls is how many times a challenge's target was started and stopped.
func (s *stubRange) calls(id string) (starts, stops int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.chals[id]
	if c == nil {
		return 0, 0
	}
	return c.startsN, c.stopsN
}
