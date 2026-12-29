package egress

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvePrecedence(t *testing.T) {
	cfg := Config{
		Enabled:  true,
		ServerID: "srv_global",
		Tools: map[Kind]Tool{
			KindLLM:   {On: true, ServerID: ""},          // pin LLM direct
			KindShell: {On: true, ServerID: "srv_shell"}, // pin shell to specific server
		},
	}
	if d := Resolve(cfg, KindLLM, Session{}); d.UseProxy || d.Via != "tool" {
		t.Fatalf("tool direct override failed: %+v", d)
	}
	if d := Resolve(cfg, KindShell, Session{}); !d.UseProxy || d.ServerID != "srv_shell" || d.Via != "tool" {
		t.Fatalf("tool proxy override failed: %+v", d)
	}
	if d := Resolve(cfg, KindHTTP, Session{}); !d.UseProxy || d.ServerID != "srv_global" || d.Via != "global" {
		t.Fatalf("global fallback failed: %+v", d)
	}
	if d := Resolve(cfg, KindHTTP, Session{Present: true, Enabled: false}); d.UseProxy {
		t.Fatalf("session direct override failed: %+v", d)
	}
	if d := Resolve(cfg, KindHTTP, Session{Present: true, Enabled: true, ServerID: "srv_sess"}); !d.UseProxy || d.ServerID != "srv_sess" || d.Via != "session" {
		t.Fatalf("session server override failed: %+v", d)
	}
}

func TestParseAndEffectiveCommands(t *testing.T) {
	cmds, err := ParseCommands([]string{"nmap, masscan", "ping nmap"})
	if err != nil || strings.Join(cmds, ",") != "nmap,masscan,ping" {
		t.Fatalf("ParseCommands = %v err=%v", cmds, err)
	}
	if _, err := ParseCommands([]string{"bash"}); err == nil {
		t.Fatal("bash must be refused")
	}
	if _, err := ParseCommands([]string{"nmap;rm"}); err == nil {
		t.Fatal("unsafe command name must be refused")
	}
	lists := []CommandList{
		{ID: "def", Name: "Default", Commands: []string{"nmap", "ping"}, IsDefault: true},
		{ID: "fast", Name: "Fast", Commands: []string{"naabu"}},
	}
	if got := EffectiveCommands(nil, "", lists); strings.Join(got, ",") != "nmap,ping" {
		t.Fatalf("default list failed: %v", got)
	}
	if got := EffectiveCommands(nil, "fast", lists); strings.Join(got, ",") != "naabu" {
		t.Fatalf("named list failed: %v", got)
	}
	if got := EffectiveCommands([]string{"masscan"}, "fast", lists); strings.Join(got, ",") != "masscan" {
		t.Fatalf("explicit list must win: %v", got)
	}
}

func TestSealAndOpenSecret(t *testing.T) {
	key, err := LoadOrCreateSecretKey(t.TempDir())
	if err != nil || len(key) != 32 {
		t.Fatalf("key err=%v len=%d", err, len(key))
	}
	sealed, err := SealSecret(key, "super-secret-pass")
	if err != nil || strings.Contains(sealed, "super-secret-pass") {
		t.Fatalf("SealSecret = %q err=%v", sealed, err)
	}
	plain, err := OpenSecret(key, sealed)
	if err != nil || plain != "super-secret-pass" {
		t.Fatalf("OpenSecret = %q err=%v", plain, err)
	}
}

func TestExecSocketRoundTripAndWrappers(t *testing.T) {
	dir := t.TempDir()
	ln, err := ListenExec(dir, func(serverID, workdir string, argv []string, out, errOut io.Writer) (int, error) {
		_, _ = io.WriteString(out, "srv="+serverID+" argv="+strings.Join(argv, " "))
		_, _ = io.WriteString(errOut, "warn")
		return 7, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var stdout, stderr bytes.Buffer
	code, err := CallExec(ExecSocket(dir), "srv_1", "/work", []string{"nmap", "-sT", "10.0.0.1"}, &stdout, &stderr)
	if err != nil || code != 7 {
		t.Fatalf("CallExec code=%d err=%v", code, err)
	}
	if stdout.String() != "srv=srv_1 argv=nmap -sT 10.0.0.1" || stderr.String() != "warn" {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	cmdDir := filepath.Join(dir, "cmds")
	if err := InstallCommandWrappers(cmdDir, []string{"nmap", "ping"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nmap", "ping", remoteHookName} {
		if _, err := os.Stat(filepath.Join(cmdDir, name)); err != nil {
			t.Fatalf("wrapper %s missing: %v", name, err)
		}
	}
}
