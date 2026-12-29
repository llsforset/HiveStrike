package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// This protocol handles bounded office tables only. The owner and the row
// readers never see each other's predictions before their first answer.
type cellTeam struct {
	layout     *sheetLayout
	draft      map[string]string
	doubt      []string
	second     bool
	unresolved []string
	audit      map[string]cellDecision
}
type cellDecision struct {
	Original       string
	Checks         map[string]string
	Selected, Rule string
	Uncertain      bool
}

const cellEnvelope = "Return one JSON object. Use basis for a concise list of selected input values or arithmetic by ID, then claims (object mapping each assigned key to a string), doubt (array of key IDs needing another independent check, empty if none). No other keys or explanation. Do not guess absent facts."

func (l *sheetLayout) request(files documentExcerpts, keys []string, role string) string {
	return role + "\n" + l.Contract + "\n" + cellEnvelope + "\nAssigned keys: " + jsonText(keys) + "\nSource tables and policies:\n" + jsonText(files)
}

func (l *sheetLayout) checks(keys []string, visit int) [][]string {
	// Preserve a vendor's invoices together. Every reader still receives
	// the full invoice population, including out-of-scope siblings.
	var groups [][]string
	groupFor := map[string]int{}
	for _, key := range keys {
		g := key
		if id := l.Vendor[key]; id != "" {
			g = id
		}
		idx, ok := groupFor[g]
		if !ok {
			idx = len(groups)
			groupFor[g] = idx
			groups = append(groups, nil)
		}
		groups[idx] = append(groups[idx], key)
	}
	span := 4
	if visit > 1 {
		span = 2
	}
	width := min(maxSheetHelpers, len(groups), max(2, (len(keys)+span-1)/span))
	if width == 0 {
		return nil
	}
	buckets := make([][]string, width)
	// A retry uses different neighbours, not a copy of an earlier opinion.
	for i, g := range groups {
		idx := i % width
		if visit%2 == 0 {
			idx = i * width / len(groups)
		}
		buckets[idx] = append(buckets[idx], g...)
	}
	return buckets
}
func (a *cellTeam) add(d *wfaDocument, files documentExcerpts, keys []string, second bool) int {
	var inputs []string
	for k := range files {
		inputs = append(inputs, k)
	}
	slices.Sort(inputs)
	id := fmt.Sprintf("rows_%02d", len(d.Parts))
	if second {
		id = fmt.Sprintf("verify_%02d", len(d.Parts))
	}
	d.Parts = append(d.Parts, sheetPart{ID: id, Inputs: inputs, Goal: "Check " + strings.Join(keys, ", "), Product: "Independent values for " + id, Check: "Recompute using the current source records", Cells: &cellScope{Keys: slices.Clone(keys), Second: second}})
	d.Metrics.Proposed++
	return len(d.Parts) - 1
}
func startCells(v *wfaVisit, f sheetFormat, description string) error {
	layout, err := layoutFor(f, v.files)
	if err != nil {
		return err
	}
	s, d := v.report, v.d
	a := &cellTeam{layout: layout}
	s.cells = a
	d.Parts = nil
	if !d.Serial && d.Limit > 1 {
		for _, keys := range layout.checks(layout.Keys, d.Visit) {
			a.add(d, v.files, keys, false)
		}
	}
	if err = os.MkdirAll(s.owner.folder, 0700); err != nil {
		return err
	}
	if err = atomicWFAFile(filepath.Join(s.owner.folder, "plan.json"), []byte(jsonText(d.Parts))); err != nil {
		return err
	}
	task := "Independently prepare the owner's report for this local workbook. Follow the source policies. The data contract below replaces only the output wrapper.\n" + description
	if d.Visit > 1 {
		task += "\nA previous submission did not pass. Re-evaluate from primary records in reverse ID order, checking effective revisions, exceptions and units."
	}
	s.ask(v, "draft", layout.request(v.files, layout.Keys, task))
	return nil
}

