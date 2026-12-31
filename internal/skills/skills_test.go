package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSkillsDiscoveryAndValidation(t *testing.T) {
	root := t.TempDir()

	// Valid nested SKILL.md (must not recurse further once SKILL.md is found).
	skDir := filepath.Join(root, "monthly-report")
	if err := os.MkdirAll(filepath.Join(skDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillContent := "---\nname: monthly-report\ndescription: Reconcile CSV sales reports into versioned deliverables.\ntask_kinds:\n  - workbench\n  - workflow\n---\n# Monthly Report SOP\nStep 1: inspect schema.\n"
	if err := os.WriteFile(filepath.Join(skDir, "SKILL.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nested SKILL.md beneath an existing skill root must be ignored per Pi rules.
	if err := os.WriteFile(filepath.Join(skDir, "sub", "SKILL.md"), []byte("---\nname: nested-ignored\ndescription: should not load\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Direct root .md file with valid frontmatter.
	rootMD := "---\nname: quick-check\ndescription: Fast sanity checks.\n---\nBody\n"
	if err := os.WriteFile(filepath.Join(root, "quick-check.md"), []byte(rootMD), 0o644); err != nil {
		t.Fatal(err)
	}
	// Root .md without description must be silently skipped.
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Plain readme\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Skill with disable-model-invocation: true should load but stay hidden from prompt XML.
	hiddenDir := filepath.Join(root, "hidden-skill")
	_ = os.MkdirAll(hiddenDir, 0o755)
	_ = os.WriteFile(filepath.Join(hiddenDir, "SKILL.md"), []byte("---\nname: hidden-skill\ndescription: Explicit only.\ndisable-model-invocation: true\n---\n"), 0o644)

	res := LoadSkills(LoadOptions{Paths: []string{root}})
	if len(res.Skills) != 3 {
		t.Fatalf("expected 3 skills (hidden-skill, monthly-report, quick-check), got %d: %+v", len(res.Skills), res.Skills)
	}

	wbSkills := FilterForTaskKind(res.Skills, "workbench")
	if len(wbSkills) != 3 {
		t.Fatalf("expected 3 workbench-compatible skills, got %d", len(wbSkills))
	}
	ctfSkills := FilterForTaskKind(res.Skills, "ctf")
	if len(ctfSkills) != 2 {
		t.Fatalf("expected monthly-report excluded for ctf, got %d: %+v", len(ctfSkills), ctfSkills)
	}

	xml := FormatSkillsForPrompt(wbSkills, "load_skill or read_file")
	if !strings.Contains(xml, "<available_skills>") || !strings.Contains(xml, "<name>monthly-report</name>") {
		t.Fatalf("missing expected skill XML:\n%s", xml)
	}
	if strings.Contains(xml, "hidden-skill") {
		t.Fatalf("disable-model-invocation skill must not appear in prompt:\n%s", xml)
	}
}

func TestSkillCollisionAndSymlinkDedup(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()

	p1 := filepath.Join(dir1, "alpha")
	p2 := filepath.Join(dir2, "alpha")
	_ = os.MkdirAll(p1, 0o755)
	_ = os.MkdirAll(p2, 0o755)
	_ = os.WriteFile(filepath.Join(p1, "SKILL.md"), []byte("---\nname: alpha\ndescription: First alpha\n---\n"), 0o644)
	_ = os.WriteFile(filepath.Join(p2, "SKILL.md"), []byte("---\nname: alpha\ndescription: Duplicate alpha\n---\n"), 0o644)

	res := LoadSkills(LoadOptions{Paths: []string{dir1, dir2}})
	if len(res.Skills) != 1 || res.Skills[0].Description != "First alpha" {
		t.Fatalf("first path should win collision, got %+v", res.Skills)
	}
	hasCollision := false
	for _, d := range res.Diagnostics {
		if d.Type == "collision" {
			hasCollision = true
		}
	}
	if !hasCollision {
		t.Fatalf("expected collision diagnostic, got %+v", res.Diagnostics)
	}
}
