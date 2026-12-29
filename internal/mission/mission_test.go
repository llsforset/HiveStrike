package mission

import (
	"testing"

	"github.com/llsforset/blacklance/internal/board"
)

func TestBuiltinRegistryAndPolicyValidation(t *testing.T) {
	reg := NewBuiltinRegistry()
	packs := reg.List()
	if len(packs) < 5 {
		t.Fatalf("expected at least 5 builtin packs, got %d", len(packs))
	}
	known := map[string]bool{"workbench": true, "engagement": true, "ctf": true}
	if err := reg.ValidateAll(known); err != nil {
		t.Fatalf("ValidateAll with known policies failed: %v", err)
	}
	if err := reg.ValidateAll(map[string]bool{"ctf": true}); err == nil {
		t.Fatalf("expected ValidateAll to fail when workbench/engagement policies are missing")
	}

	// Custom slug preserves its kind while inheriting safe workbench defaults.
	custom := reg.Resolve(board.TaskKind("contract-review"))
	if custom.Kind != board.TaskKind("contract-review") {
		t.Fatalf("expected custom slug preserved, got %q", custom.Kind)
	}
	if custom.PolicyName != "workbench" || !custom.EnableDeliverables || !custom.PreserveOriginals {
		t.Fatalf("custom slug should inherit workbench safety defaults, got %+v", custom)
	}

	// CTF pack stays hidden from interactive non-CTF launcher.
	for _, p := range reg.ListLauncher() {
		if p.Kind == board.TaskCTF {
			t.Fatalf("ctf pack must remain LauncherHidden=true")
		}
	}
}

func TestConcurrencyValidationAndOverridesRoundTrip(t *testing.T) {
	reg := NewBuiltinRegistry()

	// single_writer_copy_on_write must reject max_writers_per_task > 1.
	bad := ConcurrencyPolicy{
		MaxOperatorsPerTask: 6,
		MaxWritersPerTask:   2,
		MaxConcurrentTasks:  2,
		WritePolicy:         board.WritePolicySingleWriter,
		SliceMode:           SliceEscalatingRounds,
		MaxTaskDurationMin:  120,
	}
	if _, err := reg.SetConcurrency(board.TaskWorkbench, bad); err == nil {
		t.Fatalf("expected single_writer_copy_on_write with max_writers=2 to be rejected")
	}

	// Valid hot override succeeds and round-trips through OverridesSnapshot / LoadOverrides.
	good := ConcurrencyPolicy{
		MaxOperatorsPerTask: 5,
		MaxWritersPerTask:   1,
		MaxConcurrentTasks:  3,
		GlobalOperatorCap:   10,
		WritePolicy:         board.WritePolicySingleWriter,
		SliceMode:           SliceEscalatingRounds,
		MaxTaskDurationMin:  180,
	}
	if _, err := reg.SetConcurrency(board.TaskWorkbench, good); err != nil {
		t.Fatalf("valid workbench concurrency rejected: %v", err)
	}
	if got := reg.EffectiveConcurrency(board.TaskWorkbench); got.MaxOperatorsPerTask != 5 || got.MaxConcurrentTasks != 3 {
		t.Fatalf("effective concurrency mismatch: %+v", got)
	}

	snap := reg.OverridesSnapshot()
	reg2 := NewBuiltinRegistry()
	reg2.LoadOverrides(snap)
	if got := reg2.EffectiveConcurrency(board.TaskWorkbench); got.MaxOperatorsPerTask != 5 || got.MaxTaskDurationMin != 180 {
		t.Fatalf("reloaded concurrency mismatch: %+v", got)
	}
}
