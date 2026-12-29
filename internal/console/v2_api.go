package console

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

func (c *Console) openRunBoard(ctx context.Context, runID string) (target *board.Board, scopedRunID string, closer func(), extraFlags []string, err error) {
	runID = strings.TrimSpace(runID)
	if runID == "" || runID == "all" {
		return c.board, "", func() {}, nil, nil
	}
	if runID == "current" {
		return c.board, c.board.CurrentRunID(), func() {}, nil, nil
	}
	if strings.HasPrefix(runID, board.ArchivePrefix) {
		ab, _, err := board.OpenArchiveDB(c.historyDir, runID)
		if err != nil {
			return nil, "", nil, nil, err
		}
		flags, _ := ab.SubmittedFlags(ctx)
		sort.Slice(flags, func(i, j int) bool { return len(flags[i]) > len(flags[j]) })
		return ab, "", func() { _ = ab.Close() }, flags, nil
	}
	if _, err := c.board.GetRun(ctx, runID); err != nil {
		return nil, "", nil, nil, err
	}
	return c.board, runID, func() {}, nil, nil
}

func (c *Console) quietWithExtra(text string, extraFlags []string) string {
	for _, f := range extraFlags {
		if f != "" {
			text = strings.ReplaceAll(text, f, "[flag]")
		}
	}
	return c.quiet(text)
}

func (c *Console) quietTelemetry(rep *board.TelemetryReport, extraFlags []string) {
	if rep == nil {
		return
	}
	for i := range rep.Challenges {
		ch := &rep.Challenges[i]
		ch.Title = c.quietWithExtra(ch.Title, extraFlags)
		for j := range ch.Flags {
			ch.Flags[j].LastResponse = c.quietWithExtra(ch.Flags[j].LastResponse, extraFlags)
		}
	}
}

func (c *Console) apiRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	runs, err := c.board.ListRuns(ctx)
	if err != nil {
		apiError(w, err)
		return
	}
	archives, err := board.DiscoverArchiveDBs(ctx, c.historyDir)
	if err == nil && len(archives) > 0 {
		runs = append(runs, archives...)
	}
	// Always expose an explicit all-time aggregate entry at the start when no
	// live/recorded runs exist yet, or after the live run when multiple runs exist.
	allRec := board.RunRecord{
		ID:       "all",
		Label:    "全部累计 (当前数据库)",
		Mode:     "aggregate",
		Source:   "all",
		Status:   "archived",
		ReadOnly: true,
	}
	if c.board.CurrentRunID() != "" {
		allRec.ReadOnly = false
	}
	if len(runs) == 0 {
		allRec.Current = true
		runs = []board.RunRecord{allRec}
	} else {
		runs = append(runs, allRec)
	}
	writeJSON(w, map[string]any{
		"current_run_id": c.board.CurrentRunID(),
		"runs":           runs,
	})
}

func (c *Console) apiTelemetry(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.URL.Query().Get("run"))
	c.serveRunTelemetry(w, r, runID)
}

func (c *Console) apiRunTelemetry(w http.ResponseWriter, r *http.Request) {
	c.serveRunTelemetry(w, r, r.PathValue("id"))
}

func (c *Console) serveRunTelemetry(w http.ResponseWriter, r *http.Request, runID string) {
	ctx := r.Context()
	target, scopedID, closeFn, extraFlags, err := c.openRunBoard(ctx, runID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer closeFn()
	rep, err := target.TelemetryForRun(ctx, scopedID)
	if err != nil {
		apiError(w, err)
		return
	}
	if runID != "" {
		rep.RunID = runID
	}
	if target == c.board && c.dedupHits != nil && (scopedID == "" || scopedID == c.board.CurrentRunID()) {
		rep.DedupHits = c.dedupHits()
	}
	c.quietTelemetry(rep, extraFlags)
	writeJSON(w, rep)
}

func (c *Console) apiRunRooms(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	runID := r.PathValue("id")
	target, scopedID, closeFn, _, err := c.openRunBoard(ctx, runID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer closeFn()
	channels, err := target.ChannelsOfRun(ctx, scopedID)
	if err != nil {
		apiError(w, err)
		return
	}
	type room struct {
		Channel string `json:"channel"`
		Lines   int    `json:"messages"`
		Open    int    `json:"help_open"`
	}
	openByCh := map[string]int{}
	if target == c.board && (scopedID == "" || scopedID == c.board.CurrentRunID()) {
		if open, err := c.unclosedHelp(ctx); err == nil {
			for _, h := range open {
				openByCh[h.Channel]++
			}
		}
	}
	out := make([]room, 0, len(channels))
	for ch, n := range channels {
		out = append(out, room{Channel: ch, Lines: n, Open: openByCh[ch]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Channel == board.GlobalChannel {
			return true
		}
		if out[j].Channel == board.GlobalChannel {
			return false
		}
		return out[i].Channel < out[j].Channel
	})
	writeJSON(w, out)
}

func (c *Console) apiRunRoom(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	runID := r.PathValue("id")
	channel := r.PathValue("channel")
	target, scopedID, closeFn, extraFlags, err := c.openRunBoard(ctx, runID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer closeFn()
	msgs, err := target.MessagesOfRun(ctx, scopedID, channel, 0)
	if err != nil {
		apiError(w, err)
		return
	}
	views := make([]messageView, 0, len(msgs))
	for _, m := range msgs {
		views = append(views, messageView{
			ID: m.ID, Ref: m.Ref(), Seq: m.Seq, Author: m.AuthorOperator, Role: m.AuthorRole, Kind: m.Kind,
			Body: c.quietWithExtra(m.Body, extraFlags), ReplyTo: m.ReplyTo, ArtifactID: m.ArtifactID, BasedOn: m.BasedOn, At: m.CreatedAt,
		})
	}
	writeJSON(w, roomView{Channel: channel, Messages: views})
}

func (c *Console) apiChallengeGraph(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	q := r.URL.Query()
	includeReads := q.Get("reads") == "1" || strings.EqualFold(q.Get("reads"), "true")
	includeCalls := q.Get("calls") == "1" || strings.EqualFold(q.Get("calls"), "true")
	g, err := c.board.GraphFor(r.Context(), id, includeReads, includeCalls)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	c.quietGraph(g)
	writeJSON(w, g)
}

func (c *Console) apiOperatorCalls(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	rawCalls, err := c.board.OperatorCallsOf(r.Context(), id)
	if err != nil {
		apiError(w, err)
		return
	}
	out := make([]board.GraphCall, 0, len(rawCalls))
	for _, rc := range rawCalls {
		gc := board.GraphCallOf(rc)
		gc.Arguments = c.quiet(gc.Arguments)
		gc.Result = c.quiet(gc.Result)
		out = append(out, gc)
	}
	writeJSON(w, map[string]any{
		"operator_id": id,
		"calls":       out,
	})
}

func (c *Console) apiAllowlist(w http.ResponseWriter, _ *http.Request) {
	ids := []string{}
	canControl := false
	if ac, ok := c.operator.(AllowlistController); ok {
		canControl = true
		if cur := ac.Allowlist(); len(cur) > 0 {
			ids = append(ids, cur...)
		}
	}
	writeJSON(w, map[string]any{
		"challenges":  ids,
		"can_control": canControl,
	})
}
