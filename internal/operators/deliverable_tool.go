package operators

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

const maxDeliverableCommitBytes = 64 << 20 // 64 MiB safety cap

// deliverableCommitTool lets the designated writer commit versioned output
// files into <workspace>/deliverables/v<N>/<logical_name> without overwriting
// original input files, computes SHA-256, records the revision on the board,
// and runs built-in deterministic acceptance checks.
type deliverableCommitTool struct {
	board      *board.Board
	challenge  string
	operatorID string
	workDir    string
}

func (t *deliverableCommitTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "deliverable_commit",
		Description: "Commit a versioned deliverable file into deliverables/v<N>/<logical_name> without modifying original workspace input files. " +
			"Computes SHA-256, records the revision on the board, and runs automatic structural checks (non-empty, CSV/JSON/Markdown/Office archive validity) plus any custom/human acceptance checks. " +
			"Use bundle_with_latest=true when adding a second file (e.g. summary.md) to the same revision version.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"logical_name": map[string]any{
					"type":        "string",
					"description": "Clean relative filename for the deliverable (e.g. 'monthly.csv', 'summary.md', 'reports/q1.xlsx').",
				},
				"source_path": map[string]any{
					"type":        "string",
					"description": "Optional workspace-relative path of an already-generated file to copy into deliverables/v<N>/.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Optional inline UTF-8 file contents to write directly into deliverables/v<N>/<logical_name>.",
				},
				"change_summary": map[string]any{
					"type":        "string",
					"description": "Concise summary of what this revision creates or fixes.",
				},
				"bundle_with_latest": map[string]any{
					"type":        "boolean",
					"description": "When true, attach this file to the latest active (non-accepted, non-needs_revision) version instead of incrementing version.",
				},
				"checks": map[string]any{
					"type":        "array",
					"description": "Optional extra acceptance checks to record against this file's SHA-256.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"check_key": map[string]any{"type": "string"},
							"label":     map[string]any{"type": "string"},
							"kind":      map[string]any{"type": "string", "description": "auto | human"},
							"required":  map[string]any{"type": "boolean"},
							"status":    map[string]any{"type": "string", "description": "pass | fail | pending_human"},
							"detail":    map[string]any{"type": "string"},
						},
						"required": []string{"check_key", "status"},
					},
				},
			},
			"required": []string{"logical_name"},
		},
	}
}

func (t *deliverableCommitTool) IsReadOnly() bool { return false }

type commitCheckInput struct {
	CheckKey string `json:"check_key"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Required *bool  `json:"required"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
}

