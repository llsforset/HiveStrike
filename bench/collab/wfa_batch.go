package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/llsforset/blacklance/internal/app"
	"github.com/llsforset/blacklance/internal/arena"
)

// The batch uses one engine, one token ledger and one writer per document.
// Only the built-in file workflows are eligible. The normal benchmark
// keeps its per-arm lifecycle and comparison format.
type wfaRange struct {
	arena.Range
	docs map[string]*singleTaskRange
}

func (w wfaRange) List(ctx context.Context) ([]arena.ChallengeInfo, error) {
	var rows []arena.ChallengeInfo
	for _, doc := range w.docs {
		items, err := doc.List(ctx)
		if err != nil {
			return nil, err
		}
		rows = append(rows, items...)
	}
	return rows, nil
}

type wfaBatch struct {
	*wfaRotation
	engine  *app.App
	docs    map[string]*singleTaskRange
	active  map[string]*wfaVisit
	retry   map[string]time.Time
	private string
	events  io.Writer
}

func atomicWFAFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".writing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (b *wfaBatch) save() error {
	content, err := json.MarshalIndent(b.wfaRotation, "", "  ")
	if err != nil {
		return err
	}
	return atomicWFAFile(filepath.Join(b.private, "state.json"), content)
}

func (b *wfaBatch) restore() error {
	data, err := os.ReadFile(filepath.Join(b.private, "state.json"))
	if err != nil {
		return err
	}
	var saved wfaRotation
	if err = json.Unmarshal(data, &saved); err != nil {
		return err
	}
	// A checkpoint predating mode selection ran centralized reviews.
	if saved.Policy.Mode == "" {
		saved.Policy.Mode = modeCentral
	}
	if saved.Policy != b.Policy || len(saved.Documents) != len(b.Documents) || saved.Deadline.IsZero() {
		return fmt.Errorf("batch settings differ from checkpoint")
	}
	for i, d := range saved.Documents {
		if d == nil || d.ID != b.Documents[i].ID || d.Round < 1 || d.Round > 4 || d.Limit < 1 || d.Limit > b.Policy.PerDoc {
			return fmt.Errorf("invalid batch checkpoint or different task selection")
		}
		if d.State == docWriting {
			d.State = docQueued
			d.Priority = true
			d.Issue = "interrupted, revalidate saved files"
		}
	}
	b.wfaRotation = &saved
	return nil
}

