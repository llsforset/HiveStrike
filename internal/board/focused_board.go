package board

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const focusedConeThreshold = 4

var (
	reScopeTokens = regexp.MustCompile(`(?i)(?:https?://[^\s"'()]+|/[a-z0-9_.\-/{}:]{3,64}|\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{2,5})?\b|:[0-9]{2,5}\b|[a-z0-9_.\-]+/[a-z0-9_.\-]+\.[a-z0-9]{1,8})`)
	reRecordSeed  = regexp.MustCompile(`\b(?:fact|sig|dead|msg)_[0-9a-f]{8,24}\b`)
)

// RenderFocusedBoard renders a CAIRN-style causal-cone projection of the board
// tailored to a worker's assigned signal and mission scope when a challenge has
// accumulated more than focusedConeThreshold facts. On smaller boards (<=12
// facts, or when neither focusSignalID nor scopeHint is set) it delegates
// directly to RenderCompactBoard.
func (b *Board) RenderFocusedBoard(ctx context.Context, challengeID, focusSignalID, scopeHint string, now time.Time) (string, error) {
	if strings.TrimSpace(focusSignalID) == "" && strings.TrimSpace(scopeHint) == "" {
		return b.RenderCompactBoard(ctx, challengeID, now)
	}
	rendered, err := b.RenderFocusedBoardUntrimmed(ctx, challengeID, focusSignalID, scopeHint, now)
	if err != nil {
		return "", err
	}
	if r := []rune(rendered); len(r) > maxCompactRunes {
		head := maxCompactRunes * 2 / 3
		tail := maxCompactRunes - head
		rendered = string(r[:head]) + "\n... [middle of board snapshot trimmed to stay within prompt budget; call board_read(section=...) for a specific section] ...\n" + string(r[len(r)-tail:])
	}
	return rendered, nil
}

