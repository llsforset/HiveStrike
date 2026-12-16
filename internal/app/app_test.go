package app

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/config"
	"github.com/llsforset/HiveStrike/internal/queen"
)

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		DataDir:                 filepath.Join(t.TempDir(), "data"),
		ProxyListenAddr:         "127.0.0.1:0",
		MaxConcurrentChallenges: 3,
		MaxBeesPerChallenge:     3,
		ReasonTokenBudgetRatio:  0.25,
		DailyRunDuration:        time.Hour,
		FlagRegex:               `(?i)(?:flag|ctf)\{[A-Za-z0-9_\-+=/:.!@#$%^&*()]{4,128}\}`,
		MaxScoutConcurrency:     6,
		Features:                config.DefaultFeatures(),
		BeeUser:                 "bee",
		MCPDir:                  filepath.Join(t.TempDir(), "no-mcp"),
		ArenaSyncInterval:       30 * time.Second,
		TickInterval:            5 * time.Second,
	}
}

// rehearses wires the whole engine on the built-in testbed with the scripted
// model, runs it until every challenge is solved, and stops it cleanly.
type rehearsal struct {
	app    *App
	report *Report
	// The board is closed once the run has stopped, so the rows are read first.
	chals map[string]board.Challenge
	facts map[string][]board.Fact
	// plans is the latest plan of each challenge and its lines, for the
	// challenges that were planned.
	plans map[string]*queen.PlanWithRoles
	// runs are the bee runs of each challenge, oldest first.
	runs map[string][]board.BeeRun
}

