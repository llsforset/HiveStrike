package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/bees"
	"github.com/llsforset/HiveStrike/internal/board"
)

// CarriedReport is what one bee was asked to carry to the model: how many
// requests it made, what they carried in all, and the largest of them. In the
// second real run one bee asked for 1,739,999 tokens in 57 requests and never
// more than 47,437 at a time: the total is the same history sent again.
type CarriedReport struct {
	Bee      string `json:"bee"`
	Role     string `json:"role"`
	Requests int64  `json:"requests"`
	Input    int64  `json:"input"`
	Largest  int64  `json:"largest"`
}

// ChallengeReport is one line of the run report.
type ChallengeReport struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Track      string `json:"track"`
	Difficulty string `json:"difficulty"`
	Status     string `json:"status"`
	Points     int    `json:"points"`
	ActiveSec  int64  `json:"active_sec"`
	Bees       int    `json:"bees"`
	Facts      int    `json:"facts"`
	DeadEnds   int    `json:"dead_ends"`
	Tokens     int64  `json:"tokens"`
	// Cost is in the currency of the prices configured for each model profile.
	Cost float64 `json:"cost"`
	// Carried is what each bee of the challenge asked to carry, by bee.
	Carried      []CarriedReport `json:"carried"`
	HintUnlocked bool            `json:"hint_unlocked"`
	Flag         string          `json:"flag"`
}

// Report is what a run did, taken while the board is still open. Token and
// cost figures are for this run; the blackboard itself carries over between days.
type Report struct {
	Mode                string                      `json:"mode"`
	StartedAt           time.Time                   `json:"started_at"`
	EndedAt             time.Time                   `json:"ended_at"`
	Duration            string                      `json:"duration"`
	PrivilegeSeparation string                      `json:"privilege_separation"`
	AutoSubmit          bool                        `json:"auto_submit"`
	QueenPaused         bool                        `json:"queen_paused"`
	Models              []string                    `json:"models"`
	Challenges          []ChallengeReport           `json:"challenges"`
	Solved              int                         `json:"solved"`
	Tokens              board.TierTokens            `json:"tokens"`
	AllTimeTokens       board.TierTokens            `json:"all_time_tokens"`
	ByTier              map[string]board.TierTokens `json:"by_tier"`
	Flags               FlagsReport                 `json:"flags"`
	Guard               map[string]int64            `json:"guard"`
	GuardDropped        int                         `json:"guard_dropped"`
	ObserverSteers      int                         `json:"observer_steers"`
	ObserverAsks        int                         `json:"observer_asks"`
	ObserverKills       int                         `json:"observer_kills"`
	Runner              bees.RunnerStats            `json:"runner"`
	Board               map[string]int64            `json:"board"`
	Syncs               int                         `json:"syncs"`
	SyncErrors          int                         `json:"sync_errors"`
	// ChallengeTokenCap and RunTokenCap are the caps the run was given, and
	// what each stood at when the report was taken.
	ChallengeTokenCap int64 `json:"challenge_token_cap"`
	RunTokenCap       int64 `json:"run_token_cap"`
	// Capped is how the run ended on its caps: "run" when run_token_cap was
	// reached, else empty. Parked is every challenge the challenge cap
	// stopped, with what it spent.
	Capped   string    `json:"capped"`
	Parked   []capNote `json:"parked"`
	Warnings []string  `json:"warnings"`
}

// FlagsReport is what the platform did with this run's submissions, and how
// many found flags are still waiting for it.
type FlagsReport struct {
	Accepted int `json:"accepted"`
	Refused  int `json:"refused"`
	Failed   int `json:"failed"`
	Waiting  int `json:"waiting"`
}

func (r *Report) headline() string {
	return fmt.Sprintf("%d of %d challenges solved, %s tokens, %d flags accepted",
		r.Solved, len(r.Challenges), thousands(r.Tokens.Tokens), r.Flags.Accepted)
}

func thousands(n int64) string {
	digits := fmt.Sprint(n)
	if len(digits) <= 3 || n < 0 {
		return digits
	}
	var out []string
	for len(digits) > 3 {
		out = append([]string{digits[len(digits)-3:]}, out...)
		digits = digits[:len(digits)-3]
	}
	return digits + "," + strings.Join(out, ",")
}

