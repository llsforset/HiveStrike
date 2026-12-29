package mission

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/llsforset/blacklance/internal/board"
)

// Registry holds all registered Mission Packs plus live runtime concurrency
// overrides edited from the Web Console.
type Registry struct {
	mu        sync.RWMutex
	packs     map[board.TaskKind]Pack
	order     []board.TaskKind
	overrides map[board.TaskKind]ConcurrencyPolicy
}

// NewRegistry returns an empty mission pack registry.
func NewRegistry() *Registry {
	return &Registry{
		packs:     make(map[board.TaskKind]Pack),
		overrides: make(map[board.TaskKind]ConcurrencyPolicy),
	}
}

// Register validates and installs (or replaces) a Pack in the registry.
func (r *Registry) Register(p Pack) error {
	p.Kind = board.TaskKind(strings.ToLower(strings.TrimSpace(string(p.Kind))))
	if err := p.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.packs[p.Kind]; !exists {
		r.order = append(r.order, p.Kind)
	}
	r.packs[p.Kind] = p
	return nil
}

// Get looks up a registered pack by TaskKind.
func (r *Registry) Get(kind board.TaskKind) (Pack, bool) {
	k := board.TaskKind(strings.ToLower(strings.TrimSpace(string(kind))))
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.packs[k]
	return p, ok
}

// Resolve returns the registered pack for kind, falling back gracefully to a
// safe default pack ("workbench" for non-security custom kinds, "ctf" for ctf)
// while preserving the caller's custom Kind string on the returned copy.
func (r *Registry) Resolve(kind board.TaskKind) Pack {
	if p, ok := r.Get(kind); ok {
		return p
	}
	if kind == board.TaskCTF {
		if p, ok := r.Get(board.TaskCTF); ok {
			return p
		}
	}
	if p, ok := r.Get(board.TaskWorkbench); ok {
		if k := board.TaskKind(strings.ToLower(strings.TrimSpace(string(kind)))); k != "" {
			p.Kind = k
		}
		return p
	}
	return BuiltinWorkbenchPack()
}

// List returns every registered pack in deterministic registration order.
func (r *Registry) List() []Pack {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Pack, 0, len(r.order))
	for _, k := range r.order {
		out = append(out, r.packs[k])
	}
	return out
}

// ListLauncher returns packs visible in the interactive non-CTF task launcher.
func (r *Registry) ListLauncher() []Pack {
	all := r.List()
	out := make([]Pack, 0, len(all))
	for _, p := range all {
		if !p.LauncherHidden {
			out = append(out, p)
		}
	}
	return out
}

// EffectiveConcurrency returns the active ConcurrencyPolicy for kind, applying
// any persisted/hot-updated override on top of the pack's default.
func (r *Registry) EffectiveConcurrency(kind board.TaskKind) ConcurrencyPolicy {
	k := board.TaskKind(strings.ToLower(strings.TrimSpace(string(kind))))
	r.mu.RLock()
	defer r.mu.RUnlock()
	if ov, ok := r.overrides[k]; ok {
		return ov
	}
	if p, ok := r.packs[k]; ok {
		return p.DefaultConcurrency
	}
	if wb, ok := r.packs[board.TaskWorkbench]; ok {
		return wb.DefaultConcurrency
	}
	return BuiltinWorkbenchPack().DefaultConcurrency
}

// SetConcurrency validates and applies a runtime concurrency override for kind.
func (r *Registry) SetConcurrency(kind board.TaskKind, cfg ConcurrencyPolicy) (ConcurrencyPolicy, error) {
	k := board.TaskKind(strings.ToLower(strings.TrimSpace(string(kind))))
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.packs[k]
	if !ok {
		return ConcurrencyPolicy{}, fmt.Errorf("未注册的场景包：%q", kind)
	}
	if err := p.ValidateConcurrency(cfg); err != nil {
		return ConcurrencyPolicy{}, err
	}
	r.overrides[k] = cfg
	return cfg, nil
}

// OverridesSnapshot returns a copy of all active concurrency overrides for persistence.
func (r *Registry) OverridesSnapshot() map[string]ConcurrencyPolicy {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]ConcurrencyPolicy, len(r.overrides))
	for k, v := range r.overrides {
		out[string(k)] = v
	}
	return out
}

// LoadOverrides applies a batch of saved concurrency overrides, skipping invalid entries.
func (r *Registry) LoadOverrides(saved map[string]ConcurrencyPolicy) {
	keys := make([]string, 0, len(saved))
	for k := range saved {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = r.SetConcurrency(board.TaskKind(k), saved[k])
	}
}

// ValidateAll checks every registered pack and verifies its PolicyName exists
// in knownPolicies (when non-nil), catching misconfiguration at startup.
func (r *Registry) ValidateAll(knownPolicies map[string]bool) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.packs) == 0 {
		return fmt.Errorf("mission registry has no registered packs")
	}
	for _, k := range r.order {
		p := r.packs[k]
		if err := p.Validate(); err != nil {
			return err
		}
		if knownPolicies != nil && !knownPolicies[p.PolicyName] {
			return fmt.Errorf("mission pack %q references unknown schedule policy %q", p.Kind, p.PolicyName)
		}
	}
	return nil
}

var (
	defaultRegOnce sync.Once
	defaultReg     *Registry
)

// DefaultRegistry returns the process-wide mission registry preloaded with all
// built-in packs (workbench, workflow, pentest, audit, ctf).
func DefaultRegistry() *Registry {
	defaultRegOnce.Do(func() {
		defaultReg = NewBuiltinRegistry()
	})
	return defaultReg
}
