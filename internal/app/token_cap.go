package app

import (
	"context"

	"github.com/llsforset/blacklance/internal/board"
)

// The token caps are insurance and not a budget to aim at. They are set wide
// (config.DefaultChallengeTokenCap and DefaultRunTokenCap say why) and are
// looked at once a tick, before the commander decides. What they stop:
//
//   - a challenge that spent challenge_token_cap in this run has its operators
//     stopped and is parked, and the log and the report say so;
//   - a run that spent run_token_cap ends there, as it does on its time.
//
// The commander's endgame takes a parked challenge out of the park when nothing
// else is left, and the management page lets the operator ask for a operator on
// one. Neither gives a challenge back its tokens: the check runs every tick,
// so a challenge over its cap is parked again before a operator is sent. A
// challenge the operator took out of the park by hand is left to them: it is
// skipped for the rest of the run, and the run cap still holds.

// capNote is what one challenge spent against the cap it was given.
type capNote struct {
	ChallengeID string
	Spent       int64
	Cap         int64
}

// capState is what the caps did in this run. It is kept on the engine and not
// on the board: the figure is counted since the floor the engine took when it
// was wired, which is where this run begins in the ledger.
type capState struct {
	// runEnded is set when the run reached run_token_cap. The run loop ends
	// on it.
	runEnded bool
	// spent is every challenge the caps parked, once each.
	spent []capNote
	// warned tracks challenges that already received an 80% soft-cap wrap-up steer.
	warned map[string]bool
	// released is a challenge the operator took out of the park after the
	// caps parked it. Its operators are not stopped for the cap again.
	released map[string]bool
}

// holdTokenCaps parks every challenge that spent its tokens in this run, and
// marks the run as ended when it spent its own. It answers the error of the
// board; a cap that is reached is not an error.
func (a *App) holdTokenCaps(ctx context.Context) error {
	// A cap that was left out is no cap. Load fills the defaults; a
	// configuration built without it, as the rehearsals are, holds a zero,
	// and a zero read as a cap ended the run on its first tick with nothing
	// spent.
	if a.cfg.RunTokenCap <= 0 && a.cfg.ChallengeTokenCap <= 0 {
		return nil
	}
	total, _, err := a.board.TokenTotalsAfter(ctx, a.floor.Token)
	if err != nil {
		return err
	}
	if a.cfg.RunTokenCap > 0 && total.Tokens >= a.cfg.RunTokenCap && !a.caps.runEnded {
		a.caps.runEnded = true
		a.logf("[blacklance] the run reached run_token_cap: %d tokens of %d, the run ends here", total.Tokens, a.cfg.RunTokenCap)
	}
	if a.cfg.ChallengeTokenCap <= 0 || a.caps.runEnded {
		return nil
	}
	challenges, err := a.board.ListChallenges(ctx)
	if err != nil {
		return err
	}
	for _, c := range challenges {
		if c.Status == board.StatusSolved || c.Status == board.StatusParked || a.caps.released[c.ID] {
			continue
		}
		spent, err := a.board.ChallengeTokensAfter(ctx, c.ID, a.floor.Token)
		if err != nil {
			return err
		}
		if spent.Tokens < a.cfg.ChallengeTokenCap {
			if spent.Tokens >= a.cfg.ChallengeTokenCap*80/100 && !a.caps.warned[c.ID] {
				if a.caps.warned == nil {
					a.caps.warned = map[string]bool{}
				}
				a.caps.warned[c.ID] = true
				if steerer, ok := any(a.spawner).(interface {
					SteerChallenge(challengeID, msg string) int
				}); ok {
					steerer.SteerChallenge(c.ID, "[URGENT TOKEN BUDGET ALERT — 80% OF CHALLENGE CAP SPENT] Stop exploratory reading immediately! Execute any remaining verified CLI/file deliverable writes, submit_flag, or record_finding calls RIGHT NOW and emit your final JSON within 1-2 turns before the challenge is hard-parked.")
				}
			}
			continue
		}
		if err := a.board.SetStatus(ctx, c.ID, board.StatusParked); err != nil {
			return err
		}
		if a.commander != nil {
			a.commander.SetCapped(c.ID, true)
		}
		a.spawner.CancelChallenge(c.ID)
		if a.coord != nil {
			_ = a.coord.Release(ctx, c.ID)
		}
		a.logf("[blacklance] %s spent %d tokens, the challenge_token_cap: its operators are stopped and it is parked", c.ID, spent.Tokens)
		a.caps.spent = append(a.caps.spent, capNote{ChallengeID: c.ID, Spent: spent.Tokens, Cap: a.cfg.ChallengeTokenCap})
	}
	return nil
}

// runCapped says whether the run reached run_token_cap.
func (a *App) runCapped() bool { return a.caps.runEnded }

// releaseCap is the operator's word for a challenge the caps parked: its operators
// are not stopped for the challenge cap again in this run. The run cap still
// holds for the whole run.
func (a *App) releaseCap(challengeID string) {
	if a.caps.released == nil {
		a.caps.released = map[string]bool{}
	}
	a.caps.released[challengeID] = true
	if a.commander != nil {
		a.commander.SetCapped(challengeID, false)
	}
}
