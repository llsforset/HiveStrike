package operators

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/commander"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
	"github.com/llsforset/blacklance/internal/runtime"
	_ "modernc.org/sqlite"
)

// Workspace plans keep one entry per assignment, including repeated roles.
// A busy lane must leave a hole in the queue, not advance a shared cursor.
type workflowStatus uint8

const (
	waitingForWork workflowStatus = iota
	working
	delivered
	missingInput
)

type workflowLine struct {
	role                               board.PlanRole
	wave                               int
	status                             workflowStatus
	readOnly, exclusive, needsEvidence bool
}

type workflowPlan struct{ lines []workflowLine }

// workflowReadOnly infers read-only intent from free text ONLY when an explicit
// read-only directive is present AND the text neither negates read-only nor
// assigns write/mutation/CLI-execution responsibilities.
func workflowReadOnly(text string) bool {
	low := strings.ToLower(text)
	hasDirective := strings.Contains(low, "do not mutate") ||
		strings.Contains(low, "without mutating") ||
		strings.Contains(low, "read-only") ||
		strings.Contains(low, "read only") ||
		strings.Contains(low, "只读审阅") ||
		strings.Contains(low, "只读检查")
	if !hasDirective {
		return false
	}
	for _, neg := range []string{
		"not read-only",
		"not read only",
		"never make this operator read-only",
		"never make this operator read only",
		"never read-only",
		"non-read-only",
		"execution-capable",
	} {
		if strings.Contains(low, neg) {
			return false
		}
	}
	for _, writeVerb := range []string{
		"write submission/",
		"under submission/",
		"produce submission/",
		"produce the mutated",
		"execute all ",
		"execute the ",
		"execute mutations",
		"then execute",
		"then run ",
		"designated writer",
		"single batched python script",
		"run only sanctioned cli",
		"run the sanctioned cli",
		"using only ./bin/",
		"settle all",
		"read-only analyst",
		"read-only spec",
		"read-only in python",
		"state.db read-only",
		"sqlite read-only",
		"open read-only",
		"read-only register",
	} {
		if strings.Contains(low, writeVerb) {
			return false
		}
	}
	return true
}

func roleIsReadOnly(r board.PlanRole) bool {
	if r.ReadOnly {
		return true
	}
	if len(r.Deps) > 0 || strings.EqualFold(strings.TrimSpace(r.Lane), "cross-branch-synth") ||
		strings.Contains(strings.ToLower(r.ScopeKey), "writer") {
		return false
	}
	return workflowReadOnly(r.Goal + " " + r.Focus)
}

func newWorkflowPlan(roles []board.PlanRole) *workflowPlan {
	ordered, ends := orderPlanWavesFor(roles, true)
	hasExplicitRO := false
	for _, r := range ordered {
		if r.ReadOnly {
			hasExplicitRO = true
			break
		}
	}
	w := &workflowPlan{}
	wave := 0
	for _, role := range ordered {
		text := strings.ToLower(role.Goal + " " + role.Focus)
		readOnly := role.ReadOnly
		if !hasExplicitRO {
			readOnly = roleIsReadOnly(role)
		}
		// Ironclad safety guard: a sole operator on a workspace must never be
		// stripped of shell/write execution tools.
		if len(ordered) == 1 && !role.ReadOnly {
			readOnly = false
		}
		shared := !readOnly && (strings.Contains(text, "state.db") || strings.Contains(text, "submission/") || strings.Contains(text, "action_log") || strings.Contains(text, "ask_log"))
		for i := 0; i < role.Count; i++ {
			if wave < len(ends) && len(w.lines) == ends[wave] {
				wave++
			}
			w.lines = append(w.lines, workflowLine{role: role, wave: wave, readOnly: readOnly, exclusive: shared, needsEvidence: wave+1 < len(ends)})
		}
	}
	return w
}

// ready is called with the runner lock held. If an entire prerequisite wave
// failed without delivering ANY verified evidence, close the plan to dispatch
// and let the commander replan once peers finish. When a parallel wave has
// multiple readers and at least one delivered evidence, proceed cleanly so one
// flaky sibling cannot deadlock the downstream writer.
func (w *workflowPlan) ready() (wave int, pending bool) {
	waveDelivered := map[int]int{}
	waveMissing := map[int]int{}
	waveRunningOrWait := map[int]int{}
	for _, l := range w.lines {
		switch l.status {
		case delivered:
			waveDelivered[l.wave]++
		case missingInput:
			waveMissing[l.wave]++
		default:
			waveRunningOrWait[l.wave]++
		}
	}
	for _, l := range w.lines {
		if waveMissing[l.wave] > 0 && waveDelivered[l.wave] == 0 && waveRunningOrWait[l.wave] == 0 {
			return 0, false
		}
		if l.status != delivered && l.status != missingInput && !pending {
			wave = l.wave
			pending = true
		}
	}
	return wave, pending
}

