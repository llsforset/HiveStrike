package board

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openKnowledgeBoard is a board with one challenge, two facts and a signal on
// it, so links have something real to join.
func openKnowledgeBoard(t *testing.T) (*Board, string, []string) {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "k1", Title: "BookHub", BasePoints: 100}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := b.UpsertChallenge(ctx, Challenge{ID: "k2", Title: "Other", BasePoints: 100}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	art, err := b.AddArtifact(ctx, Artifact{ChallengeID: "k1", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "a.log"), SHA256: "00", SizeBytes: 1})
	if err != nil {
		t.Fatalf("artifact: %v", err)
	}
	f1, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: "service", Title: "nginx 1.25", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatalf("fact: %v", err)
	}
	f2, err := b.AddFact(ctx, Fact{ChallengeID: "k1", Kind: "endpoint", Title: "/admin", Summary: "s", EvidenceArtifactID: art, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatalf("fact: %v", err)
	}
	s1, err := b.EmitSignal(ctx, Signal{ChallengeID: "k1", Kind: SigVulnLead, Title: "sqli in login", PriorityBase: 3, CreatorOperator: "op_a"})
	if err != nil {
		t.Fatalf("signal: %v", err)
	}
	// A fact of another challenge: a link to it must be refused.
	art2, _ := b.AddArtifact(ctx, Artifact{ChallengeID: "k2", Kind: "command_output", FilePath: filepath.Join(t.TempDir(), "b.log"), SHA256: "00", SizeBytes: 1})
	fOther, err := b.AddFact(ctx, Fact{ChallengeID: "k2", Kind: "service", Title: "other fact", EvidenceArtifactID: art2, CreatorOperator: "op_z"})
	if err != nil {
		t.Fatalf("fact: %v", err)
	}
	return b, fOther, []string{f1, f2, s1}
}

