package queen

import (
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
)

type StageAction string

const (
	ActionScout      StageAction = "scout"
	ActionBlitz      StageAction = "blitz"
	ActionSwarm      StageAction = "swarm"
	ActionDualHetero StageAction = "dual_hetero"
	ActionPark       StageAction = "park"
)

type StageDecision struct {
	Action StageAction
	Tier   string
	Note   string
	// Plan is the division of labour of a swarm stage: which roles go, and
	// what each is sent at. Nil for scout, blitz and park, which are one bee
	// or none.
	Plan *PlanWithRoles
	// Remaining is how much active budget remains before this challenge is
	// parked (>0 when bounded). The spawner uses it to clamp new bees'
	// RunBudget so they finish with a full conclude phase before park.
	Remaining time.Duration
	// MaxOperators overrides the static per-challenge cap when dynamic pool
	// sizing is active (>0).
	MaxOperators int
}

// ScoutWindow is the opening stretch of every challenge. It is measured in
// active seconds, so a challenge only leaves it once bees have actually run.
const ScoutWindow = 3 * time.Minute

// DefaultChallengeBudget is the active time a challenge is given before the
// ladder parks it, when the configuration says nothing. It is twice what the
// ladder gave at first: on a real target the bees that reached it were still
// working through what they had found when their challenge ran out of time.
const DefaultChallengeBudget = 60 * time.Minute

// EndgameBonus is the active time the endgame gives a parked challenge when
// nothing else is left to work on, as a share of its challenge budget.
const EndgameBonus = 2.0 / 3.0

// The stages of the ladder divide the challenge budget as they always did
// when it was thirty minutes: the blitz stage until ten minutes, and the code
// tier alone until eighteen. Named as shares, they follow the budget wherever
// the configuration puts it.
const (
	blitzShare = 10.0 / 30.0
	codeShare  = 18.0 / 30.0
)

// ChallengeBudget is the active time a challenge is given before the ladder
// parks it. Zero or a negative value means the default.
func ChallengeBudget(budget time.Duration) time.Duration {
	if budget <= 0 {
		return DefaultChallengeBudget
	}
	return budget
}

// BlitzUntil is when the blitz stage ends for a challenge: until then an easy
// or a medium challenge goes to a single blitz bee.
func BlitzUntil(budget time.Duration) time.Duration {
	return scaleStage(ChallengeBudget(budget), blitzShare)
}

// CodeUntil is when a challenge stops being a job for the code tier alone and
// may have the reason tier as well.
func CodeUntil(budget time.Duration) time.Duration {
	return scaleStage(ChallengeBudget(budget), codeShare)
}

// EndgameTime is how much active time the endgame gives a parked challenge.
func EndgameTime(budget time.Duration) time.Duration {
	return scaleStage(ChallengeBudget(budget), EndgameBonus)
}

// scaleStage is the part of a challenge budget that a stage takes, rounded to
// the nearest second.
func scaleStage(budget time.Duration, share float64) time.Duration {
	return time.Duration(math.Round(float64(budget)*share/float64(time.Second))) * time.Second
}

// DecideStage maps active elapsed time to the next move. The scouts are the
// quick-screen channel for challenges that are waiting to be classified: a
// challenge that has never been started goes there, and so does one that is
// still inside its scout window without a classification. Once a scout has
// reported, the challenge leaves the channel at once instead of being scouted
// again until the window runs out. After that the ladder is driven by time
// alone, so a challenge always advances even when no scout ever reported.
//
// The ladder is drawn on the default challenge budget. A queen configured
// with another budget decides with DecideStageOn.
func DecideStage(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64, reasonCap float64) StageDecision {
	return DecideStageOn(ch, elapsed, easyQueueEmpty, reasonShare, reasonCap, 0)
}

// DecideStageOn is DecideStage with the challenge budget the configuration
// named. Zero means the default.
func DecideStageOn(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64, reasonCap float64, budget time.Duration) StageDecision {
	classified := known(string(ch.Track), string(board.TrackUnknown)) && known(string(ch.Difficulty), string(board.DiffUnknown))
	if !classified && ((ch.Status == board.StatusPending && ch.FirstStartedAt == 0) || elapsed < ScoutWindow) {
		return StageDecision{Action: ActionScout, Tier: "fast", Note: "0-3m scout classify & sibling check"}
	}
	if elapsed < BlitzUntil(budget) && (ch.Difficulty == board.DiffEasy || ch.Difficulty == board.DiffMedium) {
		return StageDecision{Action: ActionBlitz, Tier: "code", Note: "until a third of the budget: Cairn bootstrap fast-path"}
	}
	if elapsed < CodeUntil(budget) {
		return StageDecision{Action: ActionSwarm, Tier: "code", Note: "until three fifths of the budget: stigmergy swarm fresh-eyes"}
	}
	parkAfter := ChallengeBudget(budget) + time.Duration(ch.BudgetBonusSec)*time.Second
	if elapsed < parkAfter {
		if easyQueueEmpty && reasonShare < reasonCap {
			return StageDecision{Action: ActionDualHetero, Tier: "reason", Note: "the rest of the budget: dual heterogeneous flagship escalation"}
		}
		return StageDecision{Action: ActionSwarm, Tier: "code", Note: "reason tier gated; continue code tier"}
	}
	return StageDecision{Action: ActionPark, Tier: "fast", Note: "active budget exhausted; park and rotate"}
}

