package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type ModelProfile struct {
	ID              string `yaml:"id"`
	Tier            string `yaml:"tier"` // fast | code | reason
	Model           string `yaml:"model"`
	BaseURL         string `yaml:"base_url"`
	APIKeyEnv       string `yaml:"api_key_env"`
	ContextWindow   int    `yaml:"context_window"`
	MaxTokens       int    `yaml:"max_tokens"`
	ThinkingType    string `yaml:"thinking_type"`    // "" | "enabled" | "disabled"; sent as thinking.type
	ReasoningEffort string `yaml:"reasoning_effort"` // "" | "low" | "medium" | "high"
	// EnableThinking is the same switch for the gateways that take a plain
	// enable_thinking flag instead of thinking.type, such as DashScope. nil
	// sends nothing and leaves the gateway default.
	EnableThinking  *bool   `yaml:"enable_thinking"`
	Family          string  `yaml:"family"` // deepseek | qwen | glm | kimi | other
	InputCostPer1M  float64 `yaml:"input_cost_per_1m"`
	OutputCostPer1M float64 `yaml:"output_cost_per_1m"`
	MaxConcurrency  int     `yaml:"max_concurrency"`
	// StreamUsage asks the gateway for a usage block in the SSE stream.
	// Turn it on only for gateways that accept OpenAI stream_options.
	StreamUsage bool `yaml:"stream_usage"`
}

type Features struct {
	RTK      bool `yaml:"rtk"`
	Observer bool `yaml:"observer"`
	FastPath bool `yaml:"fastpath"`
	DeadEnds bool `yaml:"deadends"`
	Arsenal  bool `yaml:"arsenal"`
	// BoardRead gives every bee the tool board_read, to read the board of
	// its challenge while it works. Without it a bee sees the board once,
	// when it leaves.
	BoardRead bool `yaml:"boardread"`
	// ClaimOrder makes the order a bee is sent at the leads of its challenge
	// follow how each lead went before: one that failed ranks lower, and the
	// way that failed on a lead is named in the bee's mission, not to be sent
	// again. Without it the leads are taken by pheromone alone.
	ClaimOrder bool `yaml:"claimorder"`
	// Rebuttals lets a bee rebut, in its final report, what another bee said
	// in the room. Without it the rebuttals of a report are not posted.
	Rebuttals bool `yaml:"rebuttals"`
	// Autonomy is how a bee works under a plan that names a direction and
	// no lead: the bee is told the direction and which open leads lie in it,
	// picks the one it takes (claim_lead), and may open a lead of its own
	// instead. Without it the bee takes the strongest lead that is free when
	// it leaves, as a line without a lead always did.
	Autonomy bool `yaml:"autonomy"`
	// RequestBees lets a bee ask the queen for another bee, with a role and
	// a reason; the queen decides on its next tick and answers in the room.
	// Without it the bee has no tool to ask with.
	RequestBees bool `yaml:"requestbees"`
	// Verification makes the queen send a bee to check a conclusion that no
	// other bee checked, when the challenge has room for one. Without it
	// conclusions are checked only by the bees that build on them.
	Verification bool `yaml:"verification"`
	// Bounties makes an unclaimed bounty — a lead a bee suspected and could
	// not prove, with the role that could prove it — a direction for the
	// queen's next plan. Without it a bounty stays a lead any bee may take.
	Bounties bool `yaml:"bounties"`
	// Votes gives every bee the tool record_vote: to say of a lead or a
	// fact that it holds or that the bee doubts it, naming the evidence it
	// saw. The votes are read on the board and by the queen, and a lead
	// that bees doubt is tried later. Without it no vote is taken and a
	// doubt weighs nothing.
	Votes bool `yaml:"votes"`
	// Disputes makes the queen read what the room left open before it plans
	// — help requests no bee answered, and rebuttals their author never
	// answered — and put them to the planning model. Without it the queen is
	// told of neither.
	Disputes bool `yaml:"disputes"`
	// Difficulty corrects the difficulty of a challenge as the work goes:
	// raised when a round of the swarm ends without a flag, lowered when the
	// challenge is solved fast. How many bees a plan may name follows it: one
	// fewer for an easy challenge, one more for a hard one, within the limit
	// of max_bees_per_challenge and the most a plan may hold. Without it the
	// grade stays as it was classified and every plan has the limit.
	Difficulty bool `yaml:"difficulty"`
}

func DefaultFeatures() Features {
	return Features{RTK: true, Observer: true, FastPath: true, DeadEnds: true, Arsenal: true, BoardRead: true, ClaimOrder: true, Rebuttals: true, Autonomy: true, RequestBees: true, Verification: true, Bounties: true, Votes: true, Disputes: true, Difficulty: true}
}

