package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Which range the engine talks to is one setting, `target`, that the command
// line may override. Every range's address and token come from the
// environment the platform issued them in.

// The four names a range may be given. An empty one is "not chosen": the
// engine then behaves as it did before the setting existed, so a YAML
// written then still loads.
func TestTargetNamesAndDefault(t *testing.T) {
	if TargetTSecBench != "tsecbench" || TargetAliCTF != "alictf" || TargetManual != "manual" || TargetLocal != "local" {
		t.Fatalf("the names of the ranges: %q %q %q %q", TargetTSecBench, TargetAliCTF, TargetManual, TargetLocal)
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Target != "" {
		t.Fatalf("without a choice the target is unset, got %q", cfg.Target)
	}
	if cfg.TaskDeadline != 6*time.Hour {
		t.Fatalf("a scoring task is written as six hours unless the YAML says otherwise, got %s", cfg.TaskDeadline)
	}
}

// The TSecBench platform issues BENCHMARK_BASE_URL and BENCHMARK_TOKEN when
// a task is created; the engine reads them under their own names.
func TestTSecBenchComesFromItsOwnEnvironment(t *testing.T) {
	t.Setenv("BENCHMARK_BASE_URL", "https://tsec.example/api")
	t.Setenv("BENCHMARK_TOKEN", "00000000-0000-4000-8000-000000000001")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BenchmarkBaseURL != "https://tsec.example/api" || cfg.BenchmarkToken != "00000000-0000-4000-8000-000000000001" {
		t.Fatalf("the benchmark address and token: %q %q", cfg.BenchmarkBaseURL, cfg.BenchmarkToken)
	}
	if cfg.TokenInFile {
		t.Fatal("a token read from the environment is not in the file")
	}
	// The competition's settings are a different range's and stay apart.
	if cfg.ArenaBaseURL != "" || cfg.ArenaToken != "" {
		t.Fatalf("the competition's settings must not be touched: %q %q", cfg.ArenaBaseURL, cfg.ArenaToken)
	}
}

// A token written into the YAML puts it into the file, whoever can read it.
func TestATSecBenchTokenInTheYAMLIsInTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("BENCHMARK_TOKEN", "")
	body := "target: tsecbench\nbenchmark_token: from-file\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.Target != "tsecbench" || cfg.BenchmarkToken != "from-file" || !cfg.TokenInFile {
		t.Fatalf("token=%q in_file=%v target=%q err=%v", cfg.BenchmarkToken, cfg.TokenInFile, cfg.Target, err)
	}
	// The environment wins over the file for which token is used. The file
	// still holds a token, so it is still a file the operators must not read:
	// which token the engine uses is one question, and what a operator can read
	// is another.
	t.Setenv("BENCHMARK_TOKEN", "from-env")
	cfg, err = Load(path)
	if err != nil || cfg.BenchmarkToken != "from-env" || !cfg.TokenInFile {
		t.Fatalf("token=%q in_file=%v err=%v: the environment decides the token, and the file still holds one", cfg.BenchmarkToken, cfg.TokenInFile, err)
	}
	// With the token out of the file, the file is no secret any more.
	if err := os.WriteFile(path, []byte("target: tsecbench\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.BenchmarkToken != "from-env" || cfg.TokenInFile {
		t.Fatalf("token=%q in_file=%v err=%v: a token that is only in the environment is not in the file", cfg.BenchmarkToken, cfg.TokenInFile, err)
	}
}