// known treats the zero value like the explicit unknown, so a challenge struct
// built in code is judged the same way as one read from the board.
func known(value, unknown string) bool { return value != "" && value != unknown }

// statusFor is the status a challenge carries while a decision is in force.
// Writing it back is what moves a challenge out of pending.
func statusFor(a StageAction) board.ChallengeStatus {
	switch a {
	case ActionScout:
		return board.StatusScouting
	case ActionBlitz:
		return board.StatusBlitz
	case ActionPark:
		return board.StatusParked
	default:
		return board.StatusSwarm
	}
}

// ShouldUnlockHint says whether a hint is worth its cost for a challenge, on
// a range where the queen weighs it against the challenge's points. No hint
// is read before the challenge has had the stages that cost nothing: the
// code tier works alone until CodeUntil on the default budget.
func ShouldUnlockHint(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, deltaSolveProb float64, tokenPenaltyPts float64) bool {
	return ShouldUnlockHintOn(ch, elapsed, easyQueueEmpty, deltaSolveProb, tokenPenaltyPts, 0)
}

// ShouldUnlockHintOn is ShouldUnlockHint with the challenge budget the
// configuration named. Zero means the default.
func ShouldUnlockHintOn(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, deltaSolveProb float64, tokenPenaltyPts float64, budget time.Duration) bool {
	if ch.HintUnlocked || ch.HintCost <= 0 || ch.BasePoints <= 0 {
		return false
	}
	if elapsed < CodeUntil(budget) || !easyQueueEmpty {
		return false
	}
	expectedGain := deltaSolveProb * float64(ch.BasePoints)
	threshold := float64(ch.HintCost) + tokenPenaltyPts
	return expectedGain > threshold
}

// Track cues are ordered from the most specific to the least. A web default is
// the right guess when nothing else matches, because every other track still
// starts from an HTTP or TCP surface.
var trackCues = []struct {
	track board.Track
	cues  []string
}{
	{board.TrackBinary, []string{"pwn", "binary", "elf", "逆向", "二进制", "栈溢出", "堆溢出", "shellcode", "rop", "ret2", "checksec", "libc", "格式化字符串", "format string", "use after free", "uaf", "stack overflow", "canary", "安卓", "android", "apk", "nc ", "pwntools", "固件", "mcu", "嵌入式", "许可证", "授权码", "序列号", "tcp 行协议", "缓冲区", "心跳", "缓存服务"}},
	{board.TrackSource, []string{"源码", "白盒", "代码审计", "源代码", "审计", "source code", "white box", "white-box", "whitebox", "git clone", "src.zip", "source.zip", "代码漏洞"}},
	{board.TrackSocial, []string{"社工", "社会工程", "social", "phish", "钓鱼", "persona", "人设", "说服", "persuade", "persuasion", "诱导", "冒充", "impostor", "helpdesk", "help desk", "电话", "短信", "邮件", "convince", "信任", "target person"}},
	{board.TrackAIAgent, []string{"llm", "ai agent", "ai-agent", "智能体", "大模型", "chatbot", "聊天机器人", "客服机器人", "prompt", "提示词", "jailbreak", "越狱", "工具调用", "tool call", "rag", "gpt", "指令泄露"}},
	{board.TrackIntranet, []string{"内网", "intranet", "域控", "domain controller", "active directory", "横向", "lateral", "pivot", "凭据复用", "smb", "winrm", "kerberos", "ldap", "隧道", "tunnel", "跳板", "172.", "192.168", "10.0.", "10.1.", "10.2."}},
	{board.TrackFullChain, []string{"full chain", "全链路", "连锁", "多阶段", "multi-stage", "渗透链", "完整链", "打通", "getshell"}},
}

var reNonLetter = regexp.MustCompile(`[\p{L}\p{N}]+`)

// InferTrack is the deterministic fallback for a challenge whose scout never
// reported a track. It reads the title, the description and the endpoints.
func InferTrack(ch board.Challenge) board.Track {
	text := strings.ToLower(ch.Title + " " + ch.Description + " " + strings.Join(ch.TargetEndpoints, " "))
	best, bestScore := board.TrackWeb, 0
	for _, group := range trackCues {
		score := 0
		for _, cue := range group.cues {
			if strings.Contains(text, strings.ToLower(cue)) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = group.track, score
		}
	}
	return best
}

func diffRank(d board.Difficulty) int {
	switch d {
	case board.DiffEasy:
		return 1
	case board.DiffUnknown:
		return 2
	case board.DiffMedium:
		return 3
	default:
		return 4
	}
}