type Config struct {
	DataDir string `yaml:"data_dir"`
	// BeeUser is the unprivileged account model-steered subprocesses run as
	// when the engine is root. Missing user or setpriv: they keep the engine uid.
	BeeUser string `yaml:"bee_user"`
	// MCPDir holds the MCP servers. Missing directory: the deferred MCP tools
	// are simply not offered.
	MCPDir string `yaml:"mcp_dir"`
	// AutoSubmitFlags turns the capture path on: a flag seen in any tool output
	// is submitted at once. nil means on.
	AutoSubmitFlags   *bool         `yaml:"auto_submit_flags"`
	ArenaSyncInterval time.Duration `yaml:"arena_sync_interval"`
	TickInterval      time.Duration `yaml:"tick_interval"`
	ArenaBaseURL      string        `yaml:"arena_base_url"`
	ArenaToken        string        `yaml:"arena_token"`
	// Target is which range the engine talks to (see ranges.go). Empty
	// means not chosen, which is how a YAML written before the setting
	// existed still loads. The command line may override it.
	Target string `yaml:"target"`
	// TaskDeadline is how long a scoring task lasts. It bounds the time a
	// challenge may take, so that a hosted run reaches every challenge.
	TaskDeadline time.Duration `yaml:"task_deadline"`
	// PlanMaxTokens is the most output tokens the queen's plan may take,
	// reasoning included. A thinking model's reasoning counts toward it, so
	// a number too small cuts every plan off while the model is still
	// thinking. Zero or left out means the default of the queen.
	PlanMaxTokens int `yaml:"plan_max_tokens"`
	// PlanTimeout bounds one call the queen makes for a plan. A thinking
	// model may reason for a long time before it writes the plan; a call
	// cut off by the clock ends with no plan and the work is divided by
	// rule. Zero or a negative value means the default, which the queen's
	// PlanCallTimeout names.
	PlanTimeout time.Duration `yaml:"plan_timeout"`
	// BeeBudgetScale is how many times the base budget of its role a bee may
	// spend, in turns and in time: 2 gives a bee twice the turns and twice
	// the time. Zero or a negative value means the default, which
	// DefaultBeeBudgetScale names.
	BeeBudgetScale float64 `yaml:"bee_budget_scale"`
	// ChallengeBudget is how much active time a challenge is given before
	// the ladder parks it; the stages of the ladder divide it in the
	// proportion they always had. Zero or a negative value means the
	// default, which DefaultChallengeBudget names.
	ChallengeBudget time.Duration `yaml:"challenge_budget"`
	// DiskMinFreeMB is how much room the data disk must keep. Below it the
	// engine empties the artifacts of solved challenges that nothing on the
	// board rests on (a row of the flag ledger, a fact, a lead), oldest
	// first, until there is room again. Zero switches this off. Left out, it
	// is DefaultDiskMinFreeMB.
	DiskMinFreeMB int64 `yaml:"disk_min_free_mb"`
	// StuckAfter is how long one tick of the engine may take before the
	// engine is given up and the process ended, so that the watchdog
	// restarts it. Zero (written as 0s) or a negative value switches the
	// watch off; left out, it is five minutes.
	StuckAfter time.Duration `yaml:"stuck_after"`
	// BenchmarkBaseURL and BenchmarkToken are what the TSecBench platform
	// issued for a scoring task, under the names it issued them in.
	BenchmarkBaseURL string `yaml:"benchmark_base_url"`
	BenchmarkToken   string `yaml:"benchmark_token"`
	// BeeLimits is what one command of the model may take (memory,
	// processes, file size, processor time); see BeeLimitSettings.
	BeeLimits BeeLimitSettings  `yaml:"bee_limits"`
	TSecBench TSecBenchSettings `yaml:"tsecbench"`
	Manual    ManualSettings    `yaml:"manual"`
	// TokenInFile says a token was read from the YAML and not from the
	// environment. The file then holds a secret, and who can read it matters.
	TokenInFile             bool          `yaml:"-"`
	LLMGatewayURL           string        `yaml:"llm_gateway_url"`
	ProxyListenAddr         string        `yaml:"proxy_listen_addr"`
	MaxConcurrentChallenges int           `yaml:"max_concurrent_challenges"`
	MaxBeesPerChallenge     int           `yaml:"max_bees_per_challenge"`
	ReasonTokenBudgetRatio  float64       `yaml:"reason_token_budget_ratio"`
	DailyRunDuration        time.Duration `yaml:"daily_run_duration"`
	FlagRegex               string        `yaml:"flag_regex"`
	MaxScoutConcurrency     int           `yaml:"max_scout_concurrency"`
	Features                Features      `yaml:"features"`
	// MaxNotes is how many findings and notes a bee may post in the rooms in
	// one run. A help request, an answer and a rebuttal are not counted.
	MaxNotes int            `yaml:"max_notes"`
	Models   []ModelProfile `yaml:"models"`
}

