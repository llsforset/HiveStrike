package main

import (
	"fmt"
	"time"
)

// This policy is only for local WFA deliverables. One clock per document,
// regardless of how many read-only reviewers are helping its writer.
type wfaPolicy struct {
	OfficeSeed            int64
	Mode                  string
	PerDoc                int
	Window                time.Duration
	TokenCap, DocumentCap int64
}

const (
	maxSheetWorkers = 8 // one writer and at most seven read-only assistants
	maxSheetHelpers = maxSheetWorkers - 1
	maxSheetParts   = 32
	modeSolo        = "solo"
	modeCentral     = "central"
	modeBoard       = "board"
	modeDiscussion  = "discussion"
	modeAdaptive    = "adaptive"
	docQueued       = "queued"
	docWriting      = "writing"
	docPaused       = "paused"
	docAccepted     = "accepted"
	docCapped       = "capped"
	docWaiting      = "needs_input"
	reviewPeriod    = 10 * time.Minute
)

type wfaDocument struct {
	ID                               string
	Round                            int
	State                            string
	Allowance, Used, Lifetime        time.Duration
	Ticket                           uint64
	Visit                            int
	Priority, Assist                 bool
	Limit, PeakHelpers               int
	Serial, Complex                  bool
	Parts                            []sheetPart
	Metrics                          teamMetrics
	CheckedFour, CheckedSix          bool
	CheckpointVersion                string
	ReviewsStarted, ReviewsPublished int
	FirstStart, Finished             time.Time
	Prepared, Closing                bool
	Stale                            int
	Best                             float64
	Last                             EvalScore
	Tokens                           int64
	Version, Snapshot                string
	Notes                            []string
	Issue                            string
}

type wfaRotation struct {
	Policy                wfaPolicy
	Documents             []*wfaDocument
	FirstBudget           time.Duration
	Deadline              time.Time
	Sequence              uint64
	LastCommand           int64
	WorkerTime            time.Duration
	PeakDocs, PeakWorkers int
}

func (p wfaPolicy) validateCapacity() error {
	if p.PerDoc < 1 || p.PerDoc > maxSheetWorkers {
		return fmt.Errorf("WFA requires 1..%d workers per document including the writer", maxSheetWorkers)
	}
	return nil
}

func newWFA(p wfaPolicy, tasks []CollabTask) (*wfaRotation, error) {
	switch p.Mode {
	case "":
		p.Mode = modeAdaptive
	case modeSolo, modeCentral, modeBoard, modeDiscussion, modeAdaptive:
	default:
		return nil, fmt.Errorf("unknown WFA collaboration mode %q", p.Mode)
	}
	if err := p.validateCapacity(); err != nil {
		return nil, err
	}
	if p.Mode == modeSolo {
		p.PerDoc = 1
	}
	if p.Window <= 0 || len(tasks) == 0 || p.TokenCap <= 0 || p.DocumentCap <= 0 {
		return nil, fmt.Errorf("invalid WFA time, task selection or token budget")
	}
	b := &wfaRotation{Policy: p}
	seen := map[string]bool{}
	for _, t := range tasks {
		if t.Suite != SuiteWFA || !t.NoFlags || t.StartTarget != nil || t.EvaluateWFA == nil || t.Materialize == nil || t.Description == nil || t.ID == "" || seen[t.ID] {
			return nil, fmt.Errorf("expected distinct local WFA workspaces, got %q", t.ID)
		}
		seen[t.ID] = true
		b.Sequence++
		b.Documents = append(b.Documents, &wfaDocument{ID: t.ID, Round: 1, State: docQueued, Ticket: b.Sequence,
			Parts: goalParts(t.Goals, nil), Limit: p.PerDoc, Serial: t.ExpectedTopology == TopologySolo || len(t.Goals) < 2, Complex: t.Difficulty == "hard"})
	}
	// Ready workspaces start together, so the window is not divided
	// into waves based on an unrelated batch worker pool.
	reserve := min(5*time.Minute, p.Window/12)
	b.FirstBudget = min(15*time.Minute, p.Window-reserve)
	if b.FirstBudget <= 0 {
		return nil, fmt.Errorf("WFA deadline too short")
	}
	return b, nil
}

func (b *wfaRotation) budget(round int) time.Duration {
	switch round {
	case 1:
		return b.FirstBudget
	case 2:
		return 30 * time.Minute
	case 3:
		return time.Hour
	default:
		return reviewPeriod // a review point, not a lifetime cap
	}
}

func (d *wfaDocument) left() time.Duration { return max(0, d.Allowance-d.Used) }

func (d *wfaDocument) at(minute int) bool {
	return d.Round == 1 && d.Used >= d.Allowance*time.Duration(minute)/15
}

// Borrow only one round ahead. A paused document has no claim on an
// actual workspace until resumed. Explicit priority wins the next free slot.
func (b *wfaRotation) next() *wfaDocument { return b.nextAvailable(nil) }

