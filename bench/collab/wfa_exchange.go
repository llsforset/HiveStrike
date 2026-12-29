package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

type sheetPair struct {
	from, to, priority int
	field, question    string
}

// Only compare the same record and field. "None in my scope" is not
// evidence against a colleague's positive finding in another scope.
func (s *sheetDesk) pairs(d *wfaDocument) []sheetPair {
	var choices []sheetPair
	for a, p := range d.Parts {
		left, ok := s.findings[a]
		if !ok || p.peer != nil {
			continue
		}
		for b, q := range d.Parts {
			right, ok := s.findings[b]
			if a == b || !ok || q.peer != nil {
				continue
			}
			pair := sheetPair{from: a, to: b}
			for _, name := range p.Inputs {
				if slices.Contains(q.Inputs, name) {
					pair.priority++
				}
			}
			if s.mode == modeDiscussion || s.mode == modeAdaptive {
				if ask := strings.TrimSpace(left.result.Question); ask != "" && left.result.To == q.ID {
					pair.question = fmt.Sprintf("%.500s", ask)
					pair.priority += 100
				}
				var disputed []string
				for field, u := range left.result.Claims {
					v := right.result.Claims[field]
					if comparableClaim(u) && comparableClaim(v) && !strings.EqualFold(u, v) {
						disputed = append(disputed, field)
					}
				}
				if len(disputed) > 0 {
					slices.Sort(disputed)
					pair.priority += 200
					pair.field = disputed[0]
					pair.question = fmt.Sprintf("Check %s against the source. My value is %q, yours is %q. Which is supported? Cite the exact row and use that field in claims.", pair.field, left.result.Claims[pair.field], right.result.Claims[pair.field])
				}
			}
			if pair.priority > 0 && (s.mode != modeAdaptive || pair.question != "") {
				choices = append(choices, pair)
			}
		}
	}
	slices.SortStableFunc(choices, func(a, b sheetPair) int { return cmp.Compare(b.priority, a.priority) })
	var out []sheetPair
	busy := map[int]bool{}
	for _, c := range choices {
		if busy[c.from] || busy[c.to] {
			continue
		}
		out = append(out, c)
		busy[c.from], busy[c.to] = true, true
		if len(out) == 2 {
			break
		}
	}
	return out
}

// Independent results are immutable. Cross-checks and replies are new
// scheduled work. No worker runs two turns on the same history at once.
func (s *sheetDesk) queue(d *wfaDocument, x sheetExchange) {
	p := d.Parts[x.target]
	name := fmt.Sprintf("peer_%d", len(d.Parts))
	for slices.ContainsFunc(d.Parts, func(p sheetPart) bool { return p.ID == name }) {
		name += "_"
	}
	d.Parts = append(d.Parts, sheetPart{ID: name, Goal: "Recheck " + d.Parts[x.source].ID, Product: "Cited table comparison", Check: "Recompute from source", Inputs: p.Inputs, peer: &x})
}

// Three phases: independent work, limited comparison, then a return to
// each original questioner. No thread can schedule an unbounded debate.
func (b *wfaBatch) exchange(v *wfaVisit) error {
	s, d := v.desk, v.d
	if v.report != nil && v.report.cells != nil {
		return nil
	}
	if s == nil || !s.shared() || s.stage >= 2 || d.reviewSlots() == 0 || len(s.findings) < 2 || d.inFlight() > 0 || d.readyPart() >= 0 {
		return nil
	}
	if v.report != nil && v.report.phase != "draft" && v.report.phase != "wait" {
		return nil
	}
	if !b.canAddPart(d) {
		s.stage = 2
		d.Metrics.PeerSkipped++
		return nil
	}
	s.stage++
	if s.stage == 2 {
		for _, x := range s.threads {
			s.queue(d, x)
		}
		return nil
	}
	for _, pair := range s.pairs(d) {
		from, to := s.findings[pair.from], s.findings[pair.to]
		x := sheetExchange{source: pair.from, target: pair.to, message: from.message, field: pair.field}
		if pair.question != "" {
			kind := "question"
			if pair.field != "" {
				kind = "conflict"
			}
			text := pair.question + "\nMy independent finding: " + from.result.Note
			msg, err := s.post(v.ctx, d, from.session.worker, to.session.worker, d.Parts[pair.from].ID, kind, text, from.artifact, from.result, "")
			if err != nil {
				return err
			}
			d.Metrics.Questions++
			x.message, x.directed = msg, true
		}
		s.queue(d, x)
	}
	return nil
}

func compareSheet(ctx context.Context, agent *sheetSession, files documentExcerpts, packet sheetPacket, x sheetExchange) (sheetReview, error) {
	action := "Compare this colleague's finding with your own independent result."
	if x.directed {
		action = "Reply directly to this colleague's question. Recompute the disputed item."
	}
	if x.closing {
		action = "Read the colleague's reply to your question. Decide whether to revise your original result."
	}
	prompt := action + " The source in your initial assignment is authoritative. Cite your own assigned source. Return only JSON with path, quote (4+ characters from the exact file), note (a short supported answer), claims (same record.field keys, string values), status (agree, revise, dispute or unsure), reference (the exact Part ID you checked). Do not assume the other answer is correct. Never invent a quote."
	if x.field != "" {
		prompt += " Re-evaluate this exact claim key: " + x.field
	}
	out, err := agent.askWith(ctx, prompt, 850, packet)
	if err != nil {
		return sheetReview{}, err
	}
	var r sheetReview
	if err = decodeSheet(out, &r); err != nil {
		return r, fmt.Errorf("invalid table comparison JSON")
	}
	if _, ok := files[r.Path]; !ok {
		r.Path = strings.TrimPrefix(r.Path, "Inputs.")
	}
	if !r.valid(files) {
		return r, fmt.Errorf("unverifiable comparison")
	}
	return r, nil
}
