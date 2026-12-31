package runtime

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/llm"
)

const (
	entryTypeMessage       = "message"
	entryTypeCompaction    = "compaction"
	entryTypeBranchSummary = "branch_summary"
)

// CompactionDetails mirrors Pi's CompactionDetails / BranchSummaryDetails
// persisted alongside compaction and branch_summary entries for cumulative
// file operation tracking across repeated compactions and branches.
type CompactionDetails struct {
	ReadFiles     []string `json:"read_files,omitempty"`
	ModifiedFiles []string `json:"modified_files,omitempty"`
}

// SessionEntry is one append-only node in the Pi-style JSONL session tree.
//
// For Type == "message", the llm.Message fields sit at the top level so legacy
// flat-JSONL readers (e.g. `json.Unmarshal(line, &llm.Message)` and operator.py)
// continue to decode every message line without change.
type SessionEntry struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ParentID  string `json:"parent_id,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`

	// Inline message fields (Type == "message").
	Role       string           `json:"role,omitempty"`
	Content    string           `json:"content,omitempty"`
	Images     []llm.ImageBlock `json:"images,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []llm.ToolCall   `json:"tool_calls,omitempty"`
	Reasoning  string           `json:"reasoning,omitempty"`

	// Compaction fields (Type == "compaction").
	Summary          string             `json:"summary,omitempty"`
	FirstKeptEntryID string             `json:"first_kept_entry_id,omitempty"`
	TokensBefore     int                `json:"tokens_before,omitempty"`
	Details          *CompactionDetails `json:"details,omitempty"`

	// Branch summary fields (Type == "branch_summary").
	FromID string `json:"from_id,omitempty"`
}

func (e SessionEntry) toLLMMessage() (llm.Message, bool) {
	switch e.Type {
	case entryTypeMessage, "":
		if e.Role == "" {
			return llm.Message{}, false
		}
		return llm.Message{
			Role:       e.Role,
			Content:    e.Content,
			Images:     e.Images,
			ToolCallID: e.ToolCallID,
			ToolCalls:  e.ToolCalls,
			Reasoning:  e.Reasoning,
		}, true
	case entryTypeCompaction:
		if e.Summary == "" {
			return llm.Message{}, false
		}
		return llm.Message{
			Role:    "user",
			Content: formatCompactionSummaryMessage(e.Summary),
		}, true
	case entryTypeBranchSummary:
		if e.Summary == "" {
			return llm.Message{}, false
		}
		return llm.Message{
			Role:    "user",
			Content: formatBranchSummaryMessage(e.Summary),
		}, true
	default:
		return llm.Message{}, false
	}
}

// SessionTree manages an append-only tree of SessionEntry nodes with a mutable
// active leaf pointer, matching Pi's SessionManager in session-manager.ts.
type SessionTree struct {
	entries []SessionEntry
	byID    map[string]int
	leafID  string
}

func NewSessionTree() *SessionTree {
	return &SessionTree{
		byID: make(map[string]int),
	}
}

func (t *SessionTree) generateID() string {
	var b [4]byte
	for i := 0; i < 100; i++ {
		_, _ = rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		if _, exists := t.byID[id]; !exists {
			return id
		}
	}
	var b8 [8]byte
	_, _ = rand.Read(b8[:])
	return hex.EncodeToString(b8[:])
}

func (t *SessionTree) LeafID() string {
	return t.leafID
}

func (t *SessionTree) Entries() []SessionEntry {
	cp := make([]SessionEntry, len(t.entries))
	copy(cp, t.entries)
	return cp
}

func (t *SessionTree) GetEntry(id string) (SessionEntry, bool) {
	idx, ok := t.byID[id]
	if !ok {
		return SessionEntry{}, false
	}
	return t.entries[idx], true
}

func (t *SessionTree) appendEntry(e SessionEntry) SessionEntry {
	if e.ID == "" {
		e.ID = t.generateID()
	}
	if e.Timestamp == "" {
		e.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	idx := len(t.entries)
	t.entries = append(t.entries, e)
	t.byID[e.ID] = idx
	t.leafID = e.ID
	return e
}

func (t *SessionTree) AppendMessage(m llm.Message) SessionEntry {
	return t.appendEntry(SessionEntry{
		Type:       entryTypeMessage,
		ParentID:   t.leafID,
		Role:       m.Role,
		Content:    m.Content,
		Images:     m.Images,
		ToolCallID: m.ToolCallID,
		ToolCalls:  m.ToolCalls,
		Reasoning:  m.Reasoning,
	})
}

func (t *SessionTree) AppendCompaction(summary, firstKeptEntryID string, tokensBefore int, details *CompactionDetails) SessionEntry {
	return t.appendEntry(SessionEntry{
		Type:             entryTypeCompaction,
		ParentID:         t.leafID,
		Summary:          summary,
		FirstKeptEntryID: firstKeptEntryID,
		TokensBefore:     tokensBefore,
		Details:          details,
	})
}

// Branch switches the active leaf to targetID (empty string moves to root).
func (t *SessionTree) Branch(targetID string) bool {
	if targetID == "" {
		t.leafID = ""
		return true
	}
	if _, ok := t.byID[targetID]; !ok {
		return false
	}
	t.leafID = targetID
	return true
}

// AppendBranchSummary branches from targetParentID and attaches a branch_summary
// entry recording what was explored along the abandoned branch ending at fromID.
func (t *SessionTree) AppendBranchSummary(targetParentID, fromID, summary string, details *CompactionDetails) (SessionEntry, bool) {
	if targetParentID != "" {
		if _, ok := t.byID[targetParentID]; !ok {
			return SessionEntry{}, false
		}
	}
	t.leafID = targetParentID
	entry := t.appendEntry(SessionEntry{
		Type:     entryTypeBranchSummary,
		ParentID: targetParentID,
		FromID:   fromID,
		Summary:  summary,
		Details:  details,
	})
	return entry, true
}

// UpdateMessageContent mutates the content of an existing message entry in-memory
// (used for once-only initial snapshot sizing and ThinkingPrefixCache tool-note attachment).
func (t *SessionTree) UpdateMessageContent(id, content string) bool {
	idx, ok := t.byID[id]
	if !ok || t.entries[idx].Type != entryTypeMessage {
		return false
	}
	t.entries[idx].Content = content
	return true
}

// GetBranch walks from leafID (defaulting to current active leaf) up to the root
// and returns entries in chronological order (root first), matching Pi's buildSessionPath.
func (t *SessionTree) GetBranch(leafID string) []SessionEntry {
	if leafID == "" {
		leafID = t.leafID
	}
	if leafID == "" {
		return nil
	}
	var rev []SessionEntry
	seen := make(map[string]bool)
	cur := leafID
	for cur != "" && !seen[cur] {
		idx, ok := t.byID[cur]
		if !ok {
			break
		}
		seen[cur] = true
		e := t.entries[idx]
		rev = append(rev, e)
		cur = e.ParentID
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// CollectEntriesForBranchSummary mirrors Pi branch-summarization.ts
// collectEntriesForBranchSummary(): walks from oldLeafID back to the deepest
// common ancestor with targetLeafID and returns the abandoned branch entries
// in chronological order along with the common ancestor ID.
func (t *SessionTree) CollectEntriesForBranchSummary(oldLeafID, targetLeafID string) ([]SessionEntry, string) {
	if oldLeafID == "" {
		return nil, ""
	}
	oldPath := t.GetBranch(oldLeafID)
	oldSet := make(map[string]bool, len(oldPath))
	for _, e := range oldPath {
		oldSet[e.ID] = true
	}

	var targetPath []SessionEntry
	if targetLeafID != "" {
		targetPath = t.GetBranch(targetLeafID)
	}
	commonAncestor := ""
	for i := len(targetPath) - 1; i >= 0; i-- {
		if oldSet[targetPath[i].ID] {
			commonAncestor = targetPath[i].ID
			break
		}
	}

	var collected []SessionEntry
	cur := oldLeafID
	seen := make(map[string]bool)
	for cur != "" && cur != commonAncestor && !seen[cur] {
		idx, ok := t.byID[cur]
		if !ok {
			break
		}
		seen[cur] = true
		e := t.entries[idx]
		collected = append(collected, e)
		cur = e.ParentID
	}
	for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
		collected[i], collected[j] = collected[j], collected[i]
	}
	return collected, commonAncestor
}

// BuildContextEntries mirrors Pi session-manager.ts buildContextEntries():
// follows the active branch and applies the latest compaction boundary while
// preserving the frozen system prompt + initial mission header at path[0..keepHead-1]
// so prefix KV-cache invariants remain intact.
func (t *SessionTree) BuildContextEntries(leafID string) []SessionEntry {
	path := t.GetBranch(leafID)
	if len(path) == 0 {
		return nil
	}

	compIdx := -1
	for i, e := range path {
		if e.Type == entryTypeCompaction {
			compIdx = i
		}
	}
	if compIdx < 0 {
		return path
	}

	comp := path[compIdx]

	// Determine leading frozen header entries: system prompt and initial user mission.
	headCount := 0
	if len(path) > 0 && path[0].Type == entryTypeMessage && path[0].Role == "system" {
		headCount = 1
		if len(path) > 1 && path[1].Type == entryTypeMessage && path[1].Role == "user" {
			headCount = 2
		}
	}

	out := make([]SessionEntry, 0, len(path))
	includedHead := make(map[string]bool, headCount)
	for i := 0; i < headCount && i < compIdx; i++ {
		out = append(out, path[i])
		includedHead[path[i].ID] = true
	}

	// Insert the newest compaction summary checkpoint.
	out = append(out, comp)

	// Replay kept entries from FirstKeptEntryID up to just before compIdx.
	foundFirstKept := comp.FirstKeptEntryID == ""
	for i := 0; i < compIdx; i++ {
		e := path[i]
		if e.ID == comp.FirstKeptEntryID {
			foundFirstKept = true
		}
		if !foundFirstKept {
			continue
		}
		if includedHead[e.ID] {
			continue
		}
		if e.Type == entryTypeCompaction || (e.Type == entryTypeMessage && e.Role == "system") {
			continue
		}
		out = append(out, e)
	}

	// Append all entries after the compaction boundary.
	for i := compIdx + 1; i < len(path); i++ {
		if path[i].Type == entryTypeCompaction {
			continue
		}
		out = append(out, path[i])
	}
	return out
}

// BuildMessages projects the active compaction-aware branch into LLM messages
// and returns both the messages and their owning entry IDs.
func (t *SessionTree) BuildMessages(leafID string) ([]llm.Message, []string) {
	ctxEntries := t.BuildContextEntries(leafID)
	msgs := make([]llm.Message, 0, len(ctxEntries))
	ids := make([]string, 0, len(ctxEntries))
	for _, e := range ctxEntries {
		if m, ok := e.toLLMMessage(); ok {
			msgs = append(msgs, m)
			ids = append(ids, e.ID)
		}
	}
	return msgs, ids
}

// LoadFromFile parses either Pi-style tree JSONL or legacy flat llm.Message JSONL,
// automatically migrating legacy lines into a linked id/parent_id chain (mirroring
// Pi's migrateV1ToV2).
func (t *SessionTree) LoadFromFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var prevID string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e SessionEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		if e.Type == "session" {
			continue
		}
		if e.Type == "" {
			if e.Role == "" {
				continue
			}
			e.Type = entryTypeMessage
		}
		if e.ID == "" {
			e.ID = t.generateID()
			if e.ParentID == "" {
				e.ParentID = prevID
			}
		}
		idx := len(t.entries)
		t.entries = append(t.entries, e)
		t.byID[e.ID] = idx
		t.leafID = e.ID
		prevID = e.ID
	}
	return sc.Err()
}