// A link is only written when both records are real and on the same
// challenge. A operator that names a record it invented, or one that belongs to
// another challenge, is refused: the rest of its report is kept.
func TestLinkOnlyJoinsRecordsThatExistOnTheChallenge(t *testing.T) {
	b, fOther, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f1, f2, s1 := ids[0], ids[1], ids[2]

	if created, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: f1, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil || !created {
		t.Fatalf("a link between two records of one challenge must be written: created=%v err=%v", created, err)
	}
	// The same link again is not a second row and not an error.
	if created, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: f1, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil || created {
		t.Fatalf("the same link must not be written twice: created=%v err=%v", created, err)
	}
	for name, l := range map[string]Link{
		"missing id":      {SrcKind: RecFact, SrcID: "fact_nope", DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"},
		"other challenge": {SrcKind: RecFact, SrcID: fOther, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"},
		"unknown kind":    {SrcKind: "spell", SrcID: f1, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"},
		"to itself":       {SrcKind: RecFact, SrcID: f1, DstKind: RecFact, DstID: f1, Kind: LinkBasedOn, ChallengeID: "k1"},
	} {
		if _, err := b.AddLink(ctx, l); err == nil {
			t.Errorf("%s: the link must be refused", name)
		}
	}
	links, err := b.ListLinks(ctx, "k1")
	if err != nil || len(links) != 1 {
		t.Fatalf("only the real link must be on the board: %+v err=%v", links, err)
	}
	droppedRefs, err := b.AddLinkRefs(ctx, "k1", RecSignal, s1, []RecordRef{{RecFact, f2}, {RecFact, "fact_made_up"}, {RecDead, "dead_nope"}})
	if err != nil || len(droppedRefs) != 2 {
		t.Fatalf("AddLinkRefs: dropped=%+v err=%v", droppedRefs, err)
	}
	links, _ = b.ListLinks(ctx, "k1")
	if len(links) != 2 {
		t.Fatalf("the real reference must be linked and the others dropped: %+v", links)
	}
	if text := b.RecordLabel(ctx, RecordRef{RecFact, f2}, "k1"); !strings.Contains(text, "/admin") {
		t.Fatalf("a record must be named by what it says: %q", text)
	}
	if text := b.RecordLabel(ctx, RecordRef{RecFact, "fact_made_up"}, "k1"); text != "" {
		t.Fatalf("a record that is not there has no label: %q", text)
	}
}

// A operator run is written when the operator leaves and closed when it ends, with what
// it had read. The claim on a signal outlives the lease, which is released
// when the operator ends.
func TestOperatorRunKeepsTheClaimAndWhatTheOperatorRead(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f1, s1 := ids[0], ids[2]
	r := OperatorRun{ID: "k1_exploit_primary_1", ChallengeID: "k1", Role: "exploit", Tier: "code", StartedAt: 100, StartedNS: 100_000_000_001, Mission: "take the login", Claimed: s1}
	if err := b.StartOperatorRun(ctx, r); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := b.RecordOperatorReads(ctx, r.ID, []RecordRef{{RecFact, f1}, {RecSignal, s1}}); err != nil {
		t.Fatalf("reads: %v", err)
	}
	if err := b.EndOperatorRun(ctx, r.ID, "completed", 7); err != nil {
		t.Fatalf("end: %v", err)
	}
	runs, err := b.OperatorRunsOf(ctx, "k1")
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %+v err=%v", runs, err)
	}
	if runs[0].Claimed != s1 || runs[0].Outcome != "completed" || runs[0].Turns != 7 || runs[0].Mission != "take the login" {
		t.Fatalf("the run must keep its claim, mission and outcome: %+v", runs[0])
	}
	reads, err := b.OperatorReads(ctx, r.ID)
	if err != nil || len(reads) != 2 {
		t.Fatalf("reads: %+v err=%v", reads, err)
	}
	got, err := b.OperatorRun(ctx, r.ID)
	if err != nil || got == nil || got.Role != "exploit" {
		t.Fatalf("OperatorRun: %+v err=%v", got, err)
	}
	if _, err := b.OperatorRun(ctx, "no_such_op"); err == nil {
		t.Fatal("a operator that never ran must not be found")
	}
}

// A plan is stored with its lines. A line that names a signal of another
// challenge keeps the line and loses the signal.
func TestPlanKeepsItsLinesAndDropsAForeignSignal(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	s1 := ids[2]
	p := Plan{ID: "plan_1", Challenge: "k1", Action: "squad", Tier: "code", Source: "model", Rationale: "two angles", Division: []string{"exploit takes the login", "scout rechecks"}, CreatedAt: 5}
	roles := []PlanRole{{Role: "exploit", Count: 1, Goal: "sql injection in /login", Signal: s1}, {Role: "pivot", Count: 1, Goal: "x", Signal: "sig_foreign"}}
	if err := b.SavePlan(ctx, p, roles); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, lines, err := b.LatestPlan(ctx, "k1")
	if err != nil || got == nil || len(lines) != 2 {
		t.Fatalf("plan: %+v %+v err=%v", got, lines, err)
	}
	if got.Source != "model" || strings.Join(got.Division, "|") != "exploit takes the login|scout rechecks" {
		t.Fatalf("plan: %+v", got)
	}
	if lines[0].Signal != s1 || lines[1].Signal != "" || lines[1].Goal != "x" {
		t.Fatalf("a foreign signal must be dropped and the line kept: %+v", lines)
	}
}

// The same line is not accepted twice in a room, whoever posts it and however
// it is punctuated. An empty message is refused. Messages are numbered inside
// their channel.
func TestRoomRefusesTheSameMessageTwice(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f1 := ids[0]
	first, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_a", AuthorRole: "exploit", Kind: MsgFinding, Body: "The login form builds SQL from the username."})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	if first.Seq != 1 || first.Ref() != "k1#1" {
		t.Fatalf("the first message of a room is #1: %+v", first)
	}
	_, _, err = b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Kind: MsgFinding, Body: "the  login form builds sql from the username"})
	if !errors.Is(err, ErrDuplicateMessage) {
		t.Fatalf("the same message from another operator must be refused as a duplicate, got %v", err)
	}
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Body: "   "}); !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("an empty message must be refused, got %v", err)
	}
	second, dropped, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Kind: MsgFinding, Body: "/admin answers 302 without a session.",
		BasedOn: []RecordRef{{RecFact, f1}, {RecFact, "fact_made_up"}}})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	if second.Seq != 2 || len(dropped) != 1 || len(second.BasedOn) != 1 {
		t.Fatalf("seq=%d dropped=%+v kept=%+v", second.Seq, dropped, second.BasedOn)
	}
	// The message is linked to the record it says it rests on.
	links, _ := b.ListLinks(ctx, "k1")
	var joined bool
	for _, l := range links {
		if l.Kind == LinkBasedOn && l.SrcID == f1 && l.DstID == second.ID && l.DstKind == "chat" {
			joined = true
		}
	}
	if !joined {
		t.Fatalf("a message must be linked to the record it is based on: %+v", links)
	}
	// Another room is independent.
	other, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k2", AuthorOperator: "op_b", Body: "The login form builds SQL from the username."})
	if err != nil || other.Seq != 1 {
		t.Fatalf("another room takes the same words: %+v err=%v", other, err)
	}
	msgs, _ := b.MessagesOf(ctx, "k1", 0)
	if len(msgs) != 2 {
		t.Fatalf("room k1 holds two messages: %+v", msgs)
	}
	if msgs, _ := b.MessagesOf(ctx, "k1", 1); len(msgs) != 1 || msgs[0].Seq != 2 {
		t.Fatalf("after=1 must leave only the second message: %+v", msgs)
	}
	counts, _ := b.Channels(ctx)
	if counts["k1"] != 2 || counts["k2"] != 1 {
		t.Fatalf("channels: %+v", counts)
	}
}

