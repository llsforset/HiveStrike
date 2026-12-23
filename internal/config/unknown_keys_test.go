package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A setting the engine does not know is refused when the file is read. It used
// to be passed over in silence: a key spelled another way (thinking for
// thinking_type) left the setting at its default while the run looked as if
// it had been made, and three real runs were spent on the first real range
// before that was found.
func TestASettingTheEngineDoesNotKnowIsRefused(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	for _, tc := range []struct {
		name string
		yaml string
		key  string
	}{
		{"at the top", "bee_budget_scales: 2\n", "bee_budget_scales"},
		{"in a profile", "models:\n  - id: a\n    tier: fast\n    model: m\n    thinking: disabled\n", "thinking"},
		{"in the range's settings", "tsecbench:\n  onlyy: [a-05]\n", "onlyy"},
		{"in the features", "features:\n  board_read: true\n", "board_read"},
		{"a misspelled budget", "challenge_budgt: 30m\n", "challenge_budgt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err == nil {
				t.Fatalf("the file was read although it holds %q the engine does not know: %+v", tc.key, cfg)
			}
			if !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("the error does not name the unknown key %q: %v", tc.key, err)
			}
		})
	}
}

// Every key of the example file is one the engine knows: the example is what
// a run's file is copied from, and an unknown key there would be refused in
// every copy.
func TestEveryKeyOfTheExampleIsKnown(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	if _, err := Load(examplePath()); err != nil {
		t.Fatalf("the example file does not load: %v", err)
	}
}

func TestTSecBenchConfigLoadsWithStigmergyDefaults(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("BENCHMARK_BASE_URL", "http://127.0.0.1:19999")
	t.Setenv("BENCHMARK_TOKEN", "tok")
	t.Setenv("HIVESTRIKE_MODEL_KEY", "key")
	path := filepath.Join("..", "..", "config.tsecbench.yaml")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("config.tsecbench.yaml failed to load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config.tsecbench.yaml failed validation: %v", err)
	}
	if !cfg.Features.Stigmergy || cfg.Features.Rebuttals || cfg.Features.Disputes || cfg.MaxNotes != 3 {
		t.Fatalf("unexpected v8.5 stigmergy settings in config.tsecbench.yaml: features=%+v max_notes=%d", cfg.Features, cfg.MaxNotes)
	}
}

// The three budget settings and the thinking switch are read under the names
// the documents give them.
func TestTheBudgetsAndTheThinkingSwitchAreReadUnderTheirNames(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	path := filepath.Join(t.TempDir(), "config.yaml")
	text := "bee_budget_scale: 3\nchallenge_budget: 90m\nplan_timeout: 240s\nbee_history_room: 18000\n" +
		"models:\n  - id: a\n    tier: fast\n    model: m\n    thinking_type: disabled\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if cfg.BeeBudgetScale != 3 || cfg.ChallengeBudget != 90*time.Minute || cfg.PlanTimeout != 240*time.Second || cfg.BeeHistoryRoom != 18000 {
		t.Fatalf("the budgets are not read under their names: scale=%v budget=%v plan=%v history room=%v", cfg.BeeBudgetScale, cfg.ChallengeBudget, cfg.PlanTimeout, cfg.BeeHistoryRoom)
	}
	if len(cfg.Models) != 1 || cfg.Models[0].ThinkingType != "disabled" {
		t.Fatalf("the thinking switch is not read under its name: %+v", cfg.Models)
	}
}