func (t *deliverableCommitTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	if strings.TrimSpace(t.workDir) == "" {
		return "error: workspace directory unavailable", nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return "invalid JSON arguments: " + err.Error(), nil
	}
	var args struct {
		LogicalName      string             `json:"logical_name"`
		SourcePath       string             `json:"source_path"`
		Content          string             `json:"content"`
		ChangeSummary    string             `json:"change_summary"`
		BundleWithLatest bool               `json:"bundle_with_latest"`
		Checks           []commitCheckInput `json:"checks"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "invalid arguments: " + err.Error(), nil
	}
	_, hasContent := raw["content"]

	cleanName, err := sanitizeDeliverableName(args.LogicalName)
	if err != nil {
		return "invalid logical_name: " + err.Error(), nil
	}

	var data []byte
	switch {
	case hasContent:
		data = []byte(args.Content)
	case strings.TrimSpace(args.SourcePath) != "":
		srcAbs, err := resolveInsideDir(t.workDir, args.SourcePath)
		if err != nil {
			return "invalid source_path: " + err.Error(), nil
		}
		data, err = readFileCapped(srcAbs, maxDeliverableCommitBytes)
		if err != nil {
			return "read source_path failed: " + err.Error(), nil
		}
	default:
		// Convenience: if caller already created <workDir>/<logical_name>, copy it into deliverables/vN/.
		srcAbs, err := resolveInsideDir(t.workDir, cleanName)
		if err != nil {
			return "source file missing; pass content or source_path", nil
		}
		data, err = readFileCapped(srcAbs, maxDeliverableCommitBytes)
		if err != nil {
			return "deliverable source not found (pass content or source_path): " + err.Error(), nil
		}
	}
	if len(data) > maxDeliverableCommitBytes {
		return fmt.Sprintf("deliverable exceeds %d byte cap", maxDeliverableCommitBytes), nil
	}

	ver := 0
	if args.BundleWithLatest {
		if existing, err := t.board.ListDeliverables(ctx, t.challenge); err == nil && len(existing) > 0 {
			latest := existing[0]
			if latest.Status != board.DelivAccepted && latest.Status != board.DelivNeedsRevision {
				ver = latest.Version
			}
		}
	}
	if ver <= 0 {
		nextVer, err := t.board.NextDeliverableVersion(ctx, t.challenge)
		if err != nil {
			return "allocate version failed: " + err.Error(), nil
		}
		ver = nextVer
	}

	relPath := path.Join("deliverables", fmt.Sprintf("v%d", ver), cleanName)
	destAbs, err := resolveInsideDir(t.workDir, relPath)
	if err != nil {
		return "destination path rejected: " + err.Error(), nil
	}
	if err := writeFileAtomic(destAbs, data); err != nil {
		return "write versioned deliverable failed: " + err.Error(), nil
	}

	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	rec, err := t.board.CommitDeliverable(ctx, board.DeliverableRecord{
		ChallengeID:       t.challenge,
		Version:           ver,
		LogicalName:       cleanName,
		RelPath:           relPath,
		SHA256:            shaHex,
		SizeBytes:         int64(len(data)),
		ChangeSummary:     clip(strings.TrimSpace(args.ChangeSummary), 500),
		CreatedByOperator: t.operatorID,
		Status:            board.DelivChecking,
	})
	if err != nil {
		return "record deliverable failed: " + err.Error(), nil
	}

	autoChecks := runBuiltInDeliverableChecks(cleanName, data)
	for _, chk := range autoChecks {
		chk.ChallengeID = t.challenge
		chk.DeliverableVersion = rec.Version
		chk.DeliverableSHA256 = shaHex
		chk.Checker = "auto"
		_, _ = t.board.UpsertAcceptanceCheck(ctx, chk)
	}
	for _, in := range args.Checks {
		key := strings.TrimSpace(in.CheckKey)
		if key == "" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if kind != board.CheckKindHuman {
			kind = board.CheckKindAuto
		}
		status := normalizeCheckStatus(in.Status)
		req := true
		if in.Required != nil {
			req = *in.Required
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = key
		}
		_, _ = t.board.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
			ChallengeID:        t.challenge,
			DeliverableVersion: rec.Version,
			DeliverableSHA256:  shaHex,
			CheckKey:           key,
			Label:              label,
			Kind:               kind,
			Required:           req,
			Status:             status,
			Detail:             clip(strings.TrimSpace(in.Detail), 400),
			Checker:            t.operatorID,
		})
	}

	verdict, _ := t.board.EvaluateDeliverableAcceptance(ctx, t.challenge)
	out, _ := json.Marshal(map[string]any{
		"ok":             true,
		"deliverable":    rec,
		"verdict_status": verdict.Status,
		"passed_auto":    verdict.PassedAuto,
		"failed_auto":    verdict.FailedAuto,
		"pending_human":  verdict.PendingHuman,
		"verdict_reason": verdict.Reason,
	})
	return string(out), nil
}

// deliverableCheckTool lets any operator (including read-only independent
// Verifiers) record structured acceptance check results against a committed
// deliverable version without mutating any workspace files.
type deliverableCheckTool struct {
	board      *board.Board
	challenge  string
	operatorID string
	role       string
}

func (t *deliverableCheckTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "deliverable_check",
		Description: "Record one or more independent acceptance checks (pass, fail, or pending_human) against a committed deliverable version. " +
			"Safe for read-only verifiers: binds checks to the committed version's SHA-256 without touching files on disk.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"version": map[string]any{
					"type":        "integer",
					"description": "Target deliverable version (0 or omitted means latest committed version).",
				},
				"logical_name": map[string]any{
					"type":        "string",
					"description": "Optional logical filename within that version to bind the check to its exact SHA-256.",
				},
				"checks": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"check_key": map[string]any{"type": "string"},
							"label":     map[string]any{"type": "string"},
							"kind":      map[string]any{"type": "string", "description": "auto | human"},
							"required":  map[string]any{"type": "boolean"},
							"status":    map[string]any{"type": "string", "description": "pass | fail | pending_human"},
							"detail":    map[string]any{"type": "string"},
						},
						"required": []string{"check_key", "status"},
					},
				},
			},
			"required": []string{"checks"},
		},
	}
}

func (t *deliverableCheckTool) IsReadOnly() bool { return false }

func (t *deliverableCheckTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	if t.board == nil {
		return "error: board unavailable", nil
	}
	var args struct {
		Version     int                `json:"version"`
		LogicalName string             `json:"logical_name"`
		Checks      []commitCheckInput `json:"checks"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "invalid arguments: " + err.Error(), nil
	}
	if len(args.Checks) == 0 {
		return "error: checks array must not be empty", nil
	}
	all, err := t.board.ListDeliverables(ctx, t.challenge)
	if err != nil {
		return "list deliverables failed: " + err.Error(), nil
	}
	if len(all) == 0 {
		return "error: no committed deliverable version exists yet", nil
	}
	ver := args.Version
	if ver <= 0 {
		ver = all[0].Version
	}
	shaHex := ""
	targetName := strings.TrimSpace(args.LogicalName)
	foundVer := false
	for _, d := range all {
		if d.Version != ver {
			continue
		}
		foundVer = true
		if targetName == "" || d.LogicalName == targetName {
			shaHex = d.SHA256
			if targetName != "" {
				break
			}
		}
	}
	if !foundVer {
		return fmt.Sprintf("error: deliverable version v%d not found", ver), nil
	}
	checker := t.operatorID
	if t.role != "" {
		checker = t.role + ":" + t.operatorID
	}
	recorded := 0
	for _, in := range args.Checks {
		key := strings.TrimSpace(in.CheckKey)
		if key == "" {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if kind != board.CheckKindHuman {
			kind = board.CheckKindAuto
		}
		status := normalizeCheckStatus(in.Status)
		req := true
		if in.Required != nil {
			req = *in.Required
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = key
		}
		if _, err := t.board.UpsertAcceptanceCheck(ctx, board.AcceptanceCheck{
			ChallengeID:        t.challenge,
			DeliverableVersion: ver,
			DeliverableSHA256:  shaHex,
			CheckKey:           key,
			Label:              label,
			Kind:               kind,
			Required:           req,
			Status:             status,
			Detail:             clip(strings.TrimSpace(in.Detail), 400),
			Checker:            checker,
		}); err == nil {
			recorded++
		}
	}
	verdict, _ := t.board.EvaluateDeliverableAcceptance(ctx, t.challenge)
	out, _ := json.Marshal(map[string]any{
		"ok":             true,
		"version":        ver,
		"recorded":       recorded,
		"verdict_status": verdict.Status,
		"passed_auto":    verdict.PassedAuto,
		"failed_auto":    verdict.FailedAuto,
		"pending_human":  verdict.PendingHuman,
		"verdict_reason": verdict.Reason,
	})
	return string(out), nil
}

func normalizeCheckStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case board.CheckPass:
		return board.CheckPass
	case board.CheckFail:
		return board.CheckFail
	case board.CheckPendingHuman:
		return board.CheckPendingHuman
	default:
		return board.CheckFail
	}
}

