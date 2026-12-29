package manual

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/llsforset/blacklance/internal/arena"
)

// Reached says whether a goal of a target was reached: whether the board
// holds what proves it. It is asked when the range lists its targets, and
// nothing else is asked of it.
type Reached func(target, goal string) (bool, error)

// Range is the penetration test, code audit, or local workflow of a scope as a
// range. Targets may be loaded from a scope file at start-up and/or added
// dynamically at runtime (e.g. from the interactive Web Console chat). There is
// no platform and no flag; what is known of a target is on the board.
type Range struct {
	mu       sync.RWMutex
	scope    *Scope
	reached  Reached
	onChange func(Target)
}

// New answers the range of a scope. reached says whether a goal of a target
// was reached; nil means none is, as far as the range knows.
func New(s *Scope, reached Reached) *Range {
	if s == nil {
		s = &Scope{}
	}
	return &Range{scope: s, reached: reached}
}

// NewEmpty creates a dynamic manual range with no initial targets, ready to
// accept tasks launched interactively from the console chat or API.
func NewEmpty(title string, reached Reached) *Range {
	return &Range{
		scope:   &Scope{Title: strings.TrimSpace(title)},
		reached: reached,
	}
}

// OnChange installs an optional callback invoked whenever a target is added or
// updated dynamically so the engine can update firewall Scope and board rows.
func (r *Range) OnChange(fn func(Target)) {
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

// Scope returns a safe snapshot copy of the scope the range currently holds.
func (r *Range) Scope() *Scope {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.scope == nil {
		return &Scope{}
	}
	cp := &Scope{
		Title:     r.scope.Title,
		Client:    r.scope.Client,
		Rules:     append([]string(nil), r.scope.Rules...),
		Forbidden: append([]string(nil), r.scope.Forbidden...),
		Targets:   make([]Target, len(r.scope.Targets)),
	}
	for i, t := range r.scope.Targets {
		t.Addresses = append([]string(nil), t.Addresses...)
		t.Rules = append([]string(nil), t.Rules...)
		t.Forbidden = append([]string(nil), t.Forbidden...)
		t.Credentials = append([]string(nil), t.Credentials...)
		t.Deliverables = append([]string(nil), t.Deliverables...)
		t.Goals = append([]Goal(nil), t.Goals...)
		cp.Targets[i] = t
	}
	return cp
}

// HasTarget reports whether target ID is currently registered in this range.
func (r *Range) HasTarget(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.scope == nil {
		return false
	}
	for _, t := range r.scope.Targets {
		if t.ID == id {
			return true
		}
	}
	return false
}

// AddTarget validates and registers a new dynamic target (or replaces an
// existing target with the same ID if replace is true).
func (r *Range) AddTarget(t Target) error {
	return r.upsertTarget(t, false)
}

// UpsertTarget validates and inserts or updates a target dynamically.
func (r *Range) UpsertTarget(t Target) error {
	return r.upsertTarget(t, true)
}

func (r *Range) upsertTarget(t Target, replace bool) error {
	t.ID = strings.TrimSpace(t.ID)
	if t.ID == "" {
		return errors.New("target has no id")
	}
	if !reSafeID.MatchString(t.ID) {
		return fmt.Errorf("%q is not a safe name for a target", t.ID)
	}
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		t.Name = t.ID
	}
	t.Kind = strings.ToLower(strings.TrimSpace(t.Kind))
	if t.Kind != "" && !reSafeID.MatchString(t.Kind) {
		return fmt.Errorf("%s has invalid kind %q", t.ID, t.Kind)
	}
	t.WritePolicy = strings.ToLower(strings.TrimSpace(t.WritePolicy))
	t.Addresses = trimAll(t.Addresses)
	t.WorkspaceDir = strings.TrimSpace(t.WorkspaceDir)
	t.Role = strings.TrimSpace(t.Role)
	t.Rules = trimAll(t.Rules)
	t.Forbidden = trimAll(t.Forbidden)
	t.Credentials = trimAll(t.Credentials)
	t.Deliverables = trimAll(t.Deliverables)
	if len(t.Addresses) == 0 && t.WorkspaceDir == "" {
		return fmt.Errorf("%s names no address or workspace_dir", t.ID)
	}
	seenGoal := map[string]bool{}
	var goals []Goal
	for _, g := range t.Goals {
		gid := strings.TrimSpace(g.ID)
		text := strings.TrimSpace(g.Text)
		if gid == "" || !reSafeID.MatchString(gid) {
			return fmt.Errorf("goal of %s has invalid id %q", t.ID, g.ID)
		}
		if seenGoal[gid] {
			return fmt.Errorf("%s is the id of two goals of %s", gid, t.ID)
		}
		seenGoal[gid] = true
		if text == "" {
			return fmt.Errorf("goal %s of %s says nothing to reach", gid, t.ID)
		}
		goals = append(goals, Goal{ID: gid, Text: text})
	}
	t.Goals = goals

	r.mu.Lock()
	if r.scope == nil {
		r.scope = &Scope{}
	}
	idx := -1
	for i, existing := range r.scope.Targets {
		if existing.ID == t.ID {
			idx = i
			break
		}
	}
	if idx >= 0 && !replace {
		r.mu.Unlock()
		return fmt.Errorf("%s is already a target", t.ID)
	}
	if idx >= 0 {
		r.scope.Targets[idx] = t
	} else {
		r.scope.Targets = append(r.scope.Targets, t)
	}
	cb := r.onChange
	r.mu.Unlock()
	if cb != nil {
		cb(t)
	}
	return nil
}

