package bees

import (
	"context"
	"strings"

	"github.com/llsforset/HiveStrike/internal/board"
)

// How a bee says in the room what it means to do, when it starts.

// startNotePrefix starts the line the engine posts in the room when a bee
// leaves. It is how a page tells such a line from one a bee wrote.
const startNotePrefix = "STARTING:"

// maxStartNoteRunes is how much of its aim a bee tells the room when it
// starts. A mission names the lead, the dead methods and the plan; the one
// thing the others need is what this bee is at, in a sentence.
const maxStartNoteRunes = 400

// tellRoomOfStart posts in the room of the challenge, under the bee's own
// name, what the bee was sent at. The engine writes it when the bee leaves:
// no model is asked, and what is in it is the goal the queen's plan named or
// the lead the bee holds.
//
// The room is where a bee that chooses its lead looks before it takes one.
// Without a line from every bee that left, a bee that holds no lead (one sent
// in a direction, a blitz bee) is not to be seen there: in the second real
// run three bees were sent at one challenge with the same mission and none of
// the others knew it.
//
// The same line is refused by the room when it was posted already. Two bees
// sent at the same work say the same thing there; the refusal is right for a
// room, and the second bee is not said to have started.
func (sr *SwarmRunner) tellRoomOfStart(ctx context.Context, challengeID, beeID string, role BeeRole, aim string) {
	body := startNote(beeID, role, aim)
	if flagIn(body) {
		// An aim carries the words of the board, and the board carries the
		// words of the target. A flag-shaped word in them is not spoken here,
		// as nowhere in the room.
		sr.logf("[chat] %s does not say in the room what it starts on: its aim carries a word shaped like a flag", beeID)
		return
	}
	if _, _, err := sr.board.PostMessage(ctx, board.ChatMessage{
		Channel: challengeID, AuthorBee: beeID, AuthorRole: string(role), Kind: board.MsgNote, Body: body,
	}); err != nil {
		sr.logf("[chat] %s could not say in the room what it starts on: %v", beeID, err)
	}
}

// startNote is what a bee tells the room when it leaves.
func startNote(beeID string, role BeeRole, aim string) string {
	aim = strings.TrimSpace(aim)
	if aim == "" {
		aim = "read the board and take a lead nobody holds"
	}
	return clip(startNotePrefix+" "+beeID+" ("+roleWord(role)+"): I am going to "+lowerFirst(aim), maxStartNoteRunes)
}

// leadAim is what a bee that holds a lead is at.
func leadAim(signalID string) string {
	return "work the lead " + signalID
}

// takenLeadAim is what a bee is at when the lead its plan named is held by
// another bee: it works the lead it does hold, and says which it was sent at
// and why, so that the one who holds that lead knows someone else was meant
// to work it too.
func takenLeadAim(held, sentAt, mission string) string {
	aim := leadAim(held) + " (sent at " + sentAt + ", which another bee holds"
	if goal := planGoalText(mission); goal != "" {
		aim += ", " + lowerFirst(goal)
	}
	return aim + ")"
}

// directionAim is what a bee sent in a direction is at: the goal the queen's
// plan named, before the lines about choosing a lead are appended to its
// mission. The mission at this point is what the plan wrote.
func directionAim(mission string) string {
	return planGoalText(mission)
}

// checkAim is what a bee sent to check a conclusion is at: the conclusion it
// checks, by id.
//
// The words that mark a check are not at the start of the mission: the runner
// puts its own sentence in front of the queen's line (planGoal), so the
// mission reads "The queen's plan for this challenge asks this of you: CHECK
// THE CONCLUSION ...". The words are looked for anywhere in the mission.
func checkAim(mission string) string {
	id := mission
	if i := strings.Index(id, checkWords); i >= 0 {
		id = id[i+len(checkWords):]
	} else {
		return firstSentence(mission)
	}
	// "fact_... (title — summary). Do what the bee did again ..."
	if i := strings.IndexAny(id, " ("); i >= 0 {
		id = id[:i]
	}
	return "check whether the conclusion " + strings.TrimSpace(id) + " holds"
}