func (b *wfaRotation) nextAvailable(excluded map[string]bool) *wfaDocument {
	first := 4
	for _, d := range b.Documents {
		if d.State == docWriting || d.State == docQueued {
			first = min(first, d.Round)
		}
	}
	var best *wfaDocument
	for _, d := range b.Documents {
		if excluded[d.ID] || d.State != docQueued || (!d.Priority && d.Round > first+1) {
			continue
		}
		if best == nil || d.Priority && !best.Priority || d.Priority == best.Priority && (d.Round < best.Round || d.Round == best.Round && d.Ticket < best.Ticket) {
			best = d
		}
	}
	return best
}

func (b *wfaRotation) admit(d *wfaDocument) {
	if d.Allowance == 0 {
		d.Allowance = b.budget(d.Round)
	}
	d.State = docWriting
	d.Priority = false
	d.Visit++
	d.Issue = ""
}

// Advance only a visit that actually finished. A pause leaves its balance intact.
func (b *wfaRotation) finish(d *wfaDocument, score EvalScore, reason string) {
	d.Last = score
	if score.Resolved && !score.IntegrityFailed && reason != docWaiting {
		d.State = docAccepted
		return
	}
	progress := score.ContinuousScore > d.Best && !score.IntegrityFailed
	if progress {
		d.Best = score.ContinuousScore
		d.Stale = 0
	}
	switch reason {
	case docCapped, docPaused, docWaiting:
		d.State = reason
		return
	case "shutdown", "continue":
		d.State = docQueued
		return
	}
	if d.Round == 4 && !progress {
		d.Stale++
		if d.Stale >= 2 {
			d.State = docWaiting
			d.Issue = "two final reviews without new accepted work"
			return
		}
	}
	d.Assist = false
	d.Round = min(4, d.Round+1)
	b.Sequence++
	d.Ticket = b.Sequence
	d.State = docQueued
	d.Allowance, d.Used = 0, 0
	d.Parts = nil
	d.CheckedFour, d.CheckedSix, d.Prepared, d.Closing = false, false, false, false
}

func (b *wfaRotation) charge(d *wfaDocument, elapsed time.Duration, workers int) {
	if elapsed <= 0 || d.State != docWriting {
		return
	}
	actual := min(elapsed, d.left())
	d.Used += actual
	d.Lifetime += actual
	b.WorkerTime += actual * time.Duration(workers)
}

// A follow-up turn uses the same helper pool as the initial checks.
func (d *wfaDocument) reviewSlots() int {
	if d.State != docWriting || d.Serial || d.Closing || d.left() <= time.Minute ||
		d.Last.ContinuousScore >= 95 || d.at(13) {
		return 0
	}
	if d.Assist || d.Round > 1 || d.at(10) || d.Complex {
		return min(d.Limit-1, maxSheetHelpers)
	}
	return 0
}

// Commands are read from a local append-only JSONL file. The sequence
// number is checkpointed with the effect so an extension is never replayed.
type wfaCommand struct {
	Seq                int64
	ID, Action, Reason string
	Minutes, Workers   int
	Helpers            *int
}

func (b *wfaRotation) apply(c wfaCommand) error {
	if c.Seq <= b.LastCommand {
		return nil
	}
	for _, d := range b.Documents {
		if d.ID != c.ID {
			continue
		}
		if d.State == docAccepted || d.State == docCapped {
			return fmt.Errorf("%s is already terminal", c.ID)
		}
		switch c.Action {
		case "pause":
			d.State = docPaused
		case "resume", "next":
			if d.State == docWaiting {
				d.Stale = 0
				if d.left() == 0 {
					d.Allowance, d.Used = 0, 0
					d.Parts = nil
					d.Prepared, d.Closing = false, false
				}
			}
			if d.State != docWriting {
				d.State = docQueued
				d.Priority = true
			}
		case "yield":
			if d.State != docWriting {
				return fmt.Errorf("%s is not active", c.ID)
			}
			d.Used = d.Allowance
		case "extend":
			if c.Minutes < 1 || c.Minutes > 1440 {
				return fmt.Errorf("invalid extension")
			}
			if d.Allowance == 0 {
				d.Allowance = b.budget(d.Round)
			}
			d.Allowance += time.Duration(c.Minutes) * time.Minute
			d.Closing = false
		case "assist":
			if d.Serial || d.Limit < 2 || d.Closing || d.at(13) {
				return fmt.Errorf("no independent review available")
			}
			d.Assist = true
		case "limit":
			if c.Helpers != nil {
				if c.Workers != 0 || *c.Helpers < 0 || *c.Helpers > maxSheetHelpers {
					return fmt.Errorf("invalid WFA assistant limit")
				}
				c.Workers = 1 + *c.Helpers
			}
			if c.Workers < 1 || c.Workers > b.Policy.PerDoc {
				return fmt.Errorf("invalid document worker limit")
			}
			d.Limit = c.Workers
		default:
			return fmt.Errorf("unknown command %q", c.Action)
		}
		b.LastCommand = c.Seq
		return nil
	}
	return fmt.Errorf("unknown WFA document %q", c.ID)
}
