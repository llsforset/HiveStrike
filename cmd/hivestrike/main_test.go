package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// build makes the real command line, so the test covers flag parsing and the
// process life cycle and not only the library.
func build(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("the command line test builds and runs the real binary")
	}
	bin := filepath.Join(t.TempDir(), "hivestrike")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

type reportJSON struct {
	Solved     int `json:"solved"`
	Challenges []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"challenges"`
	Tokens struct {
		Tokens int64 `json:"tokens"`
		Calls  int64 `json:"calls"`
	} `json:"tokens"`
	Flags struct {
		Accepted int `json:"accepted"`
		Refused  int `json:"refused"`
		Waiting  int `json:"waiting"`
	} `json:"flags"`
	Guard map[string]int64 `json:"guard"`
}

func TestCommandLineRehearsesTheWholeEngine(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	report := filepath.Join(dir, "nested", "report.json")
	// The data directory defaults to a scratch directory unless -data says
	// otherwise, and a missing YAML is fine for a rehearsal.
	cmd := exec.Command(bin, "-local", "-scripted", "-tick", "300ms", "-duration", "60s", "-until-solved",
		"-data", data, "-report", report, "-catalog", filepath.Join(dir, "no-catalog.yaml"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hivestrike exited with %v\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{"# HiveStrike run report", "7 of 7 challenges solved", "report written to " + report} {
		if !strings.Contains(text, want) {
			t.Fatalf("output should contain %q:\n%s", want, out)
		}
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	var r reportJSON
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("report json: %v\n%s", err, raw)
	}
	if r.Solved != 7 || len(r.Challenges) != 7 || r.Flags.Accepted != 7 || r.Flags.Refused != 0 || r.Flags.Waiting != 0 {
		t.Fatalf("report: %+v", r)
	}
	for _, c := range r.Challenges {
		if c.Status != "solved" {
			t.Fatalf("%s ended as %s", c.ID, c.Status)
		}
	}
	if r.Guard["cmd_guard"] < 7 {
		t.Fatalf("the out-of-scope probes must be refused and recorded: %v", r.Guard)
	}
	// A second start on the same blackboard finds nothing left to do and exits cleanly.
	out2, err := exec.Command(bin, "-local", "-scripted", "-tick", "300ms", "-duration", "4s", "-data", data).CombinedOutput()
	if err != nil {
		t.Fatalf("second run exited with %v\n%s", err, out2)
	}
	if !strings.Contains(string(out2), "7 of 7 challenges solved") {
		t.Fatalf("a resumed run must keep its solved challenges:\n%s", out2)
	}
}

func TestCheckRefusesAConfigWithoutModels(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("data_dir: "+filepath.Join(dir, "data")+"\nmodels: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "-check", "-config", cfg, "-catalog", filepath.Join(dir, "none.yaml")).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "no model profile configured") {
		t.Fatalf("a run without models must be refused before it starts, got err=%v\n%s", err, out)
	}
	started := time.Now()
	out, err = exec.Command(bin, "-check", "-local", "-scripted", "-data", filepath.Join(dir, "data2"),
		"-catalog", filepath.Join(dir, "none.yaml")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "configuration and wiring are fine") {
		t.Fatalf("-check on a sound setup: err=%v\n%s", err, out)
	}
	if time.Since(started) > 30*time.Second {
		t.Fatalf("-check should return at once, took %s", time.Since(started))
	}
}

// A rehearsal proves the engine from an empty board. Without -data, every
// rehearsal gets a directory of its own: the second one must run as many bees
// as the first, not find a solved board and report a success it did not earn.
func TestEachRehearsalStartsFromAnEmptyBoard(t *testing.T) {
	bin := build(t)
	tmp := t.TempDir()
	for run := 1; run <= 2; run++ {
		report := filepath.Join(tmp, "report.json")
		cmd := exec.Command(bin, "-local", "-scripted", "-tick", "300ms", "-duration", "60s", "-until-solved",
			"-report", report, "-catalog", filepath.Join(tmp, "no-catalog.yaml"))
		cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "HIVESTRIKE_DATA_DIR=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("rehearsal %d exited with %v\n%s", run, err, out)
		}
		raw, err := os.ReadFile(report)
		if err != nil {
			t.Fatalf("rehearsal %d: read report: %v", run, err)
		}
		var r reportJSON
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("rehearsal %d: report json: %v", run, err)
		}
		if r.Solved != 7 || r.Flags.Accepted != 7 || r.Flags.Refused != 0 || r.Tokens.Tokens <= 0 {
			t.Fatalf("rehearsal %d must solve everything from scratch: solved=%d flags=%+v tokens=%+v", run, r.Solved, r.Flags, r.Tokens)
		}
	}
}
