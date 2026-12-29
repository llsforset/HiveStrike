package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type reportSession struct {
	cells          *cellTeam
	reminders      []string
	owner, checker *sheetSession
	request, phase string
	waiting        time.Time
	reply          chan reportReply
	merged         sheetAnswer
	retried        bool
}

type reportReply struct {
	reads int
	text  string
	err   error
}

type sheetAnswer struct {
	Report json.RawMessage
	Used   []struct{ ID, Value string }
}

func (s *reportSession) ask(v *wfaVisit, phase, prompt string) {
	s.askWith(v, phase, prompt, sheetPacket{})
}
func (s *reportSession) askWith(v *wfaVisit, phase, prompt string, packet sheetPacket) {
	s.phase = phase
	agent := s.owner
	if phase == "check" {
		agent = s.checker
		v.d.Metrics.ReviewerCalls++
	} else {
		v.d.Metrics.WriterCalls++
	}
	c := make(chan reportReply, 1)
	s.reply = c
	go func() {
		limit := 2600
		if phase == "plan" {
			limit = 6000
		}
		reads := agent.reads
		text, err := agent.askWith(v.ctx, prompt, limit, packet)
		c <- reportReply{text: text, err: err, reads: agent.reads - reads}
	}()
}

func (b *wfaBatch) beginReport(v *wfaVisit, format sheetFormat) {
	d := v.d
	doc := b.docs[d.ID]
	key := fmt.Sprintf("%s_v%d", d.ID, d.Visit)
	s := &reportSession{
		owner:   newSheetSession(b.engine.Router(), b.private, d.ID, key+"_writer", "You own this document. Return only JSON objects, no markdown."),
		checker: newSheetSession(b.engine.Router(), b.private, d.ID, key+"_checker", "Independently check this proposed report. Return only JSON."),
		request: doc.task.Description("workspace", nil) + "\n" + format.instructions + "\nThe source data is below. Use the actual table rows even if the narrative has a different count. DB tables appear as database/table.csv.\n" + jsonText(v.files),
	}
	v.report = s
	if b.Policy.Mode == modeAdaptive {
		if err := startCells(v, format, doc.task.Description("workspace", nil)); err != nil {
			d.Issue = err.Error()
			b.stop(v, docWaiting)
		}
		return
	}
	prompt := "Design the independent document assignments for this work. Give only useful non-overlapping checks selected from the data. Up to 32 checks can be queued. Independent checks run as worker slots become available. Each owns a distinct subset of records or a distinct check, with concrete output. You own all assembly and publication. Assign intermediate tables or findings only. Do not assign submission files or a final report to any subtask. Include all sources necessary for each check, use exact file keys. Aim for at least two parallel checks. If you can use the source rows directly, do so without depending on a preparatory join. Inputs must contain only existing file keys from the map, never a teammate's output. Only add a dependency when a prior result is required. Return {\"parts\":[{\"id\":\"short_id\",\"goal\":\"...\",\"inputs\":[\"exact file key\"],\"product\":\"...\",\"check\":\"...\",\"needs\":[]}]} in dependency order.\n"
	d.Parts = nil
	handoff := "\nPrevious handoff (revalidate): " + jsonText(d.Notes)
	if d.Visit > 1 {
		if all, err := excerpts(doc.workDir); err == nil {
			if previous := all["submission/"+format.output]; previous != "" {
				handoff += "\nPrevious unverified submission to improve (excerpt): " + jsonText(previous)
			}
		}
	}
	if b.Policy.PerDoc == 1 {
		s.ask(v, "draft", "Build your own provisional report independently. Return the provisional data as JSON.\n"+s.request+handoff)
		return
	}
	s.ask(v, "plan", prompt+s.request+handoff)
}

const sheetAnswerContract = "Return the final data as JSON only, wrapped as {\"report\":{...},\"used\":[{\"id\":\"part ID\",\"value\":\"literal\"}]}. For each subtask you actually used cite exactly one record ID, decision code, or amount copied verbatim in BOTH its result and the report. Do not cite unused results. The report must match the requested schema. No additional prose."

func (s *reportSession) decode(text string) (sheetAnswer, error) {
	var a sheetAnswer
	if err := decodeSheet(text, &a); err != nil {
		return a, err
	}
	var obj map[string]any
	if err := json.Unmarshal(a.Report, &obj); err != nil || len(obj) == 0 {
		return a, fmt.Errorf("missing report")
	}
	return a, nil
}

// A citation must match an entire reported value. A partial identifier or
// an amount nested inside a longer number must not count as adoption.
func reportLiterals(data json.RawMessage) map[string]bool {
	values := map[string]bool{}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var collect func(any)
	collect = func(x any) {
		switch v := x.(type) {
		case string:
			values[v] = true
		case json.Number:
			values[v.String()] = true
		case []any:
			for _, elem := range v {
				collect(elem)
			}
		case map[string]any:
			for _, elem := range v {
				collect(elem)
			}
		}
	}
	var obj any
	if dec.Decode(&obj) == nil {
		collect(obj)
	}
	return values
}