// A partial last line is retried on the next poll. Commands do not reset
// time or cost budgets and cannot turn a failed evaluation into success.
func (b *wfaBatch) commands() error {
	data, err := os.ReadFile(filepath.Join(b.private, "commands.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	end := bytes.LastIndexByte(data, '\n')
	for _, line := range bytes.Split(data[:end+1], []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var cmd wfaCommand
		if err := json.Unmarshal(line, &cmd); err != nil {
			return fmt.Errorf("invalid commands.jsonl: %w", err)
		}
		if cmd.Seq <= b.LastCommand {
			continue
		}
		if err := b.apply(cmd); err != nil {
			log.Printf("[wfa] command %d refused: %v", cmd.Seq, err)
			b.LastCommand = cmd.Seq
			continue
		}
		log.Printf("[wfa] command %d %q %s reason=%q", cmd.Seq, cmd.Action, cmd.ID, cmd.Reason)
		if v := b.active[cmd.ID]; v != nil && cmd.Action == "pause" {
			b.stop(v, docPaused)
		}
		if err := b.save(); err != nil {
			return err
		}
	}
	return nil
}

func runWFABatch(ctx context.Context, tasks []CollabTask, cfg RunConfig, p wfaPolicy, resume bool, out string) error {
	rotation, err := newWFA(p, tasks)
	if err != nil {
		return err
	}
	p = rotation.Policy
	root := cfg.KeepDir
	if root == "" {
		if resume {
			return fmt.Errorf("resume requires -keep-dir")
		}
		root, err = os.MkdirTemp("", "wfa-batch-*")
		if err != nil {
			return err
		}
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	private := filepath.Join(root, "batch")
	if err = os.MkdirAll(private, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(private, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("WFA batch directory in use: %w", err)
	}
	log.Printf("[wfa] checkpoints and control file in %s", private)
	b := &wfaBatch{wfaRotation: rotation, docs: map[string]*singleTaskRange{}, active: map[string]*wfaVisit{}, retry: map[string]time.Time{}, private: private, events: os.Stdout}
	if resume {
		if err = b.restore(); err != nil {
			return err
		}
		if !time.Now().Before(b.Deadline) {
			return fmt.Errorf("saved batch deadline has passed")
		}
	} else {
		for _, name := range []string{filepath.Join(private, "state.json"), filepath.Join(root, "data")} {
			if _, e := os.Stat(name); !errors.Is(e, os.ErrNotExist) {
				return fmt.Errorf("use a fresh WFA batch directory or -batch-resume")
			}
		}
	}
	if out != "" {
		f, e := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			return e
		}
		defer f.Close()
		b.events = f
	}
	log.Printf("[wfa] %d workspaces, each up to %d workers (1 writer + %d assistants), no shared worker limit", len(tasks), p.PerDoc, p.PerDoc-1)
	for _, task := range tasks {
		if !filepath.IsLocal(task.ID) || strings.ContainsAny(task.ID, "/\\") {
			return fmt.Errorf("invalid document ID")
		}
		work := filepath.Join(root, "data", "workspaces", task.ID)
		eval := filepath.Join(private, "grade", task.ID)
		for _, dir := range []string{work, eval} {
			if resume {
				if st, e := os.Stat(dir); e != nil || !st.IsDir() {
					return fmt.Errorf("missing saved directory %s", dir)
				}
			} else if e := os.MkdirAll(dir, 0755); e != nil {
				return e
			}
		}
		if !resume {
			if err = task.Materialize(work, eval); err != nil {
				return fmt.Errorf("prepare %s: %w", task.ID, err)
			}
		}
		b.docs[task.ID] = newSingleTaskRange(task, work, eval, nil, nil)
	}
	ec, _, proc, _ := collabEngineConfig(root, "squad", p.Window, cfg)
	// The engine only runs document writers. Provision one for every
	// selected workspace. Readers are admitted by their own document.
	ec.MaxConcurrentChallenges = len(tasks)
	ec.MaxTotalOperators = len(tasks)
	// Shared profiles otherwise default to 30 (or 16 when unspecified).
	// Size the WFA-only transport for every possible live session, even
	// when all workspaces use the same model. No other runs are changed.
	for i := range ec.Models {
		ec.Models[i].MaxConcurrency = len(tasks) * p.PerDoc
	}
	// The single-task benchmark halves role budgets. That would stop the
	// writer after 7m30s, before a first-round reviewer can join at 10m.
	ec.OperatorBudgetScale = 1
	ec.MaxOperatorsPerChallenge = 1 // reviewers use immutable excerpts outside the writer
	ec.MCPDir = filepath.Join(root, "empty-mcp")
	rng := wfaRange{Range: b.docs[tasks[0].ID], docs: b.docs}
	logf := log.Printf
	if cfg.Quiet {
		logf = func(string, ...any) {}
	}
	b.engine, err = app.Wire(app.Options{Config: ec, Range: rng, Duration: p.Window, StuckAfter: -1, ProcRoot: proc, Logf: logf})
	if err != nil {
		return fmt.Errorf("wire WFA batch: %w", err)
	}
	defer b.engine.Close()
	if err = b.engine.SyncChallenges(ctx); err != nil {
		return err
	}
	if resume {
		// The files may have been edited while stopped. Never trust a stale pass.
		for _, d := range b.Documents {
			if d.State != docAccepted {
				continue
			}
			sc := b.docs[d.ID].FinalScore()
			if !sc.Resolved || sc.IntegrityFailed {
				d.Last = sc
				d.State = docWaiting
				d.Issue = "accepted document changed while offline"
			}
		}
	}
	if !resume {
		b.Deadline = time.Now().Add(p.Window)
	}
	if err = b.save(); err != nil {
		return err
	}
	return b.run(ctx)
}

type wfaGrade struct {
	score EvalScore
	path  string
	err   error
}

// Snapshot only once a writer has stopped. Each publication uses a new
// directory. The old checkpoint is still usable if copying or saving fails.
func snapshotWFA(private string, doc *singleTaskRange) (string, error) {
	stage, err := os.MkdirTemp(private, ".snapshot-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	root, err := os.OpenRoot(doc.workDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err = os.CopyFS(stage, root.FS()); err != nil {
		return "", err
	}
	name := doc.task.ID + "-" + strings.TrimPrefix(filepath.Base(stage), ".snapshot-")
	if err = os.Rename(stage, filepath.Join(private, name)); err != nil {
		return "", err
	}
	return name, nil
}
