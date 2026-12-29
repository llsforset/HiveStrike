package commander

import (
	"math"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

type StageAction string

const (
	ActionScout      StageAction = "scout"
	ActionBlitz      StageAction = "blitz"
	ActionSquad      StageAction = "squad"
	ActionDualHetero StageAction = "dual_hetero"
	ActionPark       StageAction = "park"
)

type StageDecision struct {
	Action StageAction
	Tier   string
	Note   string
	// Plan is the division of labour of a squad stage: which roles go, and
	// what each is sent at. Nil for scout, blitz and park, which are one operator
	// or none.
	Plan *PlanWithRoles
	// Remaining is how much active budget remains before this challenge is
	// parked (>0 when bounded). The spawner uses it to clamp new operators'
	// RunBudget so they finish with a full conclude phase before park.
	Remaining time.Duration
	// StageRemaining bounds how long the current sub-stage (such as Blitz) may
	// run before handing off to the next stage on the ladder.
	StageRemaining time.Duration
	// MaxOperators overrides the static per-challenge cap when dynamic pool
	// sizing is active (>0).
	MaxOperators int
	// Phase names the semantic work phase for non-CTF mission packs
	// (e.g. "explore", "execute", "verify", "mapping", "wide_hunt", "verify_chain", "closure").
	// Empty for CTF runs.
	Phase string
	// Round tracks the orthogonal escalation/revision round (1-indexed).
	Round int
}

// ScoutWindow is the opening stretch of every challenge. It is measured in
// active seconds, so a challenge only leaves it once operators have actually run.
const ScoutWindow = 2 * time.Minute

// DefaultChallengeBudget is the active time a challenge is given before the
// ladder parks it, when the configuration says nothing. It is twice what the
// ladder gave at first: on a real target the operators that reached it were still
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
// or a medium challenge goes to a single blitz operator.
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

// RoundVisitBudget computes the 4-tier escalating rotation slice for visit
// `round` (1-indexed: Round 1 = initial visit, Round 2 = first re-entry,
// Round 3 = deep crack, Round 4+ = repeating review slices without a lifetime
// cap):
//   - Standard baseBudget >= 15m (e.g. 15m TSecBench/WFA):
//       Round 1 = baseBudget (15m), Round 2 = 30m, Round 3 = 60m, Round 4+ = 20m
//   - Short baseBudget < 15m (fast tests / tight benchmarks):
//       scales proportionally using exact 1 : 2 : 4 : 4/3 ratios, clamped to
//       the [min(3m, base), 20m/30m/60m] bounds.
func RoundVisitBudget(round int, baseBudget time.Duration) time.Duration {
	base := ChallengeBudget(baseBudget)
	switch {
	case round <= 1:
		return base
	case round == 2:
		if d := base * 2; d < 30*time.Minute {
			return d
		}
		return 30 * time.Minute
	case round == 3:
		if d := base * 4; d < 60*time.Minute {
			return d
		}
		return 60 * time.Minute
	default:
		review := scaleStage(base, 4.0/3.0)
		if review > 20*time.Minute {
			review = 20 * time.Minute
		}
		floor := 3 * time.Minute
		if base < floor {
			floor = base
		}
		if review < floor {
			review = floor
		}
		return review
	}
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
// The ladder is drawn on the default challenge budget. A commander configured
// with another budget decides with DecideStageOn.
func DecideStage(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64, reasonCap float64) StageDecision {
	return DecideStageOn(ch, elapsed, easyQueueEmpty, reasonShare, reasonCap, 0)
}

// DecideStageOn is DecideStage with the challenge budget the configuration
// named. Zero means the default.
func DecideStageOn(ch board.Challenge, elapsed time.Duration, easyQueueEmpty bool, reasonShare float64, reasonCap float64, budget time.Duration) StageDecision {
	classified := known(string(ch.Track), string(board.TrackUnknown)) && known(string(ch.Difficulty), string(board.DiffUnknown))
	if !classified && ((ch.Status == board.StatusPending && ch.FirstStartedAt == 0) || elapsed < ScoutWindow) {
		return StageDecision{Action: ActionScout, Tier: "fast", Note: "0-2m scout classify & sibling check"}
	}
	if elapsed < BlitzUntil(budget) && (ch.Difficulty == board.DiffEasy || ch.Difficulty == board.DiffMedium) {
		return StageDecision{Action: ActionBlitz, Tier: "code", Note: "until a third of the budget: Cairn bootstrap fast-path"}
	}
	if elapsed < CodeUntil(budget) {
		return StageDecision{Action: ActionSquad, Tier: "code", Note: "until three fifths of the budget: boardsync squad fresh-eyes"}
	}
	parkAfter := ChallengeBudget(budget) + time.Duration(ch.BudgetBonusSec)*time.Second
	if elapsed < parkAfter {
		if easyQueueEmpty && reasonShare < reasonCap {
			return StageDecision{Action: ActionDualHetero, Tier: "reason", Note: "the rest of the budget: dual heterogeneous flagship escalation"}
		}
		return StageDecision{Action: ActionSquad, Tier: "code", Note: "reason tier gated; continue code tier"}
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
		return board.StatusSquad
	}
}

// ShouldUnlockHint says whether a hint is worth its cost for a challenge, on
// a range where the commander weighs it against the challenge's points. No hint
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
	{board.TrackBinary, []string{"pwn", "binary", "elf", "逆向", "二进制", "栈溢出", "堆溢出", "shellcode", "rop", "ret2", "checksec", "libc", "格式化字符串", "format string", "use after free", "uaf", "stack overflow", "canary", "安卓", "android", "apk", "nc", "pwntools", "固件", "mcu", "嵌入式", "许可证", "授权码", "序列号", "tcp 行协议", "缓冲区", "心跳", "缓存服务"}},
	{board.TrackSource, []string{"源码", "白盒", "代码审计", "源代码", "审计", "source code", "white box", "white-box", "whitebox", "git clone", "src.zip", "source.zip", "代码漏洞"}},
	{board.TrackSocial, []string{"社工", "社会工程", "social", "phish", "钓鱼", "persona", "人设", "说服", "persuade", "persuasion", "诱导", "冒充", "impostor", "helpdesk", "help desk", "电话", "短信", "邮件", "convince", "信任", "target person"}},
	{board.TrackAIAgent, []string{"llm", "ai agent", "ai-agent", "智能体", "大模型", "chatbot", "聊天机器人", "客服机器人", "prompt", "提示词", "jailbreak", "越狱", "工具调用", "tool call", "rag", "gpt", "指令泄露"}},
	{board.TrackIntranet, []string{"内网", "intranet", "域控", "domain controller", "active directory", "横向", "lateral", "pivot", "pivoting", "凭据复用", "smb", "winrm", "kerberos", "ldap", "隧道", "tunnel", "跳板", "multi-host"}},
	{board.TrackFullChain, []string{"full chain", "全链路", "连锁", "多阶段", "multi-stage", "渗透链", "完整链", "打通", "getshell"}},
}

var (
	intranetSubnetCues = []string{"172.", "192.168.", "10.0.", "10.1.", "10.2."}
	explicitWebAppCues = []string{"web", "portal", "cms", "graphql", "cookie", "jwt", "login", "sql", "ssrf", "xss", "upload", "website", "webapp", "网站", "后台", "网页", "博客", "商城", "登录"}
)

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

// cueMatches matches cue against lowercased text using ASCII word boundaries
// whenever cue is an ASCII identifier/phrase starting or ending with a word
// character (preventing short tokens like "elf" from matching "shelf"/"self"
// or "apt" from matching "captcha"/"capture").
func cueMatches(lowerText, rawCue string) bool {
	cue := strings.ToLower(strings.TrimSpace(rawCue))
	if cue == "" {
		return false
	}
	if !isPureASCII(cue) {
		return strings.Contains(lowerText, cue)
	}
	needLeft := isASCIIWordByte(cue[0])
	needRight := isASCIIWordByte(cue[len(cue)-1])
	if !needLeft && !needRight {
		return strings.Contains(lowerText, cue)
	}
	off := 0
	for {
		idx := strings.Index(lowerText[off:], cue)
		if idx < 0 {
			return false
		}
		pos := off + idx
		leftOK := !needLeft || pos == 0 || !isASCIIWordByte(lowerText[pos-1])
		end := pos + len(cue)
		rightOK := !needRight || end >= len(lowerText) || !isASCIIWordByte(lowerText[end])
		if leftOK && rightOK {
			return true
		}
		off = pos + 1
	}
}

func hasExplicitWebCue(ch board.Challenge) bool {
	titleDesc := strings.ToLower(ch.Title + " " + ch.Description)
	for _, cue := range explicitWebAppCues {
		if cueMatches(titleDesc, cue) {
			return true
		}
	}
	return false
}

// InferTrack is the deterministic fallback for a challenge whose scout never
// reported a track. It uses word-boundary matching on the title and description
// (never treating platform-assigned private container entry IPs as intranet
// evidence) and automatically promotes genuinely cross-domain combinations
// (e.g. Binary+Intranet, Binary+Web app, Source+Intranet) to TrackFullChain.
func InferTrack(ch board.Challenge) board.Track {
	titleDesc := strings.ToLower(ch.Title + " " + ch.Description)
	fullText := titleDesc
	if len(ch.TargetEndpoints) > 0 {
		fullText += " " + strings.ToLower(strings.Join(ch.TargetEndpoints, " "))
	}
	scores := make(map[board.Track]int, len(trackCues))
	best, bestScore := board.TrackWeb, 0
	for _, group := range trackCues {
		score := 0
		// Match against title+description so platform entry URLs/hostnames do
		// not bias track classification; only non-IP cues can inspect fullText.
		haystack := titleDesc
		if group.track == board.TrackBinary || group.track == board.TrackSource {
			haystack = fullText
		}
		for _, cue := range group.cues {
			if cueMatches(haystack, cue) {
				score++
			}
		}
		// Multiple distinct private subnets mentioned inside the problem prose
		// itself (not the platform-assigned TargetEndpoints) indicate multi-hop intranet.
		if group.track == board.TrackIntranet {
			subnets := 0
			for _, sub := range intranetSubnetCues {
				if strings.Contains(titleDesc, sub) {
					subnets++
				}
			}
			if subnets >= 2 {
				score++
			}
		}
		scores[group.track] = score
		if score > bestScore {
			best, bestScore = group.track, score
		}
	}
	// Mixed-track promotion: when a challenge combines genuinely orthogonal
	// disciplines whose single-track lane filters would block each other,
	// classify as TrackFullChain so all lanes and full-stack tooling stay open.
	if scores[board.TrackBinary] > 0 && (scores[board.TrackIntranet] > 0 || scores[board.TrackSource] > 0 || hasExplicitWebCue(ch)) {
		return board.TrackFullChain
	}
	if scores[board.TrackSource] > 0 && scores[board.TrackIntranet] > 0 {
		return board.TrackFullChain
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