func readCells(ctx context.Context, agent *sheetSession, l *sheetLayout, scope cellScope, files documentExcerpts, packet sheetPacket) (sheetReview, error) {
	view := l.view(files, scope.Keys)
	// Give the reader a different method from the owner's whole-document
	// pass. The reader can trigger a blind audit even on matching values.
	role := "Check just the assigned output values. Work policy-first: apply each rule across the assigned keys in priority order, including keys with missing data. Record the decisive inputs or calculation per key. Retain relevant revisions. Put keys with competing rules, ambiguous units or uncertain evidence in doubt even if you can propose a value."
	if scope.Second {
		role = "Blind second reading. Rebuild each value from the raw rows. Test the highest priority rules before relying on a missing record or applying an exception. Check effective revisions, numeric cutoffs, exclusions, arithmetic and units."
	}
	// One compact call per slice instead of repeating an entire private draft.
	request := l.request(view, scope.Keys, role)
	if scope.Second && len(packet.ids) != 0 {
		request = strings.Replace(request, "No other keys or explanation.", "Also include reference with the exact Part ID of the question. No other keys or explanation.", 1)
	}
	text, err := agent.askWith(ctx, request, min(1800, 350+175*len(scope.Keys)), packet)
	if err != nil {
		return sheetReview{}, err
	}
	values, doubts, reference := l.parse(text, scope.Keys)
	if len(values) == 0 {
		return sheetReview{}, fmt.Errorf("no schema-valid output for %s", agent.worker)
	}
	// Attach a real source line programmatically. It establishes provenance,
	// never correctness of the entire calculation. The model cannot supply
	// its own artifact ID. The full file set is revalidated before delivery.
	quote := ""
	for _, line := range strings.Split(strings.TrimSpace(files[l.Source]), "\n")[1:] {
		id, _, _ := strings.Cut(line, ",")
		if _, ok := values[id]; ok || l.Output == "reconciliation.json" {
			quote = line
			break
		}
	}
	result := sheetReview{Path: l.Source, Quote: quote, Note: "Independent check " + jsonText(values), Claims: values, Doubt: doubts}
	if len(packet.data) > 0 {
		result.Reference = reference
	}
	if !result.valid(files) {
		return sheetReview{}, fmt.Errorf("no supporting table row")
	}
	return result, nil
}

func (a *cellTeam) capture(s *reportSession, text string) error {
	a.draft, a.doubt, _ = a.layout.parse(text, a.layout.Keys)
	if raw, err := a.layout.report(a.draft); err == nil {
		if err = atomicWFAFile(filepath.Join(s.owner.folder, "draft.json"), raw); err != nil {
			return err
		}
	}
	return atomicWFAFile(filepath.Join(s.owner.folder, "draft-cells.json"), []byte(jsonText(a.draft)))
}

// Compare actual versioned board deliveries, not cached text or an evaluator.
// One owner and one primary slice get one vote each per cell. A fresh reader
// may break a disagreement. Repeated messages from an author give no votes.
func (a *cellTeam) reconcile(d *wfaDocument, mail []sheetMail) []string {
	a.audit = map[string]cellDecision{}
	var outstanding []string
	for _, k := range a.layout.Keys {
		original, hasOwner := a.draft[k]
		choice := cellDecision{Original: original, Selected: original, Checks: map[string]string{}, Rule: "owner", Uncertain: slices.Contains(a.doubt, k)}
		count := map[string]int{}
		if hasOwner {
			count[original] = 1
		}
		seen := map[string]bool{}
		hasRecheck, recheckDoubt := false, false
		secondValue := ""
		for _, m := range mail {
			val, ok := m.Values[k]
			if !ok {
				continue
			}
			idx := slices.IndexFunc(d.Parts, func(p sheetPart) bool { return p.ID == m.Part })
			if idx < 0 {
				continue
			}
			part := d.Parts[idx]
			if checked, valid := a.layout.value(k, []byte(jsonText(val))); !valid || checked != val {
				continue
			}
			if part.Cells == nil || !slices.Contains(part.Cells.Keys, k) || part.Author == "" || m.author != part.Author || seen[part.Author] || part.State != "delivered" {
				continue
			}
			seen[part.Author] = true
			choice.Checks[m.Part] = val
			if slices.Contains(m.Doubt, k) {
				choice.Uncertain = true
			}
			if part.Cells.Second {
				hasRecheck = true
				secondValue = val
				recheckDoubt = slices.Contains(m.Doubt, k)
			}
			count[val]++
			if !hasOwner && len(choice.Checks) == 1 {
				choice.Selected = val
				choice.Rule = "single check"
			}
			if count[val] >= 2 {
				choice.Selected = val
				choice.Rule = "corroborated"
			}
		}
		if len(count) == 0 {
			choice.Rule = "missing"
		}
		// Agreement that a reader explicitly doubts is provisional. If
		// the independent check contradicts it, let the owner adjudicate.
		if choice.Rule == "corroborated" && choice.Uncertain && (!hasRecheck || recheckDoubt || secondValue != choice.Selected) {
			choice.Rule = "provisional"
		}
		if choice.Rule != "corroborated" {
			outstanding = append(outstanding, k)
		}
		a.audit[k] = choice
	}
	return outstanding
}

