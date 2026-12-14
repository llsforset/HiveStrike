package rtk

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	reANSI       = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	reHTMLScript = regexp.MustCompile(`(?is)<(script|style|svg)[^>]*>.*?</(script|style|svg)>`)
	reHTMLTag    = regexp.MustCompile(`<[^>]+>`)
	reMultiSpace = regexp.MustCompile(`[ \t]{2,}`)
	reFlagCand   = regexp.MustCompile(`(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`)
)

func SetFlagPattern(expr string) error {
	re, err := regexp.Compile(expr)
	if err != nil {
		return err
	}
	reFlagCand = re
	return nil
}

func compressByCommand(command, raw string) string {
	if looksBinary(raw) {
		return fmt.Sprintf("[BINARY %d bytes]", len(raw))
	}
	clean := reANSI.ReplaceAllString(raw, "")
	low := strings.ToLower(command)
	switch {
	case strings.Contains(low, "nmap"):
		return parseNmap(clean)
	case strings.Contains(low, "ffuf") || strings.Contains(low, "gobuster") || strings.Contains(low, "feroxbuster"):
		return parseDirFuzz(clean)
	case strings.Contains(low, "sqlmap"):
		return parseSQLMap(clean)
	case strings.Contains(low, "curl") || strings.Contains(low, "httpx") || strings.Contains(low, "katana"):
		if strings.Contains(strings.ToLower(clean), "<html") {
			return parseHTML(clean)
		}
		return dedupeLines(clean)
	default:
		return dedupeLines(clean)
	}
}

func parseNmap(s string) string {
	var keep []string
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "Nmap scan report") ||
			strings.Contains(l, "/tcp") || strings.Contains(l, "/udp") ||
			strings.HasPrefix(l, "|") || strings.HasPrefix(l, "Service Info:") ||
			strings.HasPrefix(l, "OS details:") {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		return dedupeLines(s)
	}
	return "[rtk:nmap]\n" + strings.Join(keep, "\n")
}

func parseDirFuzz(s string) string {
	var keep []string
	dropped404 := 0
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, ":: Progress:") || strings.HasPrefix(l, "Progress:") {
			continue
		}
		if strings.Contains(l, "Status: 404") || strings.Contains(l, "(Status: 404)") {
			dropped404++
			continue
		}
		keep = append(keep, l)
	}
	return fmt.Sprintf("[rtk:dirfuzz dropped_404=%d kept=%d]\n%s", dropped404, len(keep), strings.Join(keep, "\n"))
}

func parseSQLMap(s string) string {
	var keep []string
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimSpace(line)
		if strings.Contains(l, "Parameter:") || strings.Contains(l, "Type:") ||
			strings.Contains(l, "Payload:") || strings.Contains(l, "back-end DBMS") ||
			strings.Contains(l, "available databases") || strings.HasPrefix(l, "[*]") ||
			strings.HasPrefix(l, "|") || strings.Contains(strings.ToLower(l), "flag") {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		return dedupeLines(s)
	}
	return "[rtk:sqlmap]\n" + strings.Join(keep, "\n")
}

var (
	// An inline script carries its body; one with a src attribute is only a reference.
	reInlineScript = regexp.MustCompile(`(?is)<script([^>]*)>(.*?)</script>`)
	// Inline handlers such as onclick="..." hold logic that the tag stripper would drop.
	reEventHandler = regexp.MustCompile(`(?i)\s(on[a-z]{3,24})\s*=\s*(?:"([^"]{0,220})"|'([^']{0,220})')`)
)

func parseHTML(s string) string {
	var keep []string
	for _, c := range regexp.MustCompile(`(?is)<!--.*?-->`).FindAllString(s, 40) {
		keep = append(keep, "[comment] "+clipRunes(strings.TrimSpace(c), 240))
	}
	// Inline code is often the vulnerability itself on a challenge page, so it is
	// summarized instead of deleted.
	inline := 0
	for _, m := range reInlineScript.FindAllStringSubmatch(s, 24) {
		if strings.Contains(strings.ToLower(m[1]), "src=") || strings.TrimSpace(m[2]) == "" {
			continue
		}
		if inline == 6 {
			keep = append(keep, "[script] ... more inline blocks omitted")
			break
		}
		keep = append(keep, "[script] "+clipRunes(strings.Join(strings.Fields(m[2]), " "), 700))
		inline++
	}
	handlers := 0
	for _, m := range reEventHandler.FindAllStringSubmatch(s, 80) {
		value := m[2]
		if value == "" {
			value = m[3]
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		if handlers == 20 {
			keep = append(keep, "[handler] ... more inline handlers omitted")
			break
		}
		keep = append(keep, "[handler] "+m[1]+"="+clipRunes(value, 180))
		handlers++
	}
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimSpace(line)
		low := strings.ToLower(l)
		if strings.Contains(low, "<form") || strings.Contains(low, "<input") || strings.Contains(low, "<textarea") || strings.Contains(low, "<select") ||
			strings.Contains(low, "<a ") || strings.Contains(low, "href=") || strings.Contains(low, "<script src") {
			keep = append(keep, clipRunes(l, 300))
		}
	}
	noNoise := regexp.MustCompile(`(?i)src="data:[^"]+"`).ReplaceAllString(s, "")
	noNoise = reHTMLScript.ReplaceAllString(noNoise, " ")
	noTags := reHTMLTag.ReplaceAllString(noNoise, " ")
	var lines []string
	for _, l := range strings.Split(noTags, "\n") {
		t := strings.TrimSpace(reMultiSpace.ReplaceAllString(l, " "))
		if t != "" {
			lines = append(lines, t)
		}
	}
	return "[rtk:html_kept]\n" + strings.Join(keep, "\n") + "\n" + dedupeLines(strings.Join(lines, "\n"))
}

func dedupeLines(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	prev := ""
	dup := 0
	flush := func() {
		if dup > 0 {
			out = append(out, fmt.Sprintf("... [repeated %d identical lines omitted]", dup))
			dup = 0
		}
	}
	for _, l := range lines {
		if l == prev && l != "" {
			dup++
			continue
		}
		flush()
		out = append(out, l)
		prev = l
	}
	flush()
	return strings.Join(out, "\n")
}

func ExtractCandidateFlags(raw string) []string {
	matches := reFlagCand.FindAllString(raw, -1)
	seen := make(map[string]struct{}, len(matches))
	var out []string
	for _, m := range matches {
		if _, ok := seen[m]; !ok {
			seen[m] = struct{}{}
			out = append(out, m)
		}
	}
	return out
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func looksBinary(s string) bool {
	sample := s
	if len(sample) > 512 {
		sample = sample[:512]
	}
	bad := 0
	for _, c := range sample {
		if c == 0 || (c < 32 && c != '\n' && c != '\r' && c != '\t') {
			bad++
		}
	}
	return len(sample) > 0 && bad*5 > len(sample)
}
