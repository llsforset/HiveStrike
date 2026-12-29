// Package mission defines declarative, pluggable vertical-scenario packs
// (everyday office workbench, local workflows, authorized security assessments,
// white-box audits, and CTF competitions) over BlackLance's shared multi-agent
// orchestration core.
//
// Dependency rule: internal/mission imports ONLY standard library packages and
// internal/board so commander, operators, console, and app can share it cleanly
// with zero import cycles.
package mission

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// TargetInputMode describes what input a mission pack expects when launched.
type TargetInputMode string

const (
	InputPlatform  TargetInputMode = "platform"  // Managed competition range (CTF)
	InputWorkspace TargetInputMode = "workspace" // Local directory / documents / repo
	InputNetwork   TargetInputMode = "network"   // Network endpoints (URL/IP)
	InputHybrid    TargetInputMode = "hybrid"    // Network endpoints and/or local workspace
)

// SliceMode describes how time budgets and long sessions behave for a pack.
type SliceMode string

const (
	SliceEscalatingRounds SliceMode = "escalating_rounds" // 4-round escalating slices (15m->30m->60m->review)
	SliceLongSession      SliceMode = "long_session"      // Continuous long session without 15m forced teardown
)

// AcceptanceMode names the single authoritative completion model for a pack.
type AcceptanceMode string

const (
	AcceptPlatformFlag      AcceptanceMode = "platform_flag"      // Platform-managed flag scoring (CTF)
	AcceptDeliverableReview AcceptanceMode = "deliverable_review" // On-disk versioned deliverables + checks + human confirm
	AcceptCoverageVerified  AcceptanceMode = "coverage_verified"  // Coverage checklist convergence + independent verification
)

// PhaseSpec describes one named execution stage shown in UI and planning prompts.
type PhaseSpec struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// ChatPreset is a clickable starter example shown in the interactive #chat UI.
type ChatPreset struct {
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
}

// ConcurrencyPolicy configures how operators scale for one mission pack.
// Every field is hot-configurable via the Web Console and persisted in SQLite.
type ConcurrencyPolicy struct {
	MaxOperatorsPerTask int       `json:"max_operators_per_task"` // Per-task/workspace ceiling (e.g. 8 = 1 writer + 7 readers)
	MaxWritersPerTask   int       `json:"max_writers_per_task"`   // Concurrent writers allowed per task (1 for office deliverables)
	MaxConcurrentTasks  int       `json:"max_concurrent_tasks"`   // Parallel active tasks of this pack
	GlobalOperatorCap   int       `json:"global_operator_cap"`    // 0 = no extra total cap beyond LLM profile max_concurrency
	WritePolicy         string    `json:"write_policy"`           // board.WritePolicySingleWriter | board.WritePolicyParallel
	SliceMode           SliceMode `json:"slice_mode"`             // escalating_rounds | long_session
	MaxTaskDurationMin  int       `json:"max_task_duration_min"`  // Hard safety ceiling in minutes (e.g. 240)
}

// Pack is a complete, declarative scenario plugin registered in BlackLance.
// Every behavior switch appears exactly once to prevent conflicting declarations.
type Pack struct {
	Kind           board.TaskKind  `json:"kind"`
	Name           string          `json:"name"`
	Summary        string          `json:"summary"`
	PolicyName     string          `json:"policy_name"` // "ctf" | "workbench" | "engagement"
	InputMode      TargetInputMode `json:"input_mode"`
	AcceptanceMode AcceptanceMode  `json:"acceptance_mode"`
	LauncherHidden bool            `json:"launcher_hidden"`

	// Single-source-of-truth capability switches.
	EnableChecklist     bool `json:"enable_checklist"`     // Enables task_checklists + checklist_update tool
	EnableDeliverables  bool `json:"enable_deliverables"`  // Enables task_deliverables + deliverable_commit tool
	RequireVerification bool `json:"require_verification"` // Requires independent verifier before completion
	AllowSubmitFlag     bool `json:"allow_submit_flag"`    // True only for CTF
	SkipBlitz           bool `json:"skip_blitz"`           // True for non-CTF packs that plan immediately
	RoleBasedTier       bool `json:"role_based_tier"`      // Route fast/code/reason by role instead of elapsed share
	PreserveOriginals   bool `json:"preserve_originals"`   // Write versioned copies under deliverables/vN/

	DefaultConcurrency ConcurrencyPolicy `json:"default_concurrency"`
	Phases             []PhaseSpec       `json:"phases"`
	ChatPresets        []ChatPreset      `json:"chat_presets,omitempty"`

	EnvToolsRule      string `json:"-"`
	PlannerMatrixHint string `json:"-"`
	DefaultGoalID     string `json:"-"`
	DefaultGoalText   string `json:"-"`
}

var rePackSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ValidSlug reports whether kind is a valid lowercase mission pack identifier.
func ValidSlug(kind string) bool {
	return rePackSlug.MatchString(strings.ToLower(strings.TrimSpace(kind)))
}

// Validate checks internal consistency of a Pack and its concurrency defaults.
func (p Pack) Validate() error {
	k := strings.ToLower(strings.TrimSpace(string(p.Kind)))
	if k == "" || !rePackSlug.MatchString(k) {
		return fmt.Errorf("mission pack has invalid kind %q", p.Kind)
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("mission pack %q has empty name", k)
	}
	if strings.TrimSpace(p.PolicyName) == "" {
		return fmt.Errorf("mission pack %q has empty policy_name", k)
	}
	if p.AllowSubmitFlag && p.AcceptanceMode != AcceptPlatformFlag {
		return fmt.Errorf("mission pack %q: allow_submit_flag requires acceptance_mode=platform_flag", k)
	}
	if p.AcceptanceMode == AcceptDeliverableReview {
		if !p.EnableDeliverables {
			return fmt.Errorf("mission pack %q: deliverable_review requires enable_deliverables=true", k)
		}
		if !p.PreserveOriginals {
			return fmt.Errorf("mission pack %q: deliverable_review requires preserve_originals=true", k)
		}
	}
	return p.ValidateConcurrency(p.DefaultConcurrency)
}

// ValidateConcurrency verifies that a ConcurrencyPolicy is valid for this Pack.
func (p Pack) ValidateConcurrency(c ConcurrencyPolicy) error {
	if c.MaxOperatorsPerTask < 1 || c.MaxOperatorsPerTask > 32 {
		return fmt.Errorf("mission %s: max_operators_per_task must be between 1 and 32 (got %d)", p.Kind, c.MaxOperatorsPerTask)
	}
	if c.MaxWritersPerTask < 1 || c.MaxWritersPerTask > c.MaxOperatorsPerTask {
		return fmt.Errorf("mission %s: max_writers_per_task (%d) must be in [1, %d]", p.Kind, c.MaxWritersPerTask, c.MaxOperatorsPerTask)
	}
	if c.MaxConcurrentTasks < 1 || c.MaxConcurrentTasks > 32 {
		return fmt.Errorf("mission %s: max_concurrent_tasks must be between 1 and 32 (got %d)", p.Kind, c.MaxConcurrentTasks)
	}
	if c.GlobalOperatorCap < 0 || c.GlobalOperatorCap > 256 {
		return fmt.Errorf("mission %s: global_operator_cap must be between 0 and 256 (got %d)", p.Kind, c.GlobalOperatorCap)
	}
	if c.MaxTaskDurationMin < 0 || c.MaxTaskDurationMin > 24*60 {
		return fmt.Errorf("mission %s: max_task_duration_min must be between 0 and 1440 (got %d)", p.Kind, c.MaxTaskDurationMin)
	}
	switch c.WritePolicy {
	case board.WritePolicySingleWriter, board.WritePolicyParallel:
	default:
		return fmt.Errorf("mission %s: unknown write_policy %q", p.Kind, c.WritePolicy)
	}
	switch c.SliceMode {
	case SliceEscalatingRounds, SliceLongSession:
	default:
		return fmt.Errorf("mission %s: unknown slice_mode %q", p.Kind, c.SliceMode)
	}
	// Safety invariant: deliverable review packs must keep strict single-writer isolation.
	if p.AcceptanceMode == AcceptDeliverableReview {
		if c.WritePolicy != board.WritePolicySingleWriter {
			return fmt.Errorf("mission %s: deliverable workbench must use write_policy=%s", p.Kind, board.WritePolicySingleWriter)
		}
		if c.MaxWritersPerTask != 1 {
			return fmt.Errorf("mission %s: deliverable workbench must keep max_writers_per_task=1 (got %d)", p.Kind, c.MaxWritersPerTask)
		}
	}
	return nil
}

// PhaseLabel returns the human-readable Chinese label for a phase ID.
func (p Pack) PhaseLabel(phaseID string) string {
	for _, ph := range p.Phases {
		if ph.ID == phaseID {
			return ph.Label
		}
	}
	return phaseID
}