func (a *cellTeam) refer(v *wfaVisit, keys []string) error {
	d, s := v.d, v.desk
	a.second = true
	// Batch related cells by the original reader. A new model context gets
	// only the question and the cited source, never the two proposed answers.
	for i, p := range d.Parts {
		if p.Cells == nil || p.Cells.Second {
			continue
		}
		var check []string
		kind := "question"
		for _, k := range p.Cells.Keys {
			if !slices.Contains(keys, k) {
				continue
			}
			check = append(check, k)
			entry := a.audit[k]
			if value, ok := entry.Checks[p.ID]; ok && entry.Original != value {
				if _, ok = a.draft[k]; ok {
					d.Metrics.Conflicts++
					kind = "conflict"
				}
			}
		}
		if len(check) == 0 {
			continue
		}
		follow := a.add(d, v.files, check, true)
		from, ok := s.findings[i]
		if !ok {
			d.Metrics.RecoveredScopes++
			continue
		}
		recipient := fmt.Sprintf("%s_v%d_review%d", d.ID, d.Visit, follow)
		q := "Independently verify these document keys: " + strings.Join(check, ", ") + ". Use original rows and policy only."
		citation := from.result
		// A referral may concern a different record from the first value
		// in the original slice. Attach a source row in this narrower scope.
		for _, line := range strings.Split(v.files[citation.Path], "\n") {
			id, _, _ := strings.Cut(line, ",")
			if slices.Contains(check, id) {
				citation.Quote = line
				break
			}
		}
		msg, err := s.post(v.ctx, d, from.session.worker, recipient, p.ID, kind, q, from.artifact, citation, "")
		if err != nil {
			return err
		}
		d.Parts[follow].Cells.Referral = msg
		d.Metrics.Questions++
	}
	return nil
}

func (a *cellTeam) finish(b *wfaBatch, v *wfaVisit, repairs map[string]string) error {
	d, s := v.d, v.report
	selected := map[string]string{}
	var ans sheetAnswer
	used := map[string]bool{}
	for _, key := range a.layout.Keys {
		choice := a.audit[key]
		if value, ok := repairs[key]; ok && slices.Contains(a.unresolved, key) {
			choice.Rule, choice.Selected = "writer review", value
			a.audit[key] = choice
		}
		if choice.Rule == "missing" {
			return fmt.Errorf("no usable document value for %s", key)
		}
		selected[key] = choice.Selected
		if choice.Rule == "corroborated" {
			d.Metrics.Corroborated++
			for _, p := range d.Parts {
				if value, ok := choice.Checks[p.ID]; ok && p.Cells != nil && !p.Cells.Second && value != choice.Original {
					if _, present := a.draft[key]; present {
						d.Metrics.Resolved++
					}
					break
				}
			}
		}
		if _, present := a.draft[key]; !present || choice.Selected != choice.Original {
			d.Metrics.DraftChanges++
		}
		for _, p := range d.Parts {
			val, ok := choice.Checks[p.ID]
			if !ok || val != choice.Selected || used[p.ID] {
				continue
			}
			literal := key
			if a.layout.Output == "reconciliation.json" {
				literal = strings.Split(val, ",")[0]
			}
			ans.Used = append(ans.Used, struct{ ID, Value string }{p.ID, literal})
			used[p.ID] = true
		}
	}
	raw, err := a.layout.report(selected)
	if err != nil {
		return err
	}
	if err = checkSheetCoverage(d.ID, v.files, raw); err != nil {
		return err
	}
	trace := map[string]any{"version": v.desk.version, "cells": a.audit, "final": selected}
	if err = atomicWFAFile(filepath.Join(s.owner.folder, "decisions.json"), []byte(jsonText(trace))); err != nil {
		return err
	}
	ans.Report = raw
	s.merged = ans
	return b.publish(v, ans)
}

