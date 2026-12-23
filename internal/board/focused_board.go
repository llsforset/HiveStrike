package board

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const focusedConeThreshold = 12

var reScopeTokens = regexp.MustCompile(`(?i)(?:https?://[^\s"'()]+|/[a-z0-9_.\-/{}:]{3,64}|\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{2,5})?\b|:[0-9]{2,5}\b)`)

// RenderFocusedBoard renders a CAIRN-style causal-cone projection of the board
// tailored to a worker's assigned signal and mission scope when a challenge has
// accumulated more than focusedConeThreshold facts. On smaller boards (<=12
// facts, or when neither focusSignalID nor scopeHint is set) it delegates
// directly to RenderCompactBoard.
func (b *Board) RenderFocusedBoard(ctx context.Context, challengeID, focusSignalID, scopeHint string, now time.Time) (string, error) {
	if strings.TrimSpace(focusSignalID) == "" && strings.TrimSpace(scopeHint) == "" {
		return b.RenderCompactBoard(ctx, challengeID, now)
	}
	facts, err := b.factsOfView(ctx, challengeID)
	if err != nil {
		return "", err
	}
	if len(facts) <= focusedConeThreshold {
		return b.RenderCompactBoard(ctx, challengeID, now)
	}

	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return "", err
	}
	states, err := b.ChecksOf(ctx, challengeID, factIDsOf(facts))
	if err != nil {
		return "", err
	}
	links, err := b.ListLinks(ctx, challengeID)
	if err != nil {
		return "", err
	}

	// Build 3-hop causal neighborhood around focusSignalID across links.
	inCone := computeCausalCone(focusSignalID, links, 3)
	scopeToks := extractScopeKeywords(scopeHint)

	var sb strings.Builder
	fmt.Fprintf(&sb, "## CHALLENGE %s (%s | track=%s | diff=%s | active=%ds)\nTargets: %s\nDescription:\n%s\n\n",
		ch.ID, ch.Title, ch.Track, ch.Difficulty, ch.ActiveElapsedSec, strings.Join(ch.TargetEndpoints, ", "), clipRunes(ch.Description, 2000))

	if sd, err := b.GetStateDigest(ctx, challengeID); err == nil && sd.Digest != "" {
		fmt.Fprintf(&sb, "### LIVING STATE DIGEST (synthesized at %d facts — authoritative summary; do not redo verified work)\n%s\n\n",
			sd.FactCount, clipRunes(sd.Digest, 2600))
	}

	if mems, err := b.SearchCampaignMemory(ctx, ch.Title, 3); err == nil && len(mems) > 0 {
		sb.WriteString("### SIBLING PLAYBOOKS\n")
		for _, m := range mems {
			fmt.Fprintf(&sb, "- [%s] %s :: %s\n", m.FamilyTag, m.Fingerprint, clipRunes(m.WinningChain, 400))
		}
		sb.WriteString("\n")
	}

	var captured, proven []Fact
	for _, f := range facts {
		if f.Kind == "loot" && strings.HasPrefix(f.Title, "flag captured") {
			captured = append(captured, f)
			continue
		}
		if states[f.ID] != CheckRefutedState && isBreakthroughFact(f) {
			proven = append(proven, f)
		}
	}
	if len(captured) > 0 {
		sb.WriteString("### CAPTURED FLAGS (ALREADY SCORED — DO NOT RE-SUBMIT THESE SOURCES)\n")
		for i, f := range captured {
			fmt.Fprintf(&sb, "- #%d [%s] %s (art=%s)\n", i+1, f.ID, clipRunes(f.Summary, 240), f.EvidenceArtifactID)
		}
		sb.WriteString("\n")
	}
	if len(proven) > 0 {
		if len(proven) > 4 {
			proven = proven[len(proven)-4:]
		}
		sb.WriteString("### PROVEN PRIMITIVES (REPLAY FIRST AFTER ANY TARGET RESET)\n")
		for _, f := range proven {
			fmt.Fprintf(&sb, "- [%s][%s] %s — %s (art=%s)\n", f.ID, f.Kind, clipRunes(f.Title, 110), clipRunes(f.Summary, 160), f.EvidenceArtifactID)
		}
		sb.WriteString("\n")
	}

	// Partition facts into in-cone full records vs folded sibling-branch index.
	var coneFacts, otherFacts []Fact
	for _, f := range facts {
		if f.Kind == "loot" && strings.HasPrefix(f.Title, "flag captured") {
			continue
		}
		keyFact := f.Kind == "cred" || f.Kind == "loot" || f.Kind == "goal_met" || isBreakthroughFact(f)
		if inCone[f.ID] || keyFact || matchesAnyScopeToken(f.Title+" "+f.Summary, scopeToks) {
			coneFacts = append(coneFacts, f)
		} else {
			otherFacts = append(otherFacts, f)
		}
	}
	// Ensure minimum recent context if cone matched very few items.
	if len(coneFacts) < 6 && len(otherFacts) > 0 {
		need := 6 - len(coneFacts)
		if need > len(otherFacts) {
			need = len(otherFacts)
		}
		split := len(otherFacts) - need
		coneFacts = append(coneFacts, otherFacts[split:]...)
		otherFacts = otherFacts[:split]
	}
	if len(coneFacts) > maxCompactFacts {
		extra := coneFacts[:len(coneFacts)-maxCompactFacts]
		otherFacts = append(extra, otherFacts...)
		coneFacts = coneFacts[len(coneFacts)-maxCompactFacts:]
	}

	sb.WriteString("### FACTS (Causal Cone for Your Assignment — full detail; unrelated branch facts folded below)\n")
	for _, f := range coneFacts {
		mark := "unchecked"
		switch states[f.ID] {
		case CheckHoldsState:
			mark = "confirmed"
		case CheckRefutedState:
			mark = "refuted (do not build on it)"
		case CheckUnknownState:
			mark = "checked, finding unclear"
		}
		fmt.Fprintf(&sb, "- [%s][%s] %s — %s (art=%s) [%s]\n", f.ID, f.Kind, clipRunes(f.Title, 110), clipRunes(f.Summary, 180), f.EvidenceArtifactID, mark)
	}
	if len(otherFacts) > 0 {
		var previews []string
		startIdx := 0
		if len(otherFacts) > 6 {
			startIdx = len(otherFacts) - 6
		}
		for _, of := range otherFacts[startIdx:] {
			// Omit raw fact_... IDs here so RecordsInBoardText tracks only the worker's cone.
			previews = append(previews, of.Kind+": "+clipRunes(of.Title, 45))
		}
		fmt.Fprintf(&sb, "- ... (%d sibling-branch facts folded: %s; call board_read(section=\"facts\") if needed)\n",
			len(otherFacts), strings.Join(previews, "; "))
	}

	sb.WriteString("\n### HOT SIGNALS (Pheromone Ranked)\n")
	sigs, err := b.ActiveSignals(ctx, challengeID, now, 0.05)
	if err != nil {
		return "", err
	}
	leadIDs := make([]string, len(sigs))
	for i, s := range sigs {
		leadIDs[i] = s.ID
	}
	undermined, err := b.LeadsRestingOnRefuted(ctx, challengeID, leadIDs)
	if err != nil {
		return "", err
	}
	shownSigs := 0
	for i, s := range sigs {
		if shownSigs >= 10 && s.ID != focusSignalID {
			continue
		}
		if i < 10 || s.ID == focusSignalID || inCone[s.ID] {
			shownSigs++
			if s.Kind == SigBounty {
				fmt.Fprintf(&sb, "- [%s][w=%.2f][bounty] %s takes a %s bee payload=%s\n", s.ID, s.EffectiveWeight, clipRunes(s.Title, 110), bountyRoleName(s.PayloadJSON), clipRunes(s.PayloadJSON, 160))
			} else {
				fmt.Fprintf(&sb, "- [%s][w=%.2f][%s] %s payload=%s\n", s.ID, s.EffectiveWeight, s.Kind, clipRunes(s.Title, 110), clipRunes(s.PayloadJSON, 160))
			}
			if undermined[s.ID] {
				sb.WriteString("  [rests on a refuted conclusion: no basis for work]\n")
			}
			sb.WriteString(b.triesLine(ctx, s.ID))
			sb.WriteString(b.votesLine(ctx, challengeID, signalRef(s.ID)))
		}
	}

	sb.WriteString("\n### DEAD_ENDS (DO NOT REPEAT THESE EXACT TRIED PATHS; single-bee entries are unverified outside their exact input)\n")
	deads, err := b.ListDeadEnds(ctx, challengeID)
	if err != nil {
		return "", err
	}
	fpBees := map[string]map[string]struct{}{}
	for _, d := range deads {
		key := strings.ToLower(strings.TrimSpace(d.Fingerprint))
		if fpBees[key] == nil {
			fpBees[key] = map[string]struct{}{}
		}
		for _, part := range strings.Split(d.CreatorBee, ",") {
			if p := strings.TrimSpace(part); p != "" {
				fpBees[key][p] = struct{}{}
			}
		}
	}
	var coneDeads, otherDeads []DeadEnd
	for _, d := range deads {
		if inCone[d.ID] || len(fpBees[strings.ToLower(strings.TrimSpace(d.Fingerprint))]) >= 2 || matchesAnyScopeToken(d.Fingerprint+" "+d.Reason, scopeToks) {
			coneDeads = append(coneDeads, d)
		} else {
			otherDeads = append(otherDeads, d)
		}
	}
	shownDeads := coneDeads
	for _, od := range otherDeads {
		if len(shownDeads) >= maxCompactDeadEnds {
			break
		}
		shownDeads = append(shownDeads, od)
	}
	if len(shownDeads) > maxCompactDeadEnds {
		shownDeads = shownDeads[:maxCompactDeadEnds]
	}
	if omitted := len(deads) - len(shownDeads); omitted > 0 {
		fmt.Fprintf(&sb, "- ... (%d unrelated/older dead ends omitted to keep prompt bounded)\n", omitted)
	}
	for _, d := range shownDeads {
		tag := "unverified — scoped to exact tried input"
		if len(fpBees[strings.ToLower(strings.TrimSpace(d.Fingerprint))]) >= 2 {
			tag = "confirmed dead"
		}
		fmt.Fprintf(&sb, "- [%s] %s :: %s [%s]\n", d.ID, clipRunes(d.Fingerprint, 100), clipRunes(d.Reason, 140), tag)
	}

	sb.WriteString("\n### HOW THE RECORDS ARE LINKED (what grew out of what; build on these, do not redo them)\n")
	var relLinks []Link
	for _, l := range links {
		if inCone[l.SrcID] || inCone[l.DstID] {
			relLinks = append(relLinks, l)
		}
	}
	if len(relLinks) == 0 && len(links) > 0 {
		relLinks = links
	}
	startLink := 0
	if len(relLinks) > maxCompactLinks {
		startLink = len(relLinks) - maxCompactLinks
		fmt.Fprintf(&sb, "- ... (%d older links omitted)\n", startLink)
	}
	names := map[string]string{}
	for _, l := range relLinks[startLink:] {
		for _, end := range [][2]string{{l.SrcKind, l.SrcID}, {l.DstKind, l.DstID}} {
			if end[0] == RecChat && names[end[1]] == "" {
				names[end[1]] = clipRunes(b.recordText(ctx, RecChat, end[1], challengeID), 80)
			}
		}
	}
	for _, l := range relLinks[startLink:] {
		src, dst := recordName(l.SrcKind, l.SrcID, names), recordName(l.DstKind, l.DstID, names)
		fmt.Fprintf(&sb, "- %s --(%s)--> %s\n", src, l.Kind, dst)
	}
	if len(relLinks) == 0 {
		sb.WriteString("(none recorded yet)\n")
	}

	sb.WriteString("\n### DISCUSSION ROOM (handovers & cone-relevant notes prioritized)\n")
	room, err := b.MessagesOf(ctx, challengeID, 0)
	if err != nil {
		return "", err
	}
	repliesByParent := make(map[string][]ChatMessage)
	var priorityRoots, recentRoots []ChatMessage
	for _, m := range room {
		if m.Kind == MsgSystem || strings.HasPrefix(m.Body, "STARTING:") {
			continue
		}
		if m.ReplyTo != "" {
			repliesByParent[m.ReplyTo] = append(repliesByParent[m.ReplyTo], m)
			continue
		}
		isHandover := strings.HasPrefix(m.Body, "I am stopping here, stuck:") || strings.HasPrefix(m.Body, "What I advise as the next step:")
		if isHandover || inCone[m.ID] || (focusSignalID != "" && strings.Contains(m.Body, focusSignalID)) || matchesAnyScopeToken(m.Body, scopeToks) {
			priorityRoots = append(priorityRoots, m)
		} else {
			recentRoots = append(recentRoots, m)
		}
	}
	if len(priorityRoots) > 4 {
		priorityRoots = priorityRoots[len(priorityRoots)-4:]
	}
	roots := append([]ChatMessage(nil), priorityRoots...)
	for i := len(recentRoots) - 1; i >= 0 && len(roots) < 6; i-- {
		roots = append(roots, recentRoots[i])
	}
	for _, m := range roots {
		author := m.AuthorBee
		if m.AuthorRole != "" {
			author = m.AuthorRole + " " + m.AuthorBee
		}
		fmt.Fprintf(&sb, "- [%s][%s] %s: %s\n", m.Ref(), m.Kind, author, clipRunes(m.Body, 240))
		for _, r := range repliesByParent[m.ID] {
			rAuthor := r.AuthorBee
			if r.AuthorRole != "" && r.AuthorRole != r.AuthorBee {
				rAuthor = r.AuthorRole + " " + r.AuthorBee
			} else if r.AuthorRole != "" {
				rAuthor = r.AuthorRole
			}
			fmt.Fprintf(&sb, "  -> [%s][%s] %s: %s\n", r.Ref(), r.Kind, rAuthor, clipRunes(r.Body, 200))
		}
	}
	if len(roots) == 0 {
		sb.WriteString("(nothing said yet)\n")
	}

	if working := b.workingOn(ctx, challengeID); working != "" {
		sb.WriteString("\n### BEES WORKING NOW (who is on which lead)\n")
		sb.WriteString(working)
	}

	rendered := sb.String()
	if r := []rune(rendered); len(r) > maxCompactRunes {
		head := maxCompactRunes * 2 / 3
		tail := maxCompactRunes - head
		rendered = string(r[:head]) + "\n... [middle of board snapshot trimmed to stay within prompt budget; call board_read(section=...) for a specific section] ...\n" + string(r[len(r)-tail:])
	}
	return rendered, nil
}