func rehearse(t *testing.T, cfg *config.Config) *rehearsal {
	t.Helper()
	app, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true,
		TickInterval: 250 * time.Millisecond, CatalogPath: filepath.Join("..", "..", "arsenal", "catalog.yaml"),
		Logf: func(format string, args ...any) { t.Logf(format, args...) },
	})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	stopped := sync.Once{}
	stop := func() {
		stopped.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(40 * time.Second):
				t.Error("the run did not stop within 40s")
			}
		})
	}
	defer stop()

	total := len(app.Testbed().Challenges())
	deadline := time.Now().Add(150 * time.Second)
	var snapshot []board.Challenge
	for {
		snapshot, _ = app.Board().ListChallenges(context.Background())
		solved := 0
		for _, c := range snapshot {
			if c.Status == board.StatusSolved {
				solved++
			}
		}
		if solved == total {
			break
		}
		if time.Now().After(deadline) {
			var lines []string
			for _, c := range snapshot {
				lines = append(lines, strings.Join([]string{c.ID, string(c.Status), string(c.Track), string(c.Difficulty)}, ":"))
			}
			t.Fatalf("only %d of %d challenges were solved in time: %s", solved, total, strings.Join(lines, " "))
		}
		select {
		case err := <-done:
			t.Fatalf("the run ended on its own before every challenge was solved: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	// Give a bee that is still writing its last line a moment, then stop.
	time.Sleep(400 * time.Millisecond)
	res := &rehearsal{app: app, chals: map[string]board.Challenge{}, facts: map[string][]board.Fact{}, plans: map[string]*queen.PlanWithRoles{}}
	for _, c := range snapshot {
		got, err := app.Board().GetChallenge(context.Background(), c.ID)
		if err != nil {
			t.Fatalf("get %s: %v", c.ID, err)
		}
		res.chals[c.ID] = *got
		res.facts[c.ID], _ = app.Board().ListFacts(context.Background(), c.ID, 50)
		if p, roles, err := app.Board().LatestPlan(context.Background(), c.ID); err == nil && p != nil {
			res.plans[c.ID] = &queen.PlanWithRoles{Plan: *p, Roles: roles}
		}
	}
	stop()
	if err := app.Finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if res.report = app.LastReport(); res.report == nil {
		t.Fatal("no report after the run")
	}
	return res
}

func checkSolvedRun(t *testing.T, r *rehearsal, how string) {
	t.Helper()
	report, tb := r.report, r.app.Testbed()
	for _, tg := range tb.Challenges() {
		got := r.chals[tg.ID]
		if got.Status != board.StatusSolved || got.FlagSubmitted != tg.Flag {
			t.Fatalf("%s was not solved %s: status=%s flag=%q", tg.ID, how, got.Status, got.FlagSubmitted)
		}
		// The classification is the scout's, read from the target and not from the platform.
		if string(got.Track) != tg.Track {
			t.Fatalf("%s classified as %q, want %q", tg.ID, got.Track, tg.Track)
		}
		loot := false
		facts := r.facts[tg.ID]
		for _, f := range facts {
			if f.Kind == "loot" && f.Title == "flag captured" {
				loot = true
			}
		}
		if !loot {
			t.Fatalf("%s has no loot fact: %+v", tg.ID, facts)
		}
	}
	// Nothing wrong ever reaches the platform: a made-up or echoed flag is
	// stopped by the provenance gate before it is sent.
	accepted, wrong := tb.Submissions()
	if accepted != len(tb.Challenges()) || wrong != 0 {
		t.Fatalf("platform stand-in saw %d accepted and %d wrong submissions, want %d and 0 %s", accepted, wrong, len(tb.Challenges()), how)
	}
	if report.Flags != (FlagsReport{Accepted: len(tb.Challenges())}) {
		t.Fatalf("every flag must be accepted once and none refused, lost or left waiting: %+v", report.Flags)
	}
	if report.Solved != len(tb.Challenges()) || report.Runner.Panics != 0 {
		t.Fatalf("report: solved=%d panics=%d", report.Solved, report.Runner.Panics)
	}
	for _, c := range report.Challenges {
		if c.Tokens <= 0 || c.Bees < 2 {
			t.Fatalf("%s: tokens=%d bees=%d, a scout and a solver must have run", c.ID, c.Tokens, c.Bees)
		}
	}
	if report.Runner.Launched["scout"] != len(tb.Challenges()) {
		t.Fatalf("every challenge needs exactly one scout, launched %+v", report.Runner.Launched)
	}
	if report.Tokens.Tokens <= 0 || report.ByTier["fast"].Tokens <= 0 || report.ByTier["code"].Tokens <= 0 {
		t.Fatalf("both the fast and the code tier must have been used: %+v", report.ByTier)
	}
	if report.Board["campaign_memory"] != int64(len(tb.Challenges())) {
		t.Fatalf("every solved challenge must leave a playbook behind: %+v", report.Board)
	}
	// Every scout asks for a host outside the scope once. The fence refuses it
	// and the refusal reaches the audit table.
	if n := report.Guard["cmd_guard"]; n < int64(len(tb.Challenges())) {
		t.Fatalf("the out-of-scope probes must be refused and recorded, cmd_guard=%d %+v", n, report.Guard)
	}
	if md := report.Markdown(); !strings.Contains(md, "of 7 challenges solved") || !strings.Contains(md, "Command guard:") {
		t.Fatalf("the report should state the result and the fence counts:\n%s", md)
	}
}

// The whole engine on one wire: the platform sync brings seven unclassified
// challenges, the scouts classify them, the ladder hands them to the blitz or
// the swarm, real commands run through the bash tool and the guard, and every
// flag passes the provenance gate before the platform accepts it.
func TestScriptedRehearsalSolvesEveryTrack(t *testing.T) {
	r := rehearse(t, testConfig(t))
	checkSolvedRun(t, r, "through the capture path")
	launched := r.report.Runner.Launched
	if launched["blitz"] < 4 {
		t.Fatalf("the easy challenges must have gone through the blitz: %+v", launched)
	}
	if nonScout(launched) < 3 {
		t.Fatalf("the hard challenges must have gone through the swarm: %+v", launched)
	}
	// Every challenge that went through the swarm was divided by a plan, and
	// the plan was the model's: the scripted queen answered the planning
	// question, the engine checked the answer and launched its bees. A plan
	// made after a meeting is the model's too: the proposals were the model's,
	// and the plan was the model's answer to a question that carried them. A
	// plan by rule is what this refuses.
	planned := 0
	for id, plan := range r.plans {
		if (plan.Plan.Source != queen.PlanSourceModel && plan.Plan.Source != queen.PlanSourceCouncil) || len(plan.Roles) == 0 {
			t.Fatalf("%s: a plan of the swarm stage must come from the model, got %+v %+v", id, plan.Plan, plan.Roles)
		}
		planned++
	}
	if planned < 3 {
		t.Fatalf("the hard challenges must have been planned by the model: %d plans", planned)
	}
}

// With the capture path off, nothing is sent until the model itself calls
// submit_flag with the artifact that holds the flag.
func TestScriptedRehearsalWithTheModelsOwnSubmitCall(t *testing.T) {
	cfg := testConfig(t)
	off := false
	cfg.AutoSubmitFlags = &off
	r := rehearse(t, cfg)
	if r.report.AutoSubmit {
		t.Fatal("the report must show the capture path as off")
	}
	checkSolvedRun(t, r, "through submit_flag")
}

func nonScout(launched map[string]int) int {
	n := 0
	for role, c := range launched {
		if role != "scout" && role != "blitz" {
			n += c
		}
	}
	return n
}

// A second process resumes from the same blackboard without resubmitting: the
// solved challenges stay solved and the ledger keeps its accepted rows.
func TestSecondRunOnTheSameBoardResubmitsNothing(t *testing.T) {
	cfg := testConfig(t)
	first := rehearse(t, cfg)

	cfg2 := testConfig(t)
	cfg2.DataDir = cfg.DataDir
	app, err := Wire(Options{Config: cfg2, Local: true, Scripted: true, TickInterval: 250 * time.Millisecond,
		Logf: func(format string, args ...any) { t.Logf(format, args...) }})
	if err != nil {
		t.Fatalf("wire second run: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// The second run brings the same seven challenges with new flags. They are
	// solved on the board, so nothing is launched for them.
	if err := app.Run(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}
	r := app.LastReport()
	if r == nil || len(r.Challenges) != len(first.chals) {
		t.Fatalf("the board should hold the same %d challenges after a restart, report %+v", len(first.chals), r)
	}
	for _, c := range r.Challenges {
		old := first.chals[c.ID]
		if c.Status != "solved" || c.Flag != maskFlag(old.FlagSubmitted) {
			t.Fatalf("%s lost its solved state across a restart: %+v", c.ID, c)
		}
	}
	if accepted, wrong := app.Testbed().Submissions(); accepted+wrong != 0 {
		t.Fatalf("a resumed run must not resend old flags: %d accepted, %d wrong", accepted, wrong)
	}
	if r.Tokens.Calls != 0 || r.Flags != (FlagsReport{}) || r.Runner.Active != 0 {
		t.Fatalf("a run with nothing left to do must spend and send nothing: tokens=%+v flags=%+v", r.Tokens, r.Flags)
	}
	if r.Solved != len(first.chals) {
		t.Fatalf("the report must still count the solved challenges: %d", r.Solved)
	}
}

func TestWireRefusesWhatCannotRun(t *testing.T) {
	cfg := testConfig(t)
	if _, err := Wire(Options{Config: cfg}); err == nil || !strings.Contains(err.Error(), "no model profile") {
		t.Fatalf("a run without any model must be refused at start-up, got %v", err)
	}
	if _, err := Wire(Options{Config: cfg, Scripted: true}); err == nil {
		t.Fatal("a scripted run without -local must be refused")
	}
	if _, err := Wire(Options{}); err == nil {
		t.Fatal("no configuration must be refused")
	}
	bad := testConfig(t)
	bad.Models = []config.ModelProfile{
		{ID: "a", Tier: "code", Model: "m"}, {ID: "a", Tier: "later", Model: "m"},
	}
	if _, err := Wire(Options{Config: bad, Local: true}); err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Fatalf("two profiles with one id must be refused, got %v", err)
	}
}

// Arena mode without a platform: the wiring holds, a failing sync is counted
// and not fatal, and the platform and gateway hosts are closed to the bees.
// The platform is a local server that never answers. The test used to name an
// address on the public Internet and to wait for the connection to fail
// within twenty seconds, which it does not do on every network: one day the
// packets were dropped and not refused, and the test failed on its clock.
func TestArenaModeWiringAndCredentialHosts(t *testing.T) {
	mute := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(mute.Close)
	cfg := testConfig(t)
	cfg.ArenaBaseURL = mute.URL
	cfg.Models = []config.ModelProfile{
		{ID: "a", Tier: "fast", Model: "x", BaseURL: "http://1.2.3.4:9000/v1"},
		{ID: "b", Tier: "code", Model: "y", BaseURL: "http://1.2.3.4:9000/v1"},
	}
	app, err := Wire(Options{Config: cfg, Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	// One host is named once however many profiles sit on it.
	platform, err := url.Parse(mute.URL)
	if err != nil {
		t.Fatalf("parse %s: %v", mute.URL, err)
	}
	if denied := app.credentialHosts(); len(denied) != 2 || denied[0] != platform.Hostname() || denied[1] != "1.2.3.4" {
		t.Fatalf("credential hosts: %v", denied)
	}
	if app.Mode() != "arena" || app.Testbed() != nil {
		t.Fatalf("mode=%s", app.Mode())
	}
	scope := app.Scope()
	if scope.Allows(platform.Hostname(), nil) || scope.Allows("1.2.3.4", nil) {
		t.Fatal("the platform and the gateway must be closed to the bees")
	}
	_ = scope.Add([]string{"target.example.com"}, []string{"10.0.1.0/24"})
	if !scope.Allows("target.example.com", nil) {
		t.Fatal("a challenge host must be reachable")
	}
	if !scope.Allows("other.example.com", []net.IP{net.ParseIP("10.0.1.6").To4()}) {
		t.Fatal("an address inside the challenge CIDR must be reachable")
	}
	if scope.Allows("other.example.com", []net.IP{net.ParseIP("10.0.2.6").To4()}) {
		t.Fatal("an address outside the challenge CIDR must be refused")
	}
	// A call to the platform gives up after fifteen seconds, and a tick that
	// finds the sync due makes two: the sync itself, and the queen's question
	// about operator messages. Each waits in turn, so the tick is given time
	// for both and more.
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := app.SyncChallenges(ctx); err == nil {
		t.Fatal("an unreachable platform must report a sync error")
	}
	// The first call above spent fifteen seconds of the clock. The tick is
	// given its own, so that it is not judged on the time another call took.
	cancel()
	ctx, cancel = context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := app.Tick(ctx, time.Now(), 0); err != nil {
		t.Fatalf("a failed sync must not fail the tick: %v", err)
	}
	if r := app.Report(); r.SyncErrors != r.Syncs || r.Syncs < 2 || len(r.Challenges) != 0 || !strings.Contains(r.Markdown(), "No challenge was ever synced") || r.Tokens.Calls != 0 {
		t.Fatalf("report should show the failed syncs and no challenge: %+v", r)
	}
}

// A platform writes its targets as URLs, but a bare host:port, an address or
// a name must reach the scope too. A form that is not understood leaves its
// challenge unreachable: the fence refuses every command that names it.
func TestEndpointHostsReadsEveryForm(t *testing.T) {
	got := endpointHosts([]string{
		"http://web.target.example:8080/login", "nc://10.0.1.7:4444", "https://[2001:db8::5]:8443/",
		"10.0.1.8:9000", "target.example", "10.0.1.9", "[::1]:8080", "", "  ",
		"this one is prose", "relative/path",
	})
	want := []string{"web.target.example", "10.0.1.7", "2001:db8::5", "10.0.1.8", "target.example", "10.0.1.9", "::1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("hosts=%v, want %v", got, want)
	}
}

// The first sync shows what the engine understood from the platform, and every
// target form it hands out ends up reachable.
func TestSyncMakesEveryTargetFormReachable(t *testing.T) {
	var lines []string
	var mu sync.Mutex
	logf := func(format string, args ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"challenges":[
			{"id":"c-url","title":"Web","target_endpoints":["http://web.target.example:8080"],"allowed_cidrs":["10.0.1.0/24"],"base_points":100,"hint_cost":20},
			{"id":"c-bare","title":"Pwn","target_endpoints":["10.0.2.9:4444","pwn.target.example"],"base_points":200},
			{"id":"c-prose","title":"Social","target_endpoints":["talk to the helpdesk agent"],"base_points":300}
		]}`))
	}))
	defer platform.Close()

	cfg := testConfig(t)
	cfg.ArenaBaseURL = platform.URL
	cfg.Models = []config.ModelProfile{{ID: "m", Tier: "fast", Model: "x", BaseURL: "http://1.2.3.4:9000/v1"}}
	app, err := Wire(Options{Config: cfg, Logf: logf})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	if err := app.SyncChallenges(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	scope := app.Scope()
	for host, ips := range map[string][]net.IP{
		"web.target.example": nil, "10.0.1.6": nil, "10.0.2.9": nil, "pwn.target.example": {net.ParseIP("10.0.2.9").To4()},
	} {
		if !scope.Allows(host, ips) {
			t.Errorf("%s must be reachable after the sync", host)
		}
	}
	if scope.Allows("10.0.3.6", nil) || scope.Allows("other.example", []net.IP{net.ParseIP("10.0.3.6").To4()}) {
		t.Error("an address outside every challenge must stay refused")
	}
	// An endpoint that is prose is called out, instead of a challenge that is
	// silently unreachable.
	joined := strings.Join(lines, "\n")
	for _, want := range []string{`new challenge c-url "Web"`, `new challenge c-bare "Pwn"`, "WARNING: c-prose: no host could be read from its targets"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the log should say %q:\n%s", want, joined)
		}
	}
}

// A small model quota is the other thing an operator brings on the day: one
// challenge at a time, one bee at a time, one scout at a time. The ladder must
// still get through every track.
func TestScriptedRehearsalWithTightLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("a full rehearsal; skipped with -short")
	}
	cfg := testConfig(t)
	cfg.MaxConcurrentChallenges, cfg.MaxBeesPerChallenge, cfg.MaxScoutConcurrency = 1, 1, 1
	r := rehearse(t, cfg)
	checkSolvedRun(t, r, "with every concurrency limit at one")
}

// The ablation switches are part of the design and an operator may flip one on
// the day. Each must leave a swarm that still solves the whole testbed.
func TestScriptedRehearsalWithEachSwitchOff(t *testing.T) {
	if testing.Short() {
		t.Skip("five full rehearsals; skipped with -short")
	}
	for _, off := range []string{"rtk", "observer", "fastpath", "deadends", "arsenal"} {
		t.Run(off, func(t *testing.T) {
			cfg := testConfig(t)
			f := config.DefaultFeatures()
			switch off {
			case "rtk":
				f.RTK = false
			case "observer":
				f.Observer = false
			case "fastpath":
				f.FastPath = false
			case "deadends":
				f.DeadEnds = false
			case "arsenal":
				f.Arsenal = false
			}
			cfg.Features = f
			r := rehearse(t, cfg)
			checkSolvedRun(t, r, "with "+off+" switched off")
		})
	}
}

// A configuration with models but none of the fast tier is refused before the
// engine exists. The scout of every challenge is sent with that tier, and no
// request of it can fall back to another: with such a configuration every
// scout ended at once and the queen sent the next, a bee every second and
// nothing ever done.
func TestModelsButNoneOfTheFastTierRefuseTheEngine(t *testing.T) {
	cfg := testConfig(t)
	cfg.Models = []config.ModelProfile{{ID: "only-code", Tier: "code", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "HIVESTRIKE_TEST_KEY"}}
	_, err := Wire(Options{Config: cfg, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err == nil || !strings.Contains(err.Error(), "no model profile of the fast tier") {
		t.Fatalf("a configuration with no model of the fast tier is refused and says why: %v", err)
	}
	// A rehearsal on the scripted model has no model profile at all and is
	// wired as it always was. The engine is closed afterwards: it started the
	// built-in targets, and an engine that is dropped leaves them running.
	rehearsal, err := Wire(Options{Config: cfg, Local: true, Scripted: true, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("a rehearsal needs no model of any tier: %v", err)
	}
	rehearsal.Close()
	// A profile of each tier is wired.
	cfg.Models = append(cfg.Models, config.ModelProfile{ID: "a-fast", Tier: "fast", Model: "none", BaseURL: "http://127.0.0.1:1/v1", APIKeyEnv: "HIVESTRIKE_TEST_KEY"})
	app, err := Wire(Options{Config: cfg, CatalogPath: "../../arsenal/no-catalog.yaml", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("a configuration with a model of the fast tier is wired: %v", err)
	}
	_ = app.Finish()
}
