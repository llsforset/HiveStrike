package queen

import (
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
}

// ScoutWindow is the opening stretch of every challenge. It is measured in
// active seconds, so a challenge only leaves it once bees have actually run.
const ScoutWindow = 3 * time.Minute

// DecideStage maps active elapsed time to the next move. The scouts are the
// quick-screen channel for challenges that are waiting to be classified: a
// challenge that has never been started goes there, and so does one that is
// still inside its scout window without a classification. Once a scout has
// reported, the challenge leaves the channel at once instead of being scouted
// again until the window runs out. After that the ladder is driven by time
// alone, so a challenge always advances even when no scout ever reported.
func DecideStage(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64, reasonCap float64) StageDecision {
	classified := known(string(ch.Track), string(board.TrackUnknown)) && known(string(ch.Difficulty), string(board.DiffUnknown))
	if !classified && ((ch.Status == board.StatusPending && ch.FirstStartedAt == 0) || elapsed < ScoutWindow) {
		return StageDecision{Action: ActionScout, Tier: "fast", Note: "0-3m scout classify & sibling check"}
	}
	if elapsed < 10*time.Minute && (ch.Difficulty == board.DiffEasy || ch.Difficulty == board.DiffMedium) {
		return StageDecision{Action: ActionBlitz, Tier: "fast", Note: "3-10m Cairn bootstrap fast-path"}
	}
	if elapsed < 18*time.Minute {
		return StageDecision{Action: ActionSwarm, Tier: "code", Note: "10-18m stigmergy swarm fresh-eyes"}
	}
	parkAfter := 30*time.Minute + time.Duration(ch.BudgetBonusSec)*time.Second
	if elapsed < parkAfter {
		if easyQueueEmpty && reasonShare < reasonCap {
			return StageDecision{Action: ActionDualHetero, Tier: "reason", Note: "18-30m dual heterogeneous flagship escalation"}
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

func ShouldUnlockHint(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, deltaSolveProb float64, tokenPenaltyPts float64) bool {
	if ch.HintUnlocked || ch.HintCost <= 0 || ch.BasePoints <= 0 {
		return false
	}
	if elapsed < 18*time.Minute || !easyQueueEmpty {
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
	{board.TrackBinary, []string{"pwn", "binary", "elf", "逆向", "二进制", "栈溢出", "堆溢出", "shellcode", "rop", "ret2", "checksec", "libc", "格式化字符串", "format string", "use after free", "uaf", "stack overflow", "canary", "安卓", "android", "apk", "nc ", "pwntools"}},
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
