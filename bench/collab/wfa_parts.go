package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// A part has one private output, explicit evidence sources and an acceptance
// check. Dependencies refer only to earlier parts; cycles are not dispatchable.
type sheetPart struct {
	Cells    *cellScope     `json:",omitempty"`
	peer     *sheetExchange // runtime only, rebuilt from fresh independent work on resume
	ID       string
	Goal     string
	Inputs   []string
	Product  string
	Check    string
	Needs    []string
	State    string
	Citation string
	Result   string
	Author   string
}

type teamMetrics struct {
	Corroborated, DraftChanges, BoardMerged, RecheckCells, RecoveredScopes              int
	ComparableClaims, FollowedPeer                                                      int
	Messages, OwnerReads, PeerReads, PeerCalls, PeerCitations, Questions, Replies       int
	ChangedClaims, Resolved, Extras, ExtraRejected, PeerSkipped, PeerTokens             int
	Proposed, Duplicate, RetainedByWriter, Published, Adopted, Conflicts, Failed, Stale int
	SubtaskCalls, ReviewerCalls, WriterCalls, Revisions, Fallbacks                      int
	BudgetSkips, CoverageRepairs                                                        int
	Wait                                                                                time.Duration
}

func (m teamMetrics) adoption() float64 {
	if m.Published == 0 {
		return 0
	}
	return float64(m.Adopted) / float64(m.Published)
}

// The owner is already building a complete draft. Returning a second
// copy of the requested file is not an independent deliverable.
func writerOwned(p sheetPart, output string) bool {
	text := strings.ToLower(p.ID + " " + p.Product)
	if strings.Contains(text, "submission/") || output != "" && strings.Contains(text, output) {
		return true
	}
	text = strings.ReplaceAll(partKey(text), " ", "_")
	for _, m := range []string{"assemble_output", "assemble_submission", "final_report", "final_submission", "final_merge", "final_output", "finalize_report", "assemble_final", "merge_results"} {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

func partKey(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

func goalParts(goals []TaskGoal, files documentExcerpts) []sheetPart {
	var parts []sheetPart
	for _, g := range goals {
		var refs []string
		for file := range files {
			if strings.Contains(g.Text, file) {
				refs = append(refs, file)
			}
		}
		parts = append(parts, sheetPart{ID: g.ID, Goal: g.Text, Inputs: refs, Product: g.Text, Check: "Show a source citation and the independently checked records for " + g.ID})
	}
	return parts
}

// Normalize proposals before reserving a worker. A duplicate can be used
// by its original ID downstream, without repeating its analysis.
func compileParts(raw []sheetPart, files documentExcerpts) ([]sheetPart, int, error) {
	var out []sheetPart
	keys := map[string]string{}
	aliases := map[string]string{}
	duplicates := 0
	if len(raw) > maxSheetParts {
		return nil, 0, fmt.Errorf("excess document assignments")
	}
	for _, p := range raw {
		p.Inputs = slices.Clone(p.Inputs)
		p.Needs = slices.Clone(p.Needs)
		if partKey(p.ID) == "" || strings.ContainsAny(p.ID, " \n\r\t") || len(p.ID) > 80 || aliases[p.ID] != "" || partKey(p.Goal) == "" || partKey(p.Product) == "" || partKey(p.Check) == "" {
			return nil, 0, fmt.Errorf("invalid or duplicate document assignment ID %q", p.ID)
		}
		if len(p.Inputs) == 0 {
			for name := range files {
				p.Inputs = append(p.Inputs, name)
			}
		}
		for i, name := range p.Inputs {
			if _, ok := files[name]; !ok {
				p.Inputs[i] = strings.TrimPrefix(name, "Inputs.")
			}
		}
		slices.Sort(p.Inputs)
		p.Inputs = slices.Compact(p.Inputs)
		for _, name := range p.Inputs {
			if _, ok := files[name]; !ok {
				return nil, 0, fmt.Errorf("unknown source %q for %s", name, p.ID)
			}
		}
		for j, dep := range p.Needs {
			if aliases[dep] == "" {
				return nil, 0, fmt.Errorf("missing or forward dependency %q", dep)
			}
			p.Needs[j] = aliases[dep]
		}
		slices.Sort(p.Needs)
		p.Needs = slices.Compact(p.Needs)
		scope := strings.Join(p.Inputs, "\x00") + "\x01" + strings.Join(p.Needs, "\x00")
		a, b := scope+"\x02"+partKey(p.Goal), scope+"\x03"+partKey(p.Product)
		if previous := cmp.Or(keys[a], keys[b]); previous != "" {
			aliases[p.ID] = previous
			duplicates++
			continue
		}
		keys[a], keys[b], aliases[p.ID] = p.ID, p.ID, p.ID
		// Never trust model-provided completion state or paths.
		out = append(out, sheetPart{ID: p.ID, Goal: p.Goal, Inputs: p.Inputs, Product: p.Product, Check: p.Check, Needs: p.Needs})
	}
	return out, duplicates, nil
}

func (d *wfaDocument) readyPart() int {
	available := map[string]bool{}
	for i := range d.Parts {
		p := &d.Parts[i]
		runnable := p.State == ""
		for _, need := range p.Needs {
			runnable = runnable && available[need]
		}
		if runnable {
			return i
		}
		available[p.ID] = p.State == "delivered" && p.Citation != ""
	}
	return -1
}

func (d *wfaDocument) inFlight() int {
	count := 0
	for _, p := range d.Parts {
		if p.State == "running" {
			count++
		}
	}
	return count
}

func (d *wfaDocument) partSources(i int, files documentExcerpts) documentExcerpts {
	selected := documentExcerpts{}
	for _, name := range d.Parts[i].Inputs {
		selected[name] = files[name]
	}
	return selected
}

func (d *wfaDocument) predecessors(i int) map[string]string {
	done := map[string]string{}
	for _, p := range d.Parts {
		if p.State == "delivered" && slices.Contains(d.Parts[i].Needs, p.ID) {
			done[p.ID] = p.Result
		}
	}
	return done
}

// Give each workspace a turn at each depth. The only worker limit is
// local to the workspace. The order still matters for scarce token budgets.
func (b *wfaRotation) assignReviews(start func(*wfaDocument, int) bool) {
	order := slices.Clone(b.Documents)
	slices.SortStableFunc(order, func(a, c *wfaDocument) int {
		if a.Assist != c.Assist {
			if a.Assist {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Ticket, c.Ticket)
	})
	for depth := 0; depth < maxSheetHelpers; depth++ {
		for _, d := range order {
			if d.reviewSlots() <= depth || d.inFlight() > depth {
				continue
			}
			i := d.readyPart()
			if i >= 0 && start(d, i) {
				d.Parts[i].State = "running"
				d.ReviewsStarted++
				d.PeakHelpers = max(d.PeakHelpers, d.inFlight())
			}
		}
	}
}
