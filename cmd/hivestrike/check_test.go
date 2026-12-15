package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// -check reads the range's list once. It is the one moment before an
// unattended run where a wrong address or a wrong token can be told from a
// range that is merely quiet, so what it prints is what an operator needs.
// These tests run the real command against a platform that answers what the
// TSecBench document says. The tokens they use are made up.

// fakePlatform is a TSecBench platform for -check. It answers the list of
// challenges with the status and body it holds, and nothing else.
type fakePlatform struct {
	mu     sync.Mutex
	status int
	body   string
	// asked and auth are what the last call carried.
	asked int
	auth  string
}

func (f *fakePlatform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	f.auth = r.Header.Get("BENCHMARK_TOKEN")
	if r.URL.Path != "/openapi/v1/challenges" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.status)
	_, _ = io.WriteString(w, f.body)
}

// seen reports how many calls came and which token the last one carried.
func (f *fakePlatform) seen() (asked int, auth string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked, f.auth
}

func (f *fakePlatform) answer(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, body
}

// listOK is a list with two challenges, one of them half done.
const listOK = `[{"unique_code":"c1","description":"a web challenge","difficulty":"easy","level":1,
	"total_score":100,"flag_count":2,"correct_flag_count":1,"is_completed":false,
	"container_status":"stopped","container_addr":[]},
	{"unique_code":"c2","description":"a binary challenge","difficulty":"hard","level":3,
	"total_score":200,"flag_count":1,"correct_flag_count":0,"is_completed":false,
	"container_status":"stopped","container_addr":[]}]`

// checkOnRange runs the real command with -check against a platform, on a
// range named by its target, and answers what it printed and how it ended.
// The environment carries the range's address and token under the names the
// platform issues them in; no model key is needed, as -scripted asks for one.
func checkOnRange(t *testing.T, platform *fakePlatform, target, token string) (out string, code int) {
	t.Helper()
	srv := httptest.NewServer(platform)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cmd := exec.Command(build(t), "-check", "-target", target, "-local", "-scripted",
		"-catalog", filepath.Join(dir, "none.yaml"), "-data", filepath.Join(dir, "data"))
	// The environment of the test says nothing about any range: what the
	// command sees of one is what this test sets.
	cmd.Env = rangeEnv(srv.URL, token)
	raw, err := cmd.CombinedOutput()
	code = 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("run -check: %v\n%s", err, raw)
	}
	return string(raw), code
}

// rangeEnv is an environment for the command with the range's address and
// token, and without anything else a range would recognise: a variable of
// the machine the tests run on must not stand in for one the test set. What
// is kept is what a process needs to run at all.
func rangeEnv(baseURL, token string) []string {
	keep := map[string]bool{"PATH": true, "HOME": true, "TMPDIR": true, "USER": true, "LANG": true, "LC_ALL": true}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if keep[name] {
			env = append(env, kv)
		}
	}
	return append(env, "BENCHMARK_BASE_URL="+baseURL, "BENCHMARK_TOKEN="+token)
}

// A range the engine does not know is refused before anything is run, with
// the names it does know.
func TestCheckRefusesARangeItDoesNotKnow(t *testing.T) {
	platform := &fakePlatform{}
	out, code := checkOnRange(t, platform, "ctf365", "TOKEN")
	if code != 2 || !strings.Contains(out, "ctf365") || !strings.Contains(out, "tsecbench") {
		t.Fatalf("an unknown range must end the command with 2 and name the known ones: code=%d\n%s", code, out)
	}
	if asked, _ := platform.seen(); asked != 0 {
		t.Fatalf("nothing may be asked of a platform before the range is known to the engine, it was asked %d times", asked)
	}
}

