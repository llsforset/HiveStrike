package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/llsforset/blacklance/internal/llm"
)

// Per-file mutation serialization matching Pi's file-mutation-queue.ts:
// concurrent writes/edits on the same canonical file path execute in order
// while operations on different files proceed in parallel.
type fileLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	fileLocksMu sync.Mutex
	fileLocks   = map[string]*fileLockEntry{}
)

func mutationLockKey(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(dir, filepath.Base(abs))
	}
	return abs
}

func withFileMutationLock[T any](path string, fn func() (T, error)) (T, error) {
	key := mutationLockKey(path)
	fileLocksMu.Lock()
	entry := fileLocks[key]
	if entry == nil {
		entry = &fileLockEntry{}
		fileLocks[key] = entry
	}
	entry.refs++
	fileLocksMu.Unlock()

	entry.mu.Lock()
	defer func() {
		entry.mu.Unlock()
		fileLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 && fileLocks[key] == entry {
			delete(fileLocks, key)
		}
		fileLocksMu.Unlock()
	}()
	return fn()
}

// TextEdit represents one targeted replacement against the original file.
type TextEdit struct {
	OldText string
	NewText string
}

type textReplacement struct {
	editIndex   int
	matchIndex  int
	matchLength int
	newText     string
}

type fuzzyMatchResult struct {
	found                 bool
	index                 int
	matchLength           int
	usedFuzzyMatch        bool
	contentForReplacement string
}

type appliedEditsResult struct {
	baseContent  string
	newContent   string
	replacements []textReplacement
}

// EditDiff holds the rendered display diff and first changed line (1-based)
// mirroring Pi's EditDiff in edit-diff.ts.
type EditDiff struct {
	Diff             string
	FirstChangedLine int
}

const (
	utf8BOM            = "\uFEFF"
	maxEditFileBytes   = 2 << 20 // 2 MiB
	maxEditDiffLines   = 160
	defaultDiffContext = 4
	diffWindowMargin   = 32
)

func splitBOM(raw string) (bom, text string) {
	if strings.HasPrefix(raw, utf8BOM) {
		return utf8BOM, raw[len(utf8BOM):]
	}
	return "", raw
}

