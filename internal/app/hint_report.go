package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/config"
)

// HintAudit counts persistent board markers. Counts require RecordsAvailable.
// Distinguishing New from Preexisting also requires BaselineAvailable.
type HintAudit struct {
	Policy            string `json:"policy"`
	BaselineAvailable bool   `json:"baseline_available"`
	RecordsAvailable  bool   `json:"records_available"`
	Preexisting       int    `json:"preexisting"`
	New               int    `json:"new"`
	UnknownOrigin     int    `json:"unknown_origin"`
	NotRecorded       int    `json:"not_recorded"`
}

// A nil map means the opening snapshot failed. An empty map is a valid baseline.
type hintHistory struct {
	policy string
	before map[string]bool
}

func captureHintHistory(b *board.Board, setting string) *hintHistory {
	h := &hintHistory{policy: "conditional"}
	if setting == config.HintsNever {
		h.policy = "disabled"
	}
	rows, err := b.ListChallenges(context.Background())
	if err != nil {
		return h
	}
	h.before = make(map[string]bool)
	for _, row := range rows {
		if row.HintUnlocked {
			h.before[row.ID] = true
		}
	}
	return h
}

func (h *hintHistory) annotate(r *Report, listErr error) {
	audit := &HintAudit{Policy: h.policy, BaselineAvailable: h.before != nil, RecordsAvailable: listErr == nil}
	r.HintAudit = audit
	if listErr != nil {
		r.Warnings = append(r.Warnings, "The local challenge list was unavailable. Platform hint totals are unknown.")
		return
	}
	for i := range r.Challenges {
		c := &r.Challenges[i]
		switch {
		case !c.HintUnlocked:
			c.HintRecord = "not_recorded"
			audit.NotRecorded++
		case h.before == nil:
			c.HintRecord = "unknown_origin"
			audit.UnknownOrigin++
		case h.before[c.ID]:
			c.HintRecord = "preexisting"
			audit.Preexisting++
		default:
			c.HintRecord = "new"
			audit.New++
		}
	}
	if audit.Policy == "disabled" && audit.New > 0 {
		r.Warnings = append(r.Warnings, "New local hint markers appeared while automatic platform hints were disabled. Check platform records before attributing any score deduction.")
	}
}

func (a *HintAudit) writeMarkdown(b *strings.Builder) {
	fmt.Fprintf(b, "\n## Platform hints\n\nAutomatic unlocking was %s for this run.\n", a.Policy)
	if !a.RecordsAvailable {
		return
	}
	if !a.BaselineAvailable {
		fmt.Fprintf(b, "\nThe initial board snapshot was unavailable. Of the challenges reported, %d have an undated unlock record and %d have no record.\n", a.UnknownOrigin, a.NotRecorded)
	} else {
		fmt.Fprintf(b, "\nLocal unlock records by challenge — %d preexisting, %d new, %d without a record.\n", a.Preexisting, a.New, a.NotRecorded)
	}
	b.WriteString("These markers do not establish whether the platform deducted points or an agent read a hint.\n")
}
