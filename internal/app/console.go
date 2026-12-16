package app

import "github.com/llsforset/HiveStrike/internal/console"

// The management page. It is part of the engine and served by it, on the
// loopback interface of its own host; with a password it is served on the
// interface the address names, so it can be opened from another machine.
//
// ctf mode, the default, opens no listener for it: the engine does exactly
// what it did before the page existed. ui mode serves it beside the swarm.

// consoleState is what the page reads of the running engine besides the
// blackboard.
type consoleState struct {
	app *App
}

func (s consoleState) Counts() (active, done int) {
	st := s.app.Runner().Stats()
	return st.Active, st.Done
}

func (s consoleState) Mode() string { return s.app.mode }

func (s consoleState) QueenState() (paused bool, note string) {
	return s.app.Queen().Paused(), ""
}

// Running is the ids of the bees the engine has at work now.
func (s consoleState) Running() []string { return s.app.Runner().RunningBeeIDs() }

var _ console.EngineState = consoleState{}

// Switches is what features the swarm runs with, by the name
// HIVESTRIKE_DISABLE knows. A switch that was switched off at start-up is
// off for the whole run.
func (s consoleState) Switches() map[string]bool {
	f := s.app.Runner().Features()
	return map[string]bool{
		"rtk": f.RTK, "observer": f.Observer, "fastpath": f.FastPath, "deadends": f.DeadEnds, "arsenal": f.Arsenal,
		"boardread": f.BoardRead, "claimorder": f.ClaimOrder, "rebuttals": f.Rebuttals,
		"autonomy": f.Autonomy, "requestbees": f.RequestBees, "verification": f.Verification, "bounties": f.Bounties, "votes": f.Votes, "disputes": f.Disputes, "difficulty": f.Difficulty,
		"council": f.Council, "deadmethodguard": f.DeadMethodGuard,
	}
}
