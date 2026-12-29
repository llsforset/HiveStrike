package evolution

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

func FindSiblingPlaybook(ctx context.Context, b *board.Board, fingerprint string) (*board.CampaignMemory, error) {
	mems, err := b.SearchCampaignMemory(ctx, fingerprint, 3)
	if err != nil || len(mems) == 0 {
		return nil, err
	}
	return &mems[0], nil
}

// DistillSolved turns a solved challenge into a campaign memory for the next
// day: what was found, which leads mattered, and which paths were dead ends.
func DistillSolved(ctx context.Context, b *board.Board, challengeID string) error {
	ch, err := b.GetChallenge(ctx, challengeID)
	if err != nil || (ch.FlagSubmitted == "" && ch.Status != board.StatusSolved) {
		return err
	}
	facts, err := b.ListFacts(ctx, challengeID, 30)
	if err != nil {
		return err
	}
	sigs, _ := b.ActiveSignals(ctx, challengeID, time.Now(), 0.01)
	deads, _ := b.ListDeadEnds(ctx, challengeID)

	var chain strings.Builder
	fmt.Fprintf(&chain, "%s | %s\n", ch.Title, strings.Join(ch.TargetEndpoints, " "))
	for _, f := range facts {
		fmt.Fprintf(&chain, "- fact[%s] %s: %s (artifact %s)\n", f.Kind, f.Title, clipRunes(f.Summary, 160), f.EvidenceArtifactID)
	}
	for i, s := range sigs {
		if i >= 6 {
			break
		}
		fmt.Fprintf(&chain, "- signal[%s] %s\n", s.Kind, s.Title)
	}
	var pitfalls strings.Builder
	for i, d := range deads {
		if i >= 6 {
			break
		}
		fmt.Fprintf(&pitfalls, "- %s: %s\n", d.Fingerprint, clipRunes(d.Reason, 140))
	}
	return b.SaveCampaignMemory(ctx, board.CampaignMemory{
		ID:           "mem_" + challengeID,
		Track:        ch.Track,
		FamilyTag:    string(ch.Track) + ":" + ch.Title,
		Fingerprint:  ch.Title + " " + strings.Join(ch.TargetEndpoints, " "),
		WinningChain: clipRunes(chain.String(), 3500),
		Pitfalls:     clipRunes(pitfalls.String(), 900),
	})
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// WordlistForChallenge builds the contextual wordlist of one challenge from the
// words of its title and the first label of its host names. Raw URLs and IP
// literals would only add noise entries.
func WordlistForChallenge(title string, endpoints []string, years []int) []string {
	return GenerateContextualWordlist(ChallengeEntities(title, endpoints), years)
}

var (
	reWord      = regexp.MustCompile(`[\p{L}\p{N}#@!$%^&*._+-]{3,40}`)
	reHasLetter = regexp.MustCompile(`\p{L}`)
)

var stopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "that": {}, "this": {},
	"http": {}, "https": {}, "www": {}, "com": {}, "html": {}, "php": {}, "index": {},
	"challenge": {}, "ctf": {},
}

func ChallengeEntities(title string, endpoints []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len([]rune(s)) < 3 {
			return
		}
		key := strings.ToLower(s)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	for _, ep := range endpoints {
		if u, err := url.Parse(ep); err == nil && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil {
			add(strings.Split(u.Hostname(), ".")[0])
		}
	}
	for _, w := range reWord.FindAllString(title, -1) {
		if _, stop := stopWords[strings.ToLower(w)]; stop {
			continue
		}
		// A bare number is not a password seed.
		if !reHasLetter.MatchString(w) {
			continue
		}
		// A dotted token is a host or a version: only its first label is a name.
		if strings.Contains(w, ".") {
			w = strings.SplitN(w, ".", 2)[0]
		}
		add(strings.Trim(w, ".-+_"))
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}
