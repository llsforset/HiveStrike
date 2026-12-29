package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Everything in this file is about which range the engine talks to. The
// engine itself is the same for every range; what differs is behind
// arena.Range (internal/arena/range.go).

// The names a range may be given in `target` or with -target.
const (
	// TargetTSecBench is the TSecBench platform: a scoring task with
	// started targets, several flags per challenge and a time limit.
	TargetTSecBench = "tsecbench"
	// TargetAliCTF is the competition platform: the addresses come with
	// the challenge list and there is nothing to start.
	TargetAliCTF = "alictf"
	// TargetManual is a penetration test of targets of the operator's own:
	// no platform, a scope file, and a report at the end.
	TargetManual = "manual"
	// TargetLocal is the built-in testbed, for rehearsals.
	TargetLocal = "local"
)

// KnownTargets is every name a range may be given.
var KnownTargets = []string{TargetTSecBench, TargetAliCTF, TargetManual, TargetLocal}

// DefaultTaskDeadline is how long a scoring task lasts unless the YAML says
// otherwise. The TSecBench platform gives a task six hours.
const DefaultTaskDeadline = 6 * time.Hour

// DefaultStuckAfter is how long one tick may take before the engine is given
// up, unless the YAML says otherwise. A healthy tick is short: it reads the
// board and asks the range, whose calls are each bounded by a timeout of
// their own. Five minutes is far beyond any healthy tick.
const DefaultStuckAfter = 5 * time.Minute

// DefaultDiskMinFreeMB is how much room the data disk keeps unless the YAML
// says otherwise: one gibibyte, room for the board, the transcripts of a
// long run and the reports.
const DefaultDiskMinFreeMB = 1024

// DefaultMaxNotes is how many findings and notes a operator may post in the rooms
// in one run, unless the YAML says otherwise. A help request, an answer and a
// rebuttal are not counted. It is generous on purpose: the limit is there
// for a operator that talks instead of working, not for one that finds much.
const DefaultMaxNotes = 10

// How long a challenge and its operators may work, unless the YAML says otherwise.
// Each is twice what it was when the numbers were fixed in the code. On the
// first real run a blitz operator ended on its turn limit while it was still
// working through what it had found on the target, and the challenge ran out
// of its thirty minutes with two operators still at work on what the earlier ones
// had found.
const (
	// DefaultOperatorBudgetScale is how many times the base time of its role a
	// operator may spend.
	DefaultOperatorBudgetScale = 2
	// DefaultOperatorHistoryRoom is how much history one request of a operator carries
	// at most, in tokens as the engine estimates them. The user chose 100,000
	// on 2026-12-16: wide, as the other limits are, so that a operator keeps more
	// of its own turns before they are folded. The engine keeps its own copy
	// of the number (runtime.HistoryRoom); TestTheEnginesRoomIsTheConfigurations
	// holds the two together. The room is never more than 70% of the model's
	// context window, whatever this number is: with the assumed window of
	// 128,000 a request is folded from 89,600 tokens. What a larger room
	// costs is written at runtime.HistoryRoom.
	DefaultOperatorHistoryRoom = 48_000
	// DefaultChallengeTokenCap is how many tokens one challenge may spend in
	// a run, and DefaultRunTokenCap how many the whole run may spend, before
	// the engine stops and says so. They are insurance, set wide. The second
	// real run spent 7,502,184 tokens on its one challenge and solved
	// nothing; the caps were fifty million and three hundred million then,
	// and the user raised them on 2026-12-16 to five hundred million for one
	// challenge and five thousand million for a run, which is sixty-six times
	// and six hundred and sixty-six times that run. The room a operator's request
	// has was raised on the same day, so a run spends more on input than it
	// did then.
	DefaultChallengeTokenCap = 500_000_000
	DefaultRunTokenCap       = 5_000_000_000
	// The least a cap can be. Below it a cap would stop a challenge before
	// its scout had reported: the scout of the second real run spent 162,800
	// tokens in seventeen requests, and a challenge is given two blitz operators
	// and a squad after that.
	MinChallengeTokenCap = 1_000_000
	MinRunTokenCap       = 10_000_000
	// DefaultChallengeBudget is the active time a challenge is given before
	// the ladder parks it.
	DefaultChallengeBudget = 60 * time.Minute
	// DefaultPlanTimeout bounds one call the commander makes for a plan. A plan
	// may take sixteen thousand tokens of reasoning, at about a hundred
	// tokens a second.
	DefaultPlanTimeout = 180 * time.Second
)

// DefaultFlagRegex is the shape of a flag where nothing else is said. The
// TSecBench document does not say what its flags look like; a run on that
// range is told to confirm the shape until one is chosen.
const DefaultFlagRegex = `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`

