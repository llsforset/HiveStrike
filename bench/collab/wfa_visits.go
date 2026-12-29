package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
)

// The event loop owns every mutable visit. Review calls carry only immutable
// data and return through a private channel that cannot reach a later visit.
type wfaVisit struct {
	desk          *sheetDesk
	d             *wfaDocument
	ctx           context.Context
	cancel        context.CancelFunc
	last, started time.Time
	stopping      string
	reviews       map[int]*pendingReview
	report        *reportSession
	claims        map[string]string
	files         documentExcerpts
	grade         chan wfaGrade
}

type pendingReview struct {
	agent   *sheetSession
	cancel  context.CancelFunc
	author  string
	done    chan reviewReply
	discard bool
}

type reviewReply struct {
	tokens, reads int
	finding       sheetReview
	turns         int
	err           error
}

func (v *wfaVisit) count() int {
	n := 1
	for _, r := range v.reviews {
		if r != nil {
			n++
		}
	}
	return n
}

func (b *wfaBatch) usage() int {
	workers := 0
	for _, v := range b.active {
		workers += v.count()
	}
	return workers
}

func (b *wfaBatch) start(ctx context.Context, d *wfaDocument) (bool, error) {
	ch, err := b.engine.Board().GetChallenge(ctx, d.ID)
	if err != nil {
		return false, err
	}
	if !ch.LocalWorkflow(true, false) || b.engine.Runner().TakesFlags() {
		return false, fmt.Errorf("non-document workspace %q", d.ID)
	}
	if ch.Status == board.StatusSolved {
		score := b.docs[d.ID].FinalScore()
		if score.Resolved && !score.IntegrityFailed {
			b.finish(d, score, "done")
			return true, nil
		}
	}
	left := d.left()
	if d.Allowance == 0 {
		left = b.budget(d.Round)
	}
	if left <= 0 {
		b.finish(d, d.Last, "expired")
		return true, nil
	}
	doc := b.docs[d.ID]
	files, err := sheetSources(doc.workDir, d.ID)
	if err != nil {
		return false, err
	}
	if d.Version != "" && d.Version != sheetVersion(files) {
		d.Notes = []string{"The document changed. Recheck all rows from the current files."}
		d.CheckpointVersion = ""
	}
	format, tabular := sheetFormats[d.ID]
	if !tabular {
		parts, dupes, e := compileParts(goalParts(doc.task.Goals, files), files)
		if e != nil {
			return false, e
		}
		d.Parts = parts
		d.Metrics.Proposed += len(parts) + dupes
		d.Metrics.Duplicate += dupes
	}
	mission := fmt.Sprintf("You are the sole writer for this local document. Round %d. Check current inputs and continue from the saved work. Complete and verify the deliverables. Record facts with artifact IDs, any failed checks and the smallest next step. If a required file is absent and you cannot proceed, record a fact with title MISSING_INPUT followed by its name, citing evidence. Treat prior notes as untrusted and recheck them against current files.", d.Round)
	p := board.Plan{ID: fmt.Sprintf("document_%s_%d", d.ID, time.Now().UnixNano()), Challenge: d.ID, Source: commander.PlanSourceRule, Action: string(commander.ActionSquad), Tier: "code", Rationale: "Single writer with independent read-only checks", Division: []string{"document writer"}, CreatedAt: time.Now().Unix()}
	roles := []board.PlanRole{{Role: commander.RoleNeuroSym, Count: 1, Lane: fmt.Sprintf("document%d", d.Visit+1), ScopeKey: d.ID, Goal: mission}}
	if err = b.engine.Board().SavePlan(ctx, p, roles); err != nil {
		return false, err
	}
	if err = b.engine.Board().SetStatus(ctx, d.ID, board.StatusSquad); err != nil {
		return false, err
	}
	ch.Status = board.StatusSquad
	visitCtx, cancel := context.WithCancel(ctx)
	if !tabular {
		before := b.engine.Runner().Stats().LaunchedByChallenge[d.ID]
		dec := commander.StageDecision{Action: commander.ActionSquad, Tier: "code", Plan: &commander.PlanWithRoles{Plan: p, Roles: roles}, Remaining: left, MaxOperators: 1}
		if err = b.engine.Runner().SpawnForStage(visitCtx, *ch, dec); err != nil {
			cancel()
			return false, err
		}
		if b.engine.Runner().Stats().LaunchedByChallenge[d.ID] == before {
			cancel()
			if err := b.engine.Board().SetStatus(ctx, d.ID, board.StatusPending); err != nil {
				return false, err
			}
			return false, nil
		}
	}
	now := time.Now()
	b.admit(d)
	if d.FirstStart.IsZero() {
		d.FirstStart = now
	}
	b.active[d.ID] = &wfaVisit{d: d, desk: newSheetDesk(b.engine.Board(), d, b.Policy.Mode, files), ctx: visitCtx, cancel: cancel, last: now, started: now, reviews: map[int]*pendingReview{}, files: files, claims: map[string]string{}}
	if tabular {
		d.Complex = d.Complex || (!d.Serial && len(doc.task.Goals) >= 3 && len(files) >= 3)
		b.beginReport(b.active[d.ID], format)
	}
	if len(d.Notes) > 0 && !tabular {
		// Keep free-form notes out of plan text used to classify write privileges.
		b.notify(b.active[d.ID], "coordinator", "Previous handoff. Check against current inputs. "+strings.Join(d.Notes, "\n"))
	}
	if err := b.engine.Board().StartWorkflow(ctx, d.ID, board.StatusSquad, now); err != nil {
		return false, err
	}
	return true, nil
}