func sanitizeDeliverableName(name string) (string, error) {
	s := strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if s == "" {
		return "", fmt.Errorf("empty name")
	}
	if strings.HasPrefix(s, "/") || strings.Contains(s, "\x00") {
		return "", fmt.Errorf("absolute or null path not allowed")
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("path traversal rejected")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid path segment %q", seg)
		}
		if seg == ".git" || seg == ".operators" || seg == "deliverables" {
			return "", fmt.Errorf("reserved segment %q not allowed", seg)
		}
	}
	return cleaned, nil
}

func resolveInsideDir(root, rel string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("absolute path not allowed")
	}
	target := filepath.Join(absRoot, filepath.FromSlash(rel))
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(absRoot, absTarget)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes workspace")
	}
	return absTarget, nil
}

func readFileCapped(p string, limit int64) ([]byte, error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("path is a directory")
	}
	if st.Size() > limit {
		return nil, fmt.Errorf("file size %d exceeds %d byte cap", st.Size(), limit)
	}
	return os.ReadFile(p)
}

func writeFileAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dlv-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	ok = true
	return nil
}

func runBuiltInDeliverableChecks(logicalName string, data []byte) []board.AcceptanceCheck {
	checks := []board.AcceptanceCheck{}
	nonEmptyStatus := board.CheckPass
	nonEmptyDetail := fmt.Sprintf("%d bytes", len(data))
	if len(bytes.TrimSpace(data)) == 0 {
		nonEmptyStatus = board.CheckFail
		nonEmptyDetail = "file is empty"
	}
	checks = append(checks, board.AcceptanceCheck{
		CheckKey: "file_non_empty:" + logicalName,
		Label:    "文件完整且非空 (" + logicalName + ")",
		Kind:     board.CheckKindAuto,
		Required: true,
		Status:   nonEmptyStatus,
		Detail:   nonEmptyDetail,
	})

	ext := strings.ToLower(path.Ext(logicalName))
	switch ext {
	case ".csv":
		r := csv.NewReader(bytes.NewReader(data))
		r.FieldsPerRecord = -1
		rows, err := r.ReadAll()
		status, detail := board.CheckPass, ""
		if err != nil {
			status = board.CheckFail
			detail = "CSV parse error: " + err.Error()
		} else if len(rows) < 2 {
			status = board.CheckFail
			detail = fmt.Sprintf("CSV has only %d row(s); expected header + data rows", len(rows))
		} else {
			cols := len(rows[0])
			badRow := -1
			for i := 1; i < len(rows); i++ {
				if len(rows[i]) != cols {
					badRow = i + 1
					break
				}
			}
			if cols == 0 {
				status = board.CheckFail
				detail = "CSV header row is empty"
			} else if badRow > 0 {
				status = board.CheckFail
				detail = fmt.Sprintf("row %d column count mismatch (expected %d)", badRow, cols)
			} else {
				detail = fmt.Sprintf("%d columns x %d data rows", cols, len(rows)-1)
			}
		}
		checks = append(checks, board.AcceptanceCheck{
			CheckKey: "csv_structure:" + logicalName,
			Label:    "CSV 表头与列数一致性 (" + logicalName + ")",
			Kind:     board.CheckKindAuto,
			Required: true,
			Status:   status,
			Detail:   detail,
		})
	case ".json":
		status, detail := board.CheckPass, "valid JSON"
		if !json.Valid(data) {
			status = board.CheckFail
			detail = "invalid JSON syntax"
		}
		checks = append(checks, board.AcceptanceCheck{
			CheckKey: "json_valid:" + logicalName,
			Label:    "JSON 格式校验 (" + logicalName + ")",
			Kind:     board.CheckKindAuto,
			Required: true,
			Status:   status,
			Detail:   detail,
		})
	case ".md", ".markdown":
		text := string(data)
		headings := 0
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				headings++
			}
		}
		status, detail := board.CheckPass, fmt.Sprintf("%d section heading(s)", headings)
		if headings == 0 {
			status = board.CheckFail
			detail = "no Markdown section headings (# ...) found"
		}
		checks = append(checks, board.AcceptanceCheck{
			CheckKey: "markdown_structure:" + logicalName,
			Label:    "文档章节结构完整 (" + logicalName + ")",
			Kind:     board.CheckKindAuto,
			Required: true,
			Status:   status,
			Detail:   detail,
		})
	case ".xlsx", ".docx", ".pptx", ".zip":
		status, detail := board.CheckPass, "valid OpenXML/ZIP header"
		if len(data) < 4 || data[0] != 'P' || data[1] != 'K' || data[2] != 0x03 || data[3] != 0x04 {
			status = board.CheckFail
			detail = "invalid ZIP/Office archive magic bytes"
		}
		checks = append(checks, board.AcceptanceCheck{
			CheckKey: "archive_valid:" + logicalName,
			Label:    "Office/压缩文件格式校验 (" + logicalName + ")",
			Kind:     board.CheckKindAuto,
			Required: true,
			Status:   status,
			Detail:   detail,
		})
	}
	return checks
}
