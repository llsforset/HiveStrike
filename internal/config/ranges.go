package config

import (
	"errors"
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

// DefaultMaxNotes is how many findings and notes a bee may post in the rooms
// in one run, unless the YAML says otherwise. A help request, an answer and a
// rebuttal are not counted.
const DefaultMaxNotes = 4

// DefaultFlagRegex is the shape of a flag where nothing else is said. The
// TSecBench document does not say what its flags look like; a run on that
// range is told to confirm the shape until one is chosen.
const DefaultFlagRegex = `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`

// How the TSecBench range may read hints. A hint costs score, and the
// platform does not say how much until the hint is read.
const (
	// HintsNever: no hint is ever read.
	HintsNever = "never"
	// HintsLastResort: a hint is read late in the task, for a challenge
	// that has no flag at all, and at most once per challenge.
	HintsLastResort = "last_resort"
)

// TSecBenchSettings are the choices of the TSecBench range.
type TSecBenchSettings struct {
	// Hints is HintsNever or HintsLastResort. The default is last_resort.
	Hints string `yaml:"hints"`
	// ResetsPerChallenge is how many times the target of a challenge is
	// closed and started again after the bees damaged it. Zero means never.
	ResetsPerChallenge int `yaml:"resets_per_challenge"`
}

// ManualSettings are the choices of the manual range.
type ManualSettings struct {
	// ScopeFile holds the targets, the goal and the rules of the test. Only
	// what it names may be touched.
	ScopeFile string `yaml:"scope_file"`
	// ReportFile is where the penetration report is written at the end. The
	// default is report.md under the data directory.
	ReportFile string `yaml:"report_file"`
}

// rangeDefaults fills what a YAML may leave out.
func (c *Config) rangeDefaults() {
	if c.TaskDeadline <= 0 {
		c.TaskDeadline = DefaultTaskDeadline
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
	if c.DiskMinFreeMB < 0 {
		problems = append(problems, "disk_min_free_mb must not be negative: write 0 to switch the check off")
	}
	// stuck_after is not checked here: zero and a negative value switch the
	// watch off, which is the operator's choice and not a mistake to refuse.
	if err := c.BeeLimits.validate(); err != nil {
		problems = append(problems, err.Error())
	}
	switch c.TSecBench.Hints {
	case "", HintsNever, HintsLastResort:
	default:
		problems = append(problems, "tsecbench.hints "+c.TSecBench.Hints+" is neither "+HintsNever+" nor "+HintsLastResort)
	}
	if c.TSecBench.ResetsPerChallenge < 0 {
		problems = append(problems, "tsecbench.resets_per_challenge must not be negative")
	}
	if c.Target == TargetManual && strings.TrimSpace(c.Manual.ScopeFile) == "" {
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
// the flags a bee hands in through submit_flag go. What the YAML or the
// environment chose goes on every range.
func (c *Config) CapturePath(penalises bool) bool {
	if c.AutoSubmitFlags != nil {
		return *c.AutoSubmitFlags
	}
	return !penalises
}