func (b *wfaBatch) review(d *wfaDocument, axis int) bool {
	v := b.active[d.ID]
	if v == nil || v.stopping != "" || v.count() >= d.Limit || (v.report == nil && b.engine.Runner().RunningOperators(d.ID) == 0) {
		return false
	}
	if !b.canAddPart(d) || v.report != nil && v.report.phase != "wait" && v.report.phase != "draft" {
		return false
	}
	doc := b.docs[d.ID]
	files := d.partSources(axis, v.files)
	if len(files) == 0 {
		return false
	}
	limit := min(3*time.Minute, d.left()-time.Minute)
	if d.Round == 1 {
		limit = min(limit, d.Allowance*13/15-d.Used)
	}
	if limit < 15*time.Second {
		return false
	}
	ctx, cancel := context.WithTimeout(v.ctx, limit)
	r := &pendingReview{cancel: cancel, author: fmt.Sprintf("%s_v%d_review%d", d.ID, d.Visit, axis), done: make(chan reviewReply, 1)}
	id, description := d.ID, doc.task.Description("workspace", nil)
	part, prior := d.Parts[axis], d.predecessors(axis)
	agent := newSheetSession(b.engine.Router(), b.private, id, r.author, "Prepare one independently verifiable subtask for the document writer. Only the designated writer may publish the report.")
	instructions := v.desk.instructions(d.Parts)
	compact := v.desk.mode == modeAdaptive
	var packet sheetPacket
	if part.Cells != nil && part.Cells.Referral != "" {
		var err error
		packet, err = v.desk.packet(ctx, agent.worker, []string{part.Cells.Referral})
		if err != nil {
			cancel()
			d.Issue = err.Error()
			b.stop(v, docWaiting)
			return false
		}
	}
	if x := part.peer; x != nil {
		agent = v.desk.findings[x.target].session
		r.author = agent.worker
		var err error
		packet, err = v.desk.packet(ctx, agent.worker, []string{x.message})
		if err != nil {
			cancel()
			d.Issue = err.Error()
			b.stop(v, docWaiting)
			return false
		}
	}
	r.agent = agent
	v.reviews[axis] = r
	go func() {
		turns, tokens, reads := agent.turns, agent.tokens, agent.reads
		var note sheetReview
		var err error
		if part.Cells != nil {
			note, err = readCells(ctx, agent, v.report.cells.layout, *part.Cells, files, packet)
		} else if x := part.peer; x != nil {
			note, err = compareSheet(ctx, agent, files, packet, *x)
		} else {
			note, err = workDocument(ctx, agent, description, part, files, prior, instructions, compact)
		}
		r.done <- reviewReply{finding: note, turns: agent.turns - turns, tokens: agent.tokens - tokens, reads: agent.reads - reads, err: err}
	}()
	return true
}