func (sr *SquadRunner) launchWorkflow(ctx context.Context, ch board.Challenge, dec commander.StageDecision, plan *commander.PlanWithRoles) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	p := sr.launchedOf[ch.ID]
	if p.planID != plan.Plan.ID || p.workflow == nil {
		if sr.running[ch.ID] != 0 {
			return
		}
		p = planProgress{planID: plan.Plan.ID, workflow: newWorkflowPlan(plan.Roles)}
	}
	defer func() { sr.launchedOf[ch.ID] = p }()
	w := p.workflow
	wave, ok := w.ready()
	if !ok {
		return
	}
	limit := sr.maxOperators
	if dec.MaxOperators > 0 {
		limit = min(limit, dec.MaxOperators)
	}
	maxWriters := 0
	if sr.noFlags && ch.TaskKind != "" && ch.TaskKind != board.TaskCTF {
		maxWriters = sr.missions().EffectiveConcurrency(ch.TaskKind).MaxWritersPerTask
	}
	workingWriters := 0
	for _, l := range w.lines {
		if l.status == working && l.exclusive {
			return
		}
		if l.status == working && !l.readOnly {
			workingWriters++
		}
	}
	for idx := range w.lines {
		if sr.running[ch.ID] >= limit {
			break
		}
		line := &w.lines[idx]
		if line.wave != wave || line.status != waitingForWork {
			continue
		}
		r := line.role
		if line.exclusive && sr.running[ch.ID] != 0 {
			continue
		}
		if !line.readOnly && maxWriters > 0 && workingWriters >= maxWriters {
			continue
		}
		angle := fmt.Sprintf("plan%d", idx)
		owner := plan.Plan.ID + ":" + angle + ":" + r.Role
		if sr.lanes != nil && !sr.lanes.AcquireLane(ch.ID, r.Lane, r.ScopeKey, owner) {
			continue
		}
		line.status = working
		if !line.readOnly {
			workingWriters++
		}
		p.sent++
		role := OperatorRole(r.Role)
		sr.countOperatorLocked(ch.ID, role)
		sr.goRun(func() {
			if sr.lanes != nil {
				defer sr.lanes.ReleaseLane(ch.ID, r.Lane, r.ScopeKey, owner)
			}
			sr.runAssignment(ctx, ch, role, dec.Tier, "", angle, r.Signal, planGoal(r), line)
		})
		if line.exclusive {
			break
		}
	}
}

// A board entry is attributable only when this worker published it in
// this workspace with an artifact belonging to the same workspace.
func (sr *SquadRunner) workflowEvidence(ctx context.Context, id, worker string) bool {
	var ok bool
	err := sr.board.DB().QueryRowContext(ctx, `
      SELECT EXISTS (
       SELECT 1 FROM facts f JOIN artifacts a ON a.id=f.evidence_artifact_id AND a.challenge_id=f.challenge_id
       WHERE f.challenge_id=? AND f.creator_operator=? AND trim(f.title) <> '' AND f.kind <> 'origin'
      )`, id, worker).Scan(&ok)
	return err == nil && ok
}

// A read-only reviewer has no shell, interpreter, background jobs or file
// writer. Give its read-only tools board artifact references for the next wave.
type workflowReader struct {
	*runtime.ReadFileTool
	filter    *rtk.Filter
	challenge string
}

func (r workflowReader) Execute(ctx context.Context, args string) (string, error) {
	text, err := r.ReadFileTool.Execute(ctx, args)
	if err != nil || r.filter == nil || !strings.HasPrefix(text, "<untrusted_output ") {
		return text, err
	}
	result, err := r.filter.Process(ctx, r.challenge, "read_file", "read_file", text)
	if err != nil {
		return "", err
	}
	return "artifact_id=" + result.ArtifactID + "\n" + text, nil
}

// workflowSearchTool lets read-only analysts enumerate ALL files in large
// workspace subdirectories (e.g. 80+ policy files) and grep across them
// without ever receiving bash, py_repl, or write_file.
type workflowSearchTool struct {
	workDir   string
	filter    *rtk.Filter
	challenge string
}

