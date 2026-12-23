package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadFromEnvAndDefaults(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("LLM_GATEWAY_URL", "http://127.0.0.1:9000/v1")
	t.Setenv("ARENA_BASE_URL", "http://127.0.0.1:8080")
	t.Setenv("HIVESTRIKE_MAX_CONCURRENT_CHALLENGES", "4")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.MaxConcurrentChallenges != 4 {
		t.Fatalf("want 4, got %d", cfg.MaxConcurrentChallenges)
	}
	if cfg.MaxBeesPerChallenge != 3 {
		t.Fatalf("want default 3 bees per challenge, got %d", cfg.MaxBeesPerChallenge)
	}
	if cfg.ProxyListenAddr == "" {
		t.Fatalf("expected non-empty default ProxyListenAddr")
	}
	// Loading has no side effects: the data directory is created when the
	// engine is wired, after the command line had its say.
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatalf("Load must not create the data directory, stat err=%v", err)
	}
	if cfg.LLMGatewayURL != "http://127.0.0.1:9000/v1" {
		t.Fatalf("gateway url not loaded: %q", cfg.LLMGatewayURL)
	}
	if cfg.MaxScoutConcurrency != 6 {
		t.Fatalf("want default 6 scouts, got %d", cfg.MaxScoutConcurrency)
	}
	if cfg.FlagRegex == "" {
		t.Fatalf("expected default flag regex")
	}
}

func TestLoadExampleYAMLDuration(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	cfg, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatalf("Load example: %v", err)
	}
	if cfg.DailyRunDuration != 8*time.Hour {
		t.Fatalf("duration = %s", cfg.DailyRunDuration)
	}
	if cfg.MaxScoutConcurrency != 6 {
		t.Fatalf("scouts = %d", cfg.MaxScoutConcurrency)
	}
	if !cfg.Features.RTK || !cfg.Features.FastPath {
		t.Fatalf("example features should stay enabled: %+v", cfg.Features)
	}
}

func TestDisableFeaturesFromEnv(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "rtk,fastpath")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.RTK || cfg.Features.FastPath {
		t.Fatalf("expected rtk and fastpath disabled: %+v", cfg.Features)
	}
	if !cfg.Features.Observer || !cfg.Features.DeadEnds || !cfg.Features.Arsenal {
		t.Fatalf("other features should stay on: %+v", cfg.Features)
	}
	if !cfg.Features.BoardRead || !cfg.Features.ClaimOrder {
		t.Fatalf("boardread and claimorder are on unless they are named: %+v", cfg.Features)
	}
}

// Each switch of the proposal is named in HIVESTRIKE_DISABLE, so that a run
// can be made without it and compared with one that has it.
func TestTheSwitchesOfTheProposalAreNamed(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "boardread,claimorder")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.BoardRead || cfg.Features.ClaimOrder {
		t.Fatalf("boardread and claimorder should be disabled: %+v", cfg.Features)
	}
	if !cfg.Features.Observer || !cfg.Features.RTK || !cfg.Features.Autonomy {
		t.Fatalf("the other features stay on: %+v", cfg.Features)
	}
}

// The autonomy switch is named like the others, and it is on unless it is
// switched off.
func TestTheAutonomySwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "AUTONOMY")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.Autonomy || !cfg.Features.ClaimOrder {
		t.Fatalf("autonomy is off by its name and the others stay on: %+v", cfg.Features)
	}
}

func TestDefaultsCoverTheNewFields(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BeeUser != "bee" || cfg.MCPDir != "/app/mcp" || cfg.ArenaSyncInterval != 30*time.Second || cfg.TickInterval != 5*time.Second {
		t.Fatalf("defaults: bee=%q mcp=%q sync=%s tick=%s", cfg.BeeUser, cfg.MCPDir, cfg.ArenaSyncInterval, cfg.TickInterval)
	}
	if !cfg.AutoSubmit() {
		t.Fatal("the capture path is on by default")
	}
	t.Setenv("HIVESTRIKE_NO_AUTOSUBMIT", "1")
	off, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if off.AutoSubmit() {
		t.Fatal("HIVESTRIKE_NO_AUTOSUBMIT must turn the capture path off")
	}
}

