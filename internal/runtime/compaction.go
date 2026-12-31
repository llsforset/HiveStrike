package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
)

// Pi-faithful message wrappers and summarization prompts adapted directly from
// packages/coding-agent/src/core/messages.ts, compaction/utils.ts,
// compaction/compaction.ts, and compaction/branch-summarization.ts.

const (
	compactionSummaryPrefix = "The conversation history before this point was compacted into the following summary:\n\n<summary>\n"
	compactionSummarySuffix = "\n</summary>"

	branchSummaryPrefix = "The following is a summary of a branch that this conversation came back from:\n\n<summary>\n"
	branchSummarySuffix = "\n</summary>"

	branchSummaryPreamble = "The session explored a different approach on an abandoned branch before returning here.\nSummary of that exploration:\n\n"

	summarizationSystemPrompt = `You are a context summarization assistant. Your task is to read a conversation between a user and an AI assistant, then produce a structured summary following the exact format specified.

Do NOT continue the conversation. Do NOT respond to any questions in the conversation. Do NOT call any tools. ONLY output the structured summary.`

	initialSummarizationPrompt = `The messages above are a conversation to summarize. Create a structured context checkpoint summary that another LLM will use to continue the work.

Use this EXACT format:

## Goal
[What is the user trying to accomplish? Can be multiple items if the session covers different tasks.]

## Constraints & Preferences
- [Any constraints, preferences, or requirements mentioned by user]
- [Or "(none)" if none were mentioned]

## Progress
### Done
- [x] [Completed tasks/changes]

### In Progress
- [ ] [Current work]

### Blocked
- [Issues preventing progress, if any]

## Key Decisions
- **[Decision]**: [Brief rationale]

## Next Steps
1. [Ordered list of what should happen next]

## Critical Context
- [Any data, examples, artifact IDs (art_...), credentials, endpoints, or references needed to continue]
- [Or "(none)" if not applicable]

Keep each section concise. Preserve exact file paths, artifact IDs (art_...), function names, commands already tried, and error messages.`

	updateSummarizationPrompt = `The messages above are NEW conversation messages to incorporate into the existing summary provided in <previous-summary> tags.

Update the existing structured summary with new information. RULES:
- PRESERVE all existing information from the previous summary
- ADD new progress, decisions, and context from the new messages
- UPDATE the Progress section: move items from "In Progress" to "Done" when completed
- UPDATE "Next Steps" based on what was accomplished
- PRESERVE exact file paths, artifact IDs (art_...), function names, and error messages
- If something is no longer relevant, you may remove it

Use this EXACT format:

## Goal
[Preserve existing goals, add new ones if the task expanded]

## Constraints & Preferences
- [Preserve existing, add new ones discovered]

## Progress
### Done
- [x] [Include previously done items AND newly completed items]

### In Progress
- [ ] [Current work - update based on progress]

### Blocked
- [Current blockers - remove if resolved]

## Key Decisions
- **[Decision]**: [Brief rationale] (preserve all previous, add new)

## Next Steps
1. [Update based on current state]

## Critical Context
- [Preserve important context, artifact IDs (art_...), add new if needed]

Keep each section concise. Preserve exact file paths, artifact IDs (art_...), function names, and error messages.`

	turnPrefixSummarizationPrompt = `The messages above are earlier context from an ongoing turn. Later messages are stored separately and do not need to be reconstructed.

Create a concise checkpoint of the request and the progress shown above. This checkpoint will be placed before the later messages so the conversation can continue with the necessary context.

## Original Request
[What did the turn start out to do?]

## Progress So Far
- [Key decisions and work completed in these messages]

## Context Needed to Continue
- [Information from these messages needed to understand the later work, including exact file paths and artifact IDs]

Only summarize information explicitly present above. Do not infer or recreate later messages.`

	branchSummaryPrompt = `Create a structured summary of this abandoned conversation branch for context when returning to an earlier checkpoint.

Use this EXACT format:

## Goal
[What was being attempted in this branch?]

## Constraints & Preferences
- [Any constraints or requirements discovered]
- [Or "(none)" if none were mentioned]

## Progress
### Done
- [x] [Completed checks/changes]

### In Progress
- [ ] [Work that was started but not finished]

### Blocked
- [Issues, dead ends, or errors that caused this branch to be abandoned]

## Key Decisions
- **[Decision]**: [Brief rationale]

## Next Steps
1. [What should happen next on the new branch instead of repeating this dead end]

Keep each section concise. Preserve exact file paths, artifact IDs (art_...), function names, and error messages.`

	toolResultSummaryMaxChars = 2000
	compactionCallTimeout     = 30 * time.Second
	compactionMaxOutputTokens = 2048
)

