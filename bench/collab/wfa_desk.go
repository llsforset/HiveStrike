package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/llsforset/blacklance/internal/board"
)

// The desk belongs to one visit to one local file set. Only routing and
// session handles live here. The receiving model reads evidence from the DB.
type sheetDesk struct {
	sources                   documentExcerpts
	db                        *board.Board
	mode, doc, owner, version string
	visit, stage, added       int
	findings                  map[int]sheetFinding
	ownerMail                 []string
	threads                   []sheetExchange
}
type sheetFinding struct {
	session           *sheetSession
	result            sheetReview
	message, artifact string
}
type sheetExchange struct {
	source, target    int
	message, field    string
	closing, directed bool
}
type sheetPacket struct {
	db   *board.Board
	ids  []string
	data []sheetMail
}
type cellEvidence struct {
	Values map[string]string `json:",omitempty"`
	Doubt  []string          `json:",omitempty"`
}
type sheetMail struct {
	cellEvidence
	author                                             string
	Message, Part, Kind, Text, Source, Quote, Evidence string
}

func sheetVersion(files documentExcerpts) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(jsonText(files))))
}

func newSheetDesk(db *board.Board, d *wfaDocument, mode string, files documentExcerpts) *sheetDesk {
	return &sheetDesk{sources: files, db: db, mode: mode, doc: d.ID, visit: d.Visit, owner: fmt.Sprintf("%s_v%d_writer", d.ID, d.Visit), version: sheetVersion(files), findings: make(map[int]sheetFinding)}
}
func (s *sheetDesk) shared() bool {
	return s.mode == modeBoard || s.mode == modeDiscussion || s.mode == modeAdaptive
}

func (s *sheetDesk) instructions(parts []sheetPart) string {
	if !s.shared() {
		return ""
	}
	var roster []string
	for _, p := range parts {
		if p.peer == nil {
			roster = append(roster, p.ID)
		}
	}
	prompt := " Name precise claims as record.field (e.g. row.amount_cents). Omit out-of-scope and N/A fields. Only if an essential document check is missing, propose one extra as extra:{id,goal,inputs,product,check}. No duplicate work."
	if s.mode == modeDiscussion || s.mode == modeAdaptive {
		prompt += " Name one concrete uncertainty or possible error for a relevant colleague to check against the source, if any. Use question (a single short string) and to (another part ID from " + jsonText(roster) + ")."
	}
	return prompt
}

// Only verbatim bytes from a validated citation become a fact. Classifications
// stay attributed hypotheses even if quoted correctly. Every message points
// at both its source and its interpretation, scoped to this table version.
func (s *sheetDesk) post(ctx context.Context, d *wfaDocument, from, to, part, kind, body, art string, r sheetReview, reply string) (string, error) {
	var refs []board.RecordRef
	for _, item := range []struct{ kind, summary string }{{"fact", r.Quote}, {kind, body}} {
		id, err := s.db.AddFact(ctx, board.Fact{ChallengeID: s.doc, CreatorOperator: from, Kind: item.kind, Title: fmt.Sprintf("WFA %s v%d %s %s", s.version, s.visit, part, r.Path), Summary: item.summary, EvidenceArtifactID: art})
		if err != nil {
			return "", err
		}
		refs = append(refs, board.RecordRef{Kind: board.RecFact, ID: id})
	}
	mk := board.MsgFinding
	if reply != "" {
		mk = board.MsgReply
	} else if kind == "question" || kind == "conflict" {
		mk = board.MsgNote
	}
	msg, dropped, err := s.db.PostMessage(ctx, board.ChatMessage{Channel: s.doc, AuthorOperator: from, AuthorRole: "reviewer", Kind: mk, ReplyTo: reply, ArtifactID: art, BasedOn: refs,
		Body: fmt.Sprintf("@%s [%s %s %s] Independent document review: %s", to, part, kind, art, body)})
	if err != nil {
		return "", err
	}
	if len(dropped) != 0 {
		return "", fmt.Errorf("missing table evidence for %s", part)
	}
	d.Metrics.Messages++
	return msg.ID, nil
}