func TestValidateAndWarnings(t *testing.T) {
	cfg := &Config{}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("no profile is valid for a scripted run: %v", err)
	}
	warnings := cfg.Warnings()
	if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, "\n"), "no model profile") {
		t.Fatalf("a missing model must be warned about: %v", warnings)
	}

	cfg = &Config{ArenaBaseURL: "http://arena:8080", Models: []ModelProfile{
		{ID: "fast", Tier: "fast", Model: "m", BaseURL: "http://gw:9000/v1", ContextWindow: 32000, InputCostPer1M: 1, OutputCostPer1M: 2,
			MaxTokens: 8192, ThinkingType: "disabled"},
		{ID: "fast", Tier: "code", Model: "m"},
	}}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "id fast is used twice") {
		t.Fatalf("a duplicated id must be refused, got %v", err)
	}
	cfg.Models[1].ID = "code"
	cfg.Models[1].Tier = "later"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), `tier later, want fast, code or reason`) {
		t.Fatalf("an unknown tier must be refused, got %v", err)
	}
	cfg.Models[1].Tier = "code"
	on := true
	cfg.Models[1].EnableThinking, cfg.Models[1].ThinkingType = &on, "enabled"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "both thinking_type and enable_thinking") {
		t.Fatalf("two thinking switches must be refused, got %v", err)
	}
	cfg.Models[1].EnableThinking, cfg.Models[1].ThinkingType = nil, ""
	cfg.Models[1].Tier = "code"
	cfg.Models[1].Model = ""
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "code has no model") {
		t.Fatalf("a profile without a model must be refused, got %v", err)
	}
	cfg.Models[1].Model = "m2"
	cfg.Models[1].APIKeyEnv = "HIVESTRIKE_TEST_KEY_UNSET"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a missing key is a warning and not a refusal: %v", err)
	}
	joined := strings.Join(cfg.Warnings(), "\n")
	for _, want := range []string{"HIVESTRIKE_TEST_KEY_UNSET is empty", "code: no price configured"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warning %q missing from %v", want, cfg.Warnings())
		}
	}
	for _, w := range cfg.Warnings() {
		if strings.Contains(w, "profile fast:") {
			t.Fatalf("the complete profile must produce no warning, got %q", w)
		}
	}
	if !strings.Contains(joined, "code: no context_window") {
		t.Fatalf("a missing window must be warned about: %v", cfg.Warnings())
	}
}

// Reasoning counts as output on most gateways, and many think unless told not
// to. A profile that may think needs room for it, or its answers are cut off.
func TestThinkingProfileNeedsRoomForItsReasoning(t *testing.T) {
	off, on := false, true
	for _, tc := range []struct {
		name    string
		profile ModelProfile
		warned  bool
	}{
		{"thinking on, 32768", ModelProfile{ThinkingType: "enabled", MaxTokens: 32768}, false},
		{"thinking on, 4096", ModelProfile{ThinkingType: "enabled", MaxTokens: 4096}, true},
		{"switch unset, max_tokens unset", ModelProfile{}, true},
		{"switch unset, 8192", ModelProfile{MaxTokens: 8192}, false},
		{"thinking_type disabled, max_tokens unset", ModelProfile{ThinkingType: "disabled"}, false},
		{"enable_thinking false, max_tokens unset", ModelProfile{EnableThinking: &off}, false},
		{"enable_thinking true, 2048", ModelProfile{EnableThinking: &on, MaxTokens: 2048}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{ArenaBaseURL: "http://arena:8080", Models: []ModelProfile{tc.profile}}
			var warned bool
			for _, w := range cfg.Warnings() {
				if strings.Contains(w, "thinking is not switched off") {
					warned = true
				}
			}
			if warned != tc.warned {
				t.Fatalf("warned=%v, want %v: %v", warned, tc.warned, cfg.Warnings())
			}
		})
	}
}