// A help request is open from the moment it is asked, answered when a reply
// arrives, and closed when the operator that asked is done or leaves.
func TestHelpRequestIsAnsweredAndClosed(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	ask, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_a", Kind: MsgHelp, Body: "The payload is blocked at /login. What else should I try?"})
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	open, err := b.HelpRequests(ctx, HelpOpen)
	if err != nil || len(open) != 1 || open[0].OperatorID != "op_a" || open[0].MessageID != ask.ID {
		t.Fatalf("open requests: %+v err=%v", open, err)
	}
	reply, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Kind: MsgReply, Body: "Try the username field with a quote.", ReplyTo: ask.ID})
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if err := b.NoteHelpReply(ctx, ask.ID); err != nil {
		t.Fatalf("note reply: %v", err)
	}
	answered, _ := b.HelpRequests(ctx, HelpAnswered)
	if len(answered) != 1 || answered[0].ReplyCount != 1 {
		t.Fatalf("answered requests: %+v", answered)
	}
	if err := b.CloseHelpOf(ctx, "op_a"); err != nil {
		t.Fatalf("close: %v", err)
	}
	if open, _ := b.HelpRequests(ctx, HelpOpen); len(open) != 0 {
		t.Fatalf("the request must be closed: %+v", open)
	}
	if closed, _ := b.HelpRequests(ctx, HelpClosed); len(closed) != 1 {
		t.Fatalf("closed requests: %+v", closed)
	}
	links, _ := b.ListLinks(ctx, "k1")
	var replies bool
	for _, l := range links {
		if l.Kind == LinkReplies && l.SrcID == ask.ID && l.DstID == reply.ID {
			replies = true
		}
	}
	if !replies {
		t.Fatalf("a reply must be linked to the message it answers: %+v", links)
	}
}

// A operator is handed each message once: its own lines are not handed back, and
// neither is the global room twice.
func TestOperatorIsHandedEachMessageOnce(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_a", Body: "first"})
	b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Body: "second"})
	b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Body: "my own line"})
	b.PostMessage(ctx, ChatMessage{Channel: GlobalChannel, AuthorOperator: "commander", Body: "general advice"})
	unread, err := b.UnreadFor(ctx, "op_b", "k1")
	if err != nil || len(unread) != 2 {
		t.Fatalf("op_b must see the first line and the global one: %+v err=%v", unread, err)
	}
	for _, m := range unread {
		_ = b.MarkOperatorRead(ctx, "op_b", m.ID)
	}
	if unread, _ := b.UnreadFor(ctx, "op_b", "k1"); len(unread) != 0 {
		t.Fatalf("nothing may be handed twice: %+v", unread)
	}
	b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_a", Body: "third"})
	if unread, _ := b.UnreadFor(ctx, "op_b", "k1"); len(unread) != 1 || unread[0].Body != "third" {
		t.Fatalf("a new line must be handed: %+v", unread)
	}
}

// A blackboard written before these tables existed is brought up to date when
// it is opened, and its rows are still there.
func TestOldBlackboardGainsTheNewTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lance.db")
	b, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx := context.Background()
	if err := b.UpsertChallenge(ctx, Challenge{ID: "old", Title: "old", BasePoints: 10}); err != nil {
		t.Fatal(err)
	}
	// What a board from before looked like: none of the new tables.
	for _, table := range []string{"links", "operator_runs", "operator_reads", "plans", "plan_roles", "chat_messages", "chat_reads", "help_requests"} {
		if _, err := b.DB().ExecContext(ctx, "DROP TABLE "+table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer b.Close()
	ch, err := b.GetChallenge(ctx, "old")
	if err != nil || ch == nil {
		t.Fatalf("the old row must still be there: %+v err=%v", ch, err)
	}
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "old", AuthorOperator: "operator", Body: "after the upgrade"}); err != nil {
		t.Fatalf("the new tables must work after the upgrade: %v", err)
	}
	if _, err := b.OperatorRunsOf(ctx, "old"); err != nil {
		t.Fatalf("operator_runs: %v", err)
	}
}

