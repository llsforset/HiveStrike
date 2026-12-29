package config

import (
	"os"
	"path/filepath"
	"testing"
)

// operator_limits names what one command of the model may take. Left out, the
// defaults; a value the block leaves out is the default and zero names no
// limit on that resource.
func TestOperatorLimitsAreConfigurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg, err := Load("")
	if err != nil || cfg.OperatorLimits != DefaultOperatorLimits() {
		t.Fatalf("left out, operator_limits is the default: %+v, err %v", cfg.OperatorLimits, err)
	}
	if err := os.WriteFile(path, []byte("operator_limits:\n  memory_mb: 2048\n  processes: 64\n  file_mb: 64\n  cpu_sec: 1800\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := OperatorLimitSettings{MemoryMB: 2048, Processes: 64, FileMB: 64, CPUSec: 1800}
	if cfg.OperatorLimits != want {
		t.Fatalf("operator_limits = %+v, want %+v", cfg.OperatorLimits, want)
	}
	// A value the block leaves out is the default; zero names no limit.
	if err := os.WriteFile(path, []byte("operator_limits:\n  processes: 64\n  memory_mb: 0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err = Load(path)
	want = DefaultOperatorLimits()
	want.Processes, want.MemoryMB = 64, 0
	if err != nil || cfg.OperatorLimits != want {
		t.Fatalf("a value left out is the default and zero names no limit: %+v, want %+v, err %v", cfg.OperatorLimits, want, err)
	}
	// Load reads the file; Validate is what refuses what cannot be run under.
	if err := os.WriteFile(path, []byte("operator_limits:\n  processes: -4\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Validate() == nil {
		t.Fatalf("a negative operator_limits value is refused")
	}
}