// At a token cutoff use only answers already received. No helper or model
// call can start here. The batch loop remains in charge of the stop reason.
func (b *wfaBatch) flushCells(v *wfaVisit) error {
	s := v.report
	a := s.cells
	var repairs map[string]string
	if s.phase == "draft" || s.phase == "resolve" {
		select {
		case result := <-s.reply:
			s.reply = nil
			if result.err != nil {
				return result.err
			}
			v.d.Metrics.OwnerReads += result.reads
			if s.phase == "draft" {
				if err := a.capture(s, result.text); err != nil {
					return err
				}
			} else {
				repairs, _, _ = a.layout.parse(result.text, a.unresolved)
			}
		default:
			if s.phase == "draft" {
				return nil
			}
		}
	}
	if a.audit == nil || s.phase == "wait" {
		packet, err := v.desk.packet(v.ctx, s.owner.worker, v.desk.ownerMail)
		if err != nil {
			return err
		}
		a.reconcile(v.d, packet.data)
		v.d.Metrics.BoardMerged += len(packet.data)
	}
	v.d.Metrics.BudgetSkips++
	return a.finish(b, v, repairs)
}

func (b *wfaBatch) completeCells(v *wfaVisit, repairs map[string]string) error {
	if err := v.report.cells.finish(b, v, repairs); err != nil {
		return err
	}
	b.stop(v, "writer_finished")
	return nil
}

func (b *wfaBatch) mergeCells(v *wfaVisit, now time.Time, packet sheetPacket) error {
	d, s := v.d, v.report
	a := s.cells
	pending := a.reconcile(d, packet.data)
	if !a.second && len(pending) > 0 && len(d.Parts) > 0 && d.reviewSlots() > 0 && b.canAddPart(d) {
		d.Metrics.RecheckCells += len(pending)
		return a.refer(v, pending)
	}
	d.Metrics.Wait += now.Sub(s.waiting)
	d.Metrics.BoardMerged += len(packet.data)
	if !a.second && len(d.Parts) > 0 && len(pending) == 0 {
		d.Metrics.PeerSkipped++
	}
	// A reader removed by a manual limit or budget cut is not evidence
	// of an error. Do not pay the owner to repeat uncontested work.
	pending = slices.DeleteFunc(pending, func(key string) bool {
		cell := a.audit[key]
		return cell.Rule == "owner" && !cell.Uncertain && len(cell.Checks) == 0
	})
	a.unresolved = pending
	// Spend one final turn only on missing or unresolved fields. An owner
	// cannot overwrite a corroborated value by regenerating the full file.
	if len(pending) > 0 && b.remainingTokens(d) >= s.reserve() && d.left() > 10*time.Second {
		only := sheetPacket{db: packet.db}
		for _, m := range packet.data {
			fields := map[string]string{}
			for _, k := range pending {
				if x, ok := m.Values[k]; ok {
					fields[k] = x
				}
			}
			if len(fields) == 0 {
				continue
			}
			m.Text = "Candidate values, verify from source"
			m.Values = fields
			only.ids = append(only.ids, m.Message)
			only.data = append(only.data, m)
		}
		d.Metrics.Revisions++
		s.askWith(v, "resolve", "Complete ONLY these disputed or missing output keys: "+jsonText(pending)+". Use your original source tables and check any assumptions. "+a.layout.Contract+" "+cellEnvelope, only)
		return nil
	}
	return b.completeCells(v, nil)
}