// DedupKey keeps the letters and digits of a body and nothing else.
func TestDedupKey(t *testing.T) {
	a := DedupKey("SQL injection in /login -- confirmed!")
	bb := DedupKey("sql   injection in LOGIN confirmed")
	if a == "" || a != bb {
		t.Fatalf("the same words must give one key: %q vs %q", a, bb)
	}
	if DedupKey("...") != "" {
		t.Fatal("a body of nothing but punctuation has no key")
	}
}

// The compact board a operator reads lists what grew out of what, and from the text
// alone the engine can tell which records the operator had read when it left.
func TestCompactBoardShowsTheLinksAndNamesWhatTheOperatorRead(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f1, f2, s1 := ids[0], ids[1], ids[2]
	dead, err := b.RecordDeadEnd(ctx, DeadEnd{ChallengeID: "k1", Fingerprint: "web:xss:/x", Reason: "no reflection", CreatorOperator: "op_a"})
	if err != nil {
		t.Fatalf("dead end: %v", err)
	}
	if _, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: f1, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil {
		t.Fatalf("link: %v", err)
	}
	msg, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_c", AuthorRole: "exploit", Kind: MsgFinding,
		Body: "the error page echoes the query", BasedOn: []RecordRef{{RecFact, f2}}})
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_d", Kind: MsgReply, Body: "quote the username and it breaks", ReplyTo: msg.ID}); err != nil {
		t.Fatalf("reply: %v", err)
	}

	view, err := b.RenderCompactBoard(ctx, "k1", time.Now())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{
		"HOW THE RECORDS ARE LINKED",
		"fact " + f1 + " --(based_on)--> signal " + s1,
		"fact " + f2 + " --(based_on)--> chat " + msg.ID,
		"DISCUSSION ROOM",
		"k1#1", "exploit op_c", "quote the username and it breaks",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("the board should say %q:\n%s", want, view)
		}
	}
	// What a operator read when it left is read back out of this very text.
	read := RecordsInBoardText(view)
	want := []RecordRef{{RecFact, f1}, {RecFact, f2}, {RecSignal, s1}, {RecDead, dead}}
	if len(read) != len(want) {
		t.Fatalf("records named by the board: %+v, want %+v", read, want)
	}
	for i := range want {
		if read[i] != want[i] {
			t.Fatalf("records named by the board: %+v, want %+v", read, want)
		}
	}
}