// planGoalText is the goal in a mission the queen's plan wrote: what follows
// the words that say the plan sends the bee at something. Empty for a mission
// written any other way.
func planGoalText(mission string) string {
	mission = strings.TrimSpace(mission)
	// Strip optional leading "[LANE: ...] ... @<lane>. " directive emitted by planGoal.
	if strings.HasPrefix(mission, "[LANE:") {
		if idx := strings.Index(mission, "The Commander's plan"); idx >= 0 {
			mission = mission[idx:]
		} else if idx := strings.Index(mission, "The queen's plan"); idx >= 0 {
			mission = mission[idx:]
		} else if end := strings.Index(mission, "] "); end >= 0 {
			mission = strings.TrimSpace(mission[end+2:])
		}
	}
	for _, opening := range []string{
		"The Commander's plan for this challenge sends you at this signal: ",
		"The Commander's plan for this challenge asks this of you: ",
		"The queen's plan for this challenge sends you at this signal: ",
		"The queen's plan for this challenge asks this of you: ",
	} {
		if rest, ok := strings.CutPrefix(mission, opening); ok {
			return firstSentence(rest)
		}
	}
	return ""
}

// firstSentence is the first sentence of a text: up to the first full stop
// that ends a word, or the whole text.
func firstSentence(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	for i := 0; i < len(text)-1; i++ {
		if text[i] == '.' && (text[i+1] == ' ' || text[i+1] == '\t') {
			return strings.TrimSpace(text[:i])
		}
	}
	return strings.TrimSuffix(strings.TrimSpace(text), ".")
}

// lowerFirst starts a text in lower case, to follow "I am going to". The
// first word is left as it is when it is an id of the board (fact_...,
// sig_..., dead_...), which is written in lower case already but is named
// here so that nothing is made of its letters.
func lowerFirst(text string) string {
	for _, prefix := range []string{"fact_", "sig_", "dead_", "msg_", "art_"} {
		if strings.HasPrefix(text, prefix) {
			return text
		}
	}
	r := []rune(text)
	if len(r) > 0 && r[0] >= 'A' && r[0] <= 'Z' {
		r[0] += 'a' - 'A'
	}
	return string(r)
}

// othersAtWork is what the bees still at work on the challenge are at, for
// the first request of a bee that is leaving: one line for each other bee,
// with what it said in the room when it started and the lead it holds.
//
// The board lists the bees at work by the lead they hold. A bee sent in a
// direction holds none until it chooses one, and a blitz bee holds none at
// all; in the second real run three bees were at work on one challenge and
// none of them was told of the others. What a bee is at is known from its
// start line in the room, which every bee leaves.
//
// Empty when the bee is alone. The bee being sent is left out: it is the one
// reading.
func (sr *SwarmRunner) othersAtWork(ctx context.Context, challengeID, beeID string) string {
	runs, err := sr.board.BeeRunsOf(ctx, challengeID)
	if err != nil {
		return ""
	}
	starts := map[string]string{}
	if msgs, err := sr.board.MessagesOf(ctx, challengeID, 0); err == nil {
		for _, m := range msgs {
			if m.Kind == board.MsgNote && strings.HasPrefix(m.Body, startNotePrefix) {
				// The most recent start line of a bee: a bee id is never
				// given twice, so this is the one.
				starts[m.AuthorBee] = m.Body
			}
		}
	}
	var lines []string
	for _, r := range runs {
		// A run ends when its bee ends; one that is still open is at work.
		if r.EndedAt != 0 || r.ID == beeID {
			continue
		}
		line := r.Role + " " + r.ID + ": " + aimOf(starts[r.ID])
		if r.Claimed != "" {
			line += " (holds the lead " + r.Claimed + ")"
		}
		lines = append(lines, "- "+line)
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n### BEES AT WORK NOW (what the others on this challenge are doing; do not do the same work)\n" + strings.Join(lines, "\n")
}

// aimOf is the aim in a start line, as a sentence after a colon: "I am
// going to find out ..." from "STARTING: bee (role): I am going to find out
// ...". A bee with no start line says it did not say.
func aimOf(startLine string) string {
	if i := strings.Index(startLine, "): "); i >= 0 {
		return startLine[i+3:]
	}
	if startLine == "" {
		return "did not say what it is at; read its lead on the board"
	}
	return startLine
}

// roleWord is how a role is named in a sentence.
func roleWord(role BeeRole) string {
	switch role {
	case RoleScout, RoleBlitz, RoleExploit, RoleNeuroSym, RolePsychRedTeam, RolePivot:
		return string(role)
	}
	return "bee"
}