func clock(t time.Time) string { return t.Format("15:04:05") }

func duration(started, ended time.Time) string {
	d := ended.Sub(started).Round(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String()
}

// Markdown is the report for reading at the end of a run.
func (r *Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# HiveStrike run report\n\n")
	fmt.Fprintf(&b, "- Mode: %s\n", r.Mode)
	fmt.Fprintf(&b, "- Ran: %s → %s (%s)\n", clock(r.StartedAt), clock(r.EndedAt), duration(r.StartedAt, r.EndedAt))
	fmt.Fprintf(&b, "- Privilege separation: %s\n", r.PrivilegeSeparation)
	fmt.Fprintf(&b, "- Auto-submit: %s\n", onOff(r.AutoSubmit))
	if len(r.Models) > 0 {
		fmt.Fprintf(&b, "- Models: %s\n", strings.Join(r.Models, ", "))
	}
	if r.QueenPaused {
		b.WriteString("- The queen was paused at the end: no model profile was available.\n")
	}

	fmt.Fprintf(&b, "\n## Result\n\n%s.\n", r.headline())
	if r.AllTimeTokens.Tokens > r.Tokens.Tokens {
		fmt.Fprintf(&b, "\n*(This segment only; cumulative tokens across all segments in this database: %s. `Active` and `Facts` below are cumulative.)*\n", thousands(r.AllTimeTokens.Tokens))
	}
	b.WriteString("\n")
	if len(r.Challenges) == 0 {
		b.WriteString("No challenge was ever synced.\n")
	} else {
		b.WriteString("| Challenge | Track | Diff | Status | Active | Bees | Facts | Tokens | Flag |\n")
		b.WriteString("|---|---|---|---|---:|---:|---:|---:|---|\n")
		for _, c := range r.Challenges {
			flag := c.Flag
			if flag == "" && c.Status == "solved" {
				flag = "(not recorded)"
			}
			fmt.Fprintf(&b, "| %s %s | %s | %s | %s | %dm%02ds | %d | %d | %s | %s |\n",
				c.ID, c.Title, c.Track, c.Difficulty, c.Status, c.ActiveSec/60, c.ActiveSec%60,
				c.Bees, c.Facts, thousands(c.Tokens), flag)
		}
	}
	// What each bee was asked to carry, for a challenge that has bees on the
	// board. The column to look at is the largest request: it says whether a
	// bee's total was work or the same history sent again.
	var carriedRows int
	for _, c := range r.Challenges {
		carriedRows += len(c.Carried)
	}
	if carriedRows > 0 {
		b.WriteString("\nPer bee, what was carried to the model (input tokens):\n\n")
		b.WriteString("| Challenge | Bee | Role | Requests | Input in all | Largest request |\n|---|---|---|---:|---:|---:|\n")
		for _, c := range r.Challenges {
			for _, w := range c.Carried {
				fmt.Fprintf(&b, "| %s | %s | %s | %d | %s | %s |\n", c.ID, w.Bee, w.Role, w.Requests, thousands(w.Input), thousands(w.Largest))
			}
		}
	}

	fmt.Fprintf(&b, "\n## Tokens\n\n%s tokens in %d calls, cost %.4f.\n", thousands(r.Tokens.Tokens), r.Tokens.Calls, r.Tokens.CostUSD)
	if r.AllTimeTokens.Tokens > r.Tokens.Tokens {
		fmt.Fprintf(&b, "All-time database cumulative: %s tokens in %d calls, cost %.4f.\n", thousands(r.AllTimeTokens.Tokens), r.AllTimeTokens.Calls, r.AllTimeTokens.CostUSD)
	}
	if r.RunTokenCap > 0 {
		fmt.Fprintf(&b, "Caps: challenge_token_cap %s · run_token_cap %s (insurance, not a budget to aim at).\n", thousands(r.ChallengeTokenCap), thousands(r.RunTokenCap))
	}
	if r.Capped == "run" {
		fmt.Fprintf(&b, "The run ended on run_token_cap: %s tokens of %s.\n", thousands(r.Tokens.Tokens), thousands(r.RunTokenCap))
	}
	for _, p := range r.Parked {
		fmt.Fprintf(&b, "%s reached challenge_token_cap: %s tokens of %s; its bees were stopped and it is parked.\n", p.ChallengeID, thousands(p.Spent), thousands(p.Cap))
	}
	if len(r.ByTier) > 0 {
		b.WriteString("\n| Tier | Tokens | Calls | Cost |\n|---|---:|---:|---:|\n")
		for _, tier := range []string{"fast", "code", "reason"} {
			if t, ok := r.ByTier[tier]; ok {
				fmt.Fprintf(&b, "| %s | %s | %d | %.4f |\n", tier, thousands(t.Tokens), t.Calls, t.CostUSD)
			}
		}
	}
	// A price of zero reads as a cost of zero, which is not the same as free.
	b.WriteString("\nCost is in the currency of the prices under `models:`; a profile without prices adds 0.\n")

	fmt.Fprintf(&b, "\n## Flags\n\nAccepted by the platform: %d · refused: %d · could not be delivered: %d\n",
		r.Flags.Accepted, r.Flags.Refused, r.Flags.Failed)
	if r.Flags.Waiting > 0 {
		fmt.Fprintf(&b, "%d flags are still on the ledger without an answer. They are retried on later ticks and after a restart.\n", r.Flags.Waiting)
	}

	fmt.Fprintf(&b, "\n## Fence\n\nCommand guard: %d · scope dial: %d · SOCKS: %d",
		r.Guard["cmd_guard"], r.Guard["scope_dial"], r.Guard["socks_deny"])
	if r.Guard["forbidden_technique"] > 0 {
		// A technique the operator forbade on a penetration test; each one
		// ended the bee that asked for it.
		fmt.Fprintf(&b, " · forbidden technique: %d", r.Guard["forbidden_technique"])
	}
	if r.GuardDropped > 0 {
		fmt.Fprintf(&b, " (%d refusals arrived faster than the audit table could take them)", r.GuardDropped)
	}
	b.WriteString("\nEvery count above is a moment the engine refused to carry out what the model asked for.\n")

	fmt.Fprintf(&b, "\n## Swarm\n\nBees launched: %d · finished: %d · panics recovered: %d\n", launched(r.Runner.Launched), r.Runner.Done, r.Runner.Panics)
	if len(r.Runner.Launched) > 0 {
		var parts []string
		for _, role := range []string{"scout", "blitz", "exploit", "neuro_sym", "psych_redteam", "pivot"} {
			if n := r.Runner.Launched[role]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", role, n))
			}
		}
		fmt.Fprintf(&b, "By role: %s\n", strings.Join(parts, ", "))
	}
	fmt.Fprintf(&b, "Observer: %d steers, %d help requests posted for a looping bee, %d kills · blackboard: %d facts, %d signals, %d dead ends, %d playbooks\n",
		r.ObserverSteers, r.ObserverAsks, r.ObserverKills, r.Board["facts"], r.Board["signals"], r.Board["dead_ends"], r.Board["campaign_memory"])
	fmt.Fprintf(&b, "Platform syncs: %d (%d failed)\n", r.Syncs, r.SyncErrors)

	if len(r.Warnings) > 0 {
		b.WriteString("\n## Warnings\n\n")
		for _, w := range r.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
	}
	return b.String()
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func launched(byRole map[string]int) int {
	n := 0
	for _, v := range byRole {
		n += v
	}
	return n
}

// WriteReport writes Markdown, or JSON when the path ends in .json.
func (r *Report) WriteReport(path string) error {
	var body []byte
	if strings.EqualFold(filepath.Ext(path), ".json") {
		raw, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		body = append(raw, '\n')
	} else {
		body = []byte(r.Markdown())
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, body, 0o644)
}

// WriteReport writes the finished report. It is a no-op before Finish.
func (a *App) WriteReport(path string) error {
	a.mu.Lock()
	r := a.report
	a.mu.Unlock()
	if r == nil {
		return fmt.Errorf("the run has not finished yet")
	}
	return r.WriteReport(path)
}
