package commander

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/mission"
)

// SliceAction tells Commander how to handle budget/convergence boundaries for one task.
type SliceAction int

const (
	SliceContinue SliceAction = iota // Keep running in-place without tearing down background procs
	SliceRotate                      // Yield slot (Park) cleanly to waiting peers
	SliceComplete                    // Mark task completed cleanly (acceptance/coverage converged)
	SliceAwait                       // Pause smoothly waiting for human review/confirmation
)

// TaskSnapshot is the immutable per-tick view passed to a SchedulePolicy.
type TaskSnapshot struct {
	Challenge       board.Challenge
	Pack            mission.Pack
	Concurrency     mission.ConcurrencyPolicy
	Elapsed         time.Duration
	Now             time.Time
	RunningOps      int
	CompletedOps    int
	ScoutsRun       int
	BlitzRun        int
	NoProgress      int
	NoOutputWaves   int
	Round           int
	Substantive     int
	BaseSubst       int
	WaitingPeers    bool
	EasyQueueEmpty  bool
	ReasonShare     float64
	ReasonCap       float64
	ChallengeBudget time.Duration
	FlagTaken       int
	FlagTotal       int
	WideBoard       bool
	Checklist       board.ChecklistStats
	Deliverable     board.DeliverableVerdict
	UnverifiedCnt   int
	ActiveFindings  int
}

// SchedulePolicy is the pluggable orchestration brain for a family of mission packs.
type SchedulePolicy interface {
	Name() string
	DecideStage(ctx context.Context, st TaskSnapshot) StageDecision
	ComputeQuota(ctx context.Context, st TaskSnapshot, cfg CommanderConfig) int
	SelectTier(role string, st TaskSnapshot, dec StageDecision) string
	EvaluateSlice(ctx context.Context, st TaskSnapshot) (SliceAction, string)
	StragglerTimeout(st TaskSnapshot, budgetScale float64) time.Duration
	RequireVerification(st TaskSnapshot) bool
}

// PolicyRegistry maps policy names ("ctf", "workbench", "engagement", or custom)
// to SchedulePolicy implementations.
type PolicyRegistry struct {
	mu       sync.RWMutex
	policies map[string]SchedulePolicy
}

// NewPolicyRegistry constructs an empty PolicyRegistry.
func NewPolicyRegistry() *PolicyRegistry {
	return &PolicyRegistry{policies: make(map[string]SchedulePolicy)}
}

// Register installs or replaces a SchedulePolicy by its canonical lowercase name.
func (r *PolicyRegistry) Register(p SchedulePolicy) {
	if p == nil {
		return
	}
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	if name == "" {
		return
	}
	r.mu.Lock()
	r.policies[name] = p
	r.mu.Unlock()
}

// Get retrieves a policy by name.
func (r *PolicyRegistry) Get(name string) (SchedulePolicy, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.policies[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// ForPack resolves the SchedulePolicy bound to pack, falling back to CTFPolicy
// for CTF or WorkbenchPolicy for unknown non-CTF packs.
func (r *PolicyRegistry) ForPack(pack mission.Pack) SchedulePolicy {
	if p, ok := r.Get(pack.PolicyName); ok {
		return p
	}
	if pack.Kind == board.TaskCTF {
		if p, ok := r.Get("ctf"); ok {
			return p
		}
		return CTFPolicy{}
	}
	if p, ok := r.Get("workbench"); ok {
		return p
	}
	return WorkbenchPolicy{}
}

// KnownNames returns a set of registered policy names for startup ValidateAll.
func (r *PolicyRegistry) KnownNames() map[string]bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]bool, len(r.policies))
	for k := range r.policies {
		out[k] = true
	}
	return out
}

// DefaultPolicyRegistry returns a PolicyRegistry preloaded with the three
// built-in orchestration policies: ctf, workbench, and engagement.
func DefaultPolicyRegistry() *PolicyRegistry {
	r := NewPolicyRegistry()
	r.Register(CTFPolicy{})
	r.Register(WorkbenchPolicy{})
	r.Register(EngagementPolicy{})
	return r
}