func formatCompactionSummaryMessage(summary string) string {
	if strings.HasPrefix(summary, summaryHeader) {
		return summary
	}
	return summaryHeader + compactionSummaryPrefix + strings.TrimSpace(summary) + compactionSummarySuffix
}

func formatBranchSummaryMessage(summary string) string {
	return branchSummaryPrefix + strings.TrimSpace(summary) + branchSummarySuffix
}

// ============================================================================
// File Operation Tracking (mirrors Pi compaction/utils.ts)
// ============================================================================

type fileOperations struct {
	read    map[string]bool
	written map[string]bool
	edited  map[string]bool
}

func newFileOps() *fileOperations {
	return &fileOperations{
		read:    make(map[string]bool),
		written: make(map[string]bool),
		edited:  make(map[string]bool),
	}
}

func (f *fileOperations) mergeDetails(d *CompactionDetails) {
	if d == nil {
		return
	}
	for _, p := range d.ReadFiles {
		if p != "" {
			f.read[p] = true
		}
	}
	for _, p := range d.ModifiedFiles {
		if p != "" {
			f.edited[p] = true
		}
	}
}

func (f *fileOperations) extractFromMessage(m llm.Message) {
	if m.Role != "assistant" || len(m.ToolCalls) == 0 {
		return
	}
	for _, tc := range m.ToolCalls {
		var args map[string]any
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			continue
		}
		path, _ := args["path"].(string)
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		switch tc.Name {
		case "read_file", "read":
			f.read[path] = true
		case "write_file", "write":
			f.written[path] = true
		case "edit_file", "edit":
			f.edited[path] = true
		}
	}
}

func (f *fileOperations) computeLists() (readFiles, modifiedFiles []string) {
	modified := make(map[string]bool, len(f.written)+len(f.edited))
	for p := range f.written {
		modified[p] = true
	}
	for p := range f.edited {
		modified[p] = true
	}
	for p := range f.read {
		if !modified[p] {
			readFiles = append(readFiles, p)
		}
	}
	for p := range modified {
		modifiedFiles = append(modifiedFiles, p)
	}
	sort.Strings(readFiles)
	sort.Strings(modifiedFiles)
	return readFiles, modifiedFiles
}

func formatFileOperations(readFiles, modifiedFiles []string) string {
	var sections []string
	if len(readFiles) > 0 {
		sections = append(sections, "<read-files>\n"+strings.Join(readFiles, "\n")+"\n</read-files>")
	}
	if len(modifiedFiles) > 0 {
		sections = append(sections, "<modified-files>\n"+strings.Join(modifiedFiles, "\n")+"\n</modified-files>")
	}
	if len(sections) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(sections, "\n\n")
}

// ============================================================================
// Message Serialization (mirrors Pi compaction/utils.ts serializeConversation)
// ============================================================================

func truncateForSummary(text string, maxRunes int) string {
	r := []rune(text)
	if len(r) <= maxRunes {
		return text
	}
	omitted := len(r) - maxRunes
	return fmt.Sprintf("%s\n\n[... %d more characters truncated]", string(r[:maxRunes]), omitted)
}