func normalizeToLF(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// getLineEndingAt mirrors Pi edit-diff.ts getLineEndingAt(): returns the line
// ending of the line containing offset, falling back to the preceding line for
// an unterminated final line or lone CR for classic Mac files.
func getLineEndingAt(content string, offset int) string {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	lineFeed := strings.IndexByte(content[offset:], '\n')
	if lineFeed != -1 {
		lineFeed += offset
	} else {
		lineFeed = strings.LastIndexByte(content[:offset], '\n')
	}
	if lineFeed == -1 {
		if strings.IndexByte(content, '\r') != -1 {
			return "\r"
		}
		return "\n"
	}
	if lineFeed > 0 && content[lineFeed-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// applyReplacementsToOriginal mirrors Pi edit-diff.ts applyReplacementsToOriginal():
// splices replacements matched in LF-normalized coordinates back into originalContent
// so untouched lines preserve exact original line endings and seam CR+LF pairs do not merge.
func applyReplacementsToOriginal(originalContent string, replacements []textReplacement) string {
	crlfBefore := 0
	nextCrlf := strings.Index(originalContent, "\r\n")
	toOriginal := func(offset int) int {
		for nextCrlf != -1 && nextCrlf-crlfBefore < offset {
			crlfBefore++
			idx := strings.Index(originalContent[nextCrlf+2:], "\r\n")
			if idx == -1 {
				nextCrlf = -1
			} else {
				nextCrlf = nextCrlf + 2 + idx
			}
		}
		return offset + crlfBefore
	}

	var sb strings.Builder
	endsWithCr := false
	push := func(part string) {
		if len(part) == 0 {
			return
		}
		if endsWithCr && part[0] == '\n' {
			sb.WriteByte('\n')
		}
		sb.WriteString(part)
		endsWithCr = part[len(part)-1] == '\r'
	}

	pos := 0
	for _, rep := range replacements {
		start := toOriginal(rep.matchIndex)
		push(originalContent[pos:start])
		ending := getLineEndingAt(originalContent, start)
		if ending == "\n" {
			push(rep.newText)
		} else {
			push(strings.ReplaceAll(rep.newText, "\n", ending))
		}
		pos = toOriginal(rep.matchIndex + rep.matchLength)
	}
	push(originalContent[pos:])
	return sb.String()
}

// normalizeForFuzzyMatch mirrors Pi edit-diff.ts normalizeForFuzzyMatch():
// strips trailing whitespace per line, normalizes smart quotes, Unicode dashes,
// special spaces, and fullwidth ASCII characters.
func normalizeForFuzzyMatch(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = strings.TrimRightFunc(line, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\v' || r == '\f' || r == '\r' ||
				r == '\u00A0' || (r >= '\u2002' && r <= '\u200A') || r == '\u202F' || r == '\u205F' || r == '\u3000'
		})
		var b strings.Builder
		b.Grow(len(line))
		for _, r := range line {
			switch {
			case r == '\u2018' || r == '\u2019' || r == '\u201A' || r == '\u201B':
				b.WriteByte('\'')
			case r == '\u201C' || r == '\u201D' || r == '\u201E' || r == '\u201F':
				b.WriteByte('"')
			case (r >= '\u2010' && r <= '\u2015') || r == '\u2212':
				b.WriteByte('-')
			case r == '\u00A0' || (r >= '\u2002' && r <= '\u200A') || r == '\u202F' || r == '\u205F' || r == '\u3000':
				b.WriteByte(' ')
			case r >= '\uFF01' && r <= '\uFF5E':
				b.WriteByte(byte(r - '\uFF01' + '!'))
			default:
				b.WriteRune(r)
			}
		}
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}

type lineSpan struct {
	start int
	end   int
}

func getLineSpans(content string) []lineSpan {
	if content == "" {
		return nil
	}
	var spans []lineSpan
	start := 0
	for start < len(content) {
		nl := strings.IndexByte(content[start:], '\n')
		if nl == -1 {
			spans = append(spans, lineSpan{start: start, end: len(content)})
			break
		}
		end := start + nl + 1
		spans = append(spans, lineSpan{start: start, end: end})
		start = end
	}
	return spans
}

func getReplacementLineRange(lines []lineSpan, rep textReplacement) (startLine, endLine int, err error) {
	repStart := rep.matchIndex
	repEnd := rep.matchIndex + rep.matchLength

	startLine = -1
	for i, ln := range lines {
		if repStart >= ln.start && repStart < ln.end {
			startLine = i
			break
		}
	}
	if startLine == -1 {
		return 0, 0, fmt.Errorf("replacement range is outside the base content")
	}
	endLine = startLine
	for endLine < len(lines) && lines[endLine].end < repEnd {
		endLine++
	}
	if endLine >= len(lines) {
		return 0, 0, fmt.Errorf("replacement range is outside the base content")
	}
	return startLine, endLine + 1, nil
}

func applyReplacements(content string, replacements []textReplacement, offset int) string {
	result := content
	for i := len(replacements) - 1; i >= 0; i-- {
		rep := replacements[i]
		idx := rep.matchIndex - offset
		result = result[:idx] + rep.newText + result[idx+rep.matchLength:]
	}
	return result
}

// widenReplacementsToLines mirrors Pi edit-diff.ts widenReplacementsToLines():
// when fuzzy matching ran in normalized space, only the lines touched by a
// replacement are rewritten from baseContent; untouched lines keep original bytes.
func widenReplacementsToLines(originalContent, baseContent string, replacements []textReplacement) ([]textReplacement, error) {
	originalLines := getLineSpans(originalContent)
	baseLines := getLineSpans(baseContent)
	if len(originalLines) != len(baseLines) {
		return nil, fmt.Errorf("cannot preserve unchanged lines because the base content has a different line count")
	}

	type lineGroup struct {
		startLine    int
		endLine      int
		replacements []textReplacement
	}
	sorted := append([]textReplacement(nil), replacements...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].matchIndex < sorted[j].matchIndex })

	var groups []lineGroup
	for _, rep := range sorted {
		sl, el, err := getReplacementLineRange(baseLines, rep)
		if err != nil {
			return nil, err
		}
		if len(groups) > 0 && sl < groups[len(groups)-1].endLine {
			cur := &groups[len(groups)-1]
			if el > cur.endLine {
				cur.endLine = el
			}
			cur.replacements = append(cur.replacements, rep)
			continue
		}
		groups = append(groups, lineGroup{startLine: sl, endLine: el, replacements: []textReplacement{rep}})
	}

	out := make([]textReplacement, 0, len(groups))
	for _, g := range groups {
		baseStart := baseLines[g.startLine].start
		baseEnd := baseLines[g.endLine-1].end
		origStart := originalLines[g.startLine].start
		origEnd := originalLines[g.endLine-1].end
		out = append(out, textReplacement{
			matchIndex:  origStart,
			matchLength: origEnd - origStart,
			newText:     applyReplacements(baseContent[baseStart:baseEnd], g.replacements, baseStart),
		})
	}
	return out, nil
}

