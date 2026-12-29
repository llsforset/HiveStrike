package operators

import (
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

var commonWebPortSuffixes = []string{
	":80", ":443", ":8000", ":8080", ":8081", ":8443", ":8888",
	":3000", ":3001", ":4000", ":5000", ":5173", ":2368", ":9000",
}

// IsWebSurfaceChallenge reports whether a challenge exposes an HTTP/Web
// application surface so Web-specific APG guidance can be attached to the
// initial mission prompt without polluting binary-only challenges.
func IsWebSurfaceChallenge(ch board.Challenge, facts []board.Fact) bool {
	if ch.Track == board.TrackWeb || ch.Track == board.TrackFullChain {
		return true
	}
	if ch.Track == board.TrackBinary {
		for _, ep := range ch.TargetEndpoints {
			low := strings.ToLower(strings.TrimSpace(ep))
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
				return true
			}
		}
		return false
	}
	for _, ep := range ch.TargetEndpoints {
		low := strings.ToLower(strings.TrimSpace(ep))
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
			return true
		}
		base := low
		if idx := strings.IndexByte(base, '/'); idx >= 0 {
			base = base[:idx]
		}
		for _, suf := range commonWebPortSuffixes {
			if strings.HasSuffix(base, suf) {
				return true
			}
		}
	}
	for _, f := range facts {
		if f.Kind == "endpoint" {
			return true
		}
		blob := strings.ToLower(f.Title + " " + f.Summary)
		if strings.Contains(blob, "http://") || strings.Contains(blob, "https://") {
			return true
		}
	}
	return false
}

const webAPGChecklistBlock = `

### WEB APPLICATION DIAGNOSTIC CHECKLIST (APG)
1. Bundle & Route Surface First: On rendered Web apps or SPAs, call browser_recon_snapshot (or read cached .web_surface.json in the workspace) before running blind directory wordlists. Extract hidden /api/*, /admin/*, /graphql routes, form schemas, cookie flags, and custom auth headers, and call arsenal_lookup once exact product/version strings appear.
2. Dual-Session Stateful Testing (py_repl): Drive multi-step auth, registration, password-reset, cart/checkout, note/shelf sharing, and role/tenant authorization checks inside py_repl using S (primary session) and secondary (second user or unauthenticated session) to compare HTTP statuses, object IDs, and JSON fields without losing cookies or CSRF tokens.
3. Document, Upload & Parser Pipelines: When the application renders or imports diagrams, XML/SVG, Markdown/templates, archives, or uploaded assets, inspect parser types, content-type validation, storage paths, and export/preview endpoints systematically in py_repl.
4. Proxy Normalization & Strictly In-Band Loopback Checks: Test reverse-proxy path/header routing differences (/api/..;/, Host/X-Forwarded-* handling) and verify server-side URL fetch or upstream forwarding strictly via in-band response differences (status code, body diff, error message, or deterministic latency) against 127.0.0.1 / local container ports. Never rely on external internet or inbound reverse callbacks across isolated range networks, and never declare a fetch/webhook feature dead merely because an external callback did not arrive.`

// WebAPGChecklist returns the compact Web SOP block for HTTP challenges and ""
// for non-Web challenges, keeping SystemPrompt (Messages[0]) untouched.
func WebAPGChecklist(ch board.Challenge, facts []board.Fact) string {
	if !IsWebSurfaceChallenge(ch, facts) {
		return ""
	}
	return webAPGChecklistBlock
}
