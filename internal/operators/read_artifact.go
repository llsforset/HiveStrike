package operators

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/rtk"
)

// readArtifactTool lets a operator read back the whole output of an earlier tool
// call by the artifact id that was printed above it.
//
// Every output is kept whole as an artifact, and the operator is given its id. The
// operator had no way to use that id: read_file takes a path, and the path is
// printed only when an output is long enough to be cut. So a operator that wanted
// an earlier output back had to run its command again, or went looking for it
// in the engine's own files. In the second real run a blitz operator spent thirteen
// of its fifty-six turns searching transcript files and artifact logs for one
// output it had lost, and found none of them.
//
// The operator reads the artifacts of its own challenge and no other: what another
// challenge's target said is not for it.
type readArtifactTool struct {
	board      *board.Board
	challenge  string
	operatorID string
}

// artifactPartRunes is how much of one artifact is handed over at a time. A
// longer one is cut in the middle, as a command output is, and the operator is told
// how to read the rest: by lines, or by searching the file.
const artifactPartRunes = 8000

func (t *readArtifactTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name: "read_artifact",
		Description: "Read back the whole output of an earlier command or tool call of this challenge, by the artifact_id printed above its output. " +
			"Use it instead of running a command again, and never look for an output in the engine's own files: every output is here. " +
			"A long output is given in parts of lines (start_line, max_lines), and its path is printed so that it can be searched with grep.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"artifact_id": map[string]any{"type": "string", "description": "the artifact_id printed above the output, such as art_1a2b3c4d5e6f"},
				"start_line":  map[string]any{"type": "integer", "description": "the first line to read; 1 when left out"},
				"max_lines":   map[string]any{"type": "integer", "description": "how many lines to read; the whole output when it fits"},
			},
			"required": []string{"artifact_id"},
		},
	}
}

func (t *readArtifactTool) IsReadOnly() bool { return true }

func (t *readArtifactTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var in struct {
		ArtifactID string `json:"artifact_id"`
		StartLine  int    `json:"start_line"`
		MaxLines   int    `json:"max_lines"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", err
	}
	id := strings.TrimSpace(in.ArtifactID)
	if id == "" {
		return "read_artifact needs the artifact_id of the output, such as {\"artifact_id\":\"art_1a2b3c4d5e6f\"}. It is printed above every tool output.", nil
	}
	art, err := t.board.GetArtifact(ctx, id)
	if err != nil || art.ChallengeID != t.challenge {
		// An artifact of another challenge is answered as unknown: that it
		// exists is not for this operator to learn.
		return fmt.Sprintf("no artifact %s on this challenge: the id has to be the artifact_id printed above an output of this challenge.", id), nil
	}
	raw, err := os.ReadFile(art.FilePath)
	if err != nil {
		return fmt.Sprintf("the output of %s is no longer on disk (%v): run the command again.", id, err), nil
	}
	head := fmt.Sprintf("artifact_id=%s\npath=%s\n", art.ID, art.FilePath)
	if strings.ContainsRune(string(raw), 0) {
		return head + fmt.Sprintf("(a binary file of %d bytes: search it with the shell tools, such as strings or xxd)\n", len(raw)), nil
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	start := in.StartLine - 1
	if start < 0 {
		start = 0
	}
	if start >= len(lines) {
		return head + fmt.Sprintf("(the output has %d lines and nothing after line %d)\n", len(lines), in.StartLine-1), nil
	}
	end := len(lines)
	if in.MaxLines > 0 && start+in.MaxLines < end {
		end = start + in.MaxLines
	}
	part := strings.Join(lines[start:end], "\n")
	for len([]rune(part)) > artifactPartRunes && end > start+1 {
		// A part that is still too long is shortened by lines, not cut inside one.
		end = start + (end-start)*2/3
		part = strings.Join(lines[start:end], "\n")
	}
	if len([]rune(part)) > artifactPartRunes {
		r := []rune(part)
		part = string(r[:artifactPartRunes]) + "\n… [this one line is longer than a part; search the file instead]"
	}
	if start > 0 || end < len(lines) {
		head += fmt.Sprintf("[lines %d-%d of %d]\n", start+1, end, len(lines))
		if end < len(lines) {
			// What to do next is said where the cut is seen: the rest by
			// lines, or a search of the file for one thing in it.
			head += fmt.Sprintf("(the rest: read_artifact with start_line=%d; to find one thing in it, grep the path above)\n", end+1)
		}
	}
	wrapped, _ := rtk.WrapUntrusted("read_artifact", head+part)
	return wrapped, nil
}
