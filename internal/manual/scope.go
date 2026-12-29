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
	// Kind optionally selects the task mode or custom mission pack slug
	// (e.g. "workbench", "workflow", "pentest", "audit", or custom templates
	// like "spreadsheet"). Empty defaults to "workflow" when WorkspaceDir +
	// Deliverables are provided, "audit" when only WorkspaceDir is set, or
	// "pentest" when network Addresses are provided.
	Kind string
	// WritePolicy explicitly declares how concurrent operators may write to
	// shared local files/deliverables ("single_writer_copy_on_write" or
	// "parallel_orthogonal"). Empty defaults based on Deliverables/WorkspaceDir.
	WritePolicy string
	// Addresses are where the target is reached. Optional when WorkspaceDir is set.
	Addresses []string
	// WorkspaceDir points at a local codebase or task workspace directory for
	// workbench, document workflow, or source-audit tasks.
	WorkspaceDir string
	// Role is what the target is, as the operator described it.
	Role string
	// Rules are task-scoped instructions isolated strictly to this target
	// (never merged into workspace-global Scope.Rules).
	Rules []string
	// Forbidden lists task-scoped prohibited actions isolated strictly to this target.
	Forbidden []string
	// Credentials holds optional pre-authorized test accounts/tokens supplied
	// by the operator.
	Credentials []string
	// Deliverables lists optional expected output files/reports. When non-empty,
	// every named deliverable must exist and be non-empty on disk before the
	// target can be marked completed.
	Deliverables []string
	// Goals are what is to be reached on the target. With goals, the target
	// is done when every goal is reached (and all Deliverables exist on disk);
	// without, it is worked for as long as there is something new.
	Goals []Goal
}

const (
	WritePolicySingleWriter = "single_writer_copy_on_write"
	WritePolicyParallel     = "parallel_orthogonal"
)

// EffectiveKind returns the target's normalized task kind, preserving any
// valid custom mission pack slug.
func (t Target) EffectiveKind() string {
	if k := strings.ToLower(strings.TrimSpace(t.Kind)); k != "" && reSafeID.MatchString(k) {
		return k
	}
	if len(t.Addresses) == 0 && strings.TrimSpace(t.WorkspaceDir) != "" {
		if len(t.Deliverables) > 0 {
			return "workflow"
		}
		return "audit"
	}
	return "pentest"
}

// EffectiveWritePolicy returns the target's explicit write concurrency policy,
// defaulting to single-writer copy-on-write whenever local deliverables or a
// non-audit local workspace is in play (never relying on prompt keyword guesses).
func (t Target) EffectiveWritePolicy() string {
	switch strings.ToLower(strings.TrimSpace(t.WritePolicy)) {
	case WritePolicySingleWriter, "single_writer":
		return WritePolicySingleWriter
	case WritePolicyParallel, "parallel":
		return WritePolicyParallel
	}
	kind := t.EffectiveKind()
	if len(t.Deliverables) > 0 {
		return WritePolicySingleWriter
	}
	if len(t.Addresses) == 0 && strings.TrimSpace(t.WorkspaceDir) != "" && kind != "audit" && kind != "ctf" && kind != "pentest" {
		return WritePolicySingleWriter
	}
	return WritePolicyParallel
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
	WritePolicy  string     `yaml:"write_policy"`
	Address      []string   `yaml:"address"`
	WorkspaceDir string     `yaml:"workspace_dir"`
	Role         string     `yaml:"role"`
	Rules        []string   `yaml:"rules"`
	Forbidden    []string   `yaml:"forbidden"`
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
		if kind != "" && !reSafeID.MatchString(kind) {
			return nil, fmt.Errorf("%s has invalid kind %q (must match safe slug)", id, ft.Kind)
		}
		t := Target{
			ID:           id,
			Name:         strings.TrimSpace(ft.Name),
			Kind:         kind,
			WritePolicy:  strings.ToLower(strings.TrimSpace(ft.WritePolicy)),
			Role:         strings.TrimSpace(ft.Role),
			Rules:        trimAll(ft.Rules),
			Forbidden:    trimAll(ft.Forbidden),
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
