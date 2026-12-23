package rtk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/firewall"
)

type FilteredResult struct {
	ArtifactID    string
	ArtifactPath  string
	Command       string
	Compressed    string
	WrappedForLLM string
	DetectedFlags []string
	// EchoedFlags matched the flag pattern but were spelled out by the command
	// itself, so they did not come from the target.
	EchoedFlags []string
}

type Filter struct {
	board       *board.Board
	artifactDir string
	maxChars    int
	// compress is the semantic denoising and nothing else. Off, the model reads
	// the raw output; the artifact on disk, the flag scan and the untrusted
	// wrapper stay, because a flag is verified against the artifact.
	compress bool
}

func NewFilter(b *board.Board, artifactDir string, maxChars int) *Filter {
	if maxChars <= 0 {
		maxChars = 6000
	}
	_ = os.MkdirAll(artifactDir, 0o755)
	return &Filter{board: b, artifactDir: artifactDir, maxChars: maxChars, compress: true}
}

// WithoutCompression is the same filter with the denoising switched off: what
// the `rtk` ablation switch asks for.
func (f *Filter) WithoutCompression() *Filter {
	raw := *f
	raw.compress = false
	return &raw
}

func (f *Filter) Process(ctx context.Context, challengeID, toolName, command, rawOutput string) (FilteredResult, error) {
	sum := sha256.Sum256([]byte(rawOutput))
	hashHex := hex.EncodeToString(sum[:])
	fileName := fmt.Sprintf("%s_%d_%s.log", sanitizeFilePart(challengeID), time.Now().UnixNano(), hashHex[:10])
	fullPath := filepath.Join(f.artifactDir, fileName)
	if err := os.WriteFile(fullPath, []byte(rawOutput), 0o644); err != nil {
		return FilteredResult{}, fmt.Errorf("write artifact: %w", err)
	}
	artID, err := f.board.AddArtifact(ctx, board.Artifact{
		ChallengeID: challengeID,
		Kind:        "command_output",
		FilePath:    fullPath,
		SHA256:      hashHex,
		SizeBytes:   int64(len(rawOutput)),
	})
	if err != nil {
		return FilteredResult{}, err
	}

	compressed := rawOutput
	if f.compress {
		compressed = compressByCommand(command, rawOutput)
	}
	runes := []rune(compressed)
	if len(runes) > f.maxChars {
		head := string(runes[:f.maxChars*2/3])
		tail := string(runes[len(runes)-f.maxChars/3:])
		compressed = fmt.Sprintf("%s\n\n... [TRUNCATED raw=%dB full_artifact_id=%s path=%s] ...\n\n%s",
			head, len(rawOutput), artID, fullPath, tail)
	}
	bodyWithRef := fmt.Sprintf("artifact_id=%s\n%s", artID, compressed)
	wrapped, _ := firewall.WrapUntrusted(toolName, bodyWithRef)
	detected, echoed := splitEchoedFlags(ExtractCandidateFlags(rawOutput), command)
	if len(echoed) > 0 {
		_ = os.WriteFile(fullPath+".echoed", []byte(strings.Join(echoed, "\n")+"\n"), 0o644)
	}
	return FilteredResult{
		ArtifactID:    artID,
		ArtifactPath:  fullPath,
		Command:       command,
		Compressed:    compressed,
		WrappedForLLM: wrapped,
		DetectedFlags: detected,
		EchoedFlags:   echoed,
	}, nil
}

// splitEchoedFlags keeps only the candidates that the command did not write out
// itself. A placeholder such as flag{example} in an echo or a heredoc is not a
// capture, and submitting it would spend a wrong answer on the platform.
func splitEchoedFlags(flags []string, command string) (detected, echoed []string) {
	lowCmd := strings.ToLower(command)
	for _, f := range flags {
		if strings.Contains(lowCmd, strings.ToLower(f)) {
			echoed = append(echoed, f)
			continue
		}
		detected = append(detected, f)
	}
	return detected, echoed
}

func sanitizeFilePart(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, s)
}