// Whether the token sits in the file decides who must be kept away from it.
func TestTokenInFileKnowsWhereTheTokenCameFrom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("ARENA_TOKEN", "")
	if err := os.WriteFile(path, []byte("arena_token: from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.ArenaToken != "from-file" || !cfg.TokenInFile {
		t.Fatalf("a token in the YAML is in the file: token=%q in_file=%v err=%v", cfg.ArenaToken, cfg.TokenInFile, err)
	}
	t.Setenv("ARENA_TOKEN", "from-env")
	if err := os.WriteFile(path, []byte("data_dir: /tmp/hivestrike\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.ArenaToken != "from-env" || cfg.TokenInFile {
		t.Fatalf("a token from the environment is not in the file: token=%q in_file=%v err=%v", cfg.ArenaToken, cfg.TokenInFile, err)
	}
}

// How many notes a bee may post in one run is the YAML's to set. Left out, or
// written below one, it is the default; and the rebuttal switch is named in
// HIVESTRIKE_DISABLE like the others.
func TestHowManyNotesABeeMayPostIsReadFromTheYAML(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("max_notes: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.MaxNotes != 2 || !cfg.Features.Rebuttals {
		t.Fatalf("max_notes is read from the YAML and rebuttals are on: notes=%d rebuttals=%v err=%v", cfg.MaxNotes, cfg.Features.Rebuttals, err)
	}
	for _, text := range []string{"max_notes: 0\n", "max_notes: -3\n", ""} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err = Load(path)
		// Ten: written as it is meant, not read from the code.
		if err != nil || cfg.MaxNotes != 10 {
			t.Fatalf("%q: the limit falls back to the default of 10, got %d (%v)", text, cfg.MaxNotes, err)
		}
	}
	t.Setenv("HIVESTRIKE_DISABLE", "rebuttals")
	if err := os.WriteFile(path, []byte("max_notes: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.Features.Rebuttals || !cfg.Features.ClaimOrder {
		t.Fatalf("rebuttals are switched off by name and the others stay on: %+v %v", cfg.Features, err)
	}
}

// The bounty switch is named like the others, is on unless it is switched
// off, and switching it off leaves the others alone.
func TestTheBountySwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "BOUNTIES")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.Bounties || !cfg.Features.Verification || !cfg.Features.RequestBees {
		t.Fatalf("bounties is off by its name and the others stay on: %+v", cfg.Features)
	}
	t.Setenv("HIVESTRIKE_DISABLE", "")
	on, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.Bounties {
		t.Fatalf("bounties is on unless it is switched off: %+v", on.Features)
	}
}

// The votes switch is named like the others, is on unless it is switched
// off, and switching it off leaves the others alone.
func TestTheVotesSwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "VOTES")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.Votes || !cfg.Features.Bounties || !cfg.Features.Verification {
		t.Fatalf("votes is off by its name and the others stay on: %+v", cfg.Features)
	}
	t.Setenv("HIVESTRIKE_DISABLE", "")
	on, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.Votes {
		t.Fatalf("votes is on unless it is switched off: %+v", on.Features)
	}
}

// The disputes switch is named like the others, is on unless it is switched
// off, and switching it off leaves the others alone.
func TestTheDisputesSwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "DISPUTES")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.Disputes || !cfg.Features.Votes {
		t.Fatalf("disputes is off by its name and the others stay on: %+v", cfg.Features)
	}
	t.Setenv("HIVESTRIKE_DISABLE", "")
	on, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.Disputes {
		t.Fatalf("disputes is on unless it is switched off: %+v", on.Features)
	}
}

// The difficulty switch is named like the others, is on unless it is switched
// off, and switching it off leaves the others alone.
func TestTheDifficultySwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "DIFFICULTY")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.Difficulty || !cfg.Features.Disputes {
		t.Fatalf("difficulty is off by its name and the others stay on: %+v", cfg.Features)
	}
	t.Setenv("HIVESTRIKE_DISABLE", "")
	on, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.Difficulty {
		t.Fatalf("difficulty is on unless it is switched off: %+v", on.Features)
	}
}

// The dead-method check is named like the others, is on unless it is switched
// off, and switching it off leaves the others alone.
func TestTheDeadMethodCheckIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "DEADMETHODGUARD")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.DeadMethodGuard || !cfg.Features.DeadEnds {
		t.Fatalf("the dead-method check is off by its name and the others stay on: %+v", cfg.Features)
	}
	t.Setenv("HIVESTRIKE_DISABLE", "")
	on, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.DeadMethodGuard {
		t.Fatalf("the dead-method check is on unless it is switched off: %+v", on.Features)
	}
}