func evidenceUsed(parts []sheetPart, a sheetAnswer) []string {
	used := map[string]bool{}
	values := reportLiterals(a.Report)
	var ids []string
	for _, ref := range a.Used {
		literal := strings.TrimSpace(ref.Value)
		if used[ref.ID] || len(literal) < 3 || !values[literal] {
			continue
		}
		pattern := regexp.MustCompile(`(^|[^\pL\pN_-])` + regexp.QuoteMeta(literal) + `($|[^\pL\pN_-])`)
		for _, p := range parts {
			if p.ID == ref.ID && p.State == "delivered" && p.Citation != "" && pattern.MatchString(p.Result) {
				used[ref.ID] = true
				ids = append(ids, ref.ID)
				break
			}
		}
	}
	return ids
}

func (b *wfaBatch) publish(v *wfaVisit, a sheetAnswer) error {
	d := v.d
	doc := b.docs[d.ID]
	current, err := sheetSources(doc.workDir, d.ID)
	if err != nil {
		return err
	}
	if jsonText(current) != jsonText(v.files) {
		d.Metrics.Stale++
		return fmt.Errorf("document sources changed before publication")
	}
	if err := publishSheet(v.ctx, doc.workDir, sheetFormats[d.ID], a.Report); err != nil {
		return err
	}
	used := evidenceUsed(d.Parts, a)
	d.Metrics.Adopted += len(used)
	return atomicWFAFile(filepath.Join(v.report.owner.folder, "merge.json"), []byte(jsonText(map[string]any{"adopted": used, "parts": d.Parts, "report": a.Report})))
}

// Leave capacity for the writer before launching optional work. These
// estimates cover a short table, including its prompt and the response.
// Enforced caps still come from the actual ledger at every tick.
const (
	mergeReserve        = 6000
	partReserve         = 4500
	verificationReserve = 8500 // checker plus one possible revision
)

func (b *wfaBatch) remainingTokens(d *wfaDocument) int64 {
	global := b.Policy.TokenCap
	for _, doc := range b.Documents {
		global -= doc.Tokens
	}
	return min(global, b.Policy.DocumentCap-d.Tokens)
}

func (s *reportSession) reserve() int64 {
	if s != nil && s.cells != nil {
		return 2800 // one compact draft or a narrow correction
	}
	return mergeReserve
}

func (b *wfaBatch) canAddPart(d *wfaDocument) bool {
	v := b.active[d.ID]
	if v == nil || v.report == nil || v.report.cells == nil {
		return b.remainingTokens(d) >= mergeReserve+int64(d.inFlight()+1)*partReserve
	}
	// No full-document merge call is required for matching cells. Leave
	// headroom for outstanding calls on other active workbooks as well.
	const readerReserve = 1400
	global := b.Policy.TokenCap
	for _, other := range b.Documents {
		global -= other.Tokens
		if o := b.active[other.ID]; other != d && o != nil && o.stopping == "" {
			cost := int64(partReserve)
			if o.report != nil && o.report.cells != nil {
				cost = readerReserve
			}
			global -= o.report.reserve() + int64(other.inFlight())*cost
		}
	}
	return min(global, b.Policy.DocumentCap-d.Tokens) >= v.report.reserve()+int64(d.inFlight()+1)*readerReserve
}