// The room a bee's request has is filled in with the default when it was left
// out, and a value that cannot work is refused and named.
func TestTheHistoryRoomHasADefaultAndRefusesWhatCannotWork(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	write := func(text string) string {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	models := "models:\n  - id: a\n    tier: fast\n    model: m\n"
	cfg, err := Load(write(models))
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if cfg.BeeHistoryRoom != 48000 {
		t.Fatalf("a file that names no room gives a bee a room of %d, not 48000", cfg.BeeHistoryRoom)
	}
	cfg, err = Load(write("bee_history_room: 0\n" + models))
	if err != nil {
		t.Fatalf("a room of 0 means the default and was refused: %v", err)
	}
	if cfg.BeeHistoryRoom != 48000 {
		t.Fatalf("a room of 0 means the default, got %d", cfg.BeeHistoryRoom)
	}
	// What cannot work is refused by the check the engine runs before it
	// starts, as -check does.
	for text, want := range map[string]string{
		"bee_history_room: -1\n" + models:   "must not be negative",
		"bee_history_room: 1000\n" + models: "must be at least 2000",
	} {
		cfg, err := Load(write(text))
		if err == nil {
			err = cfg.Validate()
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q was not refused with %q: %v", strings.SplitN(text, "\n", 2)[0], want, err)
		}
	}
}

// The dead-method check of the command fence is on unless the file turns it
// off. The user asked on 2026-12-16 that it be on by default. It is a
// refusal on the text of a command, so the file can still turn it off.
func TestTheDeadMethodCheckIsOnUnlessTheFileTurnsItOff(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	models := "models:\n  - id: a\n    tier: fast\n    model: m\n"
	write := func(text string) string {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cfg, err := Load(write(models))
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if !cfg.Features.DeadMethodGuard {
		t.Fatal("a file that says nothing of the dead-method check leaves it on")
	}
	// The file turns it off under its name, as it turns any switch off.
	cfg, err = Load(write("features:\n  deadmethodguard: false\n" + models))
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if cfg.Features.DeadMethodGuard {
		t.Fatal("the dead-method check is not turned off under its name")
	}
	cfg, err = Load(write("features:\n  deadmethodguard: true\n" + models))
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if !cfg.Features.DeadMethodGuard {
		t.Fatal("the dead-method check is not read under its name")
	}
}

// The token caps are insurance, and generous. The second real run spent
// about seven and a half million tokens on one challenge and solved nothing.
// The user raised the caps on 2026-12-16: a challenge is allowed five
// hundred million and a run five thousand million before the engine stops
// and says so. Each is a setting, and a value that cannot work is refused
// and named.
func TestTheTokenCapsHaveGenerousDefaultsAndRefuseWhatCannotWork(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	write := func(text string) string {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	models := "models:\n  - id: a\n    tier: fast\n    model: m\n"
	cfg, err := Load(write(models))
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if cfg.ChallengeTokenCap != 500_000_000 || cfg.RunTokenCap != 5_000_000_000 {
		t.Fatalf("a file that names no caps gives a challenge %d and a run %d, not 500,000,000 and 5,000,000,000", cfg.ChallengeTokenCap, cfg.RunTokenCap)
	}
	cfg, err = Load(write("challenge_token_cap: 8000000\nrun_token_cap: 25000000\n" + models))
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if cfg.ChallengeTokenCap != 8_000_000 || cfg.RunTokenCap != 25_000_000 {
		t.Fatalf("the caps are not read under their names: challenge %d run %d", cfg.ChallengeTokenCap, cfg.RunTokenCap)
	}
	// What cannot work is refused by the check the engine runs before it
	// starts, as -check does, and the setting is named.
	for text, want := range map[string]string{
		"challenge_token_cap: -5\n" + models:     "challenge_token_cap must not be negative",
		"challenge_token_cap: 999999\n" + models: "challenge_token_cap must be at least",
		"run_token_cap: 9999999\n" + models:      "run_token_cap must be at least",
		// One challenge allowed more than the whole run. Both are written, so
		// that the case does not depend on what the default of a run is.
		"challenge_token_cap: 6000000000\nrun_token_cap: 5000000000\n" + models: "challenge_token_cap must not be more than run_token_cap",
	} {
		cfg, err := Load(write(text))
		if err == nil {
			err = cfg.Validate()
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q was not refused with %q: %v", strings.SplitN(text, "\n", 2)[0], want, err)
		}
	}
}

// An operator's hint for a challenge can be given to the engine before it
// starts, as a file per challenge. Without this the only way was the
// management page, after the engine had started — and the queen sends the
// scout one second after that, so the first bee always left without it.
func TestAnOperatorsHintIsReadFromAFilePerChallenge(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	dir := t.TempDir()
	hint := filepath.Join(dir, "hint-a05.json")
	if err := os.WriteFile(hint, []byte("a hint written before the run"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	text := "operator_hints:\n  a-05: " + hint + "\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the file was refused: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a hint whose file is there is refused: %v", err)
	}
	if got := cfg.OperatorHints["a-05"]; got != hint {
		t.Fatalf("the hint of a-05 is not read under its name: %q", got)
	}
	// A hint file that is not there is a mistake to refuse, and the challenge
	// is named.
	cfg.OperatorHints["a-06"] = filepath.Join(dir, "missing.json")
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "a-06") || !strings.Contains(err.Error(), "operator_hints") {
		t.Fatalf("a hint file that is not there is not refused with the challenge named: %v", err)
	}
}