// The compact board is cached by version. A message or a link changes what it
// says, so the next operator to be launched in the same minute reads the new line
// and not the cached view from before.
func TestRoomWritesEndTheLifeOfTheCachedBoard(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f1, s1 := ids[0], ids[2]
	now := time.Unix(1_800_000_000, 0)
	first, err := b.RenderCompactBoard(ctx, "k1", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, "(nothing said yet)") || !strings.Contains(first, "(none recorded yet)") {
		t.Fatalf("a fresh board has no line and no link: %s", first)
	}
	msg, dropped, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_a", Body: "the error page echoes the query", BasedOn: []RecordRef{{RecFact, f1}}})
	if err != nil || len(dropped) != 0 {
		t.Fatalf("post: %v dropped=%+v", err, dropped)
	}
	// Same minute, new content.
	second, err := b.RenderCompactBoard(ctx, "k1", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{msg.Ref(), "the error page echoes the query", "fact " + f1 + " --(based_on)--> chat " + msg.ID} {
		if !strings.Contains(second, want) {
			t.Errorf("the board must show %q right after the message:\n%s", want, second)
		}
	}
	if _, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: f1, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil {
		t.Fatal(err)
	}
	third, err := b.RenderCompactBoard(ctx, "k1", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(third, "fact "+f1+" --(based_on)--> signal "+s1) {
		t.Errorf("the board must show a new link right after it is written:\n%s", third)
	}
	// A link that was already there changes nothing and is not a second row.
	if created, err := b.AddLink(ctx, Link{SrcKind: RecFact, SrcID: f1, DstKind: RecSignal, DstID: s1, Kind: LinkBasedOn, ChallengeID: "k1"}); err != nil || created {
		t.Fatalf("the same link must not be written twice: created=%v err=%v", created, err)
	}
}

// The global room belongs to no challenge. A message there is kept, and the
// records it says it rests on are handed back unlinked: a line for every
// challenge must not be joined to a record of one of them.
func TestGlobalRoomJoinsNoRecord(t *testing.T) {
	b, _, ids := openKnowledgeBoard(t)
	ctx := context.Background()
	f1 := ids[0]
	msg, dropped, err := b.PostMessage(ctx, ChatMessage{Channel: GlobalChannel, AuthorOperator: "commander", Body: "quote every parameter before you move on", BasedOn: []RecordRef{{RecFact, f1}}})
	if err != nil || msg.Ref() != GlobalChannel+"#1" {
		t.Fatalf("post: %+v err=%v", msg, err)
	}
	if len(dropped) != 1 || dropped[0].ID != f1 || len(msg.BasedOn) != 0 {
		t.Fatalf("the reference must be handed back and not kept: dropped=%+v kept=%+v", dropped, msg.BasedOn)
	}
	// A reply in the global room answers a message of that room; it is kept as
	// what it says and joined to nothing.
	// A reply in the global room answers a message of that room; it is kept as
	// what it says and joined to nothing.
	ask, _, err := b.PostMessage(ctx, ChatMessage{Channel: GlobalChannel, AuthorOperator: "op_a", Body: "who has seen a login like this?"})
	if err != nil {
		t.Fatal(err)
	}
	reply, _, err := b.PostMessage(ctx, ChatMessage{Channel: GlobalChannel, AuthorOperator: "op_b", Kind: MsgReply, Body: "the one on the second host", ReplyTo: ask.ID})
	if err != nil || reply.ReplyTo != ask.ID {
		t.Fatalf("reply: %+v err=%v", reply, err)
	}
	links, err := b.ListLinks(ctx, "k1")
	if err != nil || len(links) != 0 {
		t.Fatalf("the global room must leave no link on a challenge: %+v err=%v", links, err)
	}
	// A line for a name that is no challenge has no room.
	if _, _, err := b.PostMessage(ctx, ChatMessage{Channel: "nowhere", AuthorOperator: "op_b", Body: "into the void"}); err == nil {
		t.Fatal("a channel that is no challenge must be refused")
	}
}

// A reply is joined to the message it answers only when that message is in the
// same room. A reply to anything else keeps its words and is joined to nothing.
func TestReplyIsJoinedOnlyInsideItsRoom(t *testing.T) {
	b, _, _ := openKnowledgeBoard(t)
	ctx := context.Background()
	inK2, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k2", AuthorOperator: "op_z", Body: "the upload takes a jar"})
	if err != nil {
		t.Fatal(err)
	}
	linksOf := func(ch string) []Link {
		t.Helper()
		ls, err := b.ListLinks(ctx, ch)
		if err != nil {
			t.Fatal(err)
		}
		return ls
	}
	// A reply in k1 to a message that lives in k2 is refused explicitly.
	reply, _, err := b.PostMessage(ctx, ChatMessage{Channel: "k1", AuthorOperator: "op_b", Kind: MsgReply, Body: "try a name with ../", ReplyTo: inK2.ID})
	if !errors.Is(err, ErrInvalidReplyTarget) {
		t.Fatalf("a reply to another room must be rejected with ErrInvalidReplyTarget: %+v err=%v", reply, err)
	}
	if ls := linksOf("k1"); len(ls) != 0 || len(linksOf("k2")) != 0 {
		t.Fatalf("no link may be written across rooms: %+v", ls)
	}
	// A reply to a message of its own room is joined to it.
	reply, _, err = b.PostMessage(ctx, ChatMessage{Channel: "k2", AuthorOperator: "op_b", Kind: MsgReply, Body: "try a name with ../", ReplyTo: inK2.ID})
	if err != nil || reply.ReplyTo != inK2.ID {
		t.Fatalf("reply: %+v err=%v", reply, err)
	}
	if ls := linksOf("k2"); len(ls) != 1 || ls[0].Kind != LinkReplies || ls[0].SrcID != inK2.ID || ls[0].DstID != reply.ID {
		t.Fatalf("a reply must be joined to the message of its own room: %+v", ls)
	}
}