// Only the batch loop changes visit state. The writer can draft while
// subtask sessions work and uses their evidence in its original history.
func (b *wfaBatch) advanceReport(v *wfaVisit, now time.Time) error {
	s, d := v.report, v.d
	if s.phase == "wait" {
		if d.inFlight() > 0 {
			return nil
		}
		if d.readyPart() >= 0 && d.reviewSlots() > 0 && b.canAddPart(d) && d.left() >= 75*time.Second && (d.Round != 1 || d.Allowance*13/15-d.Used >= 15*time.Second) {
			return nil
		}
		packet, err := v.desk.packet(v.ctx, s.owner.worker, v.desk.ownerMail)
		if err != nil {
			return err
		}
		if s.cells != nil {
			return b.mergeCells(v, now, packet)
		}
		d.Metrics.Wait += now.Sub(s.waiting)
		var missed []string
		for _, p := range d.Parts {
			if p.State != "delivered" {
				missed = append(missed, p.ID)
			}
		}
		task := "Cross-check the independent findings against the source. Resolve discrepancies using the original data. Complete any missing parts yourself. The quote is a verified excerpt. A hypothesis or peer agreement still needs checking. Cite the Part identifier for each result used. "
		if b.Policy.PerDoc == 1 {
			task = "Recheck your own draft against the source. Use no peer references. "
		}
		// Only the roster of missing work comes from the local plan.
		s.askWith(v, "merge", task+sheetAnswerContract+"\nMissing checks: "+jsonText(missed)+"\nCoordinator: "+jsonText(s.reminders), packet)
		return nil
	}
	var result reportReply
	select {
	case result = <-s.reply:
		s.reply = nil
	default:
		return nil
	}
	if result.err != nil {
		return fmt.Errorf("model call failed during %s (%T)", s.phase, result.err)
	}
	d.Metrics.OwnerReads += result.reads
	switch s.phase {
	case "plan":
		var proposal struct{ Parts []sheetPart }
		err := decodeSheet(result.text, &proposal)
		rawCount := len(proposal.Parts)
		proposal.Parts = slices.DeleteFunc(proposal.Parts, func(p sheetPart) bool { return writerOwned(p, sheetFormats[d.ID].output) })
		d.Metrics.RetainedByWriter += rawCount - len(proposal.Parts)
		parts, dupes, planErr := compileParts(proposal.Parts, v.files)
		if err != nil || planErr != nil || len(parts) == 0 {
			fallback := goalParts(b.docs[d.ID].task.Goals, nil)
			for i := range fallback {
				fallback[i].Product = "Intermediate checked rows for " + fallback[i].ID
			}
			parts, dupes, planErr = compileParts(fallback, v.files)
			if planErr != nil {
				return planErr
			}
			d.Metrics.Fallbacks++
		}
		d.Parts = parts
		d.Metrics.Proposed += len(parts) + dupes + rawCount - len(proposal.Parts)
		d.Metrics.Duplicate += dupes
		if err := atomicWFAFile(filepath.Join(s.owner.folder, "plan.json"), []byte(jsonText(parts))); err != nil {
			return err
		}
		s.ask(v, "draft", "Build your own provisional report now from the source. Check calculations and preserve identifiers. Return the provisional report as JSON. Teammates will return independent checks separately.")
	case "resolve":
		repairs, _, _ := s.cells.layout.parse(result.text, s.cells.unresolved)
		return b.completeCells(v, repairs)
	case "draft":
		if s.cells != nil {
			if err := s.cells.capture(s, result.text); err != nil {
				return err
			}
		}
		s.waiting = now
		s.phase = "wait"
	case "merge", "revision":
		answer, err := s.decode(result.text)
		if err != nil {
			if s.retried {
				return err
			}
			s.retried = true
			s.ask(v, s.phase, "The envelope was invalid. "+sheetAnswerContract)
			return nil
		}
		if err := checkSheetCoverage(d.ID, v.files, answer.Report); err != nil {
			if s.retried {
				return err
			}
			s.retried = true
			d.Metrics.CoverageRepairs++
			s.ask(v, s.phase, "The report failed a source coverage check: "+err.Error()+". Correct the report based on the source. "+sheetAnswerContract)
			return nil
		}
		s.merged = answer
		if s.phase == "merge" && d.Limit > 1 && d.left() > 15*time.Second {
			if b.remainingTokens(d) < verificationReserve {
				d.Metrics.BudgetSkips++
				return b.completeReport(v)
			}
			s.ask(v, "check", s.request+"\nProposed report: "+string(answer.Report)+"\nRecompute every decision, arithmetic, date and identifier from source rows. For time comparisons subtract the timestamps exactly. Report only definite discrepancies. If the report matches your final calculations, mark valid true and give no correction. Respond with {\"valid\":true or false,\"correction\":\"specific changes, or empty if correct\"}.")
			return nil
		}
		return b.completeReport(v)
	case "check":
		var verdict struct {
			Valid      bool
			Correction string
		}
		if err := decodeSheet(result.text, &verdict); err != nil {
			return fmt.Errorf("invalid independent review")
		}
		if !verdict.Valid && strings.TrimSpace(verdict.Correction) != "" {
			d.Metrics.Revisions++
			s.ask(v, "revision", "Recalculate any disputed items. The reviewer returned: "+verdict.Correction+"\n"+sheetAnswerContract)
			return nil
		}
		return b.completeReport(v)
	}
	return nil
}

// Never start a new call at the token cutoff. A completed, structurally
// valid merge that has not yet been submitted can still be graded locally.
// An explicit pause, expired clock or rejected candidate takes precedence.
func (b *wfaBatch) flushAtTokenLimit(v *wfaVisit) {
	s := v.report
	if s == nil || v.stopping != "" || v.ctx.Err() != nil || v.d.left() == 0 {
		return
	}
	if s.cells != nil {
		if err := b.flushCells(v); err != nil {
			v.d.Issue = err.Error()
		}
		return
	}
	if s.reply == nil {
		return
	}
	var answer sheetAnswer
	switch s.phase {
	case "check":
		select {
		case result := <-s.reply:
			s.reply = nil
			var check struct{ Valid bool }
			if result.err != nil || decodeSheet(result.text, &check) != nil || !check.Valid {
				return
			}
		default:
			v.d.Metrics.BudgetSkips++
		}
		answer = s.merged
	case "merge", "revision":
		select {
		case result := <-s.reply:
			s.reply = nil
			if result.err != nil {
				return
			}
			v.d.Metrics.OwnerReads += result.reads
			a, err := s.decode(result.text)
			if err != nil || checkSheetCoverage(v.d.ID, v.files, a.Report) != nil {
				return
			}
			answer = a
		default:
			return
		}
	default:
		return
	}
	if err := b.publish(v, answer); err != nil {
		v.d.Issue = err.Error()
	}
}

func (b *wfaBatch) completeReport(v *wfaVisit) error {
	if err := b.publish(v, v.report.merged); err != nil {
		return err
	}
	b.stop(v, "writer_finished")
	return nil
}
