package commander

import "github.com/llsforset/blacklance/internal/board"

// SecurityMode strictly enumerates the platform's two supported modes.
type SecurityMode string

const (
	ModeCTF     SecurityMode = "ctf"
	ModePentest SecurityMode = "pentest"
)

// ModePolicy encapsulates the only 4 behavioral differences between CTF batch
// mode and Pentest engagement mode so the core loop has zero ad-hoc branching.
type ModePolicy struct {
	Mode              SecurityMode
	MaxChallenges     int
	UsesTimeSlices    bool
	EnableTaskVault   bool
	RequireHITL       bool
	PentestSafeChecks bool
}

func PolicyFor(kind board.TaskKind, defaultMaxChal int) ModePolicy {
	if kind == board.TaskPentest {
		return ModePolicy{
			Mode:              ModePentest,
			MaxChallenges:     1,
			UsesTimeSlices:    false,
			EnableTaskVault:   true,
			RequireHITL:       true,
			PentestSafeChecks: true,
		}
	}
	if defaultMaxChal <= 0 {
		defaultMaxChal = 3
	}
	return ModePolicy{
		Mode:              ModeCTF,
		MaxChallenges:     defaultMaxChal,
		UsesTimeSlices:    true,
		EnableTaskVault:   false,
		RequireHITL:       false,
		PentestSafeChecks: false,
	}
}
