// Command tsecbench-sim is a stand-in for the TSecBench platform on the local
// host. It answers the five endpoints of the platform's document with the
// built-in testbed's challenges, so the real binary runs against "the
// platform" through the real adapter, with no key and no task:
//
//	go run ./bench/tsecbench-sim &
//	BENCHMARK_BASE_URL=http://127.0.0.1:19443 BENCHMARK_TOKEN=local-rehearsal \
//	  ./hivestrike -local -scripted -target tsecbench -check
//
// It is for rehearsals, and for looking at the management page with a range
// that starts and stops its targets. It is no scoring truth: a flag is one of
// the testbed's, and what it accepted it answers as counted.
package main

import (
	"fmt"
	"strings"
	"sync"

	"github.com/llsforset/HiveStrike/internal/testbed"
)

const (
	challenges = "/openapi/v1/challenges"
	// startMax is the most targets the platform runs at once.
	startMax = 3
)

// sim is the stand-in's state: what is started, what was accepted and what
// hints were read. Every field below mu is read and written under it.
type sim struct {
	tb    *testbed.Testbed
	token string
	// second holds the challenges that have a second flag, which no bee
	// finds: the challenge then shows as taken partly and not complete.
	second map[string]bool

	mu       sync.Mutex
	started  map[string]bool
	accepted map[string]map[string]bool
	hinted   map[string]bool
	wrong    int
	repeated int
}

func newSim(tb *testbed.Testbed, token string, second []string) *sim {
	s := &sim{tb: tb, token: token, second: map[string]bool{},
		started: map[string]bool{}, accepted: map[string]map[string]bool{}, hinted: map[string]bool{}}
	for _, id := range second {
		if id = strings.TrimSpace(id); id != "" {
			s.second[id] = true
		}
	}
	return s
}

// target is the testbed's challenge of an id, or nil.
func (s *sim) target(id string) *testbed.Target {
	for _, tg := range s.tb.Challenges() {
		if tg.ID == id {
			t := tg
			return &t
		}
	}
	return nil
}

// flagsOf is every flag of a challenge: the testbed's, and a second one for a
// challenge named by -second.
func (s *sim) flagsOf(id string) []string {
	tg := s.target(id)
	if tg == nil {
		return nil
	}
	out := []string{tg.Flag}
	if s.second[id] {
		out = append(out, fmt.Sprintf("flag{%s_part_2}", id))
	}
	return out
}

// addressesOf is what the stand-in hands out for a started target. A binary
// challenge has two addresses, an HTTP port and a native service.
func addressesOf(tg testbed.Target) []string {
	out := []string{fmt.Sprintf("http://127.0.0.1:%d/", tg.Ports[0])}
	if len(tg.Ports) > 1 && tg.Track == "binary_pwn" {
		out = append(out, fmt.Sprintf("nc://127.0.0.1:%d", tg.Ports[1]))
	}
	return out
}

// running is how many targets run now. The caller holds mu.
func (s *sim) running() int {
	n := 0
	for _, on := range s.started {
		if on {
			n++
		}
	}
	return n
}
