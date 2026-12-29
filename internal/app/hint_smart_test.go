package app

import (
	"testing"
	"time"
)

func smartHintReady(n SmartHintNeed) bool {
	ok, _ := SmartHintDecision(n)
	return ok
}

func TestSmartHintReadyEnforcesAllFourTightGates(t *testing.T) {
	base := SmartHintNeed{
		ChallengeBudget:         24 * time.Minute,
		ActiveElapsed:           26 * time.Minute,
		StagnantSpecialistWaves: 2,
	}
	if !smartHintReady(base) {
		t.Fatal("26m Easy/Medium challenge after Pass 1 with 2 stagnant waves and 0 breakthroughs should unlock hint")
	}

	// Gate 1: Pass-1 zero-hint sweep blocks while untouched challenges remain.
	g1 := base
	g1.HasUntouchedPending = true
	if smartHintReady(g1) {
		t.Fatal("Gate 1 failed: must never unlock hints during Pass 1 while untouched challenges are pending")
	}

	// Gate 2: Hard / Multi-Flag challenges require >=40m free grind (35m must be refused).
	g2 := base
	g2.IsHardOrMultiFlag = true
	g2.ActiveElapsed = 35 * time.Minute
	if smartHintReady(g2) {
		t.Fatal("Gate 2 failed: 35m Hard/Multi-Flag challenge must NOT unlock hint before 40m free grind floor")
	}
	g2.ActiveElapsed = 41 * time.Minute
	if !smartHintReady(g2) {
		t.Fatal("Gate 2 failed: 41m stagnant Hard/Multi-Flag challenge should pass 40m floor")
	}

	// Gate 3a: Progress Veto blocks when a breakthrough fact landed within last 15m.
	g3a := g2
	g3a.HasBreakthrough = true
	g3a.SinceLastBreakthrough = 9 * time.Minute
	if smartHintReady(g3a) {
		t.Fatal("Gate 3a failed: recent breakthrough (<15m) must veto paid hint unlock")
	}

	// Gate 3b: Progress Veto blocks if the latest completed wave produced a breakthrough.
	g3b := g2
	g3b.HasBreakthrough = true
	g3b.SinceLastBreakthrough = 20 * time.Minute
	g3b.LastWaveHadBreakthrough = true
	if smartHintReady(g3b) {
		t.Fatal("Gate 3b failed: breakthrough in latest wave must veto paid hint unlock")
	}

	// Gate 4: Must have >=2 stagnant specialist waves (1 wave is not enough).
	g4 := g2
	g4.StagnantSpecialistWaves = 1
	if smartHintReady(g4) {
		t.Fatal("Gate 4 failed: 1 specialist wave is insufficient; require >=2 stagnant specialist waves")
	}

	// Multi-flag stuck after an old Flag-1 breakthrough (>15m ago + 2 stagnant waves) is approved.
	multiStuck := g2
	multiStuck.HasBreakthrough = true
	multiStuck.SinceLastBreakthrough = 22 * time.Minute
	multiStuck.StagnantSpecialistWaves = 2
	if !smartHintReady(multiStuck) {
		t.Fatal("Multi-flag challenge stuck 22m after Flag 1 with 2 stagnant waves should unlock hint")
	}

	// 4-tier rotation alignment (Round 1 = 15m, Round 2 = 30m -> 45m):
	// ChallengeBudget=15m must preserve the strict 24m (Easy/Med) and 40m (Hard) free grind floors.
	if got := SmartHintFloor(15*time.Minute, false); got != 24*time.Minute {
		t.Fatalf("SmartHintFloor(15m, easy/med) = %s, want 24m", got)
	}
	if got := SmartHintFloor(15*time.Minute, true); got != 40*time.Minute {
		t.Fatalf("SmartHintFloor(15m, hard/multi) = %s, want 40m", got)
	}
	if got := SmartHintVetoWindow(15 * time.Minute); got != 15*time.Minute {
		t.Fatalf("SmartHintVetoWindow(15m) = %s, want 15m", got)
	}

	// SmartHintDecision returns clear diagnostic reason strings for every gate.
	if ok, reason := SmartHintDecision(g1); ok || reason != "pass1_untouched_pending" {
		t.Fatalf("Gate 1 decision = (%v, %q), want (false, pass1_untouched_pending)", ok, reason)
	}
	if ok, reason := SmartHintDecision(g2); !ok || reason != "ready" {
		t.Fatalf("Ready decision = (%v, %q), want (true, ready)", ok, reason)
	}
	g2Early := base
	g2Early.IsHardOrMultiFlag = true
	g2Early.ActiveElapsed = 35 * time.Minute
	if ok, reason := SmartHintDecision(g2Early); ok || reason == "" {
		t.Fatalf("Early hard decision = (%v, %q), want false with elapsed reason", ok, reason)
	}
	if ok, reason := SmartHintDecision(g3a); ok || reason == "" {
		t.Fatalf("Recent breakthrough decision = (%v, %q), want false with reason", ok, reason)
	}
	if ok, reason := SmartHintDecision(g3b); ok || reason != "last_wave_had_breakthrough" {
		t.Fatalf("Last-wave breakthrough decision = (%v, %q), want (false, last_wave_had_breakthrough)", ok, reason)
	}
	if ok, reason := SmartHintDecision(g4); ok || reason == "" {
		t.Fatalf("Stagnant wave decision = (%v, %q), want false with reason", ok, reason)
	}
}