func (s workflowSearchTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "search_files",
		Description: "Strictly read-only file listing and text search inside WORKSPACE. " +
			"Use action='list' to list ALL files under path (e.g. 'policies' or '.'), or action='grep' with pattern (case-insensitive regex/substring) to search across all text files under path. Returns an artifact_id for citation.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":  map[string]any{"type": "string", "description": "'list' or 'grep'"},
				"path":    map[string]any{"type": "string", "description": "Relative directory or file path inside WORKSPACE (default '.')"},
				"pattern": map[string]any{"type": "string", "description": "For action='grep': case-insensitive regex or literal substring to match"},
				"max":     map[string]any{"type": "integer", "description": "Maximum entries/matches to return (default 150, max 400)"},
			},
			"required": []string{"action"},
		},
	}
}

func (s workflowSearchTool) IsReadOnly() bool { return true }

func (s workflowSearchTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Action  string `json:"action"`
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
		Max     int    `json:"max"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(s.workDir)
	if err != nil {
		return fmt.Sprintf("search_files error: %v", err), nil
	}
	defer root.Close()
	rel := strings.TrimSpace(in.Path)
	if rel == "" || rel == "/" {
		rel = "."
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "search_files rejected: path escapes workspace", nil
	}
	limit := in.Max
	if limit <= 0 || limit > 400 {
		limit = 150
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	var outLines []string
	switch action {
	case "list":
		_ = fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if d.IsDir() && p != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__") {
				return fs.SkipDir
			}
			if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			sz := int64(0)
			if fi, err := d.Info(); err == nil {
				sz = fi.Size()
			}
			outLines = append(outLines, fmt.Sprintf("%s (%d bytes)", p, sz))
			return nil
		})
		slices.Sort(outLines)
		total := len(outLines)
		if len(outLines) > limit {
			outLines = append(outLines[:limit], fmt.Sprintf("... (%d more files omitted; total=%d)", total-limit, total))
		}
		header := fmt.Sprintf("[list %s: %d files]\n", rel, total)
		return s.wrap(ctx, "search_files:list", header+strings.Join(outLines, "\n"))
	case "grep":
		pat := strings.TrimSpace(in.Pattern)
		if pat == "" {
			return "search_files error: pattern is required for action='grep'", nil
		}
		re, rerr := regexp.Compile("(?i)" + pat)
		if rerr != nil {
			re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(pat))
		}
		var files []string
		_ = fs.WalkDir(root.FS(), rel, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if d.IsDir() && p != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__") {
				return fs.SkipDir
			}
			if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			files = append(files, p)
			return nil
		})
		slices.Sort(files)
		matches := 0
		for _, p := range files {
			if matches >= limit {
				break
			}
			f, ferr := root.Open(p)
			if ferr != nil {
				continue
			}
			raw, rerr := io.ReadAll(io.LimitReader(f, 512<<10))
			_ = f.Close()
			if rerr != nil || len(raw) == 0 || !utf8.Valid(raw) {
				continue
			}
			for lnIdx, ln := range strings.Split(string(raw), "\n") {
				if re.MatchString(ln) {
					matches++
					outLines = append(outLines, fmt.Sprintf("%s:%d: %s", p, lnIdx+1, clip(strings.TrimSpace(ln), 240)))
					if matches >= limit {
						break
					}
				}
			}
		}
		header := fmt.Sprintf("[grep %q in %s: %d matches across %d files]\n", pat, rel, matches, len(files))
		return s.wrap(ctx, "search_files:grep", header+strings.Join(outLines, "\n"))
	default:
		return "search_files error: action must be 'list' or 'grep'", nil
	}
}

func (s workflowSearchTool) wrap(ctx context.Context, cmd, raw string) (string, error) {
	if len(raw) > 28000 {
		raw = raw[:28000] + "\n... [OUTPUT CAPPED]"
	}
	if s.filter == nil {
		return raw, nil
	}
	res, err := s.filter.Process(ctx, s.challenge, "search_files", cmd, raw)
	if err != nil {
		return raw, nil
	}
	return res.WrappedForLLM, nil
}

// workflowSQLiteTool lets read-only analysts inspect SQLite databases inside
// WORKSPACE strictly in read-only query_only mode (zero mutation possible).
type workflowSQLiteTool struct {
	workDir   string
	filter    *rtk.Filter
	challenge string
}

func (q workflowSQLiteTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "sqlite_read",
		Description: "Strictly read-only SQLite query tool for inspecting database files inside WORKSPACE (default path: 'state.db'). " +
			"Only SELECT, WITH, PRAGMA, and EXPLAIN statements are allowed; database is opened read-only with query_only=ON. Returns an artifact_id for citation.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":  map[string]any{"type": "string", "description": "Relative SQLite path inside WORKSPACE (default 'state.db')"},
				"query": map[string]any{"type": "string", "description": "Read-only SQL query (SELECT / WITH / PRAGMA / EXPLAIN). Example: \"SELECT name, sql FROM sqlite_master WHERE type='table'\""},
				"limit": map[string]any{"type": "integer", "description": "Maximum rows to return (default 100, max 300)"},
			},
			"required": []string{"query"},
		},
	}
}

func (q workflowSQLiteTool) IsReadOnly() bool { return true }

func (q workflowSQLiteTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		Path  string `json:"path"`
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	rel := strings.TrimSpace(in.Path)
	if rel == "" {
		rel = "state.db"
	}
	rel = filepath.Clean(rel)
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "sqlite_read rejected: path escapes workspace", nil
	}
	full := filepath.Join(q.workDir, rel)
	if _, err := os.Stat(full); err != nil {
		return fmt.Sprintf("sqlite_read error: %v", err), nil
	}
	sqlText := strings.TrimSpace(in.Query)
	if sqlText == "" {
		return "sqlite_read error: empty query", nil
	}
	trimmedSQL := strings.TrimRight(sqlText, "; \t\r\n")
	if strings.Contains(trimmedSQL, ";") {
		return "sqlite_read refused: multi-statement SQL is not allowed", nil
	}
	firstWord := ""
	if fields := strings.Fields(trimmedSQL); len(fields) > 0 {
		firstWord = strings.ToUpper(fields[0])
	}
	switch firstWord {
	case "SELECT", "WITH", "EXPLAIN":
	case "PRAGMA":
		if strings.Contains(trimmedSQL, "=") {
			return "sqlite_read refused: mutating PRAGMA assignments are not allowed", nil
		}
	default:
		return fmt.Sprintf("sqlite_read refused: only SELECT/WITH/PRAGMA/EXPLAIN allowed (got %q)", firstWord), nil
	}
	limit := in.Limit
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(3000)", full)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Sprintf("sqlite_read open error: %v", err), nil
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, sqlText)
	if err != nil {
		return fmt.Sprintf("sqlite_read query error: %v", err), nil
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return fmt.Sprintf("sqlite_read columns error: %v", err), nil
	}
	var sb strings.Builder
	sb.WriteString(strings.Join(cols, "\t") + "\n")
	rawVals := make([]any, len(cols))
	scanArgs := make([]any, len(cols))
	for i := range rawVals {
		scanArgs[i] = &rawVals[i]
	}
	nRows := 0
	capped := false
	for rows.Next() {
		if nRows >= limit || sb.Len() >= 24000 {
			capped = true
			break
		}
		if err := rows.Scan(scanArgs...); err != nil {
			return fmt.Sprintf("sqlite_read scan error: %v", err), nil
		}
		parts := make([]string, len(cols))
		for i, v := range rawVals {
			switch x := v.(type) {
			case nil:
				parts[i] = "NULL"
			case []byte:
				parts[i] = string(x)
			default:
				parts[i] = fmt.Sprint(x)
			}
		}
		sb.WriteString(strings.Join(parts, "\t") + "\n")
		nRows++
	}
	if capped {
		sb.WriteString(fmt.Sprintf("... [capped at %d rows]\n", nRows))
	}
	body := fmt.Sprintf("[sqlite_read %s | %d rows]\n%s", rel, nRows, sb.String())
	if q.filter == nil {
		return body, nil
	}
	res, err := q.filter.Process(ctx, q.challenge, "sqlite_read", sqlText, body)
	if err != nil {
		return body, nil
	}
	return res.WrappedForLLM, nil
}

// Seed before rendering the board. An intervening message remains unread,
// as do directed requests even if omitted from the brief room snapshot.
func (sr *SquadRunner) seedWorkflowInbox(ctx context.Context, id, worker, role, lane string) {
	history, err := sr.board.MessagesOf(ctx, id, 0)
	if err != nil {
		return
	}
	var ids []string
	for _, m := range history {
		if m.AuthorRole == "operator" || mentionsOperatorMode(m.Body, worker, role, lane, !sr.features.BoardSync) {
			continue
		}
		ids = append(ids, m.ID)
	}
	if err := sr.board.MarkOperatorReadBatch(ctx, worker, ids); err != nil {
		sr.logf("[workflow] failed to initialize inbox for %s: %v", worker, err)
	}
}