// How the TSecBench range may read hints. A hint costs score, and the
// platform does not say how much until the hint is read.
const (
	// HintsNever: no hint is ever read.
	HintsNever = "never"
	// HintsSmart: adaptive four-gate hint policy (Pass-1 zero-hint sweep,
	// difficulty/multi-flag 24m/40m free grind floor, recent-progress veto,
	// and >=2 stagnant specialist waves before unlocking).
	HintsSmart = "smart"
	// HintsLastResort: legacy rule — read only past 2/3 of task_deadline
	// for challenges with zero flags.
	HintsLastResort = "last_resort"
)

// TSecBenchSettings are the choices of the TSecBench range.
type TSecBenchSettings struct {
	// Hints is HintsNever or HintsLastResort. The default is last_resort.
	Hints string `yaml:"hints"`
	// ResetsPerChallenge is how many times the target of a challenge is
	// closed and started again after the operators damaged it. Zero means never.
	ResetsPerChallenge int `yaml:"resets_per_challenge"`
	// Only names the challenges the run works on, by their unique_code on
	// the platform. Empty means every challenge the task lists. A first run
	// on a task of dozens is made on one or two: nothing of any other is
	// started or submitted to.
	Only []string `yaml:"only"`
}

// ManualSettings are the choices of the manual range.
type ManualSettings struct {
	// ScopeFile holds the targets, the goal and the rules of the test. Only
	// what it names may be touched.
	ScopeFile string `yaml:"scope_file"`
	// ReportFile is where the penetration report is written at the end. The
	// default is report.md under the data directory.
	ReportFile string `yaml:"report_file"`
	// Dynamic allows starting target: manual with no initial scope_file so
	// tasks can be launched interactively from the Web Console chat.
	Dynamic bool `yaml:"dynamic"`
}

// rangeDefaults fills what a YAML may leave out.
func (c *Config) rangeDefaults() {
	if c.TaskDeadline <= 0 {
		c.TaskDeadline = DefaultTaskDeadline
	}
	// The budgets are filled when they were left out, which is zero. A
	// negative one is a mistake and not a default: it is left for Validate
	// to refuse, and to name.
	if c.OperatorBudgetScale == 0 {
		c.OperatorBudgetScale = DefaultOperatorBudgetScale
	}
	if c.ChallengeBudget == 0 {
		c.ChallengeBudget = DefaultChallengeBudget
	}
	if c.OperatorHistoryRoom == 0 {
		c.OperatorHistoryRoom = DefaultOperatorHistoryRoom
	}
	if c.PlanTimeout == 0 {
		c.PlanTimeout = DefaultPlanTimeout
	}
	if c.ChallengeTokenCap == 0 {
		c.ChallengeTokenCap = DefaultChallengeTokenCap
	}
	if c.RunTokenCap == 0 {
		c.RunTokenCap = DefaultRunTokenCap
	}
	if c.TSecBench.Hints == "" {
		c.TSecBench.Hints = HintsLastResort
	}
}

