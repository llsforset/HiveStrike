package validator

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

func TestFlagRegexRejectsInvalidCandidatesLocally(t *testing.T) {
	v := New(nil, nil)
	v.SetFlagRegex(regexp.MustCompile(`(?i)^(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}$`))
	for _, bad := range []string{"flag1", "VM_KEY07", "flag{a}", "A3_key}"} {
		ok, _, reason, err := v.VerifyAndSubmitArtifact(context.Background(), "c1", bad, "")
		if err != nil || ok || !strings.Contains(reason, "INVALID_FLAG_FORMAT") {
			t.Fatalf("candidate %q: got ok=%v reason=%q err=%v, want INVALID_FLAG_FORMAT", bad, ok, reason, err)
		}
	}
}