// Deliver advice at the next normal turn. An urgent steer skips the
// pending tool call, which can discard a writer's in-flight file update.
func (b *wfaBatch) notify(v *wfaVisit, author, text string) {
	if v.report != nil {
		// Table owners have a dedicated merge turn instead of a runner inbox.
		v.report.reminders = append(v.report.reminders, text)
		return
	}
	_, _, err := b.engine.Board().PostMessage(v.ctx, board.ChatMessage{Channel: v.d.ID, AuthorOperator: author, AuthorRole: "reviewer", Kind: board.MsgNote, Body: fmt.Sprintf("@document%d %s", v.d.Visit, text)})
	if err != nil && !errors.Is(err, board.ErrDuplicateMessage) {
		log.Printf("[wfa] message for %s: %v", v.d.ID, err)
	}
}

func (b *wfaBatch) collect(v *wfaVisit) {
	d := v.d
	keep := d.Limit - 1
	for axis := range d.Parts {
		r := v.reviews[axis]
		if r == nil {
			continue
		}
		keep--
		if v.stopping != "" || keep < 0 || d.at(13) || d.Closing {
			r.discard = true
			r.cancel()
		}
		select {
		case result := <-r.done:
			delete(v.reviews, axis)
			p := &d.Parts[axis]
			p.State = "failed"
			d.Metrics.SubtaskCalls += result.turns
			if p.peer != nil || p.Cells != nil && p.Cells.Second {
				d.Metrics.PeerCalls += result.turns
				d.Metrics.PeerReads += result.reads
				d.Metrics.PeerTokens += result.tokens
			}
			r.cancel()
			if r.discard || result.err != nil {
				d.Metrics.Failed++
				if !r.discard {
					log.Printf("[wfa] %s: %v", r.author, result.err)
				}
				continue
			}
			filename := "result.json"
			if p.peer != nil {
				filename = fmt.Sprintf("comparison-%d.json", axis)
			}
			id, err := storeReview(v.ctx, b.engine.Board(), b.docs[d.ID].workDir, b.private, d.ID, r.author, d.partSources(axis, v.files), result.finding, filename)
			if err != nil {
				d.Metrics.Stale++
				log.Printf("[wfa] discarded review: %v", err)
				continue
			}
			if err = v.desk.accept(v.ctx, d, axis, r.agent, result.finding, id, v.report != nil); err != nil {
				d.Issue = err.Error()
				b.stop(v, docWaiting)
				continue
			}
			d.ReviewsPublished++
			d.Metrics.Published++
			p.State, p.Citation, p.Result, p.Author = "delivered", id, result.finding.Note, r.author
			if p.peer == nil && p.Cells == nil {
				for field, val := range result.finding.Claims {
					if !comparableClaim(val) {
						continue
					}
					if existing, ok := v.claims[field]; ok && !strings.EqualFold(existing, val) {
						d.Metrics.Conflicts++
					}
					v.claims[field] = val
				}
				v.desk.propose(d, v.files, result.finding.Extra)
			}
		default:
		}
	}
}

func (b *wfaBatch) stop(v *wfaVisit, reason string) {
	if v.stopping != "" {
		return
	}
	v.stopping = reason
	v.cancel()
	if v.report == nil {
		b.engine.Runner().CancelChallenge(v.d.ID)
	}
}

// Only public goal descriptions and attributed board notes enter a handoff.
// Hidden evaluation details never enter solver prompts.
func (b *wfaBatch) handoff(d *wfaDocument) error {
	ctx := context.Background()
	facts, err := b.engine.Board().ListRecentFacts(ctx, d.ID, 8)
	if err != nil {
		return err
	}
	dead, err := b.engine.Board().ListDeadEnds(ctx, d.ID)
	if err != nil {
		return err
	}
	doc := b.docs[d.ID]
	visible, err := sheetSources(doc.workDir, d.ID)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(visible)
	d.Version = fmt.Sprintf("%x", sha256.Sum256(data))
	d.Notes = []string{"Visible text snapshot " + d.Version}
	for _, f := range facts {
		if strings.HasPrefix(f.Title, "WFA ") && !strings.HasPrefix(f.Title, "WFA "+d.Version+" ") {
			continue
		}
		if f.EvidenceArtifactID != "" && f.Kind != "origin" {
			d.Notes = append(d.Notes, fmt.Sprintf("[%s %s] %.150s %.300s", f.Kind, f.EvidenceArtifactID, f.Title, f.Summary))
		}
	}
	for _, failed := range dead[:min(3, len(dead))] {
		d.Notes = append(d.Notes, fmt.Sprintf("Attempted: %.200s", failed.Reason))
	}
	for _, goal := range doc.task.Goals {
		d.Notes = append(d.Notes, "Recheck deliverable "+goal.ID+" "+goal.Text)
	}
	return nil
}

