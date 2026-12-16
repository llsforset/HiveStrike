package board

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// How the board says whether a conclusion has been checked, and how the
// check came out.
//
// A conclusion that matters — where a vulnerability is, where a flag may be,
// that a road is dead — counts for what its evidence is worth. Another bee
// may check it: it reads the evidence, does the work over itself, and writes
// a fact of kind FactKindVerification that rests on the conclusion. The
// first word of that fact's title says what it found (CheckHolds,
// CheckRefuted). Before, the board knew only whether some bee had written a
// verification: not what the verification said, so a conclusion that was
// refuted went on standing like one that was confirmed.

// CheckState is how a conclusion stands with the swarm.
type CheckState string

const (
	// CheckNone: no other bee checked the conclusion.
	CheckNone CheckState = "none"
	// CheckHoldsState: another bee checked it and found it to stand.
	CheckHoldsState CheckState = "holds"
	// CheckRefutedState: another bee checked it and found it not to stand.
	// Nothing is to be built on it until the disagreement is settled.
	CheckRefutedState CheckState = "refuted"
	// CheckUnknownState: another bee wrote a verification of it whose title
	// says neither that it holds nor that it is refuted. It was checked, but
	// what the check found cannot be read.
	CheckUnknownState CheckState = "unknown"
)

// FactOf is one fact of a challenge by its id, and nil when there is none.
func (b *Board) FactOf(ctx context.Context, challengeID, factID string) (*Fact, error) {
	var f Fact
	var at int64
	err := b.db.QueryRowContext(ctx, `
		SELECT id, kind, title, summary, evidence_artifact_id, creator_bee, created_at
		FROM facts WHERE id = ? AND challenge_id = ?`, factID, challengeID).
		Scan(&f.ID, &f.Kind, &f.Title, &f.Summary, &f.EvidenceArtifactID, &f.CreatorBee, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.ChallengeID = challengeID
	f.CreatedAt = time.Unix(at, 0)
	return &f, nil
}

// checkVerdict reads what a verification says: the first word of its title,
// when it is HOLDS or REFUTED.
//
// The word is read without regard to case and to what stands around it: a
// model writes it as "HOLDS:", *HOLDS:*, "HOLDS" or Holds —, and a check
// whose finding cannot be read for want of a colon would leave a conclusion
// unchecked that was checked.
func checkVerdict(title string) CheckState {
	switch firstWord(title) {
	case strings.ToUpper(strings.TrimSuffix(CheckHolds, ":")):
		return CheckHoldsState
	case strings.ToUpper(strings.TrimSuffix(CheckRefuted, ":")):
		return CheckRefutedState
	}
	return CheckUnknownState
}

// firstWord is the first run of letters of a text, in upper case, past
// whatever stands in front of it that is not a letter. Empty when the text
// holds no letter.
func firstWord(text string) string {
	i := 0
	for i < len(text) && !isASCIILetter(text[i]) {
		i++
	}
	j := i
	for j < len(text) && isASCIILetter(text[j]) {
		j++
	}
	return strings.ToUpper(text[i:j])
}

func isASCIILetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// ChecksOf says, for each fact id named, how its conclusion stands: the
// refutation is the strongest finding. A verification rests on the
// conclusion it checks, so the based_on link goes from the conclusion (src)
// to the verification (dst), matching AddLinkRefs and UnverifiedConclusions.
// A conclusion one bee confirmed and another refuted is not to be built on.
// A check by the bee that wrote the conclusion is no check, and a
// verification that rests on nothing checks nothing.
//
// Every id named is in the answer: an id that was checked by nobody, or that
// is not on the board, stands as CheckNone.
func (b *Board) ChecksOf(ctx context.Context, challengeID string, factIDs []string) (map[string]CheckState, error) {
	out := make(map[string]CheckState, len(factIDs))
	for _, id := range factIDs {
		out[id] = CheckNone
	}
	if len(factIDs) == 0 {
		return out, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT l.src_id, v.title
		FROM links l JOIN facts v ON v.id = l.dst_id JOIN facts c ON c.id = l.src_id
		WHERE l.challenge_id = ? AND l.kind = ? AND l.src_kind = ? AND l.dst_kind = ?
		  AND v.kind = ? AND v.creator_bee != c.creator_bee`, challengeID, LinkBasedOn, RecFact, RecFact, FactKindVerification)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wanted := make(map[string]bool, len(factIDs))
	for _, id := range factIDs {
		wanted[id] = true
	}
	for rows.Next() {
		var factID, title string
		if err := rows.Scan(&factID, &title); err != nil {
			return nil, err
		}
		if !wanted[factID] {
			continue
		}
		state := checkVerdict(title)
		// The refutation is the strongest finding; a check that cannot be
		// read is weaker than one that can.
		if checkRank(state) > checkRank(out[factID]) {
			out[factID] = state
		}
	}
	return out, rows.Err()
}

// checkRank orders findings by how much they are to be trusted: a refutation
// over a confirmation over a check that says nothing the engine can read.
func checkRank(s CheckState) int {
	switch s {
	case CheckRefutedState:
		return 3
	case CheckHoldsState:
		return 2
	case CheckUnknownState:
		return 1
	}
	return 0
}

// CheckStateOf says how one conclusion stands, by the checks of it on the
// board: CheckNone when no other bee checked it.
func (b *Board) CheckStateOf(ctx context.Context, challengeID, factID string) (CheckState, error) {
	states, err := b.ChecksOf(ctx, challengeID, []string{factID})
	if err != nil {
		return CheckNone, err
	}
	if s, ok := states[factID]; ok {
		return s, nil
	}
	return CheckNone, nil
}

// Check is one verification as the board reads it: which conclusion it checks
// and how it came out.
type Check struct {
	// ID is the id of the verification, the fact the checking bee wrote.
	ID string
	// Claim is the id of the conclusion checked.
	Claim string
	// Title and Summary are what the checking bee wrote.
	Title, Summary string
	// State is how the check came out: CheckHoldsState, CheckRefutedState, or
	// CheckUnknownState when its title says neither.
	State CheckState
}

// ChecksBy reads the checks a bee wrote: the facts of kind FactKindVerification
// it created that rest on a fact of the challenge, oldest first. A check that
// rests on nothing is not read: it says of no conclusion that it stands or
// falls.
func (b *Board) ChecksBy(ctx context.Context, challengeID, beeID string) ([]Check, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT v.id, l.src_id, v.title, v.summary
		FROM facts v JOIN links l ON l.dst_kind = ? AND l.dst_id = v.id
		WHERE l.challenge_id = ? AND l.kind = ? AND l.src_kind = ? AND v.challenge_id = ? AND v.creator_bee = ? AND v.kind = ?
		ORDER BY v.created_at, v.rowid, l.rowid`, RecFact, challengeID, LinkBasedOn, RecFact, challengeID, beeID, FactKindVerification)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Check
	for rows.Next() {
		var c Check
		if err := rows.Scan(&c.ID, &c.Claim, &c.Title, &c.Summary); err != nil {
			return nil, err
		}
		c.State = checkVerdict(c.Title)
		out = append(out, c)
	}
	return out, rows.Err()
}

// maxViewFacts is how many facts the compact board lists, oldest first.
const maxViewFacts = 80

// factsOfView is the facts of a challenge as the compact board lists them,
// oldest first, at most maxViewFacts.
func (b *Board) factsOfView(ctx context.Context, challengeID string) ([]Fact, error) {
	rows, err := b.db.QueryContext(ctx, `
		SELECT id, kind, title, summary, evidence_artifact_id, created_at
		FROM facts WHERE challenge_id = ? ORDER BY created_at ASC, rowid ASC LIMIT ?`, challengeID, maxViewFacts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fact
	for rows.Next() {
		var f Fact
		var at int64
		if err := rows.Scan(&f.ID, &f.Kind, &f.Title, &f.Summary, &f.EvidenceArtifactID, &at); err != nil {
			return nil, err
		}
		f.ChallengeID = challengeID
		f.CreatedAt = time.Unix(at, 0)
		out = append(out, f)
	}
	return out, rows.Err()
}

// factIDsOf is the ids of the facts named.
func factIDsOf(facts []Fact) []string {
	out := make([]string, len(facts))
	for i, f := range facts {
		out[i] = f.ID
	}
	return out
}

// LeadsRestingOnRefuted says, of the leads named, which grew out of a
// conclusion another bee refuted. A lead grew out of a conclusion when a
// based_on link goes from the conclusion to the lead. Such a lead is no
// direction for a bee: a bee sent at it would go by a conclusion that was
// found not to stand. A lead that grew out of nothing, or out of conclusions
// nobody refuted, is not among them.
func (b *Board) LeadsRestingOnRefuted(ctx context.Context, challengeID string, leadIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(leadIDs) == 0 {
		return out, nil
	}
	rests, err := b.restsOn(ctx, challengeID, RecSignal, leadIDs)
	if err != nil {
		return nil, err
	}
	// The conclusions the leads grew out of, each named once.
	var ids []string
	seen := map[string]bool{}
	for _, r := range rests {
		for _, ref := range r {
			if ref.Kind == RecFact && !seen[ref.ID] {
				seen[ref.ID] = true
				ids = append(ids, ref.ID)
			}
		}
	}
	states, err := b.ChecksOf(ctx, challengeID, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range leadIDs {
		if undermined(rests[id], states) {
			out[id] = true
		}
	}
	return out, nil
}

// UnderminedLines is the lines of the latest plan of a challenge that rest on
// a conclusion another bee refuted: those whose lead grew out of such a
// conclusion (LeadsRestingOnRefuted). Such a line is no basis for sending
// bees: the queen divides the work again. Nil when the challenge has no plan,
// or when none of its lines does.
func (b *Board) UnderminedLines(ctx context.Context, challengeID string) ([]PlanRole, error) {
	_, roles, err := b.LatestPlan(ctx, challengeID)
	if err != nil || len(roles) == 0 {
		return nil, err
	}
	var leads []string
	for _, r := range roles {
		if r.Signal != "" {
			leads = append(leads, r.Signal)
		}
	}
	dead, err := b.LeadsRestingOnRefuted(ctx, challengeID, leads)
	if err != nil {
		return nil, err
	}
	var out []PlanRole
	for _, r := range roles {
		if dead[r.Signal] {
			out = append(out, r)
		}
	}
	return out, nil
}

// restsOn is, for each record named, the records it grew out of: what the
// based_on links of the challenge name as their source when the record named
// is their destination. A record that grew out of nothing has no entry.
func (b *Board) restsOn(ctx context.Context, challengeID, kind string, ids []string) (map[string][]RecordRef, error) {
	out := make(map[string][]RecordRef, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT l.dst_id, l.src_kind, l.src_id FROM links l
		WHERE l.challenge_id = ? AND l.kind = ? AND l.dst_kind = ?
		ORDER BY l.id`, challengeID, LinkBasedOn, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	for rows.Next() {
		var dst, srcKind, srcID string
		if err := rows.Scan(&dst, &srcKind, &srcID); err != nil {
			return nil, err
		}
		if wanted[dst] {
			out[dst] = append(out[dst], RecordRef{Kind: srcKind, ID: srcID})
		}
	}
	return out, rows.Err()
}

// undermined says whether a line that goes by a lead rests on a conclusion
// another bee refuted: when one of the records the lead grew out of is a fact
// whose check refuted it.
func undermined(rests []RecordRef, states map[string]CheckState) bool {
	for _, r := range rests {
		if r.Kind == RecFact && states[r.ID] == CheckRefutedState {
			return true
		}
	}
	return false
}

// LeadRestsOnRefutedSince says whether the lead grew out of a conclusion
// that another bee refuted with a check written between the two links named
// (after the first, up to and including the second).
func (b *Board) LeadRestsOnRefutedSince(ctx context.Context, challengeID, lead string, after, upto int64) (bool, error) {
	rests, err := b.restsOn(ctx, challengeID, RecSignal, []string{lead})
	if err != nil {
		return false, err
	}
	var ids []string
	for _, r := range rests[lead] {
		if r.Kind == RecFact {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	states, err := b.ChecksOf(ctx, challengeID, ids)
	if err != nil {
		return false, err
	}
	// The checks of those conclusions, with the link that joins each to the
	// conclusion it checks.
	rows, err := b.db.QueryContext(ctx, `
		SELECT l.src_id FROM links l JOIN facts v ON v.id = l.dst_id
		WHERE l.challenge_id = ? AND l.kind = ? AND l.src_kind = ? AND l.dst_kind = ? AND v.kind = ?
		  AND l.id > ? AND l.id <= ?`, challengeID, LinkBasedOn, RecFact, RecFact, FactKindVerification, after, upto)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var claim string
		if err := rows.Scan(&claim); err != nil {
			return false, err
		}
		if states[claim] == CheckRefutedState {
			return true, nil
		}
	}
	return false, rows.Err()
}