func computeCausalCone(seedID string, links []Link, maxHops int) map[string]bool {
	cone := map[string]bool{}
	seedID = strings.TrimSpace(seedID)
	if seedID == "" {
		return cone
	}
	cone[seedID] = true
	adj := make(map[string][]string)
	for _, l := range links {
		if l.SrcID == "" || l.DstID == "" {
			continue
		}
		adj[l.SrcID] = append(adj[l.SrcID], l.DstID)
		adj[l.DstID] = append(adj[l.DstID], l.SrcID)
	}
	frontier := []string{seedID}
	for hop := 0; hop < maxHops && len(frontier) > 0; hop++ {
		var next []string
		for _, cur := range frontier {
			for _, nb := range adj[cur] {
				if !cone[nb] {
					cone[nb] = true
					next = append(next, nb)
				}
			}
		}
		frontier = next
	}
	return cone
}

func extractScopeKeywords(scopeHint string) []string {
	if strings.TrimSpace(scopeHint) == "" {
		return nil
	}
	matches := reScopeTokens.FindAllString(strings.ToLower(scopeHint), 12)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		m = strings.Trim(m, ".,;)")
		if len(m) < 3 || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

func matchesAnyScopeToken(text string, tokens []string) bool {
	if len(tokens) == 0 || text == "" {
		return false
	}
	low := strings.ToLower(text)
	for _, tok := range tokens {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}