// A range that answers: the command says what the range holds, reads the
// list once and nothing more, and ends well.
func TestCheckReadsTheRangeOnceAndEndsWell(t *testing.T) {
	platform := &fakePlatform{status: 200, body: listOK}
	out, code := checkOnRange(t, platform, "tsecbench", "TOKEN-OK")
	if code != 0 || !strings.Contains(out, "2 challenges, 0 complete, 1 of 3 flags taken") || !strings.Contains(out, "configuration and wiring are fine") {
		t.Fatalf("code=%d\n%s", code, out)
	}
	if asked, auth := platform.seen(); asked != 1 || auth != "TOKEN-OK" {
		t.Fatalf("the list is read once with the token, got %d calls and token %q", asked, auth)
	}
	// Nothing is left on the range by a look.
	for _, word := range []string{"started", "closed"} {
		if strings.Contains(out, "[range] "+word) {
			t.Fatalf("-check must not start or close anything, its log says: %s", out)
		}
	}
}

// Each way a range cannot be used ends the command with 2 and says which
// one it was.
func TestCheckEndsWithTwoWhenTheRangeCannotBeUsed(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		says   string
	}{
		{"unknown token", 400, `{"code":"task_not_found","message":"no such task","detail":{}}`, "does not know this task"},
		{"ended task", 400, `{"code":"invalid_state","message":"task is finished","detail":{}}`, "ended"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			platform := &fakePlatform{status: 0, body: ""}
			platform.answer(tc.status, tc.body)
			out, code := checkOnRange(t, platform, "tsecbench", "TOKEN-1")
			if code != 2 || !strings.Contains(out, "the range cannot be used") || !strings.Contains(out, tc.says) {
				t.Fatalf("code=%d\n%s", code, out)
			}
			if strings.Contains(out, "configuration and wiring are fine") {
				t.Fatalf("a range that cannot be used must not be called fine: %s", out)
			}
		})
	}
}

// A check is a look, not a run. On the penetration-test range the end of a
// run writes a report; the check must not write it, or a look at the
// configuration between two runs would replace the report of the first with
// one that says nothing was found.
//
// Building the engine makes the database and the two working directories in
// the data directory, on every range, and a check builds the engine: that is
// not what this test is about.
func TestACheckLeavesTheReportOfTheEarlierRunAndWritesNothing(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	earlier := filepath.Join(data, "pentest-report.md")
	const reportOfTheEarlierRun = "# The test of yesterday\n\nA finding that was checked.\n"
	if err := os.WriteFile(earlier, []byte(reportOfTheEarlierRun), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := filepath.Join(dir, "scope.yaml")
	if err := os.WriteFile(scope, []byte("title: A check\ntargets:\n  - id: web-01\n    address: [127.0.0.1:9]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	// A fast-tier profile is what every configuration that can run needs.
	conf := "data_dir: " + data + "\ntarget: manual\nmanual:\n  scope_file: " + scope +
		"\nmodels:\n  - id: none\n    tier: fast\n    model: none\n    base_url: http://127.0.0.1:9/v1\n    api_key_env: HIVESTRIKE_TEST_CHECK_KEY\n"
	if err := os.WriteFile(cfg, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-check", "-config", cfg, "-catalog", filepath.Join(dir, "none.yaml"))
	cmd.Env = append(rangeEnv("http://127.0.0.1:9", ""), "HIVESTRIKE_TEST_CHECK_KEY=not-a-key")
	out, err := cmd.CombinedOutput()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("run -check: %v\n%s", err, out)
	}
	if code != 0 || !strings.Contains(string(out), "configuration and wiring are fine") {
		t.Fatalf("the check ends well: code=%d\n%s", code, out)
	}
	// The report of the earlier run is where it was, as it was.
	got, err := os.ReadFile(earlier)
	if err != nil {
		t.Fatalf("the report of the earlier run is gone: %v\n%s", err, out)
	}
	if string(got) != reportOfTheEarlierRun {
		t.Fatalf("the check replaced the report of the earlier run:\n%s", got)
	}
	// A check is not a run, and its log must not say a run ended: the line
	// that says a report was written, and the one that closes the log of a
	// run, belong to a run.
	for _, word := range []string{"penetration report written", "stopped:", "report written to"} {
		if strings.Contains(string(out), word) {
			t.Fatalf("the log of a check must not say %q:\n%s", word, out)
		}
	}
}