func fuzzyFindText(content, oldText string) fuzzyMatchResult {
	if idx := strings.Index(content, oldText); idx != -1 {
		return fuzzyMatchResult{
			found:                 true,
			index:                 idx,
			matchLength:           len(oldText),
			usedFuzzyMatch:        false,
			contentForReplacement: content,
		}
	}
	fuzzyContent := normalizeForFuzzyMatch(content)
	fuzzyOld := normalizeForFuzzyMatch(oldText)
	if idx := strings.Index(fuzzyContent, fuzzyOld); idx != -1 {
		return fuzzyMatchResult{
			found:                 true,
			index:                 idx,
			matchLength:           len(fuzzyOld),
			usedFuzzyMatch:        true,
			contentForReplacement: fuzzyContent,
		}
	}
	return fuzzyMatchResult{contentForReplacement: content}
}

func countFuzzyOccurrences(content, oldText string) int {
	fuzzyContent := normalizeForFuzzyMatch(content)
	fuzzyOld := normalizeForFuzzyMatch(oldText)
	if fuzzyOld == "" {
		return 0
	}
	return strings.Count(fuzzyContent, fuzzyOld)
}

func applyEditsToNormalizedContent(normalizedContent string, edits []TextEdit, displayPath string) (appliedEditsResult, error) {
	if len(edits) == 0 {
		return appliedEditsResult{}, fmt.Errorf("edit tool input is invalid: edits must contain at least one replacement")
	}
	normEdits := make([]TextEdit, len(edits))
	for i, e := range edits {
		normEdits[i] = TextEdit{
			OldText: normalizeToLF(e.OldText),
			NewText: normalizeToLF(e.NewText),
		}
		if normEdits[i].OldText == "" {
			if len(edits) == 1 {
				return appliedEditsResult{}, fmt.Errorf("old_text must not be empty in %s", displayPath)
			}
			return appliedEditsResult{}, fmt.Errorf("edits[%d].old_text must not be empty in %s", i, displayPath)
		}
	}

	usedFuzzy := false
	for _, e := range normEdits {
		m := fuzzyFindText(normalizedContent, e.OldText)
		if m.usedFuzzyMatch {
			usedFuzzy = true
			break
		}
	}
	replacementBase := normalizedContent
	if usedFuzzy {
		replacementBase = normalizeForFuzzyMatch(normalizedContent)
	}

	matched := make([]textReplacement, 0, len(normEdits))
	for i, e := range normEdits {
		m := fuzzyFindText(replacementBase, e.OldText)
		if !m.found {
			if len(normEdits) == 1 {
				return appliedEditsResult{}, fmt.Errorf("Could not find the exact text in %s. The old_text must match exactly including all whitespace and newlines.", displayPath)
			}
			return appliedEditsResult{}, fmt.Errorf("Could not find edits[%d] in %s. The old_text must match exactly including all whitespace and newlines.", i, displayPath)
		}
		occ := countFuzzyOccurrences(replacementBase, e.OldText)
		if occ > 1 {
			if len(normEdits) == 1 {
				return appliedEditsResult{}, fmt.Errorf("Found %d occurrences of the text in %s. The text must be unique. Please provide more context to make it unique.", occ, displayPath)
			}
			return appliedEditsResult{}, fmt.Errorf("Found %d occurrences of edits[%d] in %s. Each old_text must be unique. Please provide more context to make it unique.", occ, i, displayPath)
		}
		matched = append(matched, textReplacement{
			editIndex:   i,
			matchIndex:  m.index,
			matchLength: m.matchLength,
			newText:     e.NewText,
		})
	}

	sort.Slice(matched, func(i, j int) bool { return matched[i].matchIndex < matched[j].matchIndex })
	for i := 1; i < len(matched); i++ {
		prev := matched[i-1]
		cur := matched[i]
		if prev.matchIndex+prev.matchLength > cur.matchIndex {
			return appliedEditsResult{}, fmt.Errorf("edits[%d] and edits[%d] overlap in %s. Merge them into one edit or target disjoint regions.", prev.editIndex, cur.editIndex, displayPath)
		}
	}

	replacements := matched
	if usedFuzzy {
		var err error
		replacements, err = widenReplacementsToLines(normalizedContent, replacementBase, matched)
		if err != nil {
			return appliedEditsResult{}, err
		}
	}

	newContent := applyReplacements(normalizedContent, replacements, 0)
	if normalizedContent == newContent {
		if len(normEdits) == 1 {
			return appliedEditsResult{}, fmt.Errorf("No changes made to %s. The replacement produced identical content. This might indicate an issue with special characters or the text not existing as expected.", displayPath)
		}
		return appliedEditsResult{}, fmt.Errorf("No changes made to %s. The replacements produced identical content.", displayPath)
	}

	return appliedEditsResult{
		baseContent:  normalizedContent,
		newContent:   newContent,
		replacements: replacements,
	}, nil
}

