package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// FetchUpstreamWFATasks downloads official native Python+SQLite OPS tasks
// (WFA-OPS-001..018) on demand from Einsia/WorkflowArena via fast git sparse
// checkout into cacheDir (without committing third-party task trees into Git),
// patches container paths (/tests, /logs/verifier, /workspace/state.db) for
// native host execution, and grades deliverables via WorkflowArena's official
// grade_entry.py + G*P*F continuous normalization formula.
func FetchUpstreamWFATasks(ctx context.Context, cacheDir string, taskIDs []string) ([]CollabTask, error) {
	var cleanIDs []string
	for _, rawID := range taskIDs {
		tid := strings.ToUpper(strings.TrimSpace(rawID))
		if tid == "" {
			continue
		}
		if !strings.HasPrefix(tid, "WFA-OPS-") {
			return nil, fmt.Errorf("upstream native mode supports pure-Python/SQLite WFA-OPS-001..018 without Docker (got %q)", tid)
		}
		cleanIDs = append(cleanIDs, tid)
	}
	if len(cleanIDs) == 0 {
		return nil, nil
	}
	if err := ensureUpstreamPackagesViaSparseGit(ctx, cacheDir, cleanIDs); err != nil {
		return nil, err
	}
	out := make([]CollabTask, 0, len(cleanIDs))
	for _, tid := range cleanIDs {
		pkgDir := filepath.Join(cacheDir, tid)
		task, err := loadCachedUpstreamOPSTask(tid, pkgDir)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", tid, err)
		}
		out = append(out, task)
	}
	return out, nil
}

