package validator

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/llsforset/HiveStrike/internal/arena"
	"github.com/llsforset/HiveStrike/internal/board"
)

type Validator struct {
	board  *board.Board
	ledger *arena.FlagLedger
	flagRe *regexp.Regexp
}

// fallbackArtifacts is how many of a challenge's recent artifacts are searched
// when the caller cannot point at the one that holds the flag.
const fallbackArtifacts = 40

func New(b *board.Board, ledger *arena.FlagLedger) *Validator {
	return &Validator{board: b, ledger: ledger}
}

// SetFlagRegex configures an optional flag format check. When set, candidates
// that do not match are refused locally before hitting the platform (preventing
// wrong-flag penalties on bare keys or filenames like "flag1" or "VM_KEY07").
func (v *Validator) SetFlagRegex(re *regexp.Regexp) {
	v.flagRe = re
}

// VerifyAndSubmit is the verbatim flag gate. The flag has to appear byte for
// byte in a raw artifact of this challenge before it is sent to the platform.
func (v *Validator) VerifyAndSubmitFlag(ctx context.Context, challengeID, candidateFlag, artifactID string) (bool, string, error) {
	ok, _, reason, err := v.VerifyAndSubmitArtifact(ctx, challengeID, candidateFlag, artifactID)
	return ok, reason, err
}

// VerifyAndSubmitArtifact is VerifyAndSubmitFlag and also reports which
// artifact proved the flag. When the named artifact does not hold it, the
// challenge's other recent artifacts are searched before the gate refuses:
// the proof is what matters, not the pointer the model typed.
func (v *Validator) VerifyAndSubmitArtifact(ctx context.Context, challengeID, candidateFlag, artifactID string) (accepted bool, provenArtifact, reason string, err error) {
	flag := strings.TrimSpace(candidateFlag)
	if flag == "" {
		return false, "", "missing flag", nil
	}
	if strings.Contains(flag, "%7B") || strings.Contains(flag, "%7b") || strings.Contains(flag, "%7D") || strings.Contains(flag, "%7d") {
		return false, "", "MALFORMED_FLAG: URL-decode the flag before submitting", nil
	}
	if v.flagRe != nil && v.flagRe.FindString(flag) != flag {
		return false, "", "INVALID_FLAG_FORMAT: candidate does not match flag regex — do not submit raw access keys, filenames, or partial tokens", nil
	}
	sawSelfEcho := false
	if artifactID != "" {
		art, err := v.board.GetArtifact(ctx, artifactID)
		if err == nil && art.ChallengeID != challengeID {
			return false, "", "artifact belongs to a different challenge", nil
		}
		if err == nil {
			holds, rerr := fileContains(art.FilePath, flag)
			if rerr == nil && holds {
				if isSelfEchoed(art.FilePath, flag) {
					sawSelfEcho = true
				} else {
					return v.submit(ctx, challengeID, flag, artifactID)
				}
			}
		}
	}
	arts, err := v.board.ListArtifacts(ctx, challengeID, fallbackArtifacts)
	if err != nil {
		return false, "", "artifact lookup failed", err
	}
	for _, art := range arts {
		holds, rerr := fileContains(art.FilePath, flag)
		if rerr == nil && holds {
			if isSelfEchoed(art.FilePath, flag) {
				sawSelfEcho = true
				continue
			}
			return v.submit(ctx, challengeID, flag, art.ID)
		}
	}
	if sawSelfEcho {
		return false, "", "PROVENANCE_REJECTED: candidate flag was echoed literally by your own command rather than emitted by the target or computed by a solver", nil
	}
	return false, "", "PROVENANCE_REJECTED: flag does not appear verbatim in any artifact output of this challenge", nil
}

func (v *Validator) submit(ctx context.Context, challengeID, flag, artifactID string) (bool, string, string, error) {
	accepted, err := v.ledger.RecordAndSubmit(ctx, challengeID, flag, artifactID)
	if err != nil {
		return false, artifactID, "arena submit error", err
	}
	if !accepted {
		return false, artifactID, "arena rejected flag", nil
	}
	return true, artifactID, "verified_and_accepted", nil
}

// fileContains searches a file in bounded memory for a literal string.
func fileContains(path, needle string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if needle == "" {
		return true, nil
	}
	want := []byte(needle)
	overlap := len(want) - 1
	r := bufio.NewReaderSize(f, 1<<20)
	buf := make([]byte, 1<<20)
	// tail carries the last overlap bytes of a block so a match across a block
	// boundary is still seen.
	var window, tail []byte
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			window = append(window[:0], tail...)
			window = append(window, buf[:n]...)
			if bytes.Contains(window, want) {
				return true, nil
			}
			if len(window) > overlap {
				window = window[len(window)-overlap:]
			}
			tail = append(tail[:0], window...)
		}
		if rerr == io.EOF {
			return false, nil
		}
		if rerr != nil {
			return false, rerr
		}
	}
}

// isSelfEchoed checks the sidecar written by rtk.Filter when a flag-shaped
// token appeared literally in the operator's own command string.
func isSelfEchoed(artPath, candidateFlag string) bool {
	if artPath == "" || candidateFlag == "" {
		return false
	}
	raw, err := os.ReadFile(artPath + ".echoed")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if s := strings.TrimSpace(line); s != "" && strings.EqualFold(s, candidateFlag) {
			return true
		}
	}
	return false
}