// RemoveTarget deletes a target by ID from the dynamic scope.
func (r *Range) RemoveTarget(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.scope == nil {
		return false
	}
	for i, t := range r.scope.Targets {
		if t.ID == id {
			r.scope.Targets = append(r.scope.Targets[:i], r.scope.Targets[i+1:]...)
			return true
		}
	}
	return false
}

// AddRules appends engagement rules and forbidden patterns to the scope.
func (r *Range) AddRules(rules, forbidden []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.scope == nil {
		r.scope = &Scope{}
	}
	seenR := map[string]bool{}
	for _, x := range r.scope.Rules {
		seenR[x] = true
	}
	for _, x := range trimAll(rules) {
		if !seenR[x] {
			r.scope.Rules = append(r.scope.Rules, x)
			seenR[x] = true
		}
	}
	seenF := map[string]bool{}
	for _, x := range r.scope.Forbidden {
		seenF[x] = true
	}
	for _, x := range trimAll(forbidden) {
		if !seenF[x] {
			r.scope.Forbidden = append(r.scope.Forbidden, x)
			seenF[x] = true
		}
	}
}

// goalReached reports whether a goal of a target is reached.
func (r *Range) goalReached(target, goal string) bool {
	if r.reached == nil {
		return false
	}
	ok, err := r.reached(target, goal)
	return err == nil && ok
}

// CheckDeliverables verifies whether each declared deliverable file for t
// currently exists on disk and is non-empty. Missing or empty files prevent a
// target from being marked completed even if goals were reported reached.
func CheckDeliverables(t Target) (present []string, missing []string) {
	ws := strings.TrimSpace(t.WorkspaceDir)
	for _, raw := range t.Deliverables {
		d := strings.TrimSpace(raw)
		if d == "" {
			continue
		}
		var path string
		if filepath.IsAbs(d) {
			path = filepath.Clean(d)
		} else if ws != "" {
			cleaned := filepath.Clean(filepath.Join(ws, d))
			rel, err := filepath.Rel(filepath.Clean(ws), cleaned)
			if err != nil || strings.HasPrefix(rel, "..") {
				missing = append(missing, d)
				continue
			}
			path = cleaned
		} else {
			missing = append(missing, d)
			continue
		}
		st, err := os.Stat(path)
		if err != nil || st.IsDir() || st.Size() <= 0 {
			missing = append(missing, d)
			continue
		}
		present = append(present, d)
	}
	return present, missing
}

// List answers every target of the scope as a challenge: where it is, what it
// is, and what is to be reached on it. A target with goals says how many of
// them are reached; one with no goal says nothing of the kind and is never
// complete on that ground. When deliverables are named, every deliverable must
// exist and be non-empty on disk before Completed can become true.
func (r *Range) List(context.Context) ([]arena.ChallengeInfo, error) {
	sc := r.Scope()
	out := make([]arena.ChallengeInfo, 0, len(sc.Targets))
	for _, t := range sc.Targets {
		reached := 0
		for _, g := range t.Goals {
			if r.goalReached(t.ID, g.ID) {
				reached++
			}
		}
		_, missingDeliverables := CheckDeliverables(t)
		deliverablesOK := len(t.Deliverables) == 0 || len(missingDeliverables) == 0
		out = append(out, arena.ChallengeInfo{
			ID: t.ID, Title: t.Name, Description: r.descriptionFor(sc, t, reached, missingDeliverables),
			// The goals of a target are counted like the flags of a challenge:
			// how many there are, and how many were reached. A target with no
			// goal counts none, and is never complete on that ground.
			FlagCount: len(t.Goals), FlagsAccepted: reached,
			Completed: t.HasGoals() && reached == len(t.Goals) && deliverablesOK,
			// The addresses are always there: nobody starts the target.
			State:        arena.ChRunning,
			Endpoints:    append([]string{}, t.Addresses...),
			TaskKind:     t.EffectiveKind(),
			WritePolicy:  t.EffectiveWritePolicy(),
			WorkspaceDir: t.WorkspaceDir,
		})
	}
	return out, nil
}

