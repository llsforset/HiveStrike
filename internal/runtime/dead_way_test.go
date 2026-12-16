package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/firewall"
)

// A command that uses a method recorded as dead on its challenge is not run,
// and the bee is told what was tried on it. In the second real run the board
// said that file names under /api/admin/ could not be listed, and three bees
// spent their turns guessing them all the same.
//
// The check is off unless the operator turns it on, for it is a refusal and
// not a hint: the bee is told of dead methods in its mission and on the board
// first. A dead method is known in a command by the words the bee that found
// it wrote down; a method with no such words is not known, and nothing is
// refused on a guess. Every word of a method must be in the command: one word
// alone is not the method.
func TestACommandThatUsesADeadMethodIsNotRunAndSaysWhatWasTried(t *testing.T) {
	scope, err := firewall.NewScope(nil, nil)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	dir := t.TempDir()
	ways := []DeadWay{
		{Method: "guessing file names under /api/admin/", Scope: "about 1500 common names and 395,000 generated ones", Why: "every name answers 404 or 403", Matches: []string{"/api/admin/", ".php"}},
		{Method: "looking for a flag file at the root", Scope: "/flag, /flag.txt", Why: "all of them answer 404"},
	}
	tool := NewBashTool(dir, "", "", scope, nil, "c01", nil)
	tool.SetDeadWays(func(context.Context) []DeadWay { return ways })

	// A command that asks for a name under the directory: not run. The words
	// are looked for in a word list of the workspace, which reaches no host,
	// so that the address fence is not what refuses and nothing waits.
	_ = os.WriteFile(filepath.Join(dir, "names.txt"), []byte("approve.php\n"), 0o644)
	refused, err := tool.Execute(context.Background(), `{"command":"grep -c approve names.txt; echo /api/admin/approve.php"}`)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if strings.Contains(refused, "200") || !strings.Contains(refused, "HIVESTRIKE_CMD_GUARD") {
		t.Fatalf("a command that uses a dead method was run: %q", refused)
	}
	for _, want := range []string{"already tried", "guessing file names under /api/admin/", "about 1500 common names and 395,000 generated ones", "every name answers 404 or 403", "another method"} {
		if !strings.Contains(refused, want) {
			t.Fatalf("the refusal does not tell the bee %q: %q", want, refused)
		}
	}
	// The directory alone is not the method: a request of the directory that
	// names no file is not refused.
	let, err := tool.Execute(context.Background(), `{"command":"echo /api/admin/"}`)
	if err != nil {
		t.Fatalf("let: %v", err)
	}
	if strings.Contains(let, "HIVESTRIKE_CMD_GUARD") {
		t.Fatalf("a command that holds one word of a dead method and not the method was refused: %q", let)
	}
	// A dead method with no words to tell it by is not known in a command.
	if let, _ = tool.Execute(context.Background(), `{"command":"echo /flag.txt"}`); strings.Contains(let, "HIVESTRIKE_CMD_GUARD") {
		t.Fatalf("a dead method with no words to tell it by was refused on a guess: %q", let)
	}
	// A command of another kind runs.
	if out, _ := tool.Execute(context.Background(), `{"command":"echo hello"}`); strings.Contains(out, "HIVESTRIKE_CMD_GUARD") || !strings.Contains(out, "hello") {
		t.Fatalf("a command that uses no dead method was refused: %q", out)
	}
}

// With the check off, which is how the tool comes, a command that uses a dead
// method runs as before: the operator asked for no refusal here.
func TestTheDeadMethodCheckIsOffUnlessItIsTurnedOn(t *testing.T) {
	scope, err := firewall.NewScope(nil, nil)
	if err != nil {
		t.Fatalf("scope: %v", err)
	}
	tool := NewBashTool(t.TempDir(), "", "", scope, nil, "c01", nil)
	out, err := tool.Execute(context.Background(), `{"command":"echo /api/admin/x.php"}`)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(out, "HIVESTRIKE_CMD_GUARD") || !strings.Contains(out, "/api/admin/x.php") {
		t.Fatalf("with the check off a command runs as before: %q", out)
	}
}
