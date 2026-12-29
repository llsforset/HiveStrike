package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// AdaptWFATaskForCTF wraps a local NoFlags WorkflowArena task with a thin,
// domain-general workspace adapter so BlackLance's real CTF engine
// (Commander -> ModelPlanner -> SquadRunner -> Blackboard -> Tools) can
// automatically discover genuine orthogonal dimensions (scaling dynamically
// from 1 up to the 1+7=8 operator ceiling) and apply strict evidence/blind
// verification without touching any hidden grading files.
func AdaptWFATaskForCTF(task CollabTask) CollabTask {
	if task.Suite != SuiteWFA || !task.NoFlags || task.Description == nil {
		return task
	}
	origDesc := task.Description
	adapted := task
	adapted.Description = func(workDir string, endpoints []string) string {
		base := origDesc(workDir, endpoints)
		var sb strings.Builder
		sb.WriteString(base)
		sb.WriteString("\n\n## [CTF-TO-WFA ADAPTER: WORKSPACE INVENTORY & COLLABORATION CONTRACT]\n")
		if inv := visibleWorkspaceInventory(workDir); len(inv) > 0 {
			sb.WriteString("Visible workspace input files (read-only inventory):\n")
			for _, line := range inv {
				sb.WriteString("- " + line + "\n")
			}
		}
		if len(task.Goals) > 0 {
			sb.WriteString("Required acceptance goals:\n")
			for _, g := range task.Goals {
				fmt.Fprintf(&sb, "- [%s] %s\n", g.ID, g.Text)
			}
		}
		sb.WriteString(
			"Execution & orthogonal scaling guidance:\n" +
				"1. Concurrency ceiling is 1+7 (up to 8 operators), dynamically sized strictly to genuine orthogonal dimensions (distinct source modules, independent read-only policy/schema/state analysis tracks, or independent verification). Never spawn duplicate writers on the same file or database.\n" +
				"2. For shared deliverables (e.g. outputs under submission/ or a shared database), keep ONE designated exclusive writer (read_only=false); any concurrent helpers MUST set read_only=true on disjoint policy/schema/DB slices (using search_files, sqlite_read, read_file) and deliver artifact-backed specs before the writer executes.\n" +
				"3. Perform record joins, effective-revision resolution, constraints, exclusions, and arithmetic deterministically via scripts in WORKSPACE. When a sanctioned CLI mediates mutations against a database with an append-only audit log, inspect the CLI source/help first to verify exact semantics and any configurable DB-path option, open the DB strictly read-only (`?mode=ro`) in helper scripts, dry-run and programmatically self-audit against a temporary staging copy under `.tmp/` before touching live state, and commit ONCE cleanly through the sanctioned CLI (removing temp staging files afterward) without mutating read-only reference tables.\n" +
				"4. Programmatically reconcile every final deliverable against live workspace state and active workspace policies: verify exact filenames, schemas/columns/keys, controlled-vocabulary status tokens (without inventing synonyms), numeric types in summed columns, documented empty-cell conventions, complete coverage of in-scope entities (excluding explicitly out-of-scope background notes), and exact totals/derived summaries.\n",
		)
		return sb.String()
	}
	return adapted
}

func visibleWorkspaceInventory(workDir string) []string {
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		return nil
	}
	info, err := os.Stat(workDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	dirCounts := map[string]int{}
	var lines []string
	_ = filepath.WalkDir(workDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(workDir, path)
		if rerr != nil || rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "__pycache__" || name == "submission" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." {
			dirCounts[dir]++
		}
		fi, serr := d.Info()
		if serr != nil {
			return nil
		}
		extra := fmt.Sprintf("%d bytes", fi.Size())
		if fi.Size() <= 512*1024 {
			if raw, rerr := os.ReadFile(path); rerr == nil {
				nLines := strings.Count(string(raw), "\n")
				if len(raw) > 0 && raw[len(raw)-1] != '\n' {
					nLines++
				}
				extra = fmt.Sprintf("%d lines, %d bytes", nLines, fi.Size())
			}
		}
		lines = append(lines, fmt.Sprintf("%s (%s)", rel, extra))
		return nil
	})
	slices.Sort(lines)
	largeDirs := map[string]bool{}
	var summary []string
	var dirs []string
	for d, cnt := range dirCounts {
		if cnt >= 10 {
			largeDirs[d] = true
			dirs = append(dirs, fmt.Sprintf("%s/ (%d files total — enumerate all via search_files or ls)", d, cnt))
		}
	}
	slices.Sort(dirs)
	summary = append(summary, dirs...)
	// Keep description compact so blackboard snapshots never truncate ### FACTS:
	// list all non-large-dir files plus at most 4 representative files per large directory.
	dirShown := map[string]int{}
	var filtered []string
	omitted := 0
	for _, ln := range lines {
		pathPart := ln
		if idx := strings.Index(ln, " ("); idx > 0 {
			pathPart = ln[:idx]
		}
		dir := filepath.ToSlash(filepath.Dir(pathPart))
		if largeDirs[dir] {
			if dirShown[dir] >= 4 {
				omitted++
				continue
			}
			dirShown[dir]++
		}
		filtered = append(filtered, ln)
	}
	if len(filtered) > 20 {
		omitted += len(filtered) - 20
		filtered = filtered[:20]
	}
	if omitted > 0 {
		filtered = append(filtered, fmt.Sprintf("... (%d additional files; total=%d — use search_files/ls to inspect all)", omitted, len(lines)))
	}
	return append(summary, filtered...)
}