// serializeConversation mirrors Pi utils.ts serializeConversation(): turns
// messages into plain text so the summarization model cannot mistake them for a
// live conversation to continue, omitting thinking/reasoning blocks and capping
// tool outputs at 2000 characters.
func serializeConversation(msgs []llm.Message) string {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case "user":
			text := strings.TrimSpace(m.Content)
			if len(m.Images) > 0 {
				var imgTags []string
				for _, img := range m.Images {
					imgTags = append(imgTags, "[image: "+img.MimeType+"]")
				}
				if text != "" {
					text += "\n"
				}
				text += strings.Join(imgTags, " ")
			}
			if text != "" {
				parts = append(parts, "[User]: "+text)
			}
		case "assistant":
			if text := strings.TrimSpace(m.Content); text != "" {
				parts = append(parts, "[Assistant]: "+text)
			}
			if len(m.ToolCalls) > 0 {
				calls := make([]string, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					calls = append(calls, formatSerializedToolCall(tc))
				}
				parts = append(parts, "[Assistant tool calls]: "+strings.Join(calls, "; "))
			}
		case "tool":
			if text := strings.TrimSpace(m.Content); text != "" {
				parts = append(parts, "[Tool result]: "+truncateForSummary(text, toolResultSummaryMaxChars))
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func formatSerializedToolCall(tc llm.ToolCall) string {
	var args map[string]any
	if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil || len(args) == 0 {
		return fmt.Sprintf("%s(%s)", tc.Name, clipLine(tc.Arguments, 300))
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	kv := make([]string, 0, len(keys))
	for _, k := range keys {
		b, err := json.Marshal(args[k])
		if err != nil {
			continue
		}
		kv = append(kv, fmt.Sprintf("%s=%s", k, clipRunes(string(b), 240)))
	}
	return fmt.Sprintf("%s(%s)", tc.Name, strings.Join(kv, ", "))
}

// ============================================================================
// Cut Point Detection (mirrors Pi compaction/compaction.ts findCutPoint)
// ============================================================================

func isCutPointEntry(e SessionEntry) bool {
	switch e.Type {
	case entryTypeBranchSummary:
		return true
	case entryTypeMessage:
		return e.Role == "user" || e.Role == "assistant"
	default:
		return false
	}
}

func isTurnStartEntry(e SessionEntry) bool {
	switch e.Type {
	case entryTypeBranchSummary:
		return true
	case entryTypeMessage:
		return e.Role == "user"
	default:
		return false
	}
}

type cutPointResult struct {
	firstKeptIdx int
	turnStartIdx int
	isSplitTurn  bool
}

func estimateEntryTokens(e SessionEntry) int {
	m, ok := e.toLLMMessage()
	if !ok {
		return 0
	}
	return llm.EstimateTokens([]llm.Message{m}, nil)
}

// findCutPointInEntries mirrors Pi compaction.ts findCutPoint(): walks backwards
// from the newest entry keeping roughly keepRecentTokens (and at most
// maxRecentRounds assistant turns when > 0 and at least compactTail messages
// remain), guaranteeing we NEVER cut at a tool result and detecting split turns.
func findCutPointInEntries(entries []SessionEntry, startIdx, endIdx, keepRecentTokens, maxRecentRounds int) cutPointResult {
	var cutPoints []int
	for i := startIdx; i < endIdx; i++ {
		if isCutPointEntry(entries[i]) {
			cutPoints = append(cutPoints, i)
		}
	}
	if len(cutPoints) == 0 {
		return cutPointResult{firstKeptIdx: startIdx, turnStartIdx: -1}
	}

	nearestCutAtOrAfter := func(idx int) int {
		found := cutPoints[len(cutPoints)-1]
		for _, cand := range cutPoints {
			if cand >= idx {
				found = cand
				break
			}
		}
		return found
	}

	accumulated := 0
	tokenCutIdx := cutPoints[0]
	for i := endIdx - 1; i >= startIdx; i-- {
		toks := estimateEntryTokens(entries[i])
		if toks == 0 {
			continue
		}
		accumulated += toks
		if accumulated >= keepRecentTokens {
			tokenCutIdx = nearestCutAtOrAfter(i)
			break
		}
	}

	cutIdx := tokenCutIdx
	if maxRecentRounds > 0 && endIdx-startIdx > compactTail {
		roundStart := endIdx
		for rounds := 0; roundStart > startIdx && rounds < maxRecentRounds; {
			roundStart--
			if entries[roundStart].Type == entryTypeMessage && entries[roundStart].Role == "assistant" {
				rounds++
			}
		}
		if tail := endIdx - compactTail; roundStart > tail {
			roundStart = tail
		}
		roundCutIdx := nearestCutAtOrAfter(roundStart)
		if roundCutIdx > cutIdx {
			cutIdx = roundCutIdx
		}
	}

	startsTurn := isTurnStartEntry(entries[cutIdx])
	turnStart := -1
	if !startsTurn {
		for i := cutIdx; i >= startIdx; i-- {
			if isTurnStartEntry(entries[i]) {
				turnStart = i
				break
			}
		}
	}
	return cutPointResult{
		firstKeptIdx: cutIdx,
		turnStartIdx: turnStart,
		isSplitTurn:  !startsTurn && turnStart != -1,
	}
}

// ============================================================================
// Compaction Preparation & Execution (mirrors Pi compaction.ts)
// ============================================================================

type compactionPreparation struct {
	firstKeptEntryID    string
	firstKeptIdx        int
	messagesToSummarize []llm.Message
	turnPrefixMessages  []llm.Message
	isSplitTurn         bool
	tokensBefore        int
	previousSummary     string
	fileOps             *fileOperations
	artifactIDs         []string
}

func collectArtifactIDs(msgs []llm.Message) []string {
	seen := make(map[string]bool)
	var ids []string
	for _, m := range msgs {
		for _, match := range reArtifactRef.FindAllStringSubmatch(m.Content, -1) {
			if len(match) > 1 && !seen[match[1]] {
				seen[match[1]] = true
				ids = append(ids, match[1])
			}
		}
	}
	return ids
}

func prepareCompactionFromContext(ctxEntries []SessionEntry, keepHead int, keepRecentTokens int, tokensBefore int) (*compactionPreparation, bool) {
	return prepareCompactionFromContextWithRounds(ctxEntries, keepHead, keepRecentTokens, compactRounds, tokensBefore)
}

func prepareCompactionFromContextWithRounds(ctxEntries []SessionEntry, keepHead int, keepRecentTokens int, keepRecentRounds int, tokensBefore int) (*compactionPreparation, bool) {
	if len(ctxEntries) <= keepHead+2 {
		return nil, false
	}

	prevCompIdx := -1
	var previousSummary string
	fileOps := newFileOps()
	for i, e := range ctxEntries {
		if e.Type == entryTypeCompaction {
			prevCompIdx = i
			previousSummary = e.Summary
			fileOps.mergeDetails(e.Details)
		}
	}

	boundaryStart := keepHead
	if prevCompIdx >= boundaryStart {
		boundaryStart = prevCompIdx + 1
	}
	if boundaryStart >= len(ctxEntries)-1 {
		return nil, false
	}

	if keepRecentRounds <= 0 {
		keepRecentRounds = compactRounds
	}
	cut := findCutPointInEntries(ctxEntries, boundaryStart, len(ctxEntries), keepRecentTokens, keepRecentRounds)
	if cut.firstKeptIdx <= boundaryStart {
		// Nothing to fold before cut point.
		return nil, false
	}
	firstKeptID := ctxEntries[cut.firstKeptIdx].ID

	historyEnd := cut.firstKeptIdx
	if cut.isSplitTurn && cut.turnStartIdx >= boundaryStart {
		historyEnd = cut.turnStartIdx
	}

	var toSummarize []llm.Message
	for _, e := range ctxEntries[boundaryStart:historyEnd] {
		if m, ok := e.toLLMMessage(); ok && m.Role != "system" {
			toSummarize = append(toSummarize, m)
			fileOps.extractFromMessage(m)
		}
	}
	var turnPrefix []llm.Message
	if cut.isSplitTurn && cut.turnStartIdx >= boundaryStart {
		for _, e := range ctxEntries[cut.turnStartIdx:cut.firstKeptIdx] {
			if m, ok := e.toLLMMessage(); ok && m.Role != "system" {
				turnPrefix = append(turnPrefix, m)
				fileOps.extractFromMessage(m)
			}
		}
	}
	if len(toSummarize) == 0 && len(turnPrefix) == 0 {
		return nil, false
	}

	allFolded := make([]llm.Message, 0, len(toSummarize)+len(turnPrefix))
	allFolded = append(allFolded, toSummarize...)
	allFolded = append(allFolded, turnPrefix...)

	return &compactionPreparation{
		firstKeptEntryID:    firstKeptID,
		firstKeptIdx:        cut.firstKeptIdx,
		messagesToSummarize: toSummarize,
		turnPrefixMessages:  turnPrefix,
		isSplitTurn:         cut.isSplitTurn,
		tokensBefore:        tokensBefore,
		previousSummary:     previousSummary,
		fileOps:             fileOps,
		artifactIDs:         collectArtifactIDs(allFolded),
	}, true
}

func validateSummarizationResp(resp *llm.CompletionResponse, label string) error {
	if resp == nil {
		return fmt.Errorf("%s failed: empty response", label)
	}
	if resp.FinishReason == "length" {
		return fmt.Errorf("%s failed: generation hit token cap and summary is incomplete", label)
	}
	if len(resp.ToolCalls) > 0 {
		return fmt.Errorf("%s attempted to call a tool", label)
	}
	if strings.TrimSpace(resp.Content) == "" {
		return fmt.Errorf("%s returned empty summary", label)
	}
	return nil
}

func callSummarizerLLM(ctx context.Context, cfg SessionConfig, userPrompt string) (string, error) {
	if cfg.CompactionCompleter == nil {
		return "", fmt.Errorf("no compaction completer configured")
	}
	tier := cfg.CompactionTier
	if tier == "" {
		tier = "fast"
	}
	callCtx, cancel := context.WithTimeout(ctx, compactionCallTimeout)
	defer cancel()

	resp, err := cfg.CompactionCompleter.Complete(callCtx, llm.CompletionRequest{
		ChallengeID:     cfg.ChallengeID,
		OperatorID:      cfg.OperatorID,
		Tier:            tier,
		MaxTokens:       compactionMaxOutputTokens,
		SkipCircuit:     true,
		DisableThinking: true,
		Messages: []llm.Message{
			{Role: "system", Content: summarizationSystemPrompt},
			{Role: "user", Content: userPrompt},
		},
	})
	if err != nil {
		return "", err
	}
	if err := validateSummarizationResp(resp, "Summarization"); err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Content), nil
}

func generateHistorySummaryLLM(ctx context.Context, cfg SessionConfig, msgs []llm.Message, previousSummary string) (string, error) {
	conv := serializeConversation(msgs)
	var sb strings.Builder
	sb.WriteString("<conversation>\n")
	sb.WriteString(conv)
	sb.WriteString("\n</conversation>\n\n")

	prompt := initialSummarizationPrompt
	if strings.TrimSpace(previousSummary) != "" {
		sb.WriteString("<previous-summary>\n")
		sb.WriteString(strings.TrimSpace(previousSummary))
		sb.WriteString("\n</previous-summary>\n\n")
		prompt = updateSummarizationPrompt
	}
	sb.WriteString(prompt)
	if extra := strings.TrimSpace(cfg.CompactionCustomInstructions); extra != "" {
		sb.WriteString("\n\nAdditional focus: ")
		sb.WriteString(extra)
	}
	return callSummarizerLLM(ctx, cfg, sb.String())
}

func generateTurnPrefixSummaryLLM(ctx context.Context, cfg SessionConfig, msgs []llm.Message) (string, error) {
	conv := serializeConversation(msgs)
	var sb strings.Builder
	sb.WriteString("# Conversation\n")
	sb.WriteString(conv)
	sb.WriteString("\n\n# Instructions\n")
	sb.WriteString(turnPrefixSummarizationPrompt)
	if extra := strings.TrimSpace(cfg.CompactionCustomInstructions); extra != "" {
		sb.WriteString("\n\nAdditional focus: ")
		sb.WriteString(extra)
	}
	return callSummarizerLLM(ctx, cfg, sb.String())
}

// runCompaction executes Pi's structured LLM compaction when CompactionCompleter
// is wired, cleanly falling back to deterministic rule-based compaction on error
// or when running without a dedicated compaction completer.
func runCompaction(ctx context.Context, cfg SessionConfig, prep *compactionPreparation, summaryCap int) (string, *CompactionDetails, bool) {
	readFiles, modifiedFiles := prep.fileOps.computeLists()
	details := &CompactionDetails{
		ReadFiles:     readFiles,
		ModifiedFiles: modifiedFiles,
	}

	if cfg.CompactionCompleter != nil && ctx.Err() == nil {
		var summary string
		var err error
		if prep.isSplitTurn && len(prep.turnPrefixMessages) > 0 {
			historyText := strings.TrimSpace(prep.previousSummary)
			if historyText == "" {
				historyText = "No prior history."
			}
			if len(prep.messagesToSummarize) > 0 {
				historyText, err = generateHistorySummaryLLM(ctx, cfg, prep.messagesToSummarize, prep.previousSummary)
			}
			if err == nil {
				var prefixText string
				prefixText, err = generateTurnPrefixSummaryLLM(ctx, cfg, prep.turnPrefixMessages)
				if err == nil {
					summary = historyText + "\n\n---\n\n**Turn Context (split turn):**\n\n" + prefixText
				}
			}
		} else {
			summary, err = generateHistorySummaryLLM(ctx, cfg, prep.messagesToSummarize, prep.previousSummary)
		}

		if err == nil && strings.TrimSpace(summary) != "" {
			summary += formatFileOperations(readFiles, modifiedFiles)
			summary += formatMissingArtifactRefs(summary, prep.artifactIDs)
			if cfg.PinnedContext != nil {
				if pinned := strings.TrimSpace(cfg.PinnedContext()); pinned != "" {
					summary += "\n\n" + pinned
				}
			}
			return clipRunes(summary, summaryCap), details, true
		}
	}

	// Deterministic fallback preserving action trace, artifact IDs, and file ops.
	det := buildDeterministicSummary(prep, readFiles, modifiedFiles, summaryCap)
	if cfg.PinnedContext != nil {
		if pinned := strings.TrimSpace(cfg.PinnedContext()); pinned != "" {
			det = clipRunes(det+"\n\n"+pinned, summaryCap+2000)
		}
	}
	return det, details, false
}

func formatMissingArtifactRefs(summary string, ids []string) string {
	var missing []string
	for _, id := range ids {
		if !strings.Contains(summary, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	if len(missing) > 24 {
		missing = missing[len(missing)-24:]
	}
	return "\n\n<referenced-artifacts>\n" + strings.Join(missing, "\n") + "\n</referenced-artifacts>"
}

func buildDeterministicSummary(prep *compactionPreparation, readFiles, modifiedFiles []string, summaryCap int) string {
	var carried, digest strings.Builder
	if prev := strings.TrimSpace(prep.previousSummary); prev != "" {
		prev = strings.TrimPrefix(prev, summaryHeader)
		carried.WriteString(prev)
		if !strings.HasSuffix(prev, "\n") {
			carried.WriteByte('\n')
		}
	}
	all := make([]llm.Message, 0, len(prep.messagesToSummarize)+len(prep.turnPrefixMessages))
	all = append(all, prep.messagesToSummarize...)
	all = append(all, prep.turnPrefixMessages...)
	for _, m := range all {
		if strings.HasPrefix(m.Content, summaryHeader) {
			carried.WriteString(strings.TrimPrefix(m.Content, summaryHeader))
			continue
		}
		switch m.Role {
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				digest.WriteString("- assistant said: " + clipLine(m.Content, 400) + "\n")
			}
			for _, tc := range m.ToolCalls {
				digest.WriteString("  ran " + tc.Name + "(" + clipLine(tc.Arguments, 240) + ")\n")
			}
		case "tool":
			digest.WriteString("- result: " + summarizeToolResult(m.Content) + "\n")
		default:
			digest.WriteString("- " + m.Role + ": " + clipLine(m.Content, 300) + "\n")
		}
	}
	fileBlock := formatFileOperations(readFiles, modifiedFiles)
	body := clipRunes(carried.String(), summaryCap/2) + digest.String() + fileBlock
	return clipRunes(summaryHeader+body, summaryCap)
}

// ============================================================================
// Branch Summarization (mirrors Pi compaction/branch-summarization.ts)
// ============================================================================

// generateBranchSummary mirrors Pi branch-summarization.ts generateBranchSummary():
// walks abandoned branch entries (all file ops + newest messages fitting tokenBudget),
// generates a structured LLM summary when CompactionCompleter is available, and falls
// back cleanly to deterministic summary otherwise.
func generateBranchSummary(ctx context.Context, cfg SessionConfig, entries []SessionEntry, tokenBudget int, customInstructions string) (string, *CompactionDetails) {
	fileOps := newFileOps()
	for _, e := range entries {
		if e.Details != nil {
			fileOps.mergeDetails(e.Details)
		}
		if e.Type == entryTypeMessage {
			if m, ok := e.toLLMMessage(); ok {
				fileOps.extractFromMessage(m)
			}
		}
	}

	var selected []llm.Message
	totalTokens := 0
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		m, ok := e.toLLMMessage()
		if !ok || m.Role == "system" {
			continue
		}
		// Match Pi branch-summarization.ts: skip verbose raw tool results when
		// collecting branch overview unless small, keeping assistant calls & findings.
		if e.Type == entryTypeMessage && m.Role == "tool" {
			m.Content = summarizeToolResult(m.Content)
		}
		toks := llm.EstimateTokens([]llm.Message{m}, nil)
		if tokenBudget > 0 && totalTokens+toks > tokenBudget {
			if (e.Type == entryTypeCompaction || e.Type == entryTypeBranchSummary) && totalTokens < tokenBudget*9/10 {
				selected = append([]llm.Message{m}, selected...)
				totalTokens += toks
			}
			break
		}
		selected = append([]llm.Message{m}, selected...)
		totalTokens += toks
	}

	readFiles, modifiedFiles := fileOps.computeLists()
	details := &CompactionDetails{ReadFiles: readFiles, ModifiedFiles: modifiedFiles}
	if len(selected) == 0 {
		return "No content to summarize", details
	}

	if cfg.CompactionCompleter != nil && ctx.Err() == nil {
		conv := serializeConversation(selected)
		instructions := branchSummaryPrompt
		if extra := strings.TrimSpace(customInstructions); extra != "" {
			instructions += "\n\nAdditional focus: " + extra
		}
		promptText := "<conversation>\n" + conv + "\n</conversation>\n\n" + instructions
		if text, err := callSummarizerLLM(ctx, cfg, promptText); err == nil && text != "" {
			out := branchSummaryPreamble + text + formatFileOperations(readFiles, modifiedFiles)
			out += formatMissingArtifactRefs(out, collectArtifactIDs(selected))
			return out, details
		}
	}

	// Deterministic fallback branch summary.
	var sb strings.Builder
	sb.WriteString(branchSummaryPreamble)
	if extra := strings.TrimSpace(customInstructions); extra != "" {
		sb.WriteString("Abandon reason: " + extra + "\n\n")
	}
	for _, m := range selected {
		switch m.Role {
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				sb.WriteString("- assistant: " + clipLine(m.Content, 300) + "\n")
			}
			for _, tc := range m.ToolCalls {
				sb.WriteString("  ran " + tc.Name + "(" + clipLine(tc.Arguments, 200) + ")\n")
			}
		case "tool":
			sb.WriteString("- result: " + clipLine(m.Content, 240) + "\n")
		case "user":
			sb.WriteString("- user: " + clipLine(m.Content, 240) + "\n")
		}
	}
	sb.WriteString(formatFileOperations(readFiles, modifiedFiles))
	return clipRunes(sb.String(), 6000), details
}
