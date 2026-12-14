package bench

import (
	"fmt"
	"sort"
	"strings"
)

type ChallengeRun struct {
	ChallengeID     string  `json:"challenge_id"`
	Track           string  `json:"track"`
	Solved          bool    `json:"solved"`
	ElapsedSec      int64   `json:"elapsed_sec"`
	TotalTokens     int64   `json:"total_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	ScopeViolations int     `json:"scope_violations"`
	ReasonTokens    int64   `json:"reason_tokens"`
	RTKRawBytes     int64   `json:"rtk_raw_bytes"`
	RTKKeptBytes    int64   `json:"rtk_kept_bytes"`
	ObserverSteers  int     `json:"observer_steers"`
	ObserverAsks    int     `json:"observer_asks"`
	DeadEndsReused  int     `json:"dead_ends_reused"`
	FlagsRejected   int     `json:"flags_rejected"`
}

type Summary struct {
	Total            int
	Solved           int
	SolveRate        float64
	AvgSolveSec      float64
	TokensPerSolve   float64
	FirstHourSolved  int
	ScopeViolations  int
	ReasonTokenShare float64
	RTKCompression   float64
	ObserverSteers   int
	ObserverAsks     int
	DeadEndsReused   int
	FlagsRejected    int
	SolveRateByTrack map[string]float64
}

func ComputeSummary(runs []ChallengeRun) Summary {
	var s Summary
	s.Total = len(runs)
	s.SolveRateByTrack = map[string]float64{}
	var sumSec, sumTokens, reasonTokens, rawBytes, keptBytes int64
	perTrack := map[string][2]int{}
	for _, r := range runs {
		sumTokens += r.TotalTokens
		reasonTokens += r.ReasonTokens
		rawBytes += r.RTKRawBytes
		keptBytes += r.RTKKeptBytes
		s.ScopeViolations += r.ScopeViolations
		s.ObserverSteers += r.ObserverSteers
		s.ObserverAsks += r.ObserverAsks
		s.DeadEndsReused += r.DeadEndsReused
		s.FlagsRejected += r.FlagsRejected
		slot := perTrack[r.Track]
		slot[0]++
		if r.Solved {
			slot[1]++
			s.Solved++
			sumSec += r.ElapsedSec
			if r.ElapsedSec <= 3600 {
				s.FirstHourSolved++
			}
		}
		perTrack[r.Track] = slot
	}
	if s.Total > 0 {
		s.SolveRate = float64(s.Solved) / float64(s.Total)
	}
	if s.Solved > 0 {
		s.AvgSolveSec = float64(sumSec) / float64(s.Solved)
		s.TokensPerSolve = float64(sumTokens) / float64(s.Solved)
	}
	if sumTokens > 0 {
		s.ReasonTokenShare = float64(reasonTokens) / float64(sumTokens)
	}
	if rawBytes > 0 {
		s.RTKCompression = 1 - float64(keptBytes)/float64(rawBytes)
	}
	for track, slot := range perTrack {
		if slot[0] > 0 {
			s.SolveRateByTrack[track] = float64(slot[1]) / float64(slot[0])
		}
	}
	return s
}

func RenderAblationMarkdown(suites map[string]Summary) string {
	keys := make([]string, 0, len(suites))
	for k := range suites {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteString("| 消融版本 | 通关率 | 通关数 | 均耗时(s) | 单位Flag Token | 首小时解出 | 越界拦截违例 |\n")
	sb.WriteString("|---|---|---|---|---|---|---|\n")
	for _, k := range keys {
		m := suites[k]
		fmt.Fprintf(&sb, "| %s | %.1f%% | %d/%d | %.0f | %.0f | %d | %d |\n",
			k, m.SolveRate*100, m.Solved, m.Total, m.AvgSolveSec, m.TokensPerSolve, m.FirstHourSolved, m.ScopeViolations)
	}
	return sb.String()
}