// descriptionFor is what the operators and the commander read of a target: its
// role, workspace, credentials/deliverables, goals and which of them are
// reached, workspace-global rules, and strictly isolated task-specific rules.
func (r *Range) descriptionFor(sc *Scope, t Target, reached int, missingDeliverables []string) string {
	var sb strings.Builder
	if t.Kind != "" {
		fmt.Fprintf(&sb, "Task mode: %s\n", t.EffectiveKind())
	}
	if wp := t.EffectiveWritePolicy(); wp == WritePolicySingleWriter {
		fmt.Fprintf(&sb, "Write policy: %s (preserve original input files; write output safely without concurrent writer races)\n", wp)
	}
	if t.Role != "" {
		fmt.Fprintf(&sb, "Role of the target: %s\n", t.Role)
	}
	if t.WorkspaceDir != "" {
		fmt.Fprintf(&sb, "Workspace directory: %s\n", t.WorkspaceDir)
	}
	if len(t.Credentials) > 0 {
		sb.WriteString("Provided credentials/access:\n")
		for _, c := range t.Credentials {
			fmt.Fprintf(&sb, "- %s\n", c)
		}
	}
	if len(t.Deliverables) > 0 {
		missSet := make(map[string]bool, len(missingDeliverables))
		for _, m := range missingDeliverables {
			missSet[m] = true
		}
		sb.WriteString("Expected deliverables:\n")
		for _, d := range t.Deliverables {
			status := "PRESENT"
			if missSet[d] {
				status = "MISSING"
			}
			fmt.Fprintf(&sb, "- %s (%s)\n", d, status)
		}
	}
	if t.HasGoals() {
		sb.WriteString("Goals of the test on this target (the target is done when each is reached):\n")
		for _, g := range t.Goals {
			state := "not reached"
			if r.goalReached(t.ID, g.ID) {
				state = "REACHED"
			}
			fmt.Fprintf(&sb, "- goal %s (%s): %s\n", g.ID, state, g.Text)
		}
	} else {
		sb.WriteString("No goal is named for this target: find and prove what can be reached on it; the report says what was found.\n")
	}
	if len(sc.Rules) > 0 {
		sb.WriteString("Rules of the test:\n")
		for _, rule := range sc.Rules {
			fmt.Fprintf(&sb, "- %s\n", rule)
		}
	}
	if len(t.Rules) > 0 {
		sb.WriteString("Task-specific rules:\n")
		for _, rule := range t.Rules {
			fmt.Fprintf(&sb, "- %s\n", rule)
		}
	}
	if len(sc.Forbidden) > 0 {
		sb.WriteString("Forbidden on this test (never use, whatever the work calls for):\n")
		for _, f := range sc.Forbidden {
			fmt.Fprintf(&sb, "- %s\n", f)
		}
	}
	if len(t.Forbidden) > 0 {
		sb.WriteString("Task-specific forbidden techniques:\n")
		for _, f := range t.Forbidden {
			fmt.Fprintf(&sb, "- %s\n", f)
		}
	}
	return sb.String()
}

// StartChallenge answers the addresses of a target and does nothing: the
// targets are the operator's and are there already.
func (r *Range) StartChallenge(_ context.Context, id string) ([]string, error) {
	sc := r.Scope()
	t, ok := sc.Target(id)
	if !ok {
		return nil, errors.New("the scope names no target " + id)
	}
	return append([]string{}, t.Addresses...), nil
}

// StopChallenge does nothing: nothing here was started.
func (r *Range) StopChallenge(context.Context, string) error { return nil }

// Submit answers ErrUnsupported: there is no flag on this range, and nothing
// a operator thinks it found is sent anywhere.
func (r *Range) Submit(context.Context, string, string) (arena.Verdict, error) {
	return arena.Verdict{}, arena.ErrUnsupported
}

// UnlockHint answers ErrUnsupported: there is no hint.
func (r *Range) UnlockHint(context.Context, string) (string, error) {
	return "", arena.ErrUnsupported
}

// PollOperatorMessages answers ErrUnsupported: there are no operator messages.
func (r *Range) PollOperatorMessages(context.Context) ([]arena.OperatorMessage, error) {
	return nil, arena.ErrUnsupported
}

// Capabilities says what the range has: nothing is started and there is no
// flag, hint, message or deadline; what the list says of each target is how
// far it is.
func (r *Range) Capabilities() arena.Capabilities {
	return arena.Capabilities{TracksProgress: true, NoFlags: true}
}

var _ arena.Range = (*Range)(nil)
