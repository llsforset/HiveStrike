package operators

import (
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// BuildDynamicTacticalCards inspects the live challenge metadata, blackboard
// facts, claimed signal, and mission text to attach 1-4 concise, task-matched
// tactical playbook cards to unified full-stack Striker / Verifier operators.
// Instead of locking operators into rigid Web-only, Binary-only, or Pivot-only
// silos, every full-stack operator gets the exact domain guardrails needed for
// the surfaces currently in play.
func BuildDynamicTacticalCards(ch board.Challenge, facts []board.Fact, sig board.Signal, mission string, flagTotal int) string {
	// Never inject offensive security tactical cards into non-security office,
	// workbench, or general document workflow tasks (where words like "sql" or
	// "login" refer to ordinary tables/logs rather than SQLi/PHP-FPM/flags).
	if ch.TaskKind != "" && !ch.EffectiveTaskKind(false).IsSecurityMode() {
		return ""
	}
	var corpus strings.Builder
	corpus.WriteString(strings.ToLower(ch.Title + "\n" + ch.Description + "\n" + mission + "\n" + sig.Title + "\n" + sig.PayloadJSON))
	for _, ep := range ch.TargetEndpoints {
		corpus.WriteByte('\n')
		corpus.WriteString(strings.ToLower(ep))
	}
	hasOfficialHint := ch.HintUnlocked
	hasCredOrFoothold := false
	for _, f := range facts {
		lowK := strings.ToLower(strings.TrimSpace(f.Kind))
		lowT := strings.ToLower(f.Title + " " + f.Summary)
		corpus.WriteByte('\n')
		corpus.WriteString(lowT)
		if lowK == "hint" || strings.Contains(lowT, "official_platform_hint") || strings.Contains(lowT, "official_hint:") {
			hasOfficialHint = true
		}
		if lowK == "cred" || lowK == "foothold" || lowK == "pivot" {
			hasCredOrFoothold = true
		}
	}
	text := corpus.String()

	isWeb := ch.Track == board.TrackWeb || ch.Track == board.TrackFullChain ||
		strings.Contains(text, "http://") || strings.Contains(text, "https://") ||
		containsAnyWord(text, "graphql", "cookie", "jwt", "login", "api/", "nginx", "flask", "nextjs", "next.js", "php", "sql", "ssrf", "xss", "upload")

	isBinaryOrSource := ch.Track == board.TrackBinary || ch.Track == board.TrackSource ||
		sig.Kind == board.SigBinarySample || sig.Kind == board.SigSourceRepo ||
		containsAnyWord(text, "elf", "firmware", ".so", "bytecode", "disassemble", "disassembly", "decompile", "rodata", ".data", "pwn", "angr", "gdb", "radare", ".jar", ".tar", "hmac", "cipher")

	hasSourceSurface := ch.Track == board.TrackSource ||
		sig.Kind == board.SigSourceRepo ||
		containsAnyWord(text, "?source", "source-file", "source leak", "source code", "raw php source", "src.zip", "source.zip", ".git")

	isLateral := ch.Track == board.TrackIntranet || ch.Track == board.TrackFullChain ||
		flagTotal > 1 || hasCredOrFoothold ||
		sig.Kind == board.SigCredential || sig.Kind == board.SigShellSession || sig.Kind == board.SigInternalNet ||
		containsAnyWord(text, "172.18.", "172.19.", "172.20.", "192.168.", "internal", "lateral", "pivot", "tunnel", "chisel", "ligolo", "ssh", "smb", "ftp")

	var out strings.Builder
	if hasOfficialHint {
		out.WriteString("\n[TACTICAL CARD — OFFICIAL PLATFORM HINT BREAKTHROUGH]\n" +
			"- An official platform hint has been unlocked on the board (see OFFICIAL_PLATFORM_HINT / OFFICIAL_HINT above). Treat it as your #1 anchor!\n" +
			"- Map the hint directly to a concrete endpoint, parameter, file, or vulnerability class in your FIRST 1-3 turns; discard older speculative rabbit holes that contradict it.")
	}
	if isWeb {
		out.WriteString("\n[TACTICAL CARD — WEB & APP EXPLOITATION]\n" +
			"- Use stateful py_repl sessions (S/secondary) and browser_recon_snapshot (for SPAs); verify exact status/length/body diffs before iterating payloads.\n" +
			"- Log poisoning: use quote-free payloads (e.g. <?php system($_GET[c]);?>) so nginx never escapes quotes; MySQL blind SQLi: use asyncio + ORD(SUBSTRING(...))/ASCII(...) (never UNICODE()) and test true/false oracles first; HTTP 500 on auth forms: test time-based blind SQLi and weak Flask/JWT session signing early.\n" +
			"- TCP 9000 closing on HTTP: probe as PHP-FPM FastCGI; one-shot/blind RCE hooks (pip/uv/npm/cron/deser): dump id, env, and flag paths in the VERY FIRST payload with unique package/file names.")
	}
	if isBinaryOrSource {
		out.WriteString("\n[TACTICAL CARD — BINARY, CRYPTO & SOURCE RE]\n" +
			"- Call re-mcp first (re_list_functions, re_decompile, re_read_bytes, re_strings_and_sections) + ast-audit-mcp/py_repl rather than manual objdump transcription.\n" +
			"- Check exact .data/.rodata symbol addresses without leading zero alignment padding, include immediate bytecode constants in 8-bit transforms, and match both FLAG{ and flag{.\n" +
			"- If a VM/binary reads ciphertext + key bytes but compiler -O2 dead-code elimination stubs out the output (e.g. prints constant dots), do NOT patch the ELF; write a fast Python/C transform-space search (XOR/ADD/SUB/ROL/ROR/RC4/CBC) cribbed against flag{/FLAG{.")
	}
	if hasSourceSurface {
		out.WriteString("\n[TACTICAL CARD — SOURCE DISCLOSURE / WHITE-BOX PIVOT]\n" +
			"- Source code or a source bundle is already accessible. Save the full source files into WORKSPACE first and inspect them directly with ast-audit-mcp (find_routes, scan_sinks, trace_dataflow) or targeted Python/rg scripts instead of blind black-box parameter guessing.")
	}
	if isLateral {
		out.WriteString("\n[TACTICAL CARD — INTRANET LATERAL & FOOTHOLD PERSISTENCE]\n" +
			"- After initial RCE/auth, immediately persist a compact POST file/cmd helper + foothold.py/creds in WORKSPACE (never send >1KB chunks over GET query strings) and share new creds/hosts via record_finding.\n" +
			"- Keep concurrent probes <=2 from shared pivot IPs to avoid MaxStartups/fail2ban; stop FTP brute-force immediately if USER returns 530; distinguish SSH exit 255 (rate-limit/network: back off 60s) from exit 5 (wrong password).")
	}
	return out.String()
}

func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsAnyWord(s string, needles ...string) bool {
	for _, n := range needles {
		if n == "" {
			continue
		}
		needLeft := isASCIIWordChar(n[0])
		needRight := isASCIIWordChar(n[len(n)-1])
		if !needLeft && !needRight {
			if strings.Contains(s, n) {
				return true
			}
			continue
		}
		off := 0
		for {
			idx := strings.Index(s[off:], n)
			if idx < 0 {
				break
			}
			pos := off + idx
			leftOK := !needLeft || pos == 0 || !isASCIIWordChar(s[pos-1])
			end := pos + len(n)
			rightOK := !needRight || end >= len(s) || !isASCIIWordChar(s[end])
			if leftOK && rightOK {
				return true
			}
			off = pos + 1
		}
	}
	return false
}
