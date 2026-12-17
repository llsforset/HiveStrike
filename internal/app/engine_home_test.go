package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llsforset/HiveStrike/internal/firewall"
)

// The directory the engine's own catalogue lives in is closed to the bees,
// as the data directory is. It is the engine's: on a machine where the
// engine is run from its own repository the catalogue is in that repository,
// and beside it may be the file the key and the token were read from. In
// the competition image the catalogue is under /app, with the configuration.
//
// The fence reads the text of a command, so this holds for a path a bee
// writes out. It is not a boundary of the system where the engine and the
// bees share a user; in the container the bee user is kept out by
// permissions.
func TestTheDirectoryOfTheEnginesCatalogueIsClosedToTheBees(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "HiveStrike")
	catalogDir := filepath.Join(repo, "arsenal")
	run := filepath.Join(home, "run")
	for _, d := range []string{catalogDir, run} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The file the key and the token were read from, beside the catalogue.
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("HIVESTRIKE_MODEL_KEY=not-a-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(home, "data")
	app, err := Wire(Options{Config: cfg, CatalogPath: filepath.Join(catalogDir, "catalog.yaml"),
		Local: true, Scripted: true, Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	refused := []string{
		filepath.Join(repo, ".env"),
		filepath.Join(catalogDir, "catalog.yaml"),
	}
	for _, path := range refused {
		err := firewall.CheckCommand("cat "+path, app.Scope())
		if err == nil || !strings.Contains(err.Error(), "the engine's own files") {
			t.Fatalf("%s was not refused as the engine's own file: %v", path, err)
		}
	}
}
