package arena

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/blacklance/internal/board"
)

type fakeArena struct {
	submits int
	valid   map[string]bool
}

func (f *fakeArena) ListChallenges(ctx context.Context) ([]board.Challenge, error) {
	return nil, nil
}
func (f *fakeArena) SubmitFlag(ctx context.Context, chalID, flag string) (bool, string, error) {
	f.submits++
	return f.valid[flag], "ok", nil
}
func (f *fakeArena) UnlockHint(ctx context.Context, chalID string) (string, error) {
	return "try /debug", nil
}
func (f *fakeArena) PollOperatorMessages(ctx context.Context) ([]OperatorMessage, error) {
	return nil, nil
}

func TestFlagLedgerDedupeAndPersistence(t *testing.T) {
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer b.Close()

	fa := &fakeArena{valid: map[string]bool{"flag{real_123}": true}}
	ledger := NewFlagLedger(b, fa)

	ok, err := ledger.RecordAndSubmit(ctx, "c01", "flag{real_123}", "art_1")
	if err != nil || !ok {
		t.Fatalf("first submit failed: ok=%v err=%v", ok, err)
	}
	ok2, err := ledger.RecordAndSubmit(ctx, "c01", "flag{real_123}", "art_2")
	if err != nil || !ok2 {
		t.Fatalf("duplicate submit should return cached accepted: ok=%v err=%v", ok2, err)
	}
	if fa.submits != 1 {
		t.Fatalf("want exactly 1 upstream submit call, got %d", fa.submits)
	}
}

type slowArena struct {
	mu       sync.Mutex
	submits  int
	accepted map[string]bool
	fail     bool
}

func (a *slowArena) ListChallenges(context.Context) ([]board.Challenge, error) { return nil, nil }
func (a *slowArena) SubmitFlag(_ context.Context, _, flag string) (bool, string, error) {
	a.mu.Lock()
	a.submits++
	a.mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	if a.fail {
		return false, "", errors.New("connection reset by peer")
	}
	return a.accepted[flag], "ok", nil
}
func (a *slowArena) UnlockHint(context.Context, string) (string, error) { return "", nil }
func (a *slowArena) PollOperatorMessages(context.Context) ([]OperatorMessage, error) {
	return nil, nil
}

