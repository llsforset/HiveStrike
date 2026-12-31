package commander

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/llm"
)

// CouncilPolicy controls when the 2-seat dialectic Council runs.
// Production default is CouncilAuto: zero triggers on smooth challenges,
// waking ONLY on prolonged stalls or cross-slice retries.
type CouncilPolicy string

const (
	CouncilAuto  CouncilPolicy = "auto"
	CouncilFirst CouncilPolicy = "first"
	CouncilOff   CouncilPolicy = "off"
)

const (
	SeatThesis     = "thesis_deepener"
	SeatAntithesis = "antithesis_challenger"
	councilTimeout = 45 * time.Second
)

type Completer interface {
	Complete(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error)
}

type CouncilAngle struct {
	Seat     string `json:"seat"`
	Target   string `json:"target"`
	Title    string `json:"title"`
	Approach string `json:"approach"`
}

// RunDialecticCouncil executes the slim 2-seat dialectic review (thesis_deepener
// vs antithesis_challenger), optionally across distinct model profiles, and
// injects 1-2 high-priority orthogonal `council_angle` signals directly into
// the shared Intel pool for autonomous Operators/Verifiers to claim.
func RunDialecticCouncil(
	ctx context.Context,
	completer Completer,
	b *board.Board,
	ch board.Challenge,
	profiles []string,
) []CouncilAngle {
	if completer == nil || b == nil {
		return nil
	}
	boardView, _ := b.RenderCompactBoard(ctx, ch.ID, time.Now())
	attemptsView := b.RenderAttemptsSection(ctx, ch.ID, 12)
	prompt := boardView + "\n" + attemptsView

	seats := []struct {
		name string
		role string
	}{
		{
			name: SeatThesis,
			role: "Deepen the highest-evidence partially verified lead: pinpoint the exact missing technical prerequisite (auth/CSRF/encoding/version quirk) and propose ONE decisive next check without repeating already recorded attempts.",
		},
		{
			name: SeatAntithesis,
			role: "Challenge the stalled dominant path as a potential blind alley: identify unverified assumptions, overlooked endpoints/ports/parsers, or cross-asset combinations from Vault to open ONE genuinely orthogonal attack angle.",
		},
	}

	cctx, cancel := context.WithTimeout(ctx, councilTimeout)
	defer cancel()

	var wg sync.WaitGroup
	results := make([]CouncilAngle, len(seats))
	for i, s := range seats {
		pinned := ""
		if len(profiles) > 0 {
			pinned = profiles[i%len(profiles)]
		}
		wg.Add(1)
		go func(idx int, seatName, seatRole, profileID string) {
			defer wg.Done()
			sys := fmt.Sprintf(`You are the %s seat of a 2-seat dialectic security council.
Goal: %s
Return ONLY one JSON object:
{"target":"host:port or path","title":"concise orthogonal lead title (<=80 chars)","approach":"2-4 concrete verification sentences"}
Never fabricate evidence or write flags.`, seatName, seatRole)
			resp, err := completer.Complete(cctx, llm.CompletionRequest{
				Tier:            "reason",
				PinnedProfileID: profileID,
				ChallengeID:     ch.ID,
				OperatorID:      "council:" + seatName,
				MaxTokens:       16384,
				Messages: []llm.Message{
					{Role: "system", Content: sys},
					{Role: "user", Content: prompt},
				},
			})
			if err != nil || resp == nil {
				return
			}
			raw := strings.TrimSpace(resp.Content)
			if a, z := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}'); a >= 0 && z > a {
				raw = raw[a : z+1]
			}
			var parsed CouncilAngle
			if json.Unmarshal([]byte(raw), &parsed) == nil && strings.TrimSpace(parsed.Title) != "" {
				parsed.Seat = seatName
				results[idx] = parsed
			}
		}(i, s.name, s.role, pinned)
	}
	wg.Wait()

	var injected []CouncilAngle
	for _, r := range results {
		if strings.TrimSpace(r.Title) == "" {
			continue
		}
		payload, _ := json.Marshal(map[string]string{
			"seat":     r.Seat,
			"approach": r.Approach,
		})
		_, _ = b.EmitSignal(ctx, board.Signal{
			ChallengeID:     ch.ID,
			Kind:            board.SigCouncilAngle,
			Target:          r.Target,
			Title:           fmt.Sprintf("[council:%s] %s", r.Seat, r.Title),
			PayloadJSON:     string(payload),
			PriorityBase:    3.5,
			CreatorOperator: "council:" + r.Seat,
			CreatedAt:       time.Now(),
		})
		injected = append(injected, r)
	}
	if len(injected) > 0 {
		var lines []string
		for _, a := range injected {
			lines = append(lines, fmt.Sprintf("- %s (%s): %s", a.Seat, a.Target, board.ClipRunes(a.Approach, 220)))
		}
		_, _ = b.PostMessage(ctx, board.ChatMessage{
			Channel:        ch.ID,
			AuthorOperator: "council",
			Kind:           board.MsgCouncil,
			Body:           "[COUNCIL DIALECTIC] Injected orthogonal Intel angles:\n" + strings.Join(lines, "\n"),
		})
	}
	return injected
}
