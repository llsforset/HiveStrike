package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func examplePath() string { return filepath.Join("..", "..", "config.example.yaml") }

// The file as shipped must load: it sets the defaults it shows and leaves the
// model list empty, so an unconfigured image refuses to start instead of
// running for eight hours without a model.
func TestExampleLoadsWithItsOwnDefaults(t *testing.T) {
	for _, name := range []string{"BLACKLANCE_CONFIG", "BLACKLANCE_DATA_DIR", "ARENA_BASE_URL", "ARENA_TOKEN",
		"LLM_GATEWAY_URL", "BLACKLANCE_PROXY_ADDR", "BLACKLANCE_MAX_CONCURRENT_CHALLENGES",
		"BLACKLANCE_MAX_SCOUT_CONCURRENCY", "BLACKLANCE_FLAG_REGEX", "BLACKLANCE_DISABLE", "BLACKLANCE_NO_AUTOSUBMIT"} {
		t.Setenv(name, "")
	}
	cfg, err := Load(examplePath())
	if err != nil {
		t.Fatalf("load the example: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the example must validate: %v", err)
	}
	if len(cfg.Models) != 0 {
		t.Fatalf("the example must not ship a model, got %+v", cfg.Models)
	}
	want := &Config{
		DataDir: "/data", OperatorUser: "operator", MCPDir: "/app/mcp", ProxyListenAddr: "127.0.0.1:18888",
		MaxConcurrentChallenges: 3, MaxOperatorsPerChallenge: 3, MaxScoutConcurrency: 6, ReasonTokenBudgetRatio: 0.25,
		DailyRunDuration: 8 * time.Hour, TickInterval: 5 * time.Second, ArenaSyncInterval: 30 * time.Second,
		FlagRegex: `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`,
		Features:  DefaultFeatures(),
	}
	if cfg.DataDir != want.DataDir || cfg.OperatorUser != want.OperatorUser || cfg.MCPDir != want.MCPDir ||
		cfg.ProxyListenAddr != want.ProxyListenAddr || cfg.MaxConcurrentChallenges != want.MaxConcurrentChallenges ||
		cfg.MaxOperatorsPerChallenge != want.MaxOperatorsPerChallenge || cfg.MaxScoutConcurrency != want.MaxScoutConcurrency ||
		cfg.ReasonTokenBudgetRatio != want.ReasonTokenBudgetRatio || cfg.DailyRunDuration != want.DailyRunDuration ||
		cfg.TickInterval != want.TickInterval || cfg.ArenaSyncInterval != want.ArenaSyncInterval ||
		cfg.FlagRegex != want.FlagRegex || cfg.Features != want.Features {
		t.Fatalf("the example drifted from the defaults:\n got %+v\nwant %+v", cfg, want)
	}
	if !cfg.AutoSubmit() {
		t.Fatal("the capture path is on unless the file or the environment turns it off")
	}
}

var (
	reExampleItem  = regexp.MustCompile(`^#  - id: (\S+)$`)
	reExampleField = regexp.MustCompile(`^#    ([a-z0-9_]+): ?(.*)$`)
)

// exampleProfiles returns the model profiles of each vendor block in the
// example, read the way an operator would uncomment them. A block is a run of
// comment lines that are a list item followed by its fields.
func exampleProfiles(t *testing.T) [][]ModelProfile {
	t.Helper()
	raw, err := os.ReadFile(examplePath())
	if err != nil {
		t.Fatalf("read the example: %v", err)
	}
	var blocks [][]ModelProfile
	var current []string
	flush := func() {
		if len(current) > 0 {
			var profiles []ModelProfile
			if err := yaml.Unmarshal([]byte(strings.Join(current, "\n")+"\n"), &profiles); err != nil {
				t.Fatalf("a vendor block does not parse once uncommented:\n%s\n%v", strings.Join(current, "\n"), err)
			}
			blocks = append(blocks, profiles)
			current = nil
		}
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if m := reExampleItem.FindStringSubmatch(line); m != nil {
			current = append(current, "  - id: "+m[1])
		} else if m := reExampleField.FindStringSubmatch(line); m != nil && len(current) > 0 && m[2] != "" {
			current = append(current, "    "+m[1]+": "+m[2])
		} else {
			flush()
		}
	}
	flush()
	return blocks
}

// Every vendor block is a configuration an operator can uncomment and run.
// Three of them cover all three tiers on their own; the fourth adds a second
// model family to the reason tier, which the dual escalation needs.
func TestExampleVendorBlocksValidate(t *testing.T) {
	blocks := exampleProfiles(t)
	if len(blocks) < 4 {
		t.Fatalf("the example should show at least four vendor blocks, got %d", len(blocks))
	}
	complete, secondFamily := 0, false
	for _, profiles := range blocks {
		cfg := &Config{Models: profiles}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("a vendor block does not validate: %v\n%+v", err, profiles)
		}
		// Every profile says whether it thinks and leaves room for reasoning.
		for _, w := range (&Config{Models: profiles}).Warnings() {
			if strings.Contains(w, "thinking is not switched off") {
				t.Errorf("the example must not ship a profile that gets cut off: %s", w)
			}
		}
		tiers, families := map[string]int{}, map[string]bool{}
		for _, p := range profiles {
			tiers[p.Tier]++
			families[p.Family] = true
			if !strings.HasPrefix(p.BaseURL, "https://") || strings.HasSuffix(p.BaseURL, "/") {
				t.Errorf("%s: base_url should be https without a trailing slash, got %q", p.ID, p.BaseURL)
			}
			if p.APIKeyEnv == "" || os.Getenv(p.APIKeyEnv) != "" {
				t.Errorf("%s: the key must come from an environment variable, api_key_env=%q set=%v", p.ID, p.APIKeyEnv, os.Getenv(p.APIKeyEnv) != "")
			}
			if p.Model == "" || p.MaxTokens <= 0 || p.MaxConcurrency <= 0 {
				t.Errorf("%s: model, max_tokens and max_concurrency should be filled in: %+v", p.ID, p)
			}
			if p.EnableThinking != nil && p.ThinkingType != "" {
				t.Errorf("%s: a gateway takes one thinking switch, not both", p.ID)
			}
			if tiers[p.Tier] > 1 {
				t.Errorf("%s: tier %s appears twice in one block", p.ID, p.Tier)
			}
		}
		if tiers["fast"] == 1 && tiers["code"] == 1 && tiers["reason"] == 1 {
			complete++
			fast := profiles[indexOfTier(profiles, "fast")]
			if fast.ThinkingType == "enabled" || (fast.EnableThinking != nil && *fast.EnableThinking) {
				t.Errorf("%s: the fast tier must not think", fast.ID)
			}
			for _, other := range blocks {
				if len(other) == len(profiles) && other[0].ID == profiles[0].ID {
					continue
				}
				for _, p := range other {
					if p.Tier == "reason" && !families[p.Family] {
						secondFamily = true
					}
				}
			}
		}
	}
	if complete < 3 {
		t.Fatalf("at least three vendor blocks must cover fast, code and reason, got %d", complete)
	}
	if !secondFamily {
		t.Fatal("no block adds a second model family to the reason tier of a complete block")
	}
}

func indexOfTier(profiles []ModelProfile, tier string) int {
	for i, p := range profiles {
		if p.Tier == tier {
			return i
		}
	}
	return -1
}
