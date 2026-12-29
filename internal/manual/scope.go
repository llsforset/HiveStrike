// Package manual is the range of a penetration test: targets of the
// operator's own, named in a scope file, with no platform and no flag.
// What ends a target is its goals, where it names any, and the work on it
// otherwise; what comes out of it is a report.
package manual

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Scope is what a scope file says: the targets, what is allowed and what is
// forbidden, and who the test is for.
type Scope struct {
	// Title and Client go on the report.
	Title  string
	Client string
	// Rules are the rules of the test, in the operator's words. They are
	// told to every operator and printed on the report.
	Rules []string
	// Forbidden names techniques the operators may not use. Each is told to
	// every operator, and a command that matches it is refused.
	Forbidden []string
	Targets   []Target
}

// Target is one system, repository, or local workspace under test.
type Target struct {
	ID   string
	Name string
	// Kind optionally selects the task mode: "pentest", "audit", or "workflow".
	// Empty defaults to "pentest" when Addresses are set, or "audit" when only
	// WorkspaceDir is provided.
	Kind string
	// Addresses are where the target is reached. The operators may reach these
	// and nothing else. Optional when WorkspaceDir is set.
	Addresses []string
	// WorkspaceDir points at a local codebase or task workspace directory for
	// source-audit or workflow tasks.
	WorkspaceDir string
	// Role is what the target is, as the operator described it.
	Role string
	// Credentials holds optional pre-authorized test accounts/tokens supplied
	// by the operator.
	Credentials []string
	// Deliverables lists optional expected output files/reports.
	Deliverables []string
	// Goals are what is to be reached on the target. With goals, the target
	// is done when every goal is reached; without, it is worked for as long
	// as there is something new.
	Goals []Goal
}

// EffectiveKind returns the target's normalized task kind.
func (t Target) EffectiveKind() string {
	switch strings.ToLower(strings.TrimSpace(t.Kind)) {
	case "pentest", "audit", "workflow", "ctf":
		return strings.ToLower(strings.TrimSpace(t.Kind))
	}
	if len(t.Addresses) == 0 && strings.TrimSpace(t.WorkspaceDir) != "" {
		return "audit"
	}
	return "pentest"
}

// Goal is one thing to reach on a target.
type Goal struct {
	ID   string
	Text string
}

// Target answers the target with that id.
func (s *Scope) Target(id string) (Target, bool) {
	for _, t := range s.Targets {
		if t.ID == id {
			return t, true
		}
	}
	return Target{}, false
}

// Goal answers the goal of the target with that id.
func (t Target) Goal(id string) (Goal, bool) {
	for _, g := range t.Goals {
		if g.ID == id {
			return g, true
		}
	}
	return Goal{}, false
}

// HasGoals says whether the target is done by its goals.
func (t Target) HasGoals() bool { return len(t.Goals) > 0 }

// Load reads a scope file. What cannot be worked with is refused here.
func Load(path string) (*Scope, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("scope file: %w", err)
	}
	var file fileScope
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("scope file %s: %w", path, err)
	}
	s, err := file.scope()
	if err != nil {
		return nil, fmt.Errorf("scope file %s: %w", path, err)
	}
	return s, nil
}

// fileScope is the scope file as it is written.
type fileScope struct {
	Title     string       `yaml:"title"`
	Client    string       `yaml:"client"`
	Rules     []string     `yaml:"rules"`
	Forbidden []string     `yaml:"forbidden"`
	Targets   []fileTarget `yaml:"targets"`
}

type fileTarget struct {
	ID           string     `yaml:"id"`
	Name         string     `yaml:"name"`
	Kind         string     `yaml:"kind"`
	Address      []string   `yaml:"address"`
	WorkspaceDir string     `yaml:"workspace_dir"`
	Role         string     `yaml:"role"`
	Credentials  []string   `yaml:"credentials"`
	Deliverables []string   `yaml:"deliverables"`
	Goals        []fileGoal `yaml:"goals"`
}

type fileGoal struct {
	ID   string `yaml:"id"`
	Text string `yaml:"text"`
}

// scope turns what was written into the scope, or says what is wrong with it.
func (f fileScope) scope() (*Scope, error) {
	if len(f.Targets) == 0 {
		return nil, errors.New("no target: the scope names nothing to test")
	}
	s := &Scope{
		Title: strings.TrimSpace(f.Title), Client: strings.TrimSpace(f.Client),
		Rules: trimAll(f.Rules), Forbidden: trimAll(f.Forbidden),
	}
	seenTarget := map[string]bool{}
	for _, ft := range f.Targets {
		id := strings.TrimSpace(ft.ID)
		if id == "" {
			return nil, errors.New("a target has no id")
		}
		if !reSafeID.MatchString(id) {
			return nil, fmt.Errorf("%q is not a safe name for a target: letters, digits, - and . only, and it must not start with a dot", id)
		}
		if seenTarget[id] {
			return nil, fmt.Errorf("%s is the id of two targets", id)
		}
		seenTarget[id] = true
		kind := strings.ToLower(strings.TrimSpace(ft.Kind))
		if kind != "" && kind != "pentest" && kind != "audit" && kind != "workflow" && kind != "ctf" {
			return nil, fmt.Errorf("%s has unknown kind %q (must be pentest, audit, or workflow)", id, ft.Kind)
		}
		t := Target{
			ID:           id,
			Name:         strings.TrimSpace(ft.Name),
			Kind:         kind,
			Role:         strings.TrimSpace(ft.Role),
			Addresses:    trimAll(ft.Address),
			WorkspaceDir: strings.TrimSpace(ft.WorkspaceDir),
			Credentials:  trimAll(ft.Credentials),
			Deliverables: trimAll(ft.Deliverables),
		}
		if t.Name == "" {
			t.Name = id
		}
		if len(t.Addresses) == 0 && t.WorkspaceDir == "" {
			return nil, fmt.Errorf("%s names no address", id)
		}
		seenGoal := map[string]bool{}
		for _, fg := range ft.Goals {
			gid := strings.TrimSpace(fg.ID)
			text := strings.TrimSpace(fg.Text)
			if gid == "" || !reSafeID.MatchString(gid) {
				return nil, fmt.Errorf("a goal of %s has no id, or one that is not a safe name: %q", id, fg.ID)
			}
			if seenGoal[gid] {
				return nil, fmt.Errorf("%s is the id of two goals of %s", gid, id)
			}
			seenGoal[gid] = true
			if text == "" {
				return nil, fmt.Errorf("goal %s of %s says nothing to reach", gid, id)
			}
			t.Goals = append(t.Goals, Goal{ID: gid, Text: text})
		}
		s.Targets = append(s.Targets, t)
	}
	return s, nil
}

func trimAll(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// reSafeID is the shape of an id in a scope file: it is used in file names.
var reSafeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
