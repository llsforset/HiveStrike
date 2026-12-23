package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateAndSaveModelsAndSecrets(t *testing.T) {
	if err := ValidateModelAPIKeyEnv("ARENA_TOKEN"); err == nil {
		t.Fatal("ARENA_TOKEN must be rejected")
	}
	if err := ValidateModelAPIKeyEnv("BENCHMARK_TOKEN"); err == nil {
		t.Fatal("BENCHMARK_TOKEN must be rejected")
	}
	for _, reserved := range []string{"HIVESTRIKE_TRANSLATE_API_KEY", "HIVESTRIKE_TRANSLATE_BASE_URL"} {
		if err := ValidateModelAPIKeyEnv(reserved); err == nil {
			t.Fatalf("%s must be rejected", reserved)
		}
	}
	if err := ValidateModelAPIKeyEnv("DEEPSEEK_API_KEY"); err != nil {
		t.Fatalf("DEEPSEEK_API_KEY should be valid: %v", err)
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	initial := "# top comment\nmodels:\n  - id: old\n    tier: fast\n    model: old-m\n    base_url: https://old.example/v1\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles := []ModelProfile{
		{ID: "ds", Tier: "fast", Model: "deepseek-v4.1-flash-1017-a", BaseURL: "https://api.example/v1", APIKeyEnv: "DEEPSEEK_API_KEY"},
	}
	saved, err := SaveModels(cfgPath, dir, profiles)
	if err != nil {
		t.Fatalf("SaveModels: %v", err)
	}
	if saved != cfgPath {
		t.Fatalf("expected save into %s, got %s", cfgPath, saved)
	}

	if err := SaveModelSecrets(dir, map[string]string{"ds": "sk-test-123"}); err != nil {
		t.Fatalf("SaveModelSecrets: %v", err)
	}
	got, err := LoadModelSecrets(dir)
	if err != nil || got["ds"] != "sk-test-123" {
		t.Fatalf("LoadModelSecrets = %v, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dir, "models.secrets"))
	if err != nil {
		t.Fatalf("stat models.secrets: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on models.secrets, got %o", info.Mode().Perm())
	}
}