// The task's time limit is the platform's to set; the YAML says how long.
func TestTaskDeadlineIsConfigurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	if err := os.WriteFile(path, []byte("task_deadline: 90m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.TaskDeadline != 90*time.Minute {
		t.Fatalf("task_deadline = %s, err %v", cfg.TaskDeadline, err)
	}
	if err := os.WriteFile(path, []byte("task_deadline: 0s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.TaskDeadline != 6*time.Hour {
		t.Fatalf("a zero limit is no limit and falls back to the default, got %s err %v", cfg.TaskDeadline, err)
	}
}

// How long the commander's plan may be is the operator's to set: a thinking
// model's reasoning counts toward it, and a number too small cuts every plan
// off. Left out, it is the commander's default.
func TestPlanMaxTokensIsConfigurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	if err := os.WriteFile(path, []byte("plan_max_tokens: 16384\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.PlanMaxTokens != 16384 {
		t.Fatalf("plan_max_tokens = %d, err %v", cfg.PlanMaxTokens, err)
	}
	if err := os.WriteFile(path, []byte("plan_max_tokens: -1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// The load reads the file; Validate is what refuses what cannot run.
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "plan_max_tokens must not be negative") {
		t.Fatalf("a negative plan_max_tokens is refused and the reason names it: %v", err)
	}
}

// The TSecBench block. A hint costs score, and the platform does not say how
// much until the hint is read. So the default is to read one only as a last
// resort: late in the task, for a challenge that has no flag at all. Reading
// hints can be switched off entirely. A damaged target is started again at
// most twice.
func TestTSecBenchDefaults(t *testing.T) {
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TSecBench.Hints != HintsLastResort || cfg.TSecBench.ResetsPerChallenge != 2 {
		t.Fatalf("defaults: %+v", cfg.TSecBench)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("tsecbench:\n  hints: never\n  resets_per_challenge: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.TSecBench.Hints != HintsNever || cfg.TSecBench.ResetsPerChallenge != 0 {
		t.Fatalf("from the YAML: %+v err %v", cfg.TSecBench, err)
	}
}

// Validate refuses what cannot run: a range nobody knows, a limit that is
// negative, a hint setting that is not one of the two, a negative number of
// resets. A manual range needs its scope file: without one there is no task.
func TestValidateRefusesWhatCannotRunAboutRanges(t *testing.T) {
	fine := TSecBenchSettings{Hints: HintsNever, ResetsPerChallenge: 2}
	for name, cfg := range map[string]*Config{
		"unknown range":        {Target: "ctf365", TSecBench: fine},
		"negative limit":       {TaskDeadline: -time.Hour, TSecBench: fine},
		"unknown hint setting": {TSecBench: TSecBenchSettings{Hints: "always", ResetsPerChallenge: 2}},
		"negative resets":      {TSecBench: TSecBenchSettings{Hints: HintsNever, ResetsPerChallenge: -1}},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s must be refused", name)
		}
	}
	plain := &Config{TSecBench: fine}
	if err := plain.Validate(); err != nil {
		t.Fatalf("a configuration with no range chosen is fine: %v", err)
	}
	manual := *plain
	manual.Target = TargetManual
	if err := manual.Validate(); err == nil {
		t.Fatal("a manual range without a scope file must be refused")
	}
	manual.Manual.ScopeFile = "/app/scope.yaml"
	if err := manual.Validate(); err != nil {
		t.Fatalf("a manual range with a scope file is fine: %v", err)
	}
}

// What is legal but costs: a range chosen whose address was never set.
func TestWarningsNameARangeWithoutItsAddress(t *testing.T) {
	t.Setenv("BENCHMARK_BASE_URL", "")
	t.Setenv("BENCHMARK_TOKEN", "")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("LLM_GATEWAY_URL", "http://127.0.0.1:9000/v1")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.Target = TargetTSecBench
	var said bool
	for _, w := range cfg.Warnings() {
		if strings.Contains(w, "BENCHMARK_BASE_URL") {
			said = true
		}
	}
	if !said {
		t.Fatalf("a TSecBench target without its address must be named in the warnings: %v", cfg.Warnings())
	}
}

// The capture path submits a flag that was merely seen in a tool output. On
// a range where a wrong submission costs score, a guess costs score: there
// the path is off unless the YAML or the environment says otherwise. The
// operator's own submission through submit_flag is untouched by this, and is
// the only way a flag goes to such a range.
func TestTheCapturePathIsOffByDefaultWhereAWrongFlagCosts(t *testing.T) {
	penalises := true
	// Not chosen in the YAML: off on a range that penalises, on elsewhere.
	var cfg Config
	if cfg.CapturePath(penalises) {
		t.Fatal("on a range where a wrong flag costs score, the capture path is off unless it is chosen")
	}
	if !cfg.CapturePath(!penalises) {
		t.Fatal("on a range that does not penalise, the capture path is on as it always was")
	}
	// Chosen in the YAML: what was chosen goes, on both kinds of range.
	on, off := true, false
	cfg.AutoSubmitFlags = &on
	if !cfg.CapturePath(penalises) || !cfg.CapturePath(!penalises) {
		t.Fatal("the YAML says on: the path is on")
	}
	cfg.AutoSubmitFlags = &off
	if cfg.CapturePath(penalises) || cfg.CapturePath(!penalises) {
		t.Fatal("the YAML says off: the path is off")
	}
}

// The environment switch is a choice too, for a run that sets no YAML.
func TestTheEnvironmentSwitchIsAChoiceForTheCapturePath(t *testing.T) {
	t.Setenv("BLACKLANCE_NO_AUTOSUBMIT", "1")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("BENCHMARK_BASE_URL", "")
	t.Setenv("BENCHMARK_TOKEN", "")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CapturePath(true) || cfg.CapturePath(false) {
		t.Fatal("BLACKLANCE_NO_AUTOSUBMIT turns the capture path off, on every range")
	}
}

// The TSecBench document does not say what a flag looks like. The engine
// finds flags by flag_regex, and a flag of another shape is neither found
// nor covered on a page. So a TSecBench run on the default shape is warned:
// what the document leaves open cannot be assumed for a scoring task.
func TestATSecBenchRunIsToldToConfirmTheShapeOfAFlag(t *testing.T) {
	t.Setenv("BENCHMARK_BASE_URL", "https://tsec.example/api")
	t.Setenv("BENCHMARK_TOKEN", "00000000-0000-4000-8000-000000000002")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.Target = TargetTSecBench
	var said bool
	for _, w := range cfg.Warnings() {
		if strings.Contains(w, "flag_regex") {
			said = true
		}
	}
	if !said {
		t.Fatalf("a TSecBench run on the default flag shape must be told to confirm it, warnings: %v", cfg.Warnings())
	}
	// A shape of its own was chosen: the operator has thought about it.
	cfg.FlagRegex = `[A-F0-9]{32}`
	said = false
	for _, w := range cfg.Warnings() {
		if strings.Contains(w, "flag_regex") {
			said = true
		}
	}
	if said {
		t.Fatalf("a chosen flag shape needs no warning, warnings: %v", cfg.Warnings())
	}
	// Another range: nothing is said about flags by this rule.
	cfg.FlagRegex = DefaultFlagRegex
	cfg.Target = TargetAliCTF
	for _, w := range cfg.Warnings() {
		if strings.Contains(w, "flag_regex") {
			t.Fatalf("the rule is the TSecBench range's, warnings: %v", cfg.Warnings())
		}
	}
}

// The budgets of a challenge, of its operators and of the commander's planning call
// are the configuration's to set. Each is read from the YAML, and each
// refuses what cannot run. The defaults are written out here, and a test in
// the packages that use them holds them to the same numbers.
func TestTheBudgetsAreConfigurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("BLACKLANCE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Left out: the defaults.
	write("data_dir: /tmp/x\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OperatorBudgetScale != 2 || cfg.ChallengeBudget != 60*time.Minute || cfg.PlanTimeout != 180*time.Second {
		t.Fatalf("the defaults are a operator budget scale of 2, a challenge budget of 60m and a plan timeout of 180s, got %v, %s, %s", cfg.OperatorBudgetScale, cfg.ChallengeBudget, cfg.PlanTimeout)
	}
	// Chosen: what the YAML says.
	write("data_dir: /tmp/x\noperator_budget_scale: 3\nchallenge_budget: 2h\nplan_timeout: 4m\n")
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a chosen budget is accepted: %v", err)
	}
	if cfg.OperatorBudgetScale != 3 || cfg.ChallengeBudget != 2*time.Hour || cfg.PlanTimeout != 4*time.Minute {
		t.Fatalf("the chosen budgets are read: scale %v, challenge %s, plan %s", cfg.OperatorBudgetScale, cfg.ChallengeBudget, cfg.PlanTimeout)
	}
	// Smaller than the default is a choice too.
	write("data_dir: /tmp/x\noperator_budget_scale: 0.5\nchallenge_budget: 30m\nplan_timeout: 40s\n")
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a budget smaller than the default is accepted: %v", err)
	}
	// What cannot run is refused, and the reason names the setting.
	for text, want := range map[string]string{
		"operator_budget_scale: -1\n":    "operator_budget_scale must not be negative",
		"operator_budget_scale: 0.001\n": "operator_budget_scale must be at least 0.01",
		"challenge_budget: -5m\n":        "challenge_budget must not be negative",
		"challenge_budget: 2m\n":         "challenge_budget must be at least 3m",
		"plan_timeout: -1s\n":            "plan_timeout must not be negative",
	} {
		write("data_dir: /tmp/x\n" + text)
		cfg, err = Load(path)
		if err != nil {
			t.Fatalf("%s: the file is read, err %v", text, err)
		}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q is refused and the reason names it; want it to hold %q, got %v", text, want, err)
		}
	}
	// Zero is the default, not a mistake: it is how a YAML says nothing.
	write("data_dir: /tmp/x\noperator_budget_scale: 0\nchallenge_budget: 0s\nplan_timeout: 0s\n")
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("zero means the default and is accepted: %v", err)
	}
}
