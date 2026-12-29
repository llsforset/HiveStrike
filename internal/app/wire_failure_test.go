package app

import (
	"strings"
	"testing"
)

// When Wire fails partway through startup (e.g. an invalid regex in config),
// teardown runs safely on the partially constructed engine without panicking.
func TestWireFailureTearsDownCleanlyWithoutPanic(t *testing.T) {
	cfg := testConfig(t)
	cfg.FlagRegex = "[unclosed"
	_, err := Wire(Options{
		Config: cfg, Local: true, Scripted: true,
		CatalogPath: "../../arsenal/catalog.yaml",
		Logf:        func(format string, args ...any) {},
	})
	if err == nil || !strings.Contains(err.Error(), "flag_regex") {
		t.Fatalf("expected invalid flag_regex error, got %v", err)
	}
}

// The teardown is safe on an engine that has nothing built yet: it is what
// runs when Wire fails early, and it must not be the thing that fails.
func TestTheTeardownDoesNothingOnAnEngineThatWasNotBuilt(t *testing.T) {
	a := &App{}
	a.close()
	// Twice: the second call finds everything closed already.
	a.close()
}
