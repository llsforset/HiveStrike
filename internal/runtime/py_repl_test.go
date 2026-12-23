package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/board"
	"github.com/llsforset/HiveStrike/internal/firewall"
	"github.com/llsforset/HiveStrike/internal/rtk"
)

func TestPyREPLPersistsStateResetsAndRecoversFromTimeout(t *testing.T) {
	t.Setenv("ARENA_TOKEN", "hidden-arena-secret")
	scope, err := firewall.NewScope(nil, nil)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	workDir := t.TempDir()
	db, err := board.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatalf("board open: %v", err)
	}
	defer db.Close()
	if err := db.UpsertChallenge(context.Background(), board.Challenge{ID: "c-repl", Title: "REPL Check"}); err != nil {
		t.Fatalf("upsert challenge: %v", err)
	}
	filter := rtk.NewFilter(db, t.TempDir(), 4000)

	var capturedFlags []string
	var capturedArtifact string
	tool := NewPyREPLTool(
		workDir,
		"http://127.0.0.1:18080",
		"",
		[]string{"http://10.0.0.5:8080"},
		scope,
		filter,
		"c-repl",
		func(flags []string, artifactID, _ string) {
			capturedFlags = append(capturedFlags, flags...)
			capturedArtifact = artifactID
		},
	)
	defer tool.Close()

	ctx := context.Background()

	// Turn 1: define state, check pre-populated globals, ensure secrets are stripped.
	out1, err := tool.Execute(ctx, `{"code":"counter = 41\nsecret = os.environ.get('ARENA_TOKEN', '')\nprint('target0=', TARGET[0], 'secret_len=', len(secret))"}`)
	if err != nil {
		t.Fatalf("turn 1 err: %v", err)
	}
	if !strings.Contains(out1, "target0= http://10.0.0.5:8080") || !strings.Contains(out1, "secret_len= 0") {
		t.Fatalf("unexpected turn 1 output: %s", out1)
	}
	if !strings.Contains(out1, "artifact_id=art_") {
		t.Fatalf("expected RTK artifact_id in output: %s", out1)
	}

	// Turn 2: read persisted variable, test subprocess stdout isolation and trailing expression auto-repr.
	out2, err := tool.Execute(ctx, `{"code":"import subprocess\nsubprocess.run(['echo', 'subproc-ok'])\ncounter += 1\n('sum', counter)"}`)
	if err != nil {
		t.Fatalf("turn 2 err: %v", err)
	}
	if !strings.Contains(out2, "subproc-ok") || !strings.Contains(out2, "('sum', 42)") {
		t.Fatalf("expected persisted counter=42 and subprocess capture, got: %s", out2)
	}

	// Turn 3: synthesized flag (not echoed literally in code) triggers RTK flag callback.
	out3, err := tool.Execute(ctx, `{"code":"prefix = 'fl' + 'ag{'\nprint(prefix + 'stateful_kernel_verified}')"}`)
	if err != nil {
		t.Fatalf("turn 3 err: %v", err)
	}
	if len(capturedFlags) != 1 || capturedFlags[0] != "flag{stateful_kernel_verified}" || !strings.HasPrefix(capturedArtifact, "art_") {
		t.Fatalf("expected RTK flag detection with artifact id, got flags=%v art=%q out=%s", capturedFlags, capturedArtifact, out3)
	}

	// Turn 4: firewall guard blocks proxy-stripping code before execution.
	blocked, err := tool.Execute(ctx, `{"code":"S.trust_env = False"}`)
	if err != nil {
		t.Fatalf("turn 4 err: %v", err)
	}
	if !strings.Contains(blocked, "HIVESTRIKE_CMD_GUARD") {
		t.Fatalf("expected proxy-strip refusal, got: %s", blocked)
	}

	// Turn 5: timeout kills hung cell cleanly, and subsequent call auto-restarts kernel.
	timedOut, err := tool.Execute(ctx, `{"code":"while True:\n    time.sleep(0.05)","timeout_sec":1}`)
	if err != nil {
		t.Fatalf("turn 5 err: %v", err)
	}
	if !strings.Contains(timedOut, "timed out") {
		t.Fatalf("expected timeout diagnostic, got: %s", timedOut)
	}

	outAfterTimeout, err := tool.Execute(ctx, `{"code":"'recovered-' + str('counter' in globals())"}`)
	if err != nil {
		t.Fatalf("post-timeout err: %v", err)
	}
	if !strings.Contains(outAfterTimeout, "'recovered-False'") {
		t.Fatalf("expected clean respawned kernel after timeout, got: %s", outAfterTimeout)
	}

	// Turn 6: explicit reset clears state.
	_, _ = tool.Execute(ctx, `{"code":"marker = 'alive'"}`)
	outReset, err := tool.Execute(ctx, `{"code":"'marker' in globals()","reset":true}`)
	if err != nil {
		t.Fatalf("reset err: %v", err)
	}
	if !strings.Contains(outReset, "False") {
		t.Fatalf("expected reset=true to clear namespace, got: %s", outReset)
	}
}
