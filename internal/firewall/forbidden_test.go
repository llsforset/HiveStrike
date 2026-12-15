package firewall

import (
	"testing"
)

// What the operator forbade on a test: every command a bee runs is read
// against the rules, without regard to case, and the one that matched is
// named in the refusal.

func forbiddenScope(t *testing.T, patterns ...string) *Scope {
	t.Helper()
	s, err := NewScope(nil, []string{"10.0.0.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	if invalid := s.Forbid(patterns...); len(invalid) != 0 {
		t.Fatalf("every rule here is a valid expression, these were refused: %q", invalid)
	}
	return s
}

// A command that uses a forbidden technique is refused by name; one that
// does not is not.
func TestACommandThatUsesAForbiddenTechniqueIsRefused(t *testing.T) {
	s := forbiddenScope(t, "dos", "sqlmap", "DROP\\s+TABLE")
	for cmd, want := range map[string]string{
		"nmap --script dos-check 10.0.0.5":          "dos",
		"hping3 --flood 10.0.0.5 # a DoS":           "dos",
		"python sqlmap.py -u http://10.0.0.5/?id=1": "sqlmap",
		"mysql -h 10.0.0.5 -e 'drop   table users'": "DROP\\s+TABLE",
		"curl -s http://10.0.0.5/login":             "",
		"nmap -sV -p 80,443 10.0.0.5":               "",
		"echo windows > notes.txt":                  "",
	} {
		if got := s.Refusal(cmd); got != want {
			t.Fatalf("%q: refused by %q, want %q", cmd, got, want)
		}
	}
}

// A rule that is not a valid expression is answered by Forbid and does not
// become a rule: a typo is told at start-up.
func TestARuleThatIsNotAnExpressionIsAnsweredAndNotKept(t *testing.T) {
	s, _ := NewScope(nil, nil)
	invalid := s.Forbid("dos", "a(b", "[", "  ", "sqlmap")
	if len(invalid) != 2 || invalid[0] != "a(b" || invalid[1] != "[" {
		t.Fatalf("the two patterns that are no expression are answered, got %q", invalid)
	}
	if got := s.Forbidden(); len(got) != 2 || got[0] != "dos" || got[1] != "sqlmap" {
		t.Fatalf("the valid rules are kept as they were written, got %q", got)
	}
	if s.Refusal("a(b") != "" || s.Refusal("sqlmap --batch") == "" {
		t.Fatal("only the valid rules refuse a command")
	}
}

// Forbidding again replaces the rules that were there.
func TestForbiddingAgainReplacesTheRules(t *testing.T) {
	s := forbiddenScope(t, "dos")
	if s.Refusal("hping3 --flood 10.0.0.5 # DoS") != "dos" {
		t.Fatal("the first rule refuses")
	}
	if invalid := s.Forbid("nikto"); len(invalid) != 0 {
		t.Fatalf("nikto is a valid rule, got %q", invalid)
	}
	if s.Refusal("hping3 --flood 10.0.0.5 # DoS") != "" || s.Refusal("nikto -h 10.0.0.5") != "nikto" {
		t.Fatalf("only the rules given last are in force: %q", s.Forbidden())
	}
}

// A scope told nothing forbids nothing.
func TestAScopeToldNothingForbidsNothing(t *testing.T) {
	s, _ := NewScope(nil, nil)
	if s.Refusal("hping3 --flood 10.0.0.5") != "" || len(s.Forbidden()) != 0 {
		t.Fatal("nothing is forbidden on a scope that was told nothing")
	}
	// And the command fence of the engine is untouched by the rules: a
	// forbidden technique is refused where the command is about to run, and
	// CheckCommand keeps to what it always refused.
	withRules := forbiddenScope(t, "dos")
	if err := CheckCommand("hping3 --flood 10.0.0.5", withRules); err != nil {
		t.Fatalf("CheckCommand does not read the forbidden rules: %v", err)
	}
	if err := CheckCommand("rm -rf /", withRules); err == nil {
		t.Fatal("CheckCommand still refuses what it always refused")
	}
}