// The council switch is named like the others, is on unless it is switched
// off, and switching it off leaves the others alone.
func TestTheCouncilSwitchIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("HIVESTRIKE_DISABLE", "COUNCIL")
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Features.Council || !cfg.Features.Disputes || !cfg.Features.Verification {
		t.Fatalf("council is off by its name and the others stay on: %+v", cfg.Features)
	}
	t.Setenv("HIVESTRIKE_DISABLE", "")
	on, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.Council {
		t.Fatalf("council is on unless it is switched off: %+v", on.Features)
	}
	// And it is read from the file, like the others.
	file := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(file, []byte("features:\n  council: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	off, err := Load(file)
	if err != nil {
		t.Fatalf("load a file that turns the council off: %v", err)
	}
	if off.Features.Council || !off.Features.Votes {
		t.Fatalf("the file turns the council off and leaves the others on: %+v", off.Features)
	}
}

func TestDualModeEnvOverrides(t *testing.T) {
	t.Setenv("HIVESTRIKE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("LLM_GATEWAY_URL", "")
	t.Setenv("HIVESTRIKE_CHALLENGES", "")
	t.Setenv("HIVESTRIKE_CHALLENGE_BUDGET", "")

	// 1. Unified repo config loads hosted defaults from llm_gateway_url.
	hosted, err := Load("../../config.tsecbench.yaml")
	if err != nil {
		t.Fatalf("load config.tsecbench.yaml: %v", err)
	}
	if err := hosted.Validate(); err != nil {
		t.Fatalf("validate config.tsecbench.yaml: %v", err)
	}
	if hosted.TokenInFile {
		t.Fatal("config.tsecbench.yaml must not contain any secret token")
	}
	if len(hosted.Models) != 3 {
		t.Fatalf("want 3 model profiles, got %d", len(hosted.Models))
	}
	for _, m := range hosted.Models {
		if m.BaseURL != "http://modelservice.jdcloud.com.tsecbench.gw/v1" {
			t.Fatalf("hosted profile %s base_url=%q", m.ID, m.BaseURL)
		}
	}
	if hosted.ChallengeBudget != 24*time.Minute || len(hosted.ChallengeAllowlist) != 0 {
		t.Fatalf("hosted defaults drifted: budget=%s allowlist=%v", hosted.ChallengeBudget, hosted.ChallengeAllowlist)
	}

	// 2. Setting env vars switches the exact same YAML to local mode without editing the file.
	t.Setenv("LLM_GATEWAY_URL", "https://modelservice.jdcloud.com/v1")
	t.Setenv("HIVESTRIKE_CHALLENGES", "b-02, c-03 ,b-02")
	t.Setenv("HIVESTRIKE_CHALLENGE_BUDGET", "45m")
	localCfg, err := Load("../../config.tsecbench.yaml")
	if err != nil {
		t.Fatalf("load local override: %v", err)
	}
	for _, m := range localCfg.Models {
		if m.BaseURL != "https://modelservice.jdcloud.com/v1" {
			t.Fatalf("LLM_GATEWAY_URL env must override profile %s base_url, got %q", m.ID, m.BaseURL)
		}
	}
	if strings.Join(localCfg.ChallengeAllowlist, ",") != "b-02,c-03" {
		t.Fatalf("HIVESTRIKE_CHALLENGES=%v, want [b-02 c-03]", localCfg.ChallengeAllowlist)
	}
	if localCfg.ChallengeBudget != 45*time.Minute {
		t.Fatalf("HIVESTRIKE_CHALLENGE_BUDGET=%s, want 45m", localCfg.ChallengeBudget)
	}

	// 3. LLM_GATEWAY_URL env also overrides profiles that already wrote an explicit base_url.
	file := filepath.Join(t.TempDir(), "explicit.yaml")
	yamlBody := "models:\n  - id: f\n    tier: fast\n    model: m\n    base_url: http://old.example/v1\n"
	if err := os.WriteFile(file, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	overridden, err := Load(file)
	if err != nil {
		t.Fatalf("load explicit: %v", err)
	}
	if overridden.Models[0].BaseURL != "https://modelservice.jdcloud.com/v1" {
		t.Fatalf("LLM_GATEWAY_URL must override explicit profile base_url, got %q", overridden.Models[0].BaseURL)
	}
}