// Load reads the YAML at yamlPath, or only the defaults when it is empty, and
// lets environment variables override. It touches nothing on disk: the command
// line may still move the data directory, and Wire creates it.
func Load(yamlPath string) (*Config, error) {
	cfg := &Config{
		DataDir:                 "/data",
		ProxyListenAddr:         "127.0.0.1:18888",
		MaxConcurrentChallenges: 3,
		MaxBeesPerChallenge:     3,
		ReasonTokenBudgetRatio:  0.25,
		DailyRunDuration:        8 * time.Hour,
		TaskDeadline:            DefaultTaskDeadline,
		StuckAfter:              DefaultStuckAfter,
		DiskMinFreeMB:           DefaultDiskMinFreeMB,
		BeeLimits:               DefaultBeeLimits(),
		TSecBench:               TSecBenchSettings{Hints: HintsLastResort, ResetsPerChallenge: 2},
		FlagRegex:               DefaultFlagRegex,
		MaxScoutConcurrency:     6,
		Features:                DefaultFeatures(),
		BeeUser:                 "bee",
		MCPDir:                  "/app/mcp",
		ArenaSyncInterval:       30 * time.Second,
		TickInterval:            5 * time.Second,
	}
	if yamlPath == "" {
		yamlPath = os.Getenv("HIVESTRIKE_CONFIG")
	}
	if yamlPath != "" {
		raw, err := os.ReadFile(yamlPath)
		if err != nil {
			return nil, fmt.Errorf("read config yaml: %w", err)
		}
		if err := yaml.Unmarshal(raw, cfg); err != nil {
			return nil, fmt.Errorf("parse config yaml: %w", err)
		}
	}
	cfg.TokenInFile = cfg.ArenaToken != "" || cfg.BenchmarkToken != ""
	if v := os.Getenv("HIVESTRIKE_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if v := os.Getenv("ARENA_BASE_URL"); v != "" {
		cfg.ArenaBaseURL = v
	}
	if v := os.Getenv("ARENA_TOKEN"); v != "" {
		cfg.ArenaToken = v
	}
	if v := os.Getenv("BENCHMARK_BASE_URL"); v != "" {
		cfg.BenchmarkBaseURL = v
	}
	if v := os.Getenv("BENCHMARK_TOKEN"); v != "" {
		cfg.BenchmarkToken = v
	}
	if v := os.Getenv("LLM_GATEWAY_URL"); v != "" {
		cfg.LLMGatewayURL = v
	}
	if v := os.Getenv("HIVESTRIKE_PROXY_ADDR"); v != "" {
		cfg.ProxyListenAddr = v
	}
	if v := os.Getenv("HIVESTRIKE_MAX_CONCURRENT_CHALLENGES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid HIVESTRIKE_MAX_CONCURRENT_CHALLENGES=%q", v)
		}
		cfg.MaxConcurrentChallenges = n
	}
	if v := os.Getenv("HIVESTRIKE_MAX_SCOUT_CONCURRENCY"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid HIVESTRIKE_MAX_SCOUT_CONCURRENCY=%q", v)
		}
		cfg.MaxScoutConcurrency = n
	}
	if v := os.Getenv("HIVESTRIKE_FLAG_REGEX"); v != "" {
		cfg.FlagRegex = v
	}
	if v := os.Getenv("HIVESTRIKE_DISABLE"); v != "" {
		for _, name := range strings.Split(v, ",") {
			switch strings.TrimSpace(strings.ToLower(name)) {
			case "rtk":
				cfg.Features.RTK = false
			case "observer":
				cfg.Features.Observer = false
			case "fastpath":
				cfg.Features.FastPath = false
			case "deadends":
				cfg.Features.DeadEnds = false
			case "arsenal":
				cfg.Features.Arsenal = false
			case "boardread":
				cfg.Features.BoardRead = false
			case "claimorder":
				cfg.Features.ClaimOrder = false
			case "rebuttals":
				cfg.Features.Rebuttals = false
			case "autonomy":
				cfg.Features.Autonomy = false
			case "requestbees":
				cfg.Features.RequestBees = false
			case "verification":
				cfg.Features.Verification = false
			case "bounties":
				cfg.Features.Bounties = false
			case "votes":
				cfg.Features.Votes = false
			case "disputes":
				cfg.Features.Disputes = false
			case "difficulty":
				cfg.Features.Difficulty = false
			}
		}
	}
	if cfg.MaxScoutConcurrency < 1 {
		cfg.MaxScoutConcurrency = 6
	}
	if cfg.MaxNotes < 1 {
		cfg.MaxNotes = DefaultMaxNotes
	}
	if cfg.BeeUser == "" {
		cfg.BeeUser = "bee"
	}
	if cfg.ArenaSyncInterval < 2*time.Second {
		cfg.ArenaSyncInterval = 30 * time.Second
	}
	if cfg.TickInterval < 200*time.Millisecond {
		cfg.TickInterval = 5 * time.Second
	}
	if os.Getenv("HIVESTRIKE_NO_AUTOSUBMIT") != "" {
		off := false
		cfg.AutoSubmitFlags = &off
	}
	if cfg.FlagRegex == "" {
		cfg.FlagRegex = DefaultFlagRegex
	}
	if v := os.Getenv("HIVESTRIKE_TASK_DEADLINE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("invalid HIVESTRIKE_TASK_DEADLINE=%q: %w", v, err)
		}
		cfg.TaskDeadline = d
	}
	cfg.rangeDefaults()
	return cfg, nil
}

