package manual

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scope.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const goodScope = `title: Portal test
client: Example Ltd.
rules:
  - Test only what is listed here.
forbidden:
  - denial of service
  - changing data
targets:
  - id: web-01
    name: Portal
    address: [10.0.0.11:8443, 10.0.0.11:80]
    role: Public portal with a login.
    goals:
      - id: shell
        text: Command execution on the web server.
      - id: data
        text: An authorization flaw that reads customer data.
  - id: db-01
    name: Database
    address: [10.0.0.21:3306]
`

// A scope file names the targets, what each is, the goals of each where
// there are any, the rules of the test and what is forbidden. What comes
// out of it is what the file said.
func TestAScopeFileIsReadAsItWasWritten(t *testing.T) {
	s, err := Load(write(t, goodScope))
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "Portal test" || s.Client != "Example Ltd." {
		t.Fatalf("title and client: %q %q", s.Title, s.Client)
	}
	if len(s.Rules) != 1 || len(s.Forbidden) != 2 {
		t.Fatalf("rules and forbidden: %v %v", s.Rules, s.Forbidden)
	}
	if len(s.Targets) != 2 {
		t.Fatalf("targets: %d", len(s.Targets))
	}
	web := s.Targets[0]
	if web.ID != "web-01" || web.Name != "Portal" || len(web.Addresses) != 2 || web.Addresses[0] != "10.0.0.11:8443" {
		t.Fatalf("first target: %+v", web)
	}
	if len(web.Goals) != 2 || web.Goals[1].ID != "data" || web.Goals[1].Text != "An authorization flaw that reads customer data." {
		t.Fatalf("goals of the first target: %+v", web.Goals)
	}
	// A target may have no goals: it is worked for as long as there is
	// something new.
	if len(s.Targets[1].Goals) != 0 {
		t.Fatalf("the second target names no goal: %+v", s.Targets[1].Goals)
	}
}

// What cannot be worked with is refused when the file is read, with the
// reason in the error: nothing is discovered hours into a run.
func TestAScopeFileThatCannotBeWorkedWithIsRefused(t *testing.T) {
	cases := []struct {
		name, text, want string
	}{
		{"no target", "title: x\n", "no target"},
		{"a target with no address", "targets:\n  - id: web-01\n", "web-01 names no address"},
		{"a target with no id", "targets:\n  - address: [10.0.0.1:80]\n", "a target has no id"},
		{"two targets with one id", "targets:\n  - id: a\n    address: [10.0.0.1:80]\n  - id: a\n    address: [10.0.0.2:80]\n", "a is the id of two targets"},
		{"an id that is not a safe name", "targets:\n  - id: ../etc\n    address: [10.0.0.1:80]\n", "not a safe name"},
		{"two goals with one id", "targets:\n  - id: a\n    address: [10.0.0.1:80]\n    goals:\n      - {id: g, text: one}\n      - {id: g, text: two}\n", "g is the id of two goals"},
		{"a goal with no text", "targets:\n  - id: a\n    address: [10.0.0.1:80]\n    goals:\n      - id: g\n", "goal g of a says nothing to reach"},
		{"a key nobody knows", "targets:\n  - id: a\n    address: [10.0.0.1:80]\ngoalz: []\n", "goalz"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(write(t, c.text))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("the error must say %q: %v", c.want, err)
			}
		})
	}
}

// A scope file that is not there is an error, and so is one that is not
// YAML.
func TestAScopeFileThatIsNotThereOrNotYAML(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "none.yaml")); err == nil {
		t.Fatal("a file that is not there is an error")
	}
	if _, err := Load(write(t, "targets: [unclosed\n")); err == nil {
		t.Fatal("a file that is not YAML is an error")
	}
}

// The goals of a target are found by their id, and a target by its id.
func TestATargetAndItsGoalAreFoundByID(t *testing.T) {
	s, err := Load(write(t, goodScope))
	if err != nil {
		t.Fatal(err)
	}
	web, ok := s.Target("web-01")
	if !ok || web.Name != "Portal" {
		t.Fatalf("the target is found by its id: %+v %v", web, ok)
	}
	if _, ok := s.Target("nope"); ok {
		t.Fatal("a target that is not there is not found")
	}
	if g, ok := web.Goal("data"); !ok || g.Text != "An authorization flaw that reads customer data." {
		t.Fatalf("the goal is found by its id: %+v %v", g, ok)
	}
}