func newLedger(t *testing.T) (*board.Board, *slowArena, *FlagLedger) {
	t.Helper()
	b, err := board.Open(filepath.Join(t.TempDir(), "lance.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	sa := &slowArena{accepted: map[string]bool{"flag{same_capture}": true}}
	return b, sa, NewFlagLedger(b, sa)
}

// A flag found with no platform wired used to crash the whole process.
func TestLedgerWithoutArenaReturnsErrorInsteadOfPanicking(t *testing.T) {
	b, _, _ := newLedger(t)
	if _, err := NewFlagLedger(b, nil).RecordAndSubmit(context.Background(), "c01", "flag{x}", "art"); !errors.Is(err, ErrNoArena) {
		t.Fatalf("want ErrNoArena, got %v", err)
	}
}

// Several operators on one challenge see the same flag and each try to submit it.
func TestConcurrentCapturesProduceOneSubmission(t *testing.T) {
	_, sa, ledger := newLedger(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = ledger.RecordAndSubmit(context.Background(), "c01", "flag{same_capture}", "art")
		}()
	}
	wg.Wait()
	if sa.submits != 1 {
		t.Fatalf("the same flag must be sent exactly once, sent %d times", sa.submits)
	}
	ok, err := ledger.RecordAndSubmit(context.Background(), "c01", "flag{same_capture}", "art")
	if err != nil || !ok {
		t.Fatalf("a later caller must see the flag as accepted: ok=%v err=%v", ok, err)
	}
}

func TestFailedSubmissionStaysPendingAndIsRetried(t *testing.T) {
	ctx := context.Background()
	_, sa, ledger := newLedger(t)
	sa.fail = true
	if _, err := ledger.RecordAndSubmit(ctx, "c01", "flag{same_capture}", "art"); err == nil {
		t.Fatalf("a transport failure must be reported")
	}
	var status string
	_ = ledger.board.DB().QueryRow(`SELECT status FROM flag_ledger WHERE flag_value = 'flag{same_capture}'`).Scan(&status)
	if status != "pending" {
		t.Fatalf("the flag must stay pending on disk, got %q", status)
	}
	sa.fail = false
	// The next commander tick comes seconds later. Retrying at once would spend the
	// whole budget of the flag during a short platform outage.
	if err := ledger.RetryPending(ctx, 16); err != nil {
		t.Fatal(err)
	}
	if sa.submits != 1 {
		t.Fatalf("a failed flag must wait out its backoff before it is sent again, submits=%d", sa.submits)
	}
	_, _ = ledger.board.DB().Exec(`UPDATE flag_ledger SET updated_at = ? WHERE flag_value = 'flag{same_capture}'`, time.Now().Add(-time.Minute).Unix())
	if err := ledger.RetryPending(ctx, 16); err != nil {
		t.Fatal(err)
	}
	_ = ledger.board.DB().QueryRow(`SELECT status FROM flag_ledger WHERE flag_value = 'flag{same_capture}'`).Scan(&status)
	if status != "accepted" || sa.submits != 2 {
		t.Fatalf("retry must resend and record acceptance: status=%q submits=%d", status, sa.submits)
	}
}

// A flag whose retries ran out stays on disk as pending. It used to be marked
// rejected, which threw away a correct flag whenever the platform was down.
func TestExhaustedFlagStaysPendingAndGetsANewBudgetNextRun(t *testing.T) {
	ctx := context.Background()
	b, sa, ledger := newLedger(t)
	sa.fail = true
	sa.accepted["flag{outage}"] = true
	if _, err := ledger.RecordAndSubmit(ctx, "c01", "flag{outage}", "art"); err == nil {
		t.Fatal("a transport failure must be reported")
	}
	_, _ = b.DB().Exec(`UPDATE flag_ledger SET attempts = ?, updated_at = ? WHERE flag_value = 'flag{outage}'`, MaxSubmitAttempts, time.Now().Add(-time.Hour).Unix())
	if err := ledger.RetryPending(ctx, 16); err != nil {
		t.Fatal(err)
	}
	var status string
	_ = b.DB().QueryRow(`SELECT status FROM flag_ledger WHERE flag_value = 'flag{outage}'`).Scan(&status)
	if status != "pending" || sa.submits != 1 {
		t.Fatalf("the retry loop must stop without giving up on the flag: status=%q submits=%d", status, sa.submits)
	}
	// The next day's process starts.
	if err := ledger.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	sa.fail = false
	if err := ledger.RetryPending(ctx, 16); err != nil {
		t.Fatal(err)
	}
	_ = b.DB().QueryRow(`SELECT status FROM flag_ledger WHERE flag_value = 'flag{outage}'`).Scan(&status)
	if status != "accepted" || sa.submits != 2 {
		t.Fatalf("a new run must retry the flag: status=%q submits=%d", status, sa.submits)
	}
}

// A process that died between claiming a flag and recording the answer must
// not leave the flag stuck in "submitting" forever.
func TestRecoverReleasesRowsLeftSubmitting(t *testing.T) {
	ctx := context.Background()
	b, sa, ledger := newLedger(t)
	_, _ = b.DB().Exec(`INSERT INTO flag_ledger (flag_value, challenge_id, artifact_id, status, attempts, created_at, updated_at)
		VALUES ('flag{same_capture}', 'c01', 'art', 'submitting', 1, 1, ?)`, time.Now().Unix())
	if err := ledger.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	sa.accepted["flag{same_capture}"] = true
	if err := ledger.RetryPending(ctx, 16); err != nil {
		t.Fatal(err)
	}
	var status string
	_ = b.DB().QueryRow(`SELECT status FROM flag_ledger WHERE flag_value = 'flag{same_capture}'`).Scan(&status)
	if status != "accepted" {
		t.Fatalf("the recovered flag must be submitted, got %q", status)
	}
}

func TestPlatformMetadataNeverTouchesRuntimeColumns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"challenges":[{"id":"ch-01","title":"Portal","description":"d",
			"target_endpoints":["http://10.0.1.5:8080/"],"allowed_cidrs":["10.0.1.5/32"],
			"base_points":150,"hint_cost":20,"status":"open","track":"misc","difficulty":"easy",
			"flag_submitted":"leak","active_elapsed_sec":9999}]}`))
	}))
	defer srv.Close()
	chals, err := NewHTTPClient(srv.URL, "t").ListChallenges(context.Background())
	if err != nil || len(chals) != 1 {
		t.Fatalf("ListChallenges: %v %v", chals, err)
	}
	c := chals[0]
	if c.ID != "ch-01" || c.Title != "Portal" || c.BasePoints != 150 || c.HintCost != 20 || len(c.TargetEndpoints) != 1 || len(c.AllowedCIDRs) != 1 {
		t.Fatalf("metadata not decoded: %+v", c)
	}
	if c.Status != "" || c.Track != "" || c.Difficulty != "" || c.FlagSubmitted != "" || c.ActiveElapsedSec != 0 {
		t.Fatalf("platform fields must not leak into runtime columns: %+v", c)
	}
}

func TestCountingClientCountsWhatThePlatformDid(t *testing.T) {
	ctx := context.Background()
	_, sa, _ := newLedger(t)
	sa.accepted["flag{right}"] = true
	c := NewCountingClient(sa)
	if ok, _, _ := c.SubmitFlag(ctx, "c01", "flag{right}"); !ok {
		t.Fatal("the right flag must be accepted")
	}
	if ok, _, _ := c.SubmitFlag(ctx, "c01", "flag{wrong}"); ok {
		t.Fatal("a wrong flag must be refused")
	}
	sa.fail = true
	if _, _, err := c.SubmitFlag(ctx, "c01", "flag{later}"); err == nil {
		t.Fatal("an outage must be reported")
	}
	accepted, refused, failed := c.Stats()
	if accepted != 1 || refused != 1 || failed != 1 {
		t.Fatalf("accepted=%d refused=%d failed=%d", accepted, refused, failed)
	}
	// Everything but submission is passed through unchanged.
	if _, err := c.ListChallenges(ctx); err != nil {
		t.Fatalf("list challenges through the counter: %v", err)
	}
}