// Only explicitly routed message IDs enter a packet. Global chat, previous
// visits, the reader's own findings and foreign evidence are never imported.
func (s *sheetDesk) packet(ctx context.Context, reader string, ids []string) (sheetPacket, error) {
	box := sheetPacket{db: s.db}
	if len(ids) == 0 {
		return box, nil
	}
	unread, err := s.db.UnreadFor(ctx, reader, s.doc)
	if err != nil {
		return box, err
	}
	lines := map[string]board.ChatMessage{}
	for _, m := range unread {
		if m.Channel == s.doc {
			lines[m.ID] = m
		}
	}
	prefix := fmt.Sprintf("WFA %s v%d ", s.version, s.visit)
	for _, id := range ids {
		m, ok := lines[id]
		if !ok || len(m.BasedOn) != 2 || m.AuthorOperator == reader {
			return box, fmt.Errorf("invalid WFA message route")
		}
		item := sheetMail{Message: id, Evidence: m.ArtifactID, author: m.AuthorOperator}
		for _, ref := range m.BasedOn {
			f, e := s.db.FactOf(ctx, s.doc, ref.ID)
			if e != nil {
				return box, e
			}
			if f == nil || ref.Kind != board.RecFact || f.CreatorOperator != m.AuthorOperator || f.EvidenceArtifactID != m.ArtifactID || !strings.HasPrefix(f.Title, prefix) {
				return box, fmt.Errorf("mismatched WFA evidence")
			}
			item.Part, item.Source, _ = strings.Cut(strings.TrimPrefix(f.Title, prefix), " ")
			if f.Kind == "fact" {
				item.Quote = f.Summary
			} else {
				item.Kind, item.Text = f.Kind, f.Summary
			}
		}
		if item.Text == "" || item.Quote == "" || !strings.Contains(s.sources[item.Source], item.Quote) {
			return box, fmt.Errorf("missing source or finding")
		}
		if s.mode == modeAdaptive && item.Kind == "hypothesis" && strings.HasPrefix(item.Text, "Cell evidence ") {
			if err = json.Unmarshal([]byte(strings.TrimPrefix(item.Text, "Cell evidence ")), &item.cellEvidence); err != nil {
				return box, err
			}
			item.Text = "Independent table proposal"
		}
		box.data = append(box.data, item)
		box.ids = append(box.ids, id)
	}
	return box, nil
}

func (s *sheetDesk) accept(ctx context.Context, d *wfaDocument, i int, agent *sheetSession, r sheetReview, artifact string, tabular bool) error {
	p := d.Parts[i]
	kind, reply, to := "hypothesis", "", s.owner
	if !tabular {
		to = fmt.Sprintf("document%d", d.Visit)
	}
	body := r.Note
	if x := p.peer; x != nil {
		prev := s.findings[x.source]
		if x.directed {
			reply = x.message
			to = prev.session.worker
		}
		if r.Reference == d.Parts[x.source].ID {
			d.Metrics.PeerCitations++
		}
		body = fmt.Sprintf("Review of %s (%s): %s", d.Parts[x.source].ID, r.Status, r.Note)
		before := s.findings[x.target].result.Claims
		for key, value := range r.Claims {
			if old, ok := before[key]; ok && comparableClaim(old) && comparableClaim(value) {
				d.Metrics.ComparableClaims++
				if !strings.EqualFold(old, value) {
					d.Metrics.ChangedClaims++
					if strings.EqualFold(value, prev.result.Claims[key]) {
						d.Metrics.FollowedPeer++
					}
				}
			}
		}
		if x.closing && x.field != "" && r.Reference == d.Parts[x.source].ID &&
			comparableClaim(r.Claims[x.field]) && strings.EqualFold(r.Claims[x.field], prev.result.Claims[x.field]) {
			kind = "decision"
			d.Metrics.Resolved++
			body = fmt.Sprintf("Peer agreement on %s = %s, recheck before submission. %s", x.field, r.Claims[x.field], body)
		}
	}
	if p.Cells != nil {
		body = "Cell evidence " + jsonText(cellEvidence{Values: r.Claims, Doubt: r.Doubt})
		reply = p.Cells.Referral
		if reply != "" && r.Reference != "" {
			if m, err := s.db.Message(ctx, reply); err == nil && m != nil && strings.Contains(m.Body, "["+r.Reference+" ") {
				d.Metrics.PeerCitations++
			}
		}
	} else if len(r.Claims) > 0 {
		body += "\nClaims: " + jsonText(r.Claims)
	}
	id, err := s.post(ctx, d, agent.worker, to, p.ID, kind, body, artifact, r, reply)
	if err != nil {
		return err
	}
	if reply != "" {
		d.Metrics.Replies++
	}
	s.findings[i] = sheetFinding{agent, r, id, artifact}
	s.ownerMail = append(s.ownerMail, id)
	if x := p.peer; x != nil && x.directed && !x.closing {
		s.threads = append(s.threads, sheetExchange{source: i, target: x.source, message: id, directed: true, closing: true, field: x.field})
	}
	return nil
}

func comparableClaim(value string) bool {
	v := partKey(value)
	return v != "" && v != "na" && v != "n a" && v != "none" && v != "unknown" && !strings.HasPrefix(v, "not applicable")
}

// An assistant may propose a missing check, but cannot allocate slots, write
// files, publish, or unlock its own prerequisites. Limit additions per visit.
func (s *sheetDesk) propose(d *wfaDocument, files documentExcerpts, extra *sheetPart) {
	if extra == nil || !s.shared() {
		return
	}
	if s.added >= 2 || len(d.Parts) >= maxSheetParts || len(extra.Inputs) == 0 || writerOwned(*extra, sheetFormats[d.ID].output) {
		d.Metrics.ExtraRejected++
		return
	}
	raw := slices.Clone(d.Parts)
	checked, dupes, err := compileParts(append(raw, *extra), files)
	if err != nil || dupes > 0 || len(checked) != len(d.Parts)+1 {
		d.Metrics.ExtraRejected++
		return
	}
	d.Parts = append(d.Parts, checked[len(checked)-1])
	d.Metrics.Extras++
	d.Metrics.Proposed++
	s.added++
}