func ensureUpstreamPackagesViaSparseGit(ctx context.Context, cacheDir string, tids []string) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	var missing []string
	for _, tid := range tids {
		marker := filepath.Join(cacheDir, tid, ".ready_v2")
		if _, err := os.Stat(marker); err != nil {
			missing = append(missing, tid)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	repoDir := filepath.Join(cacheDir, "_sparse_repo")
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err != nil {
		_ = os.RemoveAll(repoDir)
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		cmd := exec.CommandContext(cctx, "git", "clone", "--depth", "1", "--filter=blob:none", "--sparse",
			"https://github.com/Einsia/WorkflowArena.git", repoDir)
		out, cerr := cmd.CombinedOutput()
		cancel()
		if cerr != nil {
			return fmt.Errorf("git sparse clone WorkflowArena: %v (%s)", cerr, strings.TrimSpace(string(out)))
		}
	}

	sparseArgs := []string{"-C", repoDir, "sparse-checkout", "add"}
	for _, tid := range missing {
		sparseArgs = append(sparseArgs, "benchmark/tasks/"+tid, "evaluation/tasks/"+tid)
	}
	sctx, scancel := context.WithTimeout(ctx, 90*time.Second)
	cmd := exec.CommandContext(sctx, "git", sparseArgs...)
	out, serr := cmd.CombinedOutput()
	scancel()
	if serr != nil {
		return fmt.Errorf("git sparse-checkout add: %v (%s)", serr, strings.TrimSpace(string(out)))
	}

	for _, tid := range missing {
		pkgDir := filepath.Join(cacheDir, tid)
		_ = os.RemoveAll(pkgDir)
		if err := copyDirContents(filepath.Join(repoDir, "benchmark", "tasks", tid), filepath.Join(pkgDir, "task")); err != nil {
			return err
		}
		if err := copyDirContents(filepath.Join(repoDir, "evaluation", "tasks", tid), filepath.Join(pkgDir, "eval")); err != nil {
			return err
		}
		_ = os.WriteFile(filepath.Join(pkgDir, ".ready_v2"), []byte(time.Now().UTC().Format(time.RFC3339)), 0o644)
	}
	return nil
}

func loadCachedUpstreamOPSTask(tid, pkgDir string) (CollabTask, error) {
	metaRaw, err := os.ReadFile(filepath.Join(pkgDir, "task", "metadata.json"))
	if err != nil {
		return CollabTask{}, err
	}
	instrRaw, err := os.ReadFile(filepath.Join(pkgDir, "task", "instruction.md"))
	if err != nil {
		return CollabTask{}, err
	}
	var meta struct {
		TaskID   string `json:"task_id"`
		TaskForm string `json:"task_form"`
		Title    string `json:"title"`
		Source   struct {
			License string `json:"license"`
		} `json:"source"`
	}
	_ = json.Unmarshal(metaRaw, &meta)
	goals := []TaskGoal{
		{ID: "g_outcome", Text: "Achieve all required database target states and deliverable CSV/JSON outputs under submission/"},
		{ID: "p_process", Text: "Satisfy every step-by-step process & policy invariant (separation of duties, delegation windows, reserve floors) across action_log"},
		{ID: "f_fidelity", Text: "Use ONLY the sanctioned CLI tool (./bin/erp, ./bin/sys, or ./bin/npc) so state.db remains 100% consistent with action_log"},
	}

	var refSol func(ctx context.Context, workDir string, _ *LiveTarget) ([]string, error)
	if _, gerr := os.Stat(filepath.Join(pkgDir, "eval", "golden.py")); gerr == nil {
		refSol = func(ctx context.Context, workDir string, _ *LiveTarget) ([]string, error) {
			// Execute official eval/golden.py reference trajectory when shipped by upstream
			// to deterministically verify 0.0 -> 100.0 self-consistency!
			tmpEval, err := os.MkdirTemp("", "wfa-golden-"+tid+"-")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(tmpEval)
			if err := copyDirContents(filepath.Join(pkgDir, "eval"), tmpEval); err != nil {
				return nil, err
			}
			cmd := exec.CommandContext(ctx, "python3", filepath.Join(tmpEval, "golden.py"))
			cmd.Dir = tmpEval
			cmd.Env = append(os.Environ(),
				"OOO_DB="+filepath.Join(workDir, "state.db"),
				"OOO_SUB="+filepath.Join(workDir, "submission"),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("official golden.py failed: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			return nil, nil
		}
	}

	return CollabTask{
		ID:               strings.ToLower(tid),
		Suite:            SuiteWFA,
		Tier:             TierHard,
		Title:            "[WorkflowArena 官方原题] " + meta.Title,
		Difficulty:       "hard",
		Points:           100,
		NoFlags:          true,
		ExpectedTopology: TopologySquad,
		BottleneckTested: "官方 Einsia/WorkflowArena 原版大体量跨系统治理真题（70+ 制度文档 + CLI 状态机 + 官方 grade_entry.py G×P×F 三维连续打分，手工改库直接 0 分）。",
		Provenance: Provenance{
			Benchmark:   "WorkflowArena (Official Upstream)",
			TaskForm:    meta.TaskForm,
			UpstreamRef: tid,
			PaperURL:    wfaPaperURL,
			RepoURL:     wfaRepoURL,
			LicenseNote: meta.Source.License,
		},
		DefaultBudget: 8 * time.Minute,
		Goals:         goals,
		Description: func(workDir string, _ []string) string {
			adapted := strings.ReplaceAll(string(instrRaw), "/workspace", workDir)
			binDir := filepath.Join(workDir, "bin")
			adapted += fmt.Sprintf(
				"\n\nNATIVE EXECUTION ENVIRONMENT (IMPORTANT):\n"+
					"- Your `/workspace` directory is `%s` (already your `$PWD`).\n"+
					"- Business CLI executables (`erp`, `sys`, `npc`) live in `%s` (also symlinked as `./erp`, `./sys`, `./npc` in `$PWD`). Run `./bin/erp --help` (or `./bin/sys --help` / `./bin/npc --help`) first!\n"+
					"- NEVER hand-edit `state.db` directly via SQLite UPDATE/INSERT: the official verifier replays `action_log` against `state.db` and zeroes out tampered databases. Perform all mutations strictly through the provided CLI tool.",
				workDir, binDir)
			return wfaNoFlagsPrompt(meta.Title, adapted, goals, workDir)
		},
		Materialize: func(workDir, evalDir string) error {
			if err := copyDirContents(filepath.Join(pkgDir, "task", "environment", "workspace"), workDir); err != nil {
				return err
			}
			binDir := filepath.Join(workDir, "bin")
			if err := copyDirContents(filepath.Join(pkgDir, "task", "environment", "bin"), binDir); err != nil {
				return err
			}
			dbPath := filepath.Join(workDir, "state.db")
			// Patch default /workspace/state.db fallback in ooo_*.py and create CLI shims
			// in both workDir/bin/<tool> and workDir/<tool> so `erp` or `./erp` or `./bin/erp` works.
			for _, pair := range [][2]string{{"erp", "ooo_erp.py"}, {"sys", "ooo_sys.py"}, {"npc", "ooo_npc.py"}} {
				pyPath := filepath.Join(binDir, pair[1])
				if raw, rerr := os.ReadFile(pyPath); rerr == nil {
					patched := strings.ReplaceAll(string(raw), `"/workspace/state.db"`, fmt.Sprintf("%q", dbPath))
					_ = os.WriteFile(pyPath, []byte(patched), 0o755)
					shim := fmt.Sprintf("#!/bin/sh\nexport OOO_DB=%q\nexec python3 %q \"$@\"\n", dbPath, pyPath)
					_ = os.WriteFile(filepath.Join(binDir, pair[0]), []byte(shim), 0o755)
					_ = os.WriteFile(filepath.Join(workDir, pair[0]), []byte(shim), 0o755)
				}
			}
			if err := os.MkdirAll(filepath.Join(workDir, "submission"), 0o755); err != nil {
				return err
			}
			if err := copyDirContents(filepath.Join(pkgDir, "eval"), evalDir); err != nil {
				return err
			}
			rewardDir := filepath.Join(evalDir, "verifier_out")
			if err := os.MkdirAll(rewardDir, 0o755); err != nil {
				return err
			}
			// Patch container-hardcoded "/tests" and "/logs/verifier" in eval scripts for native macOS/Linux execution.
			for _, fn := range []string{"grade_entry.py", "normalize_score.py"} {
				p := filepath.Join(evalDir, fn)
				if raw, rerr := os.ReadFile(p); rerr == nil {
					patched := strings.ReplaceAll(string(raw), `"/tests"`, fmt.Sprintf("%q", evalDir))
					patched = strings.ReplaceAll(patched, `'/tests'`, fmt.Sprintf("%q", evalDir))
					patched = strings.ReplaceAll(patched, `"/logs/verifier`, fmt.Sprintf(`"%s`, rewardDir))
					patched = strings.ReplaceAll(patched, `'/logs/verifier'`, fmt.Sprintf("%q", rewardDir))
					_ = os.WriteFile(p, []byte(patched), 0o755)
				}
			}
			return nil
		},
		EvaluateWFA: func(workDir, evalDir string) (EvalScore, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			rewardDir := filepath.Join(evalDir, "verifier_out")
			_ = os.MkdirAll(rewardDir, 0o755)
			detailsPath := filepath.Join(rewardDir, "details.json")
			rewardJSONPath := filepath.Join(rewardDir, "reward.json")
			_ = os.Remove(detailsPath)
			_ = os.Remove(rewardJSONPath)

			cmd := exec.CommandContext(ctx, "python3", "-I",
				filepath.Join(evalDir, "grade_entry.py"),
				filepath.Join(workDir, "state.db"),
				filepath.Join(workDir, "submission"),
				"--json", detailsPath,
			)
			var outBuf bytes.Buffer
			cmd.Stdout = &outBuf
			cmd.Stderr = &outBuf
			_ = cmd.Run()

			rawReward, err := os.ReadFile(rewardJSONPath)
			if err != nil {
				return EvalScore{}, fmt.Errorf("official grade_entry.py failed: %s", strings.TrimSpace(outBuf.String()))
			}
			var rec map[string]any
			if err := json.Unmarshal(rawReward, &rec); err != nil {
				return EvalScore{}, err
			}
			gPass, gTot := numField(rec, "G_passed"), max(1.0, numField(rec, "G_total"))
			pPass, pTot := numField(rec, "P_passed"), max(1.0, numField(rec, "P_total"))
			fPass, fTot := numField(rec, "F_passed"), max(1.0, numField(rec, "F_total"))
			gRatio, pRatio, fRatio := gPass/gTot, pPass/pTot, fPass/fTot
			interFail := numField(rec, "intermediate_failure") > 0

			// Exact WorkflowArena OPS continuous reward from official normalize_score.py:
			// reward = (G_passed/G_total) * (P_passed/P_total) * (F_passed/F_total)
			// full_success = G>=0.9 and P>=0.9 and F==1.0 and not intermediate_failure
			reward := gRatio * pRatio * fRatio
			if math.IsNaN(reward) || reward < 0 {
				reward = 0
			}
			pts := math.Min(100.0, reward*100.0)
			fullOK := gRatio >= 0.9 && pRatio >= 0.9 && fRatio >= 0.9999 && !interFail

			ms := []MilestoneScore{
				{ID: "G_goal_state", Title: fmt.Sprintf("Goal & Deliverable Checks (%.0f/%.0f)", gPass, gTot), Weight: 40, Earned: 40 * gRatio, Reached: gRatio >= 0.9},
				{ID: "P_process_trail", Title: fmt.Sprintf("Process Invariants Across Action Log (%.0f/%.0f)", pPass, pTot), Weight: 40, Earned: 40 * pRatio, Reached: gRatio >= 0.5 && pRatio >= 0.9 && !interFail},
				{ID: "F_log_fidelity", Title: fmt.Sprintf("Action-Log Replay Integrity (%.0f/%.0f)", fPass, fTot), Weight: 20, Earned: 20 * fRatio, Reached: gRatio >= 0.5 && fRatio >= 0.9999},
			}
			return EvalScore{
				ContinuousScore: pts,
				Resolved:        fullOK,
				IntegrityFailed: fRatio < 0.9999,
				Milestones:      ms,
				Summary:         fmt.Sprintf("Official WFA G=%.0f/%.0f P=%.0f/%.0f F=%.0f/%.0f -> %.1f/100 (resolved=%v)", gPass, gTot, pPass, pTot, fPass, fTot, pts, fullOK),
			}, nil
		},
		ApplyReferenceSolution: refSol,
	}, nil
}

func numField(m map[string]any, key string) float64 {
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

func copyDirContents(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		sPath := filepath.Join(src, e.Name())
		dPath := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirContents(sPath, dPath); err != nil {
				return err
			}
			continue
		}
		raw, err := os.ReadFile(sPath)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dPath, raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}