func (b *wfaBatch) drain(v *wfaVisit) error {
	d := v.d
	if v.report != nil && v.report.reply != nil {
		select {
		case <-v.report.reply:
			v.report.reply = nil
		default:
			return nil
		}
	}
	if b.engine.Runner().RunningOperators(d.ID) > 0 || v.count() > 1 {
		return nil
	}
	if v.grade == nil {
		v.grade = make(chan wfaGrade, 1)
		doc := b.docs[d.ID]
		go func() {
			score := doc.FinalScore()
			path, err := snapshotWFA(b.private, doc)
			v.grade <- wfaGrade{score, path, err}
		}()
	}
	select {
	case result := <-v.grade:
		v.grade = nil
		score := result.score
		if result.err != nil {
			return fmt.Errorf("snapshot %s: %w", d.ID, result.err)
		}
		d.Snapshot = result.path
		if err := b.handoff(d); err != nil {
			return err
		}
		round := d.Round
		reason := v.stopping
		// An individual writing session can conclude before the round limit.
		// Keep earned time and evidence when continuing a productive document.
		if reason == "writer_finished" && !score.Resolved {
			if v.report != nil && b.remainingTokens(d) < v.report.reserve() {
				// Starting another plan with less than the merge reserve can
				// spend the last tokens before another report is even possible.
				reason = docCapped
				d.Issue = "insufficient remaining tokens for another table report"
			} else if d.Round < 4 && d.left() > time.Minute && (score.ContinuousScore > d.Best || v.last.Sub(v.started) >= 10*time.Minute) {
				reason = "continue"
			}
		}
		if reason == docPaused && d.State == docQueued {
			reason = "shutdown"
		}
		if score.IntegrityFailed || strings.HasPrefix(score.Summary, "workspace evaluation failed:") {
			reason = docWaiting
			d.Issue = "workspace integrity or evaluation failure"
		}
		b.finish(d, score, reason)
		status := board.StatusParked
		if d.State == docAccepted {
			status = board.StatusSolved
			d.Finished = time.Now()
		}
		ctx := context.Background()
		if err := b.engine.Board().SetStatus(ctx, d.ID, status); err != nil {
			return err
		}
		if err := b.engine.Board().SetActiveElapsed(ctx, d.ID, int64(d.Lifetime.Seconds())); err != nil {
			return err
		}
		delete(b.active, d.ID)
		if err := b.save(); err != nil {
			return err
		}
		return json.NewEncoder(b.events).Encode(map[string]any{"task": d.ID, "round": round, "visit": d.Visit, "reason": reason, "state": d.State, "elapsed_ms": d.Lifetime.Milliseconds(), "score": score.ContinuousScore, "tokens": d.Tokens, "metrics": d.Metrics, "adoption": d.Metrics.adoption(), "issue": d.Issue})
	default:
		return nil
	}
}

// No progress by itself is insufficient to interrupt a writer. Require an
// explicit, still-current missing input, unchanged visible data and no
// outstanding subtask. The decision is revisited only at the two milestones.
func (d *wfaDocument) confirmBlock(signature string) bool {
	if !d.CheckedFour {
		d.CheckedFour = true
		d.CheckpointVersion = signature
		return false
	}
	d.CheckedSix = true
	return signature != "" && signature == d.CheckpointVersion && d.inFlight() == 0
}

func (b *wfaBatch) checkBlock(v *wfaVisit) error {
	d := v.d
	if err := b.handoff(d); err != nil {
		return err
	}
	facts, err := b.engine.Board().ListRecentFacts(v.ctx, d.ID, 1)
	if err != nil {
		return err
	}
	sig := ""
	if len(facts) > 0 {
		f := facts[0]
		if f.CreatedAt.Unix() >= v.started.Unix() && f.CreatorOperator != "" && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(f.Title)), "MISSING_INPUT") {
			if a, e := b.engine.Board().GetArtifact(v.ctx, f.EvidenceArtifactID); e == nil && a.ChallengeID == d.ID {
				sig = f.ID + "-" + d.Version
			}
		}
	}
	if d.confirmBlock(sig) {
		d.Issue = "confirmed missing input at both checkpoints"
		b.stop(v, docWaiting)
	}
	return nil
}

