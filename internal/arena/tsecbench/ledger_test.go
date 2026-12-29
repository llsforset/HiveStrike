package tsecbench

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/llsforset/blacklance/internal/arena"
	"github.com/llsforset/blacklance/internal/board"
)

// The engine hands every flag to a ledger, and the ledger speaks to a
// platform through arena.Client: accepted or not, and an error when the
// answer did not arrive. The TSecBench adapter is a range, whose Submit
// answers a verdict. What follows is the bridge between the two, and what
// the ledger makes of each verdict.

// openLedger wires a ledger over the adapter and answers the board it writes.
func openLedger(t *testing.T, c *Client) (*arena.FlagLedger, *board.Board) {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return arena.NewFlagLedger(b, c), b
}

func ledgerStatus(t *testing.T, b *board.Board, flag string) string {
	t.Helper()
	var status string
	err := b.DB().QueryRowContext(context.Background(), `SELECT status FROM flag_ledger WHERE flag_value = ?`, flag).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	return status
}

// A correct flag is accepted and stays accepted on the ledger.
func TestALedgerOverTheAdapterAcceptsACorrectFlag(t *testing.T) {
	c := clientWith(func(*http.Request) (int, string) {
		return 200, `{"correct":true,"awarded":50,"cumulative_score":50,"correct_flag_count":1,"total_flag_count":2,"matched_flag_index":0}`
	})
	ledger, b := openLedger(t, c)
	accepted, err := ledger.RecordAndSubmit(context.Background(), "c1", "flag{a}", "")
	if err != nil || !accepted {
		t.Fatalf("a correct flag must be accepted: accepted=%v err=%v", accepted, err)
	}
	if got := ledgerStatus(t, b, "flag{a}"); got != "accepted" {
		t.Fatalf("the ledger must remember the flag as accepted, got %q", got)
	}
	// The ledger keeps it: the same flag is never sent twice.
	accepted, err = ledger.RecordAndSubmit(context.Background(), "c1", "flag{a}", "")
	if err != nil || !accepted || ledgerStatus(t, b, "flag{a}") != "accepted" {
		t.Fatalf("an accepted flag is answered from the ledger without being sent again: accepted=%v err=%v", accepted, err)
	}
}

// A wrong flag is refused. It stays refused: the ledger must not keep sending
// it, since a wrong submission is written as costing score.
func TestALedgerOverTheAdapterKeepsAWrongFlagRefused(t *testing.T) {
	var asked int
	c := clientWith(func(*http.Request) (int, string) {
		asked++
		return 200, `{"correct":false,"awarded":0,"cumulative_score":0,"correct_flag_count":0,"total_flag_count":2,"matched_flag_index":null}`
	})
	ledger, b := openLedger(t, c)
	accepted, err := ledger.RecordAndSubmit(context.Background(), "c1", "flag{wrong}", "")
	if err != nil || accepted {
		t.Fatalf("a wrong flag must be refused: accepted=%v err=%v", accepted, err)
	}
	if got := ledgerStatus(t, b, "flag{wrong}"); got != "rejected" {
		t.Fatalf("the ledger must remember the flag as rejected, got %q", got)
	}
	ledger.RecordAndSubmit(context.Background(), "c1", "flag{wrong}", "")
	if err := ledger.RetryPending(context.Background(), 16); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("a refused flag must not be sent again, the platform was asked %d times", asked)
	}
}

// A repeated correct flag answers duplicate. The platform already holds the
// flag, so it is answered as accepted: a challenge must not stay open because
// a flag of its own was sent twice.
func TestALedgerOverTheAdapterReadsADuplicateAsAccepted(t *testing.T) {
	c := clientWith(func(*http.Request) (int, string) {
		return 409, `{"code":"duplicate","message":"the same flag was submitted again","detail":{}}`
	})
	ledger, b := openLedger(t, c)
	accepted, err := ledger.RecordAndSubmit(context.Background(), "c1", "flag{again}", "")
	if err != nil || !accepted {
		t.Fatalf("a duplicate is a flag the platform already holds: accepted=%v err=%v", accepted, err)
	}
	if got := ledgerStatus(t, b, "flag{again}"); got != "accepted" {
		t.Fatalf("the ledger must remember it as accepted, got %q", got)
	}
}

// The task ended before the flag was sent. The flag is recorded as refused
// for good: there is nothing left to score, and a pending flag would be sent
// again on every tick of a task that is over.
func TestALedgerOverTheAdapterStopsWhenTheTaskIsOver(t *testing.T) {
	var asked int
	c := clientWith(func(*http.Request) (int, string) {
		asked++
		return 400, `{"code":"invalid_state","message":"task is finished","detail":{}}`
	})
	ledger, b := openLedger(t, c)
	accepted, err := ledger.RecordAndSubmit(context.Background(), "c1", "flag{late}", "")
	if err != nil || accepted {
		t.Fatalf("nothing can be scored after the task ended: accepted=%v err=%v", accepted, err)
	}
	if got := ledgerStatus(t, b, "flag{late}"); got != "rejected" {
		t.Fatalf("the flag must not wait for a retry, got %q", got)
	}
	if err := ledger.RetryPending(context.Background(), 16); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("the platform must not be asked again, it was asked %d times", asked)
	}
}

// No answer at all: the flag waits on the ledger and is sent again.
func TestALedgerOverTheAdapterKeepsAFlagWithNoAnswer(t *testing.T) {
	ledger, b := openLedger(t, offline())
	accepted, err := ledger.RecordAndSubmit(context.Background(), "c1", "flag{later}", "")
	if err == nil || accepted {
		t.Fatalf("with no answer the flag is neither accepted nor refused: accepted=%v err=%v", accepted, err)
	}
	if got := ledgerStatus(t, b, "flag{later}"); got != "pending" {
		t.Fatalf("the flag must wait for a retry, got %q", got)
	}
}
