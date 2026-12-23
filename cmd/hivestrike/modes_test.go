package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestModesAndTranslateFlags(t *testing.T) {
	bin := build(t)
	baseEnv := stripEnv(stripEnv(stripEnv(stripEnv(os.Environ(),
		"HIVESTRIKE_UI_TRANSLATE"),
		"HIVESTRIKE_TRANSLATE_BASE_URL"),
		"HIVESTRIKE_TRANSLATE_API_KEY"),
		"HIVESTRIKE_TRANSLATE_MODEL")

	run := func(env []string, args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), string(out)
		}
		t.Fatalf("exec failed: %v\n%s", err, out)
		return -1, ""
	}

	dir := t.TempDir()
	noCat := filepath.Join(dir, "no-catalog.yaml")
	data := filepath.Join(dir, "data")

	// 1. -ui-translate is rejected in -mode ctf.
	code, out := run(baseEnv, "-check", "-local", "-scripted", "-mode", "ctf", "-ui-translate", "-data", data, "-catalog", noCat)
	if code != 2 || !strings.Contains(out, "-ui-translate is for -mode ui or -mode view") {
		t.Fatalf("expected exit 2 for -ui-translate in ctf mode, got %d:\n%s", code, out)
	}

	// 2. -mode ctf ignores inherited HIVESTRIKE_UI_TRANSLATE / HIVESTRIKE_TRANSLATE_* env vars and succeeds.
	ctfEnv := append(append([]string(nil), baseEnv...), "HIVESTRIKE_UI_TRANSLATE=1", "HIVESTRIKE_TRANSLATE_API_KEY=sk-only")
	code, out = run(ctfEnv, "-check", "-local", "-scripted", "-mode", "ctf", "-data", data, "-catalog", noCat)
	if code != 0 || !strings.Contains(out, "ignoring translation environment variables") {
		t.Fatalf("expected exit 0 ignoring translate env in ctf mode, got %d:\n%s", code, out)
	}

	// 3. -mode ui with default settings keeps translation disabled.
	code, out = run(baseEnv, "-check", "-local", "-scripted", "-mode", "ui", "-data", data, "-catalog", noCat)
	if code != 0 || !strings.Contains(out, "console translation: disabled") {
		t.Fatalf("expected disabled translation in default ui mode, got %d:\n%s", code, out)
	}

	// 4. -mode ui with partial standalone env exits 2 instead of falling back to fast tier.
	partialEnv := append(append([]string(nil), baseEnv...), "HIVESTRIKE_TRANSLATE_API_KEY=sk-only")
	code, out = run(partialEnv, "-check", "-local", "-scripted", "-mode", "ui", "-data", data, "-catalog", noCat)
	if code != 2 || !strings.Contains(out, "incomplete standalone translation config") {
		t.Fatalf("expected exit 2 for partial translate env in ui mode, got %d:\n%s", code, out)
	}

	// 5. -mode view -check works without config.yaml and without models.
	viewData := filepath.Join(dir, "view-data")
	code, out = run(baseEnv, "-check", "-mode", "view", "-data", viewData)
	if code != 0 || !strings.Contains(out, "translation=disabled") {
		t.Fatalf("expected exit 0 for view -check without config, got %d:\n%s", code, out)
	}

	// 6. -mode view rejects short password with exit 2.
	shortEnv := append(append([]string(nil), baseEnv...), pageEnv+"=short")
	code, out = run(shortEnv, "-mode", "view", "-ui-password-env", pageEnv, "-data", viewData)
	if code != 2 || !strings.Contains(out, "at least 12 characters") {
		t.Fatalf("expected exit 2 for short password in view mode, got %d:\n%s", code, out)
	}

	// 7. -mode view with standalone env reports standalone mode.
	stEnv := append(append([]string(nil), baseEnv...),
		"HIVESTRIKE_TRANSLATE_BASE_URL=https://example.com/v1",
		"HIVESTRIKE_TRANSLATE_MODEL=qwen-flash",
	)
	code, out = run(stEnv, "-check", "-mode", "view", "-data", viewData)
	if code != 0 || !strings.Contains(out, "translation=standalone (qwen-flash)") {
		t.Fatalf("expected standalone translation in view -check, got %d:\n%s", code, out)
	}

	// 8. HIVESTRIKE_MODE env selects mode when -mode CLI flag is omitted; CLI flag overrides env.
	envUI := append(append([]string(nil), baseEnv...), "HIVESTRIKE_MODE=ui", "HIVESTRIKE_UI_LISTEN=127.0.0.1:8766")
	code, out = run(envUI, "-check", "-local", "-scripted", "-data", data, "-catalog", noCat)
	if code != 0 || !strings.Contains(out, "console translation: disabled") {
		t.Fatalf("expected HIVESTRIKE_MODE=ui to enable ui mode, got %d:\n%s", code, out)
	}
	code, out = run(envUI, "-check", "-local", "-scripted", "-mode", "ctf", "-data", data, "-catalog", noCat)
	if code != 0 || strings.Contains(out, "console translation:") {
		t.Fatalf("expected explicit -mode ctf CLI flag to override HIVESTRIKE_MODE=ui, got %d:\n%s", code, out)
	}
}