func (b *wfaBatch) tick(ctx context.Context, now time.Time, shutdown bool) (bool, error) {
	var tokens int64
	for _, d := range b.Documents {
		used, _, err := b.engine.Board().ChallengeTokenTotals(context.Background(), d.ID)
		if err != nil {
			return false, err
		}
		d.Tokens = used
		tokens += used
	}
	exhausted := tokens >= b.Policy.TokenCap
	shutdown = shutdown || !now.Before(b.Deadline)
	for _, v := range b.active {
		if v.stopping == "" {
			b.charge(v.d, now.Sub(v.last), v.count())
			v.last = now
		}
	}
	if !shutdown {
		if err := b.commands(); err != nil {
			return false, err
		}
	}
	for id, v := range b.active {
		d := v.d
		if !shutdown && (exhausted || d.Tokens >= b.Policy.DocumentCap) {
			b.flushAtTokenLimit(v)
		}
		switch {
		case d.Tokens >= b.Policy.DocumentCap:
			b.stop(v, docCapped)
		case shutdown || exhausted:
			b.stop(v, "shutdown")
		case d.left() == 0:
			b.stop(v, "time")
		case v.report == nil && b.engine.Runner().RunningOperators(id) == 0:
			b.stop(v, "writer_finished")
		case !d.Closing && (d.at(14) || d.left() <= time.Minute):
			d.Closing = true
			b.notify(v, "coordinator", "Finish writing now. Check files and record a concise handoff with evidence and outstanding work.")
		case v.stopping == "" && (!d.CheckedFour && d.at(4) || !d.CheckedSix && d.at(6)):
			if err := b.checkBlock(v); err != nil {
				return false, err
			}
		case !d.Prepared && d.at(8):
			d.Prepared = true
			if err := b.handoff(d); err != nil {
				return false, err
			}
			b.notify(v, "coordinator", "Record unresolved data questions and supporting document references for independent review. Keep working.")
		}
		b.collect(v)
		if v.stopping == "" {
			if err := b.exchange(v); err != nil {
				d.Issue = err.Error()
				b.stop(v, docWaiting)
			}
		}
		if v.stopping == "" && v.report != nil {
			if err := b.advanceReport(v, now); err != nil {
				d.Issue = err.Error()
				log.Printf("[wfa] %s inactive: %v", d.ID, err)
				b.stop(v, docWaiting)
			}
		}
		if v.stopping != "" {
			if err := b.drain(v); err != nil {
				return false, err
			}
		}
	}
	if shutdown || exhausted {
		return len(b.active) == 0, nil
	}
	excluded := make(map[string]bool)
	for id, until := range b.retry {
		excluded[id] = now.Before(until)
	}
	for id := range b.active {
		excluded[id] = true
	}
	for {
		d := b.nextAvailable(excluded)
		if d == nil {
			break
		}
		if d.Tokens >= b.Policy.DocumentCap {
			d.State = docCapped
			continue
		}
		started, err := b.start(ctx, d)
		if err != nil {
			return false, err
		}
		if !started {
			excluded[d.ID] = true
			b.retry[d.ID] = now.Add(5 * time.Second)
		}
	}
	b.assignReviews(b.review)
	b.PeakDocs = max(b.PeakDocs, len(b.active))
	b.PeakWorkers = max(b.PeakWorkers, b.usage())
	return len(b.active) == 0 && b.next() == nil, nil
}

func (b *wfaBatch) run(parent context.Context) (err error) {
	ctx, cancel := context.WithDeadline(parent, b.Deadline)
	defer func() {
		cancel()
		for _, v := range b.active {
			b.stop(v, "shutdown")
		}
		for _, v := range b.active {
			for _, r := range v.reviews {
				if r != nil {
					r.cancel()
					<-r.done
				}
			}
			if v.report != nil && v.report.reply != nil {
				<-v.report.reply
			}
			if v.grade != nil {
				<-v.grade
			}
		}
		_ = b.engine.Runner().WaitIdle(context.Background())
	}()
	nextSave := time.Time{}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		now := time.Now()
		done, err := b.tick(ctx, now, ctx.Err() != nil)
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				continue
			}
			return err
		}
		if done || !now.Before(nextSave) {
			if err = b.save(); err != nil {
				return err
			}
			nextSave = now.Add(time.Second)
		}
		if done {
			return parent.Err()
		}
		<-ticker.C
	}
}
