package main

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The password of the management page as the command reads it: from an
// environment variable, never from a flag.

// pagePassword is long enough for the page.
const pagePassword = "correct horse battery"

// pageEnv is the variable the tests put the password in.
const pageEnv = "HIVESTRIKE_TEST_PAGE_PASSWORD"

// pageOutput is what the running command writes, kept under a lock: the
// command keeps writing while the test reads.
type pageOutput struct {
	mu  sync.Mutex
	out strings.Builder
}

func (o *pageOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.out.Write(p)
}

// text is what the command wrote so far.
func (o *pageOutput) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.out.String()
}

// freePort is a port nothing listens on now.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// startPage runs the real command in ui mode with the page on addr and the
// password in pageEnv, and returns once the page answers. It answers where
// the command's output goes, which is still being written to.
func startPage(t *testing.T, bin, addr string) (*pageOutput, func()) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(bin, "-local", "-scripted", "-mode", "ui", "-ui-listen", addr, "-ui-password-env", pageEnv,
		"-tick", "300ms", "-duration", "20s", "-data", filepath.Join(dir, "data"), "-catalog", filepath.Join(dir, "no-catalog.yaml"))
	cmd.Env = append(os.Environ(), pageEnv+"="+pagePassword)
	out := &pageOutput{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	// ended is closed when the command has exited; exitErr is how.
	ended := make(chan struct{})
	var exitErr error
	go func() { exitErr = cmd.Wait(); close(ended) }()
	// stop ends the command the way a host does, and waits for it: what it
	// wrote is complete after that. It is done once, by the test or by the
	// cleanup, whichever comes first.
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = cmd.Process.Signal(os.Interrupt)
			select {
			case <-ended:
			case <-time.After(15 * time.Second):
				_ = cmd.Process.Kill()
				<-ended
			}
		})
	}
	t.Cleanup(stop)
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		done := false
		select {
		case <-ended:
			done = true
		default:
		}
		if done {
			t.Fatalf("the command ended before the page listened (%v):\n%s", exitErr, out.text())
		}
		resp, err := http.Get("http://" + addr + "/")
		if err == nil {
			resp.Body.Close()
			return out, stop
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the page never listened on %s:\n%s", addr, out.text())
	return nil, nil
}

// askPage makes one request of the running page.
func askPage(t *testing.T, addr, path, authorization string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("GET", "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// With the password in its environment variable the command serves the page
// where the address says, asks for the password on a read, answers it with
// the password, and writes the password nowhere.
func TestTheCommandServesThePageWithAPassword(t *testing.T) {
	bin := build(t)
	addr := freePort(t)
	out, stop := startPage(t, bin, addr)
	if status, _ := askPage(t, addr, "/api/overview", ""); status != http.StatusUnauthorized {
		t.Fatalf("a read waits for the password, got %d", status)
	}
	if status, body := askPage(t, addr, "/", ""); status != http.StatusOK || !strings.Contains(body, "gate-form") {
		t.Fatalf("the page itself is served before the password is given, so the box that asks for it can be shown: %d", status)
	}
	if status, _ := askPage(t, addr, "/api/overview", "Bearer "+pagePassword); status != http.StatusOK {
		t.Fatalf("a read with the password is answered, got %d", status)
	}
	// The command is stopped as a host stops it, and its whole output is read
	// then: the line it writes at the end is in it too.
	stop()
	if strings.Contains(out.text(), pagePassword) {
		t.Fatalf("the password is written nowhere in the log:\n%s", out.text())
	}
	// The line that says where the page is says it asks for the password.
	if !strings.Contains(out.text(), "it asks for its password on every request") || !strings.Contains(out.text(), "management page on http://"+addr) {
		t.Fatalf("the start of the run says where the page is and that it asks for its password:\n%s", out.text())
	}
	if !strings.Contains(out.text(), "requests to the management page came without the right password") {
		t.Fatalf("the end of the run says how many requests came without the right password:\n%s", out.text())
	}
}

// A variable that is not set, or one that holds a password too short to
// protect the page, ends the command with the status of a setup that cannot
// run, before anything listens.
func TestTheCommandRefusesAPasswordItCannotUse(t *testing.T) {
	bin := build(t)
	for _, tc := range []struct{ value, want string }{
		{"", "HIVESTRIKE_TEST_PAGE_PASSWORD is not set or is empty"},
		{"short", "at least 12 characters"},
	} {
		dir := t.TempDir()
		cmd := exec.Command(bin, "-check", "-local", "-scripted", "-mode", "ui", "-ui-listen", "127.0.0.1:0",
			"-ui-password-env", pageEnv, "-data", filepath.Join(dir, "data"), "-catalog", filepath.Join(dir, "no-catalog.yaml"))
		cmd.Env = append(stripEnv(os.Environ(), pageEnv), pageEnv+"="+tc.value)
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 2 {
			t.Fatalf("a password %q ends the command with 2, got %v\n%s", tc.value, err, out)
		}
		if !strings.Contains(string(out), tc.want) {
			t.Fatalf("a password %q is refused and the reason says %q:\n%s", tc.value, tc.want, out)
		}
	}
}

// The password is for the page: naming its variable in ctf mode, which opens
// no page, is a mistake and ends the command with 2.
func TestTheCommandRefusesAPagePasswordWithoutThePage(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	cmd := exec.Command(bin, "-check", "-local", "-scripted", "-ui-password-env", pageEnv,
		"-data", filepath.Join(dir, "data"), "-catalog", filepath.Join(dir, "no-catalog.yaml"))
	cmd.Env = append(os.Environ(), pageEnv+"="+pagePassword)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(out), "-ui-password-env is for -mode ui") {
		t.Fatalf("a page password without the page is refused with 2, got %v\n%s", err, out)
	}
}

// A configuration with models but none of the fast tier is one that cannot
// run: the scout of every challenge is sent with that tier. -check says so
// and ends with 2, so the watchdog does not restart it.
func TestCheckRefusesModelsButNoneOfTheFastTier(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("data_dir: "+filepath.Join(dir, "data")+"\nmodels:\n  - id: only-code\n    tier: code\n    model: none\n"),
		0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "-check", "-config", cfg, "-catalog", filepath.Join(dir, "none.yaml")).CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("a configuration with no model of the fast tier ends -check with 2, got %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "no model profile of the fast tier") {
		t.Fatalf("the reason is said:\n%s", out)
	}
}

// stripEnv takes one variable out of an environment.
func stripEnv(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