// RenderFocusedBoardUntrimmed renders the full causal-cone board without
// slicing the middle at maxCompactRunes, enabling reliable section extraction.
func (b *Board) RenderFocusedBoardUntrimmed(ctx context.Context, challengeID, focusSignalID, scopeHint string, now time.Time) (string, error) {
	if strings.TrimSpace(focusSignalID) == "" && strings.TrimSpace(scopeHint) == "" {
		return b.RenderCompactBoardUntrimmed(ctx, challengeID, now)
	}
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil {
		return "", err
	}
	minute := now.Unix() / 60
	cacheKey := challengeID + "\x00" + focusSignalID + "\x00" + scopeHint
	b.cacheMu.RLock()
	cv, ok := b.focusedCache[cacheKey]
	b.cacheMu.RUnlock()
	if ok && cv.version == ch.BoardVersion && cv.minute == minute {
		return cv.text, nil
	}
	facts, err := b.factsOfView(ctx, challengeID)
	if err != nil {
		return "", err
	}
	if len(facts) <= focusedConeThreshold {
		rendered, err := b.RenderCompactBoardUntrimmed(ctx, challengeID, now)
		if err != nil {
			return "", err
		}
		b.putFocusedCache(cacheKey, ch.BoardVersion, minute, rendered)
		return rendered, nil
	}

	states, err := b.ChecksOf(ctx, challengeID, factIDsOf(facts))
	if err != nil {
		return "", err
	}
	links, err := b.ListLinks(ctx, challengeID)
	if err != nil {
		return "", err
	}

	// Build 3-hop causal neighborhood around focusSignalID and any record seeds
	// cited directly in scopeHint (e.g. dual-seed cross-branch synthesis pairs).
	seeds := extractConeSeeds(focusSignalID, scopeHint)
	inCone := computeMultiSeedCausalCone(seeds, links, 3)
	scopeToks := extractChallengeScopeKeywords(scopeHint, ch.TargetEndpoints)

	var sb strings.Builder
	fmt.Fprintf(&sb, "## CHALLENGE %s (%s | track=%s | diff=%s | active=%ds)\nTargets: %s\nDescription:\n%s\n\n",
		ch.ID, ch.Title, ch.Track, ch.Difficulty, ch.ActiveElapsedSec, strings.Join(ch.TargetEndpoints, ", "), ClipDescriptionRunes(ch.Description, 4000))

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

	sigs, err := b.ActiveSignals(ctx, challengeID, now, 0.05)
	if err != nil {
		return "", err
	}
	if cp := renderStageCheckpoint(facts, states, sigs); cp != "" {
		sb.WriteString(cp)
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
	// Ensure minimum recent context if cone matched very few items, without flooding
	// focused workers with unrelated sibling-branch facts.
	minPad := 3
	if len(coneFacts) == 0 {
		minPad = 5
	}
	if len(coneFacts) < minPad && len(otherFacts) > 0 {
		need := minPad - len(coneFacts)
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
		sumCap := 180
		if f.Kind == "cred" || f.Kind == "loot" || f.Kind == "goal_met" || f.Kind == "decision" || f.Kind == FactKindVerification ||
			isBreakthroughFact(f) || strings.Contains(f.Summary, "[verbatim:") || strings.Contains(f.Summary, "[verified-quote:") {
			sumCap = 480
		}
		if len(ch.TargetEndpoints) == 0 && sumCap < 560 {
			sumCap = 560
		}
		fmt.Fprintf(&sb, "- [%s][%s] %s — %s (art=%s) [%s]\n", f.ID, f.Kind, clipRunes(f.Title, 110), clipRunes(f.Summary, sumCap), f.EvidenceArtifactID, mark)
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

	sb.WriteString("\n### HOT SIGNALS (Priority Ranked)\n")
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
		if shownSigs >= 6 && s.ID != focusSignalID && !inCone[s.ID] {
			continue
		}
		if i < 5 || s.ID == focusSignalID || inCone[s.ID] {
			shownSigs++
			payloadCap := 220
			if s.ID == focusSignalID || i < 2 {
				payloadCap = 750
			}
			if s.Kind == SigBounty {
				fmt.Fprintf(&sb, "- [%s][w=%.2f][bounty] %s takes a %s operator payload=%s\n", s.ID, s.EffectiveWeight, clipRunes(s.Title, 110), bountyRoleName(s.PayloadJSON), clipRunes(s.PayloadJSON, payloadCap))
			} else {
				fmt.Fprintf(&sb, "- [%s][w=%.2f][%s] %s payload=%s\n", s.ID, s.EffectiveWeight, s.Kind, clipRunes(s.Title, 110), clipRunes(s.PayloadJSON, payloadCap))
			}
			if undermined[s.ID] {
				sb.WriteString("  [rests on a refuted conclusion: no basis for work]\n")
			}
			sb.WriteString(b.triesLine(ctx, s.ID))
			sb.WriteString(b.votesLine(ctx, challengeID, signalRef(s.ID)))
		}
	}

	sb.WriteString("\n### DEAD_ENDS (DO NOT REPEAT THESE EXACT TRIED PATHS; single-operator entries are unverified outside their exact input)\n")
	deads, err := b.ListDeadEnds(ctx, challengeID)
	if err != nil {
		return "", err
	}
	fpOperators := map[string]map[string]struct{}{}
	for _, d := range deads {
		key := strings.ToLower(strings.TrimSpace(d.Fingerprint))
		if fpOperators[key] == nil {
			fpOperators[key] = map[string]struct{}{}
		}
		for _, part := range strings.Split(d.CreatorOperator, ",") {
			if p := strings.TrimSpace(part); p != "" {
				fpOperators[key][p] = struct{}{}
			}
		}
	}
	var coneDeads, otherDeads []DeadEnd
	for _, d := range deads {
		if inCone[d.ID] || len(fpOperators[strings.ToLower(strings.TrimSpace(d.Fingerprint))]) >= 2 || matchesAnyScopeToken(d.Fingerprint+" "+d.Reason, scopeToks) {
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
		if len(fpOperators[strings.ToLower(strings.TrimSpace(d.Fingerprint))]) >= 2 {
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
		author := m.AuthorOperator
		if m.AuthorRole != "" {
			author = m.AuthorRole + " " + m.AuthorOperator
		}
		bodyCap := 240
		if strings.HasPrefix(m.Body, "I am stopping here, stuck:") || strings.Contains(m.Body, "What I advise as the next step:") {
			bodyCap = 1400
		}
		fmt.Fprintf(&sb, "- [%s][%s] %s: %s\n", m.Ref(), m.Kind, author, clipRunes(m.Body, bodyCap))
		for _, r := range repliesByParent[m.ID] {
			rAuthor := r.AuthorOperator
			if r.AuthorRole != "" && r.AuthorRole != r.AuthorOperator {
				rAuthor = r.AuthorRole + " " + r.AuthorOperator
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
		sb.WriteString("\n### OPERATORS WORKING NOW (who is on which lead)\n")
		sb.WriteString(working)
	}

	b.appendNonCTFBoardSections(ctx, &sb, ch)

	rendered := sb.String()
	b.putFocusedCache(cacheKey, ch.BoardVersion, minute, rendered)
	return rendered, nil
}

// renderStageCheckpoint pins confirmed non-refuted credentials, footholds,
// pivots, and internal network reach at the top of board snapshots so
// multi-stage relay waves never re-enumerate earlier stages after compaction.
// Returns "" on simple single-stage challenges with zero stage anchors.
func renderStageCheckpoint(facts []Fact, states map[string]CheckState, sigs []RankedSignal) string {
	var creds, stages []string
	seen := make(map[string]bool)
	for _, f := range facts {
		if states[f.ID] == CheckRefutedState {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(f.Kind))
		if k != "cred" && k != "foothold" && k != "pivot" {
			continue
		}
		dedupKey := k + "|" + strings.ToLower(strings.TrimSpace(f.Title))
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		line := fmt.Sprintf("- [%s][%s] %s — %s (art=%s)\n", f.ID, f.Kind, clipRunes(f.Title, 100), clipRunes(f.Summary, 160), f.EvidenceArtifactID)
		if k == "cred" {
			creds = append(creds, line)
		} else {
			stages = append(stages, line)
		}
	}
	for _, s := range sigs {
		if s.Kind != SigInternalNet && s.Kind != SigShellSession {
			continue
		}
		dedupKey := "sig|" + string(s.Kind) + "|" + strings.ToLower(strings.TrimSpace(s.Title))
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		stages = append(stages, fmt.Sprintf("- [%s][%s] %s\n", s.ID, s.Kind, clipRunes(s.Title, 110)))
	}
	if len(creds) == 0 && len(stages) == 0 {
		return ""
	}
	if len(creds) > 8 {
		creds = creds[len(creds)-8:]
	}
	if len(stages) > 6 {
		stages = stages[len(stages)-6:]
	}
	var sb strings.Builder
	sb.WriteString("### STAGE CHECKPOINT (CONFIRMED CREDS, FOOTHOLDS & INTERNAL REACH — ADVANCE FROM HERE, DO NOT RE-ENUMERATE)\n")
	for _, line := range creds {
		sb.WriteString(line)
	}
	for _, line := range stages {
		sb.WriteString(line)
	}
	sb.WriteByte('\n')
	return sb.String()
}

// appendNonCTFBoardSections surfaces live checklist coverage and versioned
// deliverables for non-CTF tasks only. CTF tasks skip these queries completely
// (zero overhead / zero prompt change).
func (b *Board) appendNonCTFBoardSections(ctx context.Context, sb *strings.Builder, ch *Challenge) {
	if ch == nil || ch.TaskKind == "" || ch.TaskKind == TaskCTF {
		return
	}
	challengeID := ch.ID
	if items, cerr := b.ListChecklist(ctx, challengeID); cerr == nil && len(items) > 0 {
		sb.WriteString("\n### COVERAGE CHECKLIST\n")
		limit := len(items)
		if limit > 30 {
			limit = 30
		}
		for _, it := range items[:limit] {
			fmt.Fprintf(sb, "- [%s][%s] %s (%s)", it.Status, it.Category, it.ItemKey, clipRunes(it.Title, 90))
			if it.OwnerOperator != "" {
				fmt.Fprintf(sb, " owner=%s", it.OwnerOperator)
			}
			if it.EvidenceArtifactID != "" {
				fmt.Fprintf(sb, " ev=%s", it.EvidenceArtifactID)
			}
			sb.WriteByte('\n')
		}
		if len(items) > limit {
			fmt.Fprintf(sb, "- ... (%d more checklist items)\n", len(items)-limit)
		}
	}
	if verdict, derr := b.EvaluateDeliverableAcceptance(ctx, challengeID); derr == nil && verdict.LatestVersion > 0 {
		fmt.Fprintf(sb, "\n### DELIVERABLES (latest v%d · status=%s)\n", verdict.LatestVersion, verdict.Status)
		for _, f := range verdict.Files {
			fmt.Fprintf(sb, "- v%d `%s` (%s, %d bytes, sha256=%s) %s\n",
				f.Version, f.LogicalName, f.RelPath, f.SizeBytes, clipRunes(f.SHA256, 12), clipRunes(f.ChangeSummary, 90))
		}
		for _, ck := range verdict.Checks {
			fmt.Fprintf(sb, "  - [%s][%s] %s: %s\n", ck.Status, ck.Kind, ck.Label, clipRunes(ck.Detail, 110))
		}
	}
}

const maxFocusedCacheEntries = 256

func (b *Board) putFocusedCache(key string, version, minute int64, text string) {
	b.cacheMu.Lock()
	if b.focusedCache == nil || len(b.focusedCache) >= maxFocusedCacheEntries {
		b.focusedCache = make(map[string]cachedView, 32)
	}
	b.focusedCache[key] = cachedView{version: version, minute: minute, text: text}
	b.cacheMu.Unlock()
}

func extractConeSeeds(focusSignalID, scopeHint string) []string {
	seen := map[string]bool{}
	var seeds []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			seeds = append(seeds, id)
		}
	}
	for _, part := range strings.FieldsFunc(focusSignalID, func(r rune) bool {
		return r == ',' || r == '+' || r == ' ' || r == ';'
	}) {
		add(part)
	}
	for _, m := range reRecordSeed.FindAllString(scopeHint, 8) {
		add(m)
	}
	return seeds
}

func computeMultiSeedCausalCone(seedIDs []string, links []Link, maxHops int) map[string]bool {
	cone := map[string]bool{}
	var frontier []string
	for _, id := range seedIDs {
		id = strings.TrimSpace(id)
		if id != "" && !cone[id] {
			cone[id] = true
			frontier = append(frontier, id)
		}
	}
	if len(frontier) == 0 {
		return cone
	}
	adj := make(map[string][]string)
	for _, l := range links {
		if l.SrcID == "" || l.DstID == "" {
			continue
		}
		adj[l.SrcID] = append(adj[l.SrcID], l.DstID)
		adj[l.DstID] = append(adj[l.DstID], l.SrcID)
	}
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

func extractChallengeScopeKeywords(scopeHint string, targetEndpoints []string) []string {
	if strings.TrimSpace(scopeHint) == "" {
		return nil
	}
	baseIgnore := map[string]bool{}
	for _, ep := range targetEndpoints {
		lowEP := strings.ToLower(strings.TrimRight(strings.TrimSpace(ep), "/"))
		if lowEP == "" {
			continue
		}
		baseIgnore[lowEP] = true
		stripped := strings.TrimPrefix(strings.TrimPrefix(lowEP, "http://"), "https://")
		if hostPort, _, ok := strings.Cut(stripped, "/"); ok {
			stripped = hostPort
		}
		if stripped != "" {
			baseIgnore[stripped] = true
			if host, port, ok := strings.Cut(stripped, ":"); ok {
				if host != "" {
					baseIgnore[host] = true
				}
				if port != "" {
					baseIgnore[":"+port] = true
				}
			}
		}
	}
	matches := reScopeTokens.FindAllString(strings.ToLower(scopeHint), 12)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		m = strings.Trim(strings.TrimRight(m, "/"), ".,;)")
		if len(m) < 3 || seen[m] || baseIgnore[m] {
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

// ClipDescriptionRunes retains up to maxRunes of a challenge description while
// preserving both the opening context (2/3) and the trailing deliverable/goals
// contract (1/3) whenever truncation is required.
func ClipDescriptionRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	head := maxRunes * 2 / 3
	tail := maxRunes - head
	return string(r[:head]) + "\n... [middle of description truncated] ...\n" + string(r[len(r)-tail:])
}