// validateRange refuses what cannot run. A range that was not chosen is
// fine: the engine then behaves as it did before the setting existed.
func (c *Config) validateRange() error {
	var problems []string
	if c.Target != "" && !KnownTarget(c.Target) {
		problems = append(problems, "target "+c.Target+" is not one of "+strings.Join(KnownTargets, ", "))
	}
	if c.TaskDeadline < 0 {
		problems = append(problems, "task_deadline must not be negative")
	}
	if c.PlanMaxTokens < 0 {
		problems = append(problems, "plan_max_tokens must not be negative: write 0 for the default")
	}
	if c.PlanTimeout < 0 {
		problems = append(problems, "plan_timeout must not be negative: write 0s for the default")
	}
	if c.OperatorBudgetScale < 0 {
		problems = append(problems, "operator_budget_scale must not be negative: write 0 for the default")
	}
	if c.OperatorBudgetScale > 0 && c.OperatorBudgetScale < 0.01 {
		problems = append(problems, "operator_budget_scale must be at least 0.01: below it an operator is given one second")
	}
	if c.OperatorHistoryRoom < 0 {
		problems = append(problems, "operator_history_room must not be negative: write 0 for the default")
	}
	// A operator's first request is its system prompt, the board, its mission and
	// the definitions of its tools, up to 10,750 tokens in the second real
	// run, and none of it can be folded away. A room of 2,000 would be
	// folded on every turn and never fit.
	if c.OperatorHistoryRoom > 0 && c.OperatorHistoryRoom < 2000 {
		problems = append(problems, "operator_history_room must be at least 2000: an operator's first request is longer than that")
	}
	if c.ChallengeBudget < 0 {
		problems = append(problems, "challenge_budget must not be negative: write 0s for the default")
	}
	if c.ChallengeTokenCap < 0 {
		problems = append(problems, "challenge_token_cap must not be negative: write 0 for the default")
	}
	if c.RunTokenCap < 0 {
		problems = append(problems, "run_token_cap must not be negative: write 0 for the default")
	}
	if c.ChallengeTokenCap > 0 && c.ChallengeTokenCap < MinChallengeTokenCap {
		problems = append(problems, fmt.Sprintf("challenge_token_cap must be at least %d: a scout alone spends 160,000", MinChallengeTokenCap))
	}
	if c.RunTokenCap > 0 && c.RunTokenCap < MinRunTokenCap {
		problems = append(problems, fmt.Sprintf("run_token_cap must be at least %d", MinRunTokenCap))
	}
	if c.ChallengeTokenCap > c.RunTokenCap {
		problems = append(problems, "challenge_token_cap must not be more than run_token_cap: one challenge cannot be allowed more than the run")
	}
	// A hint file that is not there would leave a challenge without the
	// direction the operator meant to give it, and nothing would say so.
	for id, path := range c.OperatorHints {
		if strings.TrimSpace(id) == "" {
			problems = append(problems, "operator_hints names a challenge by an empty id")
		}
		if strings.TrimSpace(path) == "" {
			problems = append(problems, "operator_hints for "+id+" names no file")
			continue
		}
		if _, err := os.Stat(path); err != nil {
			problems = append(problems, "operator_hints for "+id+": "+path+" cannot be read: "+err.Error())
		}
	}
	// The stages of the ladder are shares of the challenge budget, and the
	// scout window is three minutes on its own. A budget that does not reach
	// past the scout window would park a challenge before it was classified.
	if c.ChallengeBudget > 0 && c.ChallengeBudget < 3*time.Minute {
		problems = append(problems, "challenge_budget must be at least 3m: the scout window alone is that long")
	}
	if c.DiskMinFreeMB < 0 {
		problems = append(problems, "disk_min_free_mb must not be negative: write 0 to switch the check off")
	}
	// stuck_after is not checked here: zero and a negative value switch the
	// watch off, which is the operator's choice and not a mistake to refuse.
	if err := c.OperatorLimits.validate(); err != nil {
		problems = append(problems, err.Error())
	}
	switch c.TSecBench.Hints {
	case "", HintsNever, HintsSmart, HintsLastResort:
	default:
		problems = append(problems, "tsecbench.hints "+c.TSecBench.Hints+" must be "+HintsNever+", "+HintsSmart+" or "+HintsLastResort)
	}
	if c.TSecBench.ResetsPerChallenge < 0 {
		problems = append(problems, "tsecbench.resets_per_challenge must not be negative")
	}
	if c.Target == TargetManual && strings.TrimSpace(c.Manual.ScopeFile) == "" && !c.Manual.Dynamic {
		problems = append(problems, "target manual needs manual.scope_file: the file that names the targets and the rules of the test")
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

// KnownTarget says whether name is a range the engine knows.
func KnownTarget(name string) bool {
	for _, t := range KnownTargets {
		if t == name {
			return true
		}
	}
	return false
}

// rangeWarnings names what is legal but cannot score.
func (c *Config) rangeWarnings() []string {
	var out []string
	switch c.Target {
	case TargetTSecBench:
		if c.BenchmarkBaseURL == "" {
			out = append(out, "target tsecbench: BENCHMARK_BASE_URL is empty, the platform's address is missing")
		}
		if c.BenchmarkToken == "" {
			out = append(out, "target tsecbench: BENCHMARK_TOKEN is empty, no scoring task can be reached")
		}
		if c.FlagRegex == DefaultFlagRegex {
			// The document does not say what a flag looks like on this range.
			out = append(out, "target tsecbench on the default flag shape: the TSecBench document does not say what its flags look like; set flag_regex to their shape, or nothing of another shape is found or covered on the page")
		}
	}
	return out
}

// CapturePath reports whether the capture path is on for this configuration
// on a range: a flag seen in any tool output is submitted at once.
//
// Left unchosen, it is on, as it always was, except on a range where a wrong
// submission costs score (penalises): there a guess is paid for, so only
// the flags a operator hands in through submit_flag go. What the YAML or the
// environment chose goes on every range.
func (c *Config) CapturePath(penalises bool) bool {
	if c.AutoSubmitFlags != nil {
		return *c.AutoSubmitFlags
	}
	return !penalises
}
