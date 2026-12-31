package operators

import (
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/arsenal"
	"github.com/llsforset/blacklance/internal/board"
)

// OperatorRole converges the entire team into strictly TWO roles:
//   - RoleOperator: full-stack autonomous security operator (recon, web, RE,
//     source audit, exploitation, intranet lateral movement).
//   - RoleVerifier: independent verification and stall/council breakthrough.
type OperatorRole string

const (
	RoleOperator OperatorRole = "operator"
	RoleVerifier OperatorRole = "verifier"
)

type RoleSpec struct {
	Role           OperatorRole
	DefaultTier    string
	RunBudget      time.Duration
	ConcludeBudget time.Duration
}

var roleSpecs = map[OperatorRole]RoleSpec{
	RoleOperator: {Role: RoleOperator, DefaultTier: "code", RunBudget: 14 * time.Minute, ConcludeBudget: 45 * time.Second},
	RoleVerifier: {Role: RoleVerifier, DefaultTier: "reason", RunBudget: 14 * time.Minute, ConcludeBudget: 45 * time.Second},
}

func BudgetScale(scale float64) float64 {
	if scale <= 0 {
		return 1.0
	}
	return scale
}

func BudgetFor(role OperatorRole, scale float64) RoleSpec {
	spec, ok := roleSpecs[role]
	if !ok {
		spec = roleSpecs[RoleOperator]
	}
	s := BudgetScale(scale)
	spec.RunBudget = time.Duration(float64(spec.RunBudget) * s)
	if spec.RunBudget < 2*time.Minute {
		spec.RunBudget = 2 * time.Minute
	}
	return spec
}

// SelectOnDemandMCPs mounts ONLY the relevant subset of the 4 stateful security
// MCP servers (browser-mcp, re-mcp, gdb-mcp, ast-audit-mcp) derived from Tier-3
// arsenal capability matching against the challenge + Vault + Intel fingerprint.
func SelectOnDemandMCPs(ch board.Challenge, vaultText string, sigs []board.RankedSignal) []string {
	var sb strings.Builder
	sb.WriteString(ch.Title)
	sb.WriteByte(' ')
	sb.WriteString(ch.Description)
	sb.WriteByte(' ')
	sb.WriteString(string(ch.Track))
	sb.WriteByte(' ')
	sb.WriteString(vaultText)
	for _, s := range sigs {
		sb.WriteByte(' ')
		sb.WriteString(s.Title)
	}
	mcps, _ := arsenal.RecommendCapabilities(sb.String())

	// Also honor explicit track hints when Vault is still empty on turn 1.
	addUniq := func(name string) {
		for _, cur := range mcps {
			if cur == name {
				return
			}
		}
		mcps = append(mcps, name)
	}
	switch ch.Track {
	case board.TrackBinary:
		addUniq("re-mcp")
		addUniq("gdb-mcp")
	case board.TrackSource:
		addUniq("ast-audit-mcp")
	}
	if ch.WorkspaceDir != "" {
		addUniq("ast-audit-mcp")
	}
	// Restrict strictly to the 4 approved stateful security MCPs.
	allowed := map[string]bool{
		"browser-mcp": true, "re-mcp": true, "gdb-mcp": true, "ast-audit-mcp": true,
	}
	var out []string
	for _, m := range mcps {
		if allowed[m] {
			out = append(out, m)
		}
	}
	return out
}