// --- Display diff generation mirroring Pi edit-diff.ts ---

type diffOpKind int

const (
	diffEqual diffOpKind = iota
	diffDelete
	diffInsert
)

type diffPart struct {
	kind  diffOpKind
	lines []string
}

func splitDiffLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// diffLinesWindow computes a line-level diff over two bounded edit windows.
// Uses exact LCS for normal windows and falls back to common-prefix/suffix
// trimming when a single replacement spans huge blocks (> 1200 lines).
func diffLinesWindow(oldText, newText string) []diffPart {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)

	// Trim common prefix and suffix first so LCS only runs on the changed core.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	var parts []diffPart
	appendPart := func(kind diffOpKind, lines []string) {
		if len(lines) == 0 {
			return
		}
		if len(parts) > 0 && parts[len(parts)-1].kind == kind {
			parts[len(parts)-1].lines = append(parts[len(parts)-1].lines, lines...)
			return
		}
		parts = append(parts, diffPart{kind: kind, lines: append([]string(nil), lines...)})
	}

	if prefix > 0 {
		appendPart(diffEqual, oldLines[:prefix])
	}

	oldMid := oldLines[prefix : len(oldLines)-suffix]
	newMid := newLines[prefix : len(newLines)-suffix]

	if len(oldMid) > 0 && len(newMid) > 0 && len(oldMid)*len(newMid) <= 250_000 {
		m, n := len(oldMid), len(newMid)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if oldMid[i] == newMid[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if oldMid[i] == newMid[j] {
				appendPart(diffEqual, oldMid[i:i+1])
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				appendPart(diffDelete, oldMid[i:i+1])
				i++
			} else {
				appendPart(diffInsert, newMid[j:j+1])
				j++
			}
		}
		if i < m {
			appendPart(diffDelete, oldMid[i:])
		}
		if j < n {
			appendPart(diffInsert, newMid[j:])
		}
	} else {
		appendPart(diffDelete, oldMid)
		appendPart(diffInsert, newMid)
	}

	if suffix > 0 {
		appendPart(diffEqual, oldLines[len(oldLines)-suffix:])
	}
	return parts
}

