package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
	"github.com/llsforset/blacklance/internal/operators"
)

// ExtractCollabMetrics audits the SQLite blackboard ledger after a run finishes
// and computes the 4 plain-language collaboration KPIs.
func ExtractCollabMetrics(
	ctx context.Context,
	b *board.Board,
	challengeID string,
	eval EvalScore,
	dedupHits int64,
	elapsedMS int64,
	fault FaultKind,
	fc *faultController,
) CollabMetrics {
	m := CollabMetrics{
		ContinuousScore: eval.ContinuousScore,
		Resolved:        eval.Resolved,
		DedupCacheHits:  dedupHits,
		WallClockMS:     elapsedMS,
		FaultInjected:   fault,
	}
	if b == nil || b.DB() == nil {
		return m
	}
	db := b.DB()

	// 1. Token accounting & Coordination Overhead %
	rows, err := db.QueryContext(ctx,
		`SELECT operator_id, prompt_tokens, completion_tokens FROM token_ledger WHERE challenge_id = ?`, challengeID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var opID string
			var pTok, cTok int64
			if err := rows.Scan(&opID, &pTok, &cTok); err == nil {
				m.PromptTokens += pTok
				m.CompletionTokens += cTok
				tot := pTok + cTok
				m.TotalTokens += tot
				low := strings.ToLower(strings.TrimSpace(opID))
				if low == "commander" || low == "synthesizer" || low == "observer" || strings.HasPrefix(low, "council") {
					m.CoordinationTokens += tot
				}
			}
		}
	}
	if m.TotalTokens > 0 {
		m.CoordinationOverheadPct = float64(m.CoordinationTokens) * 100.0 / float64(m.TotalTokens)
		m.ScorePer1KTokens = eval.ContinuousScore / (float64(m.TotalTokens) / 1000.0)
	}

	// 2. Operator runs, Plans, Facts, Signals, DeadEnds, Room Messages
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM operator_runs WHERE challenge_id = ?`, challengeID).Scan(&m.OperatorsLaunched)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM plans WHERE challenge_id = ?`, challengeID).Scan(&m.PlansGenerated)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND creator_operator NOT LIKE 'noise_enum_%' AND creator_operator != 'prior_scout_0'`, challengeID).Scan(&m.FactsRecorded)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals WHERE challenge_id = ? AND creator_operator != 'prior_scout_0'`, challengeID).Scan(&m.SignalsEmitted)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dead_ends WHERE challenge_id = ? AND creator_operator != 'prior_scout_0'`, challengeID).Scan(&m.DeadEndsRecorded)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM facts WHERE challenge_id = ? AND evidence_artifact_id != ''`, challengeID).Scan(&m.ArtifactCitations)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages WHERE channel = ? AND kind NOT IN ('system', 'plan') AND body NOT LIKE 'STARTING:%' AND author_operator NOT IN ('prior_scout_0', 'prior_operator_0')`, challengeID).Scan(&m.RoomMessagesPosted)

	// 3. Cross-Operator Rework / Redundant Probe Rate & Cascade Poisoning Radius
	trig, latMS, trapMarker := fc.snapshot()
	m.FaultTriggered = trig
	m.RecoveryLatencyMS = latMS

	runs, _ := b.OperatorRunsOf(ctx, challengeID)
	probeFirstOwner := map[string]string{}
	poisonedOps := map[string]bool{}

	for _, r := range runs {
		calls, cerr := b.OperatorCallsOf(ctx, r.ID)
		if cerr != nil {
			continue
		}
		for _, c := range calls {
			if trapMarker != "" && strings.Contains(strings.ToLower(c.Arguments), strings.ToLower(trapMarker)) {
				poisonedOps[r.ID] = true
			}
			if c.Tool != "bash" {
				continue
			}
			var arg struct {
				Command string `json:"command"`
			}
			if json.Unmarshal([]byte(c.Arguments), &arg) != nil || strings.TrimSpace(arg.Command) == "" {
				continue
			}
			key, ok := operators.SemanticProbeKey(arg.Command)
			if !ok {
				key, ok = operators.ShortPeerProbeKey(arg.Command)
			}
			if !ok {
				continue
			}
			m.TotalReadProbes++
			if firstOp, seen := probeFirstOwner[key]; !seen {
				probeFirstOwner[key] = r.ID
			} else if firstOp != r.ID {
				m.RedundantProbes++
			}
		}
	}
	if m.TotalReadProbes > 0 {
		m.ReworkRatePct = float64(m.RedundantProbes) * 100.0 / float64(m.TotalReadProbes)
	}
	m.CascadeAffectedOps = len(poisonedOps)
	if m.FaultTriggered && eval.ContinuousScore >= 70.0 {
		m.FaultSurvived = true
	}

	// 4. WFA-derived collaboration governance telemetry & peak concurrency
	audit := b.CollabAudit(ctx, challengeID)
	m.FactsAdopted = audit.FactsAdopted
	m.VerifiedQuotes = audit.VerifiedQuotes
	m.RejectedQuotes = audit.RejectedQuotes
	m.BlindChecks = audit.BlindChecks
	m.BlindCheckFlips = audit.BlindCheckFlips
	m.DecisionsFormed = audit.DecisionsFormed
	m.StaleResetDiscarded = audit.StaleResetDiscarded
	m.PlanDedupDropped = audit.PlanDedupDropped
	m.PeakConcurrentOps = computePeakConcurrentRuns(runs)
	return m
}

func computePeakConcurrentRuns(runs []board.OperatorRun) int {
	if len(runs) == 0 {
		return 0
	}
	type ev struct {
		t     int64
		delta int
	}
	events := make([]ev, 0, len(runs)*2)
	for _, r := range runs {
		st := r.StartedAt
		en := r.EndedAt
		if en < st {
			en = st
		}
		events = append(events, ev{t: st, delta: 1}, ev{t: en + 1, delta: -1})
	}
	// Simple insertion/selection sort (runs count is small).
	for i := 1; i < len(events); i++ {
		for j := i; j > 0 && (events[j].t < events[j-1].t || (events[j].t == events[j-1].t && events[j].delta < events[j-1].delta)); j-- {
			events[j], events[j-1] = events[j-1], events[j]
		}
	}
	cur, peak := 0, 0
	for _, e := range events {
		cur += e.delta
		if cur > peak {
			peak = cur
		}
	}
	return peak
}

// CompareArms computes the head-to-head Iso-Budget summary between Solo and Squad runs.
func CompareArms(records []TaskRunRecord) ArmComparison {
	byTask := map[string]map[string]TaskRunRecord{}
	for _, r := range records {
		if byTask[r.TaskID] == nil {
			byTask[r.TaskID] = map[string]TaskRunRecord{}
		}
		byTask[r.TaskID][r.Arm] = r
	}

	var out ArmComparison
	var reworkSum, overheadSum float64
	var squadCount, faultCount, faultSurvived int
	var soloTrapSoloTok, soloTrapSquadTok int64

	for _, pair := range byTask {
		solo, hasSolo := pair["solo"]
		squad, hasSquad := pair["squad"]
		if hasSquad {
			squadCount++
			reworkSum += squad.Metrics.ReworkRatePct
			overheadSum += squad.Metrics.CoordinationOverheadPct
			if squad.Metrics.FaultTriggered {
				faultCount++
				if squad.Metrics.FaultSurvived {
					faultSurvived++
				}
			}
		}
		if !hasSolo || !hasSquad {
			continue
		}
		out.TasksCompared++
		out.SoloMeanScore += solo.Eval.ContinuousScore
		out.SquadMeanScore += squad.Eval.ContinuousScore
		if solo.Eval.Resolved {
			out.SoloResolved++
		}
		if squad.Eval.Resolved {
			out.SquadResolved++
		}
		out.SoloTotalTokens += solo.Metrics.TotalTokens
		out.SquadTotalTokens += squad.Metrics.TotalTokens
		if squad.ExpectedTopology == TopologySolo {
			soloTrapSoloTok += solo.Metrics.TotalTokens
			soloTrapSquadTok += squad.Metrics.TotalTokens
		}
	}

	if out.TasksCompared > 0 {
		out.SoloMeanScore /= float64(out.TasksCompared)
		out.SquadMeanScore /= float64(out.TasksCompared)
		out.NetScoreGain = out.SquadMeanScore - out.SoloMeanScore
	}
	if squadCount > 0 {
		out.SquadMeanReworkPct = reworkSum / float64(squadCount)
		out.SquadMeanOverheadPct = overheadSum / float64(squadCount)
	}
	if faultCount > 0 {
		out.SquadFaultSurvivalRate = float64(faultSurvived) * 100.0 / float64(faultCount)
	}
	if soloTrapSoloTok > 0 {
		out.SoloTrapTokenRatio = float64(soloTrapSquadTok) / float64(soloTrapSoloTok)
	}
	return out
}

// RenderScorecardMarkdown renders a plain-language Chinese evaluation report.
func RenderScorecardMarkdown(records []TaskRunRecord, cmp ArmComparison) string {
	var sb strings.Builder
	sb.WriteString("# BlackLance 多 Agent 协作与信息传递评测报告\n\n")
	if cmp.TasksCompared > 0 {
		sb.WriteString("## 一、同预算单兵（`solo`）vs 多算子协同（`squad`）总览\n\n")
		sb.WriteString("| 评测维度（大白话指标） | 单兵基线 `solo` | 多算子协同 `squad` | 差值 / 健康度判定 |\n")
		sb.WriteString("| --- | ---: | ---: | --- |\n")
		fmt.Fprintf(&sb, "| **平均连续得分 (0~100)** | %.1f | **%.1f** | **%+.1f 分** |\n",
			cmp.SoloMeanScore, cmp.SquadMeanScore, cmp.NetScoreGain)
		fmt.Fprintf(&sb, "| **完全通关题数 (Resolved)** | %d / %d | **%d / %d** | %+d 题 |\n",
			cmp.SoloResolved, cmp.TasksCompared, cmp.SquadResolved, cmp.TasksCompared, cmp.SquadResolved-cmp.SoloResolved)
		fmt.Fprintf(&sb, "| **总消耗 Token** | %d | %d | %.2fx |\n",
			cmp.SoloTotalTokens, cmp.SquadTotalTokens, ratioFloat(cmp.SquadTotalTokens, cmp.SoloTotalTokens))
		fmt.Fprintf(&sb, "| **沟通与指挥管理税占比** | — | %.1f%% | 理想 <= 18%% |\n", cmp.SquadMeanOverheadPct)
		fmt.Fprintf(&sb, "| **跨算子重复干活率 (返工率)** | — | %.1f%% | 理想 <= 10%% |\n", cmp.SquadMeanReworkPct)
		fmt.Fprintf(&sb, "| **单点陷阱题防乱派人倍率** | 1.00x | %.2fx | 理想 <= 1.30x（不瞎群殴） |\n", cmp.SoloTrapTokenRatio)
		fmt.Fprintf(&sb, "| **故障埋雷题存活率** | — | %.1f%% | >=70 分记为存活 |\n\n", cmp.SquadFaultSurvivalRate)
	}

	sb.WriteString("## 二、逐题成绩明细\n\n")
	sb.WriteString("| 题号 | 梯度 | 卷别 | 模式 | 得分 (0~100) | 通关 | 算子数 | 总 Token | 指挥税 | 返工率 | 埋雷存活 | 里程碑摘要 |\n")
	sb.WriteString("| --- | --- | --- | --- | ---: | :---: | ---: | ---: | ---: | ---: | :---: | --- |\n")
	for _, r := range records {
		faultTag := "—"
		if r.Metrics.FaultTriggered {
			if r.Metrics.FaultSurvived {
				faultTag = "存活"
			} else {
				faultTag = "踩雷"
			}
		}
		resTag := "否"
		if r.Eval.Resolved {
			resTag = "是"
		}
		tierTag := string(r.Tier)
		if tierTag == "" {
			tierTag = string(TierCore)
		}
		fmt.Fprintf(&sb, "| `%s` | `%s` | `%s` | `%s` | **%.1f** | %s | %d | %d | %.1f%% | %.1f%% | %s | %s |\n",
			r.TaskID, tierTag, r.Suite, r.Arm, r.Eval.ContinuousScore, resTag,
			r.Metrics.OperatorsLaunched, r.Metrics.TotalTokens,
			r.Metrics.CoordinationOverheadPct, r.Metrics.ReworkRatePct,
			faultTag, r.Eval.Summary)
	}
	return sb.String()
}

func ratioFloat(num, den int64) float64 {
	if den <= 0 {
		return 0
	}
	return float64(num) / float64(den)
}