// AutoSubmit reports whether the capture path is on.
func (c *Config) AutoSubmit() bool { return c.AutoSubmitFlags == nil || *c.AutoSubmitFlags }

// ThinkingOff reports whether the profile explicitly switches thinking off.
// Many current gateways think by default, so an unset switch is not "off".
func (p ModelProfile) ThinkingOff() bool {
	return p.ThinkingType == "disabled" || (p.EnableThinking != nil && !*p.EnableThinking)
}

// Validate refuses a configuration that cannot route a request: profiles
// without an id or a model, two profiles with one id, or a tier that does not
// exist. An empty model list is not a problem here, because a scripted run has
// none; Wire decides.
func (c *Config) Validate() error {
	var problems []string
	seen := map[string]bool{}
	for _, p := range c.Models {
		switch {
		case p.ID == "":
			problems = append(problems, "a model profile has no id")
		case seen[p.ID]:
			problems = append(problems, "model profile id "+p.ID+" is used twice")
		}
		seen[p.ID] = true
		if p.Model == "" {
			problems = append(problems, "model profile "+p.ID+" has no model")
		}
		switch p.Tier {
		case "fast", "code", "reason":
		default:
			problems = append(problems, "model profile "+p.ID+" has tier "+p.Tier+", want fast, code or reason")
		}
		if p.EnableThinking != nil && p.ThinkingType != "" {
			// A gateway knows one of the two and may answer 400 to the other.
			problems = append(problems, "model profile "+p.ID+" sets both thinking_type and enable_thinking; keep the one its gateway takes")
		}
	}
	if err := c.validateRange(); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

// Warnings lists what is legal but likely to cost points: a key that was never
// put into the environment, a profile that names no endpoint, a missing price
// or context window. They are printed at start-up and kept in the run report.
func (c *Config) Warnings() []string {
	var out []string
	if len(c.Models) == 0 {
		out = append(out, "no model profile under `models:`")
	}
	for _, p := range c.Models {
		if p.APIKeyEnv != "" && os.Getenv(p.APIKeyEnv) == "" {
			out = append(out, "model profile "+p.ID+": environment variable "+p.APIKeyEnv+" is empty, calls go out without a key")
		}
		if p.BaseURL == "" && os.Getenv("LLM_GATEWAY_URL") == "" {
			out = append(out, "model profile "+p.ID+": no base_url and LLM_GATEWAY_URL is unset")
		}
		if p.ContextWindow <= 0 {
			out = append(out, "model profile "+p.ID+": no context_window, compaction is planned against 128000 tokens")
		}
		if p.InputCostPer1M <= 0 || p.OutputCostPer1M <= 0 {
			out = append(out, "model profile "+p.ID+": no price configured, its cost reads as zero")
		}
		// Reasoning counts as output on most gateways. A thinking model that is
		// cut off at max_tokens never reaches its answer.
		if !p.ThinkingOff() {
			if p.MaxTokens > 0 && p.MaxTokens < 8192 {
				out = append(out, "model profile "+p.ID+": thinking is not switched off and max_tokens is "+strconv.Itoa(p.MaxTokens)+", the reasoning may be cut off before the answer")
			} else if p.MaxTokens <= 0 {
				out = append(out, "model profile "+p.ID+": thinking is not switched off and max_tokens is unset, so a call is capped at 4096 output tokens")
			}
		}
	}
	if c.ArenaBaseURL == "" {
		out = append(out, "no arena_base_url: nothing is synced from a platform unless -local is used")
	}
	return append(out, c.rangeWarnings()...)
}