func formatDisplayDiff(parts []diffPart, oldStartLine, newStartLine, lineNumWidth, contextLines int) ([]string, int) {
	var output []string
	oldLine := oldStartLine
	newLine := newStartLine
	lastWasChange := false
	firstChanged := 0
	padNum := func(n int) string {
		s := strconv.Itoa(n)
		if len(s) < lineNumWidth {
			return strings.Repeat(" ", lineNumWidth-len(s)) + s
		}
		return s
	}
	skipMarker := " " + strings.Repeat(" ", lineNumWidth) + " ..."

	for i, part := range parts {
		if part.kind != diffEqual {
			if firstChanged == 0 {
				firstChanged = newLine
			}
			for _, ln := range part.lines {
				if part.kind == diffInsert {
					output = append(output, "+"+padNum(newLine)+" "+ln)
					newLine++
				} else {
					output = append(output, "-"+padNum(oldLine)+" "+ln)
					oldLine++
				}
			}
			lastWasChange = true
			continue
		}

		nextIsChange := i < len(parts)-1 && parts[i+1].kind != diffEqual
		raw := part.lines
		switch {
		case lastWasChange && nextIsChange:
			if len(raw) <= contextLines*2 {
				for _, ln := range raw {
					output = append(output, " "+padNum(oldLine)+" "+ln)
					oldLine++
					newLine++
				}
			} else {
				for _, ln := range raw[:contextLines] {
					output = append(output, " "+padNum(oldLine)+" "+ln)
					oldLine++
					newLine++
				}
				skipped := len(raw) - contextLines*2
				output = append(output, skipMarker)
				oldLine += skipped
				newLine += skipped
				for _, ln := range raw[len(raw)-contextLines:] {
					output = append(output, " "+padNum(oldLine)+" "+ln)
					oldLine++
					newLine++
				}
			}
		case lastWasChange:
			show := min(contextLines, len(raw))
			for _, ln := range raw[:show] {
				output = append(output, " "+padNum(oldLine)+" "+ln)
				oldLine++
				newLine++
			}
			if skipped := len(raw) - show; skipped > 0 {
				output = append(output, skipMarker)
				oldLine += skipped
				newLine += skipped
			}
		case nextIsChange:
			skipped := max(0, len(raw)-contextLines)
			if skipped > 0 {
				output = append(output, skipMarker)
				oldLine += skipped
				newLine += skipped
			}
			for _, ln := range raw[skipped:] {
				output = append(output, " "+padNum(oldLine)+" "+ln)
				oldLine++
				newLine++
			}
		default:
			oldLine += len(raw)
			newLine += len(raw)
		}
		lastWasChange = false
	}
	return output, firstChanged
}

type diffWindow struct {
	oldStart int
	oldEnd   int
	oldLine  int
	newStart int
	newEnd   int
	newLine  int
}

func lineStartBefore(text string, offset int) int {
	if offset <= 0 {
		return 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	return strings.LastIndexByte(text[:offset], '\n') + 1
}

func getDiffWindows(baseContent string, replacements []textReplacement) []diffWindow {
	var windows []diffWindow
	offsetDelta := 0
	lineDelta := 0
	cursorOffset := 0
	cursorLine := 0

	for _, rep := range replacements {
		matchEnd := rep.matchIndex + rep.matchLength
		start := lineStartBefore(baseContent, rep.matchIndex)
		for i := 0; i < diffWindowMargin && start > 0; i++ {
			start = lineStartBefore(baseContent, start-1)
		}
		end := matchEnd
		for i := 0; i <= diffWindowMargin && end < len(baseContent); i++ {
			searchFrom := end
			if i == 0 {
				searchFrom = max(matchEnd-1, rep.matchIndex)
			}
			nl := strings.IndexByte(baseContent[searchFrom:], '\n')
			if nl == -1 {
				end = len(baseContent)
			} else {
				end = searchFrom + nl + 1
			}
		}
		repOffsetDelta := len(rep.newText) - rep.matchLength
		repLineDelta := strings.Count(rep.newText, "\n") - strings.Count(baseContent[rep.matchIndex:matchEnd], "\n")

		if len(windows) > 0 && start <= windows[len(windows)-1].oldEnd {
			prev := &windows[len(windows)-1]
			if end > prev.oldEnd {
				prev.oldEnd = end
			}
			prev.newEnd = prev.oldEnd + offsetDelta + repOffsetDelta
		} else {
			cursorLine += strings.Count(baseContent[cursorOffset:start], "\n")
			cursorOffset = start
			windows = append(windows, diffWindow{
				oldStart: start,
				oldEnd:   end,
				oldLine:  cursorLine,
				newStart: start + offsetDelta,
				newEnd:   end + offsetDelta + repOffsetDelta,
				newLine:  cursorLine + lineDelta,
			})
		}
		offsetDelta += repOffsetDelta
		lineDelta += repLineDelta
	}
	return windows
}

func generateEditDiff(baseContent, newContent string, replacements []textReplacement, contextLines int) EditDiff {
	if contextLines <= 0 {
		contextLines = defaultDiffContext
	}
	maxLines := max(strings.Count(baseContent, "\n")+1, strings.Count(newContent, "\n")+1)
	lineNumWidth := len(strconv.Itoa(maxLines))
	skipMarker := " " + strings.Repeat(" ", lineNumWidth) + " ..."

	var output []string
	firstChanged := 0
	for _, w := range getDiffWindows(baseContent, replacements) {
		oldSlice := baseContent[w.oldStart:w.oldEnd]
		newSlice := newContent[w.newStart:w.newEnd]
		shown, fc := formatDisplayDiff(diffLinesWindow(oldSlice, newSlice), w.oldLine+1, w.newLine+1, lineNumWidth, contextLines)
		if firstChanged == 0 && fc > 0 {
			firstChanged = fc
		}
		if len(output) > 0 && output[len(output)-1] == skipMarker && len(shown) > 0 && shown[0] == skipMarker {
			shown = shown[1:]
		}
		output = append(output, shown...)
	}
	if len(output) > maxEditDiffLines {
		omitted := len(output) - maxEditDiffLines
		head := maxEditDiffLines * 3 / 4
		tail := maxEditDiffLines - head
		trimmed := make([]string, 0, maxEditDiffLines+1)
		trimmed = append(trimmed, output[:head]...)
		trimmed = append(trimmed, fmt.Sprintf(" %s ... (%d diff lines omitted)", strings.Repeat(" ", lineNumWidth), omitted))
		trimmed = append(trimmed, output[len(output)-tail:]...)
		output = trimmed
	}
	return EditDiff{
		Diff:             strings.Join(output, "\n"),
		FirstChangedLine: firstChanged,
	}
}

// --- EditFileTool mirroring Pi's tools/edit.ts ---

// EditFileTool performs surgical exact/fuzzy text replacements inside the scoped
// workspace, supporting multiple disjoint edits in one call while preserving
// BOM, untouched line endings, and per-file mutation serialization.
type EditFileTool struct {
	roots []string
}

func NewEditFileTool(roots ...string) *EditFileTool {
	return &EditFileTool{roots: roots}
}

func (e *EditFileTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "edit_file",
		Description: "Edit a single file inside the challenge workspace using targeted exact text replacement. " +
			"Every edits[].old_text must match a unique, non-overlapping region of the original file. " +
			"Batch disjoint changes to one file in a single call; merge nearby changes into one edit instead of overlapping.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file to edit (relative to workspace or absolute inside workspace).",
				},
				"edits": map[string]any{
					"type":        "array",
					"description": "One or more targeted replacements matched against the original file (not incrementally). Do not overlap.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"old_text": map[string]any{
								"type":        "string",
								"description": "Exact text to find and replace. Must be unique in the original file.",
							},
							"new_text": map[string]any{
								"type":        "string",
								"description": "Replacement text.",
							},
						},
						"required": []string{"old_text", "new_text"},
					},
				},
				"old_text": map[string]any{
					"type":        "string",
					"description": "Optional single-edit shorthand (when edits array is omitted).",
				},
				"new_text": map[string]any{
					"type":        "string",
					"description": "Optional single-edit shorthand replacement.",
				},
			},
			"required": []string{"path"},
		},
	}
}

func (e *EditFileTool) IsReadOnly() bool { return false }

type rawEditItem struct {
	OldTextSnake *string `json:"old_text"`
	NewTextSnake *string `json:"new_text"`
	OldTextCamel *string `json:"oldText"`
	NewTextCamel *string `json:"newText"`
}

func (r rawEditItem) toTextEdit() (TextEdit, bool) {
	oldPtr := r.OldTextSnake
	if oldPtr == nil {
		oldPtr = r.OldTextCamel
	}
	newPtr := r.NewTextSnake
	if newPtr == nil {
		newPtr = r.NewTextCamel
	}
	if oldPtr == nil || newPtr == nil {
		return TextEdit{}, false
	}
	return TextEdit{OldText: *oldPtr, NewText: *newPtr}, true
}

// parseEditArgs mirrors Pi edit.ts prepareEditArguments(): handles standard
// edits[] arrays, stringified JSON edits (produced by some GLM/Opus models),
// single-object edits, and legacy top-level old_text/new_text (snake or camel).
func parseEditArgs(argsJSON string) (string, []TextEdit, error) {
	var raw struct {
		Path         string          `json:"path"`
		Edits        json.RawMessage `json:"edits"`
		OldTextSnake *string         `json:"old_text"`
		NewTextSnake *string         `json:"new_text"`
		OldTextCamel *string         `json:"oldText"`
		NewTextCamel *string         `json:"newText"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return "", nil, fmt.Errorf("invalid edit_file args: %w", err)
	}
	if strings.TrimSpace(raw.Path) == "" {
		return "", nil, fmt.Errorf("edit_file requires a non-empty path")
	}

	var edits []TextEdit
	trimmed := bytes.TrimSpace(raw.Edits)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		// Unwrap stringified JSON if a model serialized edits as a JSON string.
		if trimmed[0] == '"' {
			var inner string
			if err := json.Unmarshal(trimmed, &inner); err == nil {
				trimmed = bytes.TrimSpace([]byte(inner))
			}
		}
		if len(trimmed) > 0 {
			switch trimmed[0] {
			case '[':
				var items []rawEditItem
				if err := json.Unmarshal(trimmed, &items); err != nil {
					return "", nil, fmt.Errorf("invalid edits array: %w", err)
				}
				for idx, it := range items {
					te, ok := it.toTextEdit()
					if !ok {
						return "", nil, fmt.Errorf("edits[%d] must contain both old_text and new_text strings", idx)
					}
					edits = append(edits, te)
				}
			case '{':
				var item rawEditItem
				if err := json.Unmarshal(trimmed, &item); err != nil {
					return "", nil, fmt.Errorf("invalid edits object: %w", err)
				}
				te, ok := item.toTextEdit()
				if !ok {
					return "", nil, fmt.Errorf("edits object must contain both old_text and new_text strings")
				}
				edits = append(edits, te)
			}
		}
	}

	topOld := raw.OldTextSnake
	if topOld == nil {
		topOld = raw.OldTextCamel
	}
	topNew := raw.NewTextSnake
	if topNew == nil {
		topNew = raw.NewTextCamel
	}
	if topOld != nil && topNew != nil {
		edits = append(edits, TextEdit{OldText: *topOld, NewText: *topNew})
	}

	if len(edits) == 0 {
		return "", nil, fmt.Errorf("Edit tool input is invalid. edits must contain at least one replacement.")
	}
	return raw.Path, edits, nil
}

func (e *EditFileTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	shownPath, edits, err := parseEditArgs(argsJSON)
	if err != nil {
		return "", err
	}
	p := shownPath
	if !filepath.IsAbs(p) && len(e.roots) > 0 {
		p = filepath.Join(e.roots[0], p)
	}
	if !pathAllowed(p, e.roots) {
		return "edit rejected: path is outside the challenge workspace", nil
	}

	return withFileMutationLock(p, func() (string, error) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		fi, err := os.Stat(p)
		if err != nil {
			return fmt.Sprintf("Could not edit file: %s. %v", shownPath, err), nil
		}
		if fi.IsDir() {
			return fmt.Sprintf("Could not edit file: %s. path is a directory", shownPath), nil
		}
		if fi.Size() > maxEditFileBytes {
			return fmt.Sprintf("Could not edit file: %s. file is %d bytes (limit %d bytes)", shownPath, fi.Size(), maxEditFileBytes), nil
		}
		rawBytes, err := os.ReadFile(p)
		if err != nil {
			return fmt.Sprintf("Could not edit file: %s. %v", shownPath, err), nil
		}
		if bytes.Contains(rawBytes, []byte{0}) {
			return fmt.Sprintf("Could not edit file: %s. binary files cannot be edited with edit_file", shownPath), nil
		}

		bom, content := splitBOM(string(rawBytes))
		normalizedContent := normalizeToLF(content)
		applied, err := applyEditsToNormalizedContent(normalizedContent, edits, shownPath)
		if err != nil {
			return err.Error(), nil
		}

		// Compute display diff before writing, matching Pi edit.ts.
		editDiff := generateEditDiff(applied.baseContent, applied.newContent, applied.replacements, defaultDiffContext)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		finalBody := applied.newContent
		if content != normalizedContent {
			finalBody = applyReplacementsToOriginal(content, applied.replacements)
		}
		finalContent := bom + finalBody

		perm := fi.Mode().Perm()
		if perm == 0 {
			perm = 0o644
		}
		if err := os.WriteFile(p, []byte(finalContent), perm); err != nil {
			return fmt.Sprintf("Could not edit file: %s. %v", shownPath, err), nil
		}
		ownFile(p)

		msg := fmt.Sprintf("Successfully replaced %d block(s) in %s.", len(edits), shownPath)
		if editDiff.FirstChangedLine > 0 {
			msg = fmt.Sprintf("Successfully replaced %d block(s) in %s (first changed line: %d).", len(edits), shownPath, editDiff.FirstChangedLine)
		}
		if editDiff.Diff != "" {
			msg += "\n\n" + editDiff.Diff
		}
		return msg, nil
	})
}

// Keep unicode imported cleanly even if future refinements expand normalization.
var _ = unicode.IsSpace
