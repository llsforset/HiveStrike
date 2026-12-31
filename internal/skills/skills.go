package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Mirrors Pi packages/coding-agent/src/core/skills.ts & utils/frontmatter.ts
// following the Agent Skills standard (https://agentskills.io/integrate-skills).

const (
	maxNameLength        = 64
	maxDescriptionLength = 1024
)

var reValidSkillName = regexp.MustCompile(`^[a-z0-9-]+$`)

// Skill represents one discovered Agent Skill (SKILL.md or root .md with frontmatter).
type Skill struct {
	Name                   string   `json:"name"`
	Description            string   `json:"description"`
	FilePath               string   `json:"file_path"`
	BaseDir                string   `json:"base_dir"`
	Source                 string   `json:"source"`
	DisableModelInvocation bool     `json:"disable_model_invocation,omitempty"`
	TaskKinds              []string `json:"task_kinds,omitempty"`
}

// Diagnostic reports a non-fatal validation warning or name collision during skill loading.
type Diagnostic struct {
	Type    string `json:"type"` // "warning" | "collision"
	Message string `json:"message"`
	Path    string `json:"path"`
}

// LoadResult holds discovered skills and any diagnostics.
type LoadResult struct {
	Skills      []Skill
	Diagnostics []Diagnostic
}

// LoadOptions specifies where to discover skills.
type LoadOptions struct {
	// Explicit skill directories or markdown files (scanned in priority order).
	Paths []string
	// Optional workspace root for workspace-local skills (.skills/ and .blacklance/skills/).
	WorkspaceDir string
}

type rawFrontmatter struct {
	Name                   string   `yaml:"name"`
	Description            string   `yaml:"description"`
	DisableModelInvocation bool     `yaml:"disable-model-invocation"`
	TaskKinds              []string `yaml:"task_kinds"`
}

// ParseFrontmatter mirrors Pi utils/frontmatter.ts: strips UTF-8 BOM, normalizes
// line endings to LF, extracts the leading YAML frontmatter block delimited by
// "---", and returns both parsed metadata and the trimmed markdown body.
func ParseFrontmatter(raw string) (rawFrontmatter, string, error) {
	text := strings.TrimPrefix(raw, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	if !strings.HasPrefix(text, "---\n") && text != "---" {
		return rawFrontmatter{}, strings.TrimSpace(text), nil
	}
	endIdx := strings.Index(text[3:], "\n---")
	if endIdx == -1 {
		return rawFrontmatter{}, strings.TrimSpace(text), nil
	}
	yamlStr := text[4 : 3+endIdx]
	body := strings.TrimSpace(text[3+endIdx+4:])

	var fm rawFrontmatter
	if err := yaml.Unmarshal([]byte(yamlStr), &fm); err != nil {
		return rawFrontmatter{}, body, err
	}
	return fm, body, nil
}

func validateName(name string) []string {
	var errs []string
	if len(name) > maxNameLength {
		errs = append(errs, fmt.Sprintf("name exceeds %d characters (%d)", maxNameLength, len(name)))
	}
	if !reValidSkillName.MatchString(name) {
		errs = append(errs, "name contains invalid characters (must be lowercase a-z, 0-9, hyphens only)")
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		errs = append(errs, "name must not start or end with a hyphen")
	}
	if strings.Contains(name, "--") {
		errs = append(errs, "name must not contain consecutive hyphens")
	}
	return errs
}

func validateDescription(desc string) []string {
	var errs []string
	if strings.TrimSpace(desc) == "" {
		errs = append(errs, "description is required")
	} else if len(desc) > maxDescriptionLength {
		errs = append(errs, fmt.Sprintf("description exceeds %d characters (%d)", maxDescriptionLength, len(desc)))
	}
	return errs
}

func loadSkillFromFile(filePath, source string) (*Skill, []Diagnostic) {
	var diags []Diagnostic
	isDeclared := filepath.Base(filePath) == "SKILL.md"

	raw, err := os.ReadFile(filePath)
	if err != nil {
		diags = append(diags, Diagnostic{Type: "warning", Message: err.Error(), Path: filePath})
		return nil, diags
	}
	fm, _, err := ParseFrontmatter(string(raw))
	if err != nil {
		if isDeclared {
			diags = append(diags, Diagnostic{Type: "warning", Message: fmt.Sprintf("failed to parse frontmatter: %v", err), Path: filePath})
		}
		return nil, diags
	}

	desc := strings.TrimSpace(fm.Description)
	if !isDeclared && desc == "" {
		return nil, diags
	}
	for _, msg := range validateDescription(desc) {
		diags = append(diags, Diagnostic{Type: "warning", Message: msg, Path: filePath})
	}

	skillDir := filepath.Dir(filePath)
	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = filepath.Base(skillDir)
	}
	for _, msg := range validateName(name) {
		diags = append(diags, Diagnostic{Type: "warning", Message: msg, Path: filePath})
	}
	if desc == "" {
		return nil, diags
	}

	absPath, err := filepath.Abs(filePath)
	if err == nil {
		filePath = absPath
		skillDir = filepath.Dir(absPath)
	}

	var kinds []string
	for _, k := range fm.TaskKinds {
		if kk := strings.ToLower(strings.TrimSpace(k)); kk != "" {
			kinds = append(kinds, kk)
		}
	}

	return &Skill{
		Name:                   name,
		Description:            desc,
		FilePath:               filePath,
		BaseDir:                skillDir,
		Source:                 source,
		DisableModelInvocation: fm.DisableModelInvocation,
		TaskKinds:              kinds,
	}, diags
}

// LoadSkillsFromDir mirrors Pi skills.ts loadSkillsFromDir():
//   - If a directory contains SKILL.md, treat it as a skill root and do not recurse further.
//   - Otherwise load direct .md files in the root and recurse into subdirectories for SKILL.md.
func LoadSkillsFromDir(dir, source string) LoadResult {
	return loadSkillsFromDirInternal(dir, source, true)
}

func loadSkillsFromDirInternal(dir, source string, includeRootFiles bool) LoadResult {
	var res LoadResult
	entries, err := os.ReadDir(dir)
	if err != nil {
		return res
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	// First pass: if SKILL.md is present, treat directory as a single skill root.
	for _, entry := range entries {
		if entry.Name() != "SKILL.md" {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		fi, err := os.Stat(fullPath)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		sk, diags := loadSkillFromFile(fullPath, source)
		if sk != nil {
			res.Skills = append(res.Skills, *sk)
		}
		res.Diagnostics = append(res.Diagnostics, diags...)
		return res
	}

	// Second pass: recurse into non-hidden subdirectories and load root .md files.
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		fullPath := filepath.Join(dir, name)
		fi, err := os.Stat(fullPath) // follows symlinks; skips broken links
		if err != nil {
			continue
		}
		if fi.IsDir() {
			sub := loadSkillsFromDirInternal(fullPath, source, false)
			res.Skills = append(res.Skills, sub.Skills...)
			res.Diagnostics = append(res.Diagnostics, sub.Diagnostics...)
			continue
		}
		if !fi.Mode().IsRegular() || !includeRootFiles || !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		sk, diags := loadSkillFromFile(fullPath, source)
		if sk != nil {
			res.Skills = append(res.Skills, *sk)
		}
		res.Diagnostics = append(res.Diagnostics, diags...)
	}
	return res
}

func canonicalKey(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

// LoadSkills loads skills from configured directories/files plus workspace-local
// skill roots, deduplicating symlinked paths and reporting name collisions.
func LoadSkills(opts LoadOptions) LoadResult {
	skillMap := make(map[string]Skill)
	realPaths := make(map[string]bool)
	var allDiags []Diagnostic
	var collDiags []Diagnostic

	addResult := func(r LoadResult) {
		allDiags = append(allDiags, r.Diagnostics...)
		for _, sk := range r.Skills {
			rp := canonicalKey(sk.FilePath)
			if realPaths[rp] {
				continue
			}
			if existing, dup := skillMap[sk.Name]; dup {
				collDiags = append(collDiags, Diagnostic{
					Type:    "collision",
					Message: fmt.Sprintf("skill name %q collision (kept %s, skipped %s)", sk.Name, existing.FilePath, sk.FilePath),
					Path:    sk.FilePath,
				})
				continue
			}
			skillMap[sk.Name] = sk
			realPaths[rp] = true
		}
	}

	type pathEntry struct {
		path   string
		source string
	}
	var scan []pathEntry
	if opts.WorkspaceDir != "" {
		scan = append(scan,
			pathEntry{path: filepath.Join(opts.WorkspaceDir, ".blacklance", "skills"), source: "workspace"},
			pathEntry{path: filepath.Join(opts.WorkspaceDir, ".skills"), source: "workspace"},
		)
	}
	for _, p := range opts.Paths {
		p = strings.TrimSpace(p)
		if p != "" {
			scan = append(scan, pathEntry{path: p, source: "path"})
		}
	}

	for _, item := range scan {
		fi, err := os.Stat(item.path)
		if err != nil {
			continue
		}
		if fi.IsDir() {
			addResult(LoadSkillsFromDir(item.path, item.source))
		} else if fi.Mode().IsRegular() && strings.HasSuffix(strings.ToLower(item.path), ".md") {
			sk, diags := loadSkillFromFile(item.path, item.source)
			r := LoadResult{Diagnostics: diags}
			if sk != nil {
				r.Skills = []Skill{*sk}
			}
			addResult(r)
		}
	}

	list := make([]Skill, 0, len(skillMap))
	for _, sk := range skillMap {
		list = append(list, sk)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return LoadResult{
		Skills:      list,
		Diagnostics: append(allDiags, collDiags...),
	}
}

// FilterForTaskKind keeps skills with empty TaskKinds or whose TaskKinds include taskKind.
func FilterForTaskKind(all []Skill, taskKind string) []Skill {
	tk := strings.ToLower(strings.TrimSpace(taskKind))
	out := make([]Skill, 0, len(all))
	for _, sk := range all {
		if len(sk.TaskKinds) == 0 || tk == "" {
			out = append(out, sk)
			continue
		}
		for _, allowed := range sk.TaskKinds {
			if allowed == tk {
				out = append(out, sk)
				break
			}
		}
	}
	return out
}

// FormatSkillsForPrompt mirrors Pi skills.ts formatSkillsForPrompt(): renders
// progressive-disclosure XML metadata so the model only reads full SKILL.md
// instructions on demand.
func FormatSkillsForPrompt(list []Skill, readTool string) string {
	visible := make([]Skill, 0, len(list))
	for _, sk := range list {
		if !sk.DisableModelInvocation {
			visible = append(visible, sk)
		}
	}
	if len(visible) == 0 {
		return ""
	}
	if readTool == "" {
		readTool = "load_skill or read_file"
	}

	var sb strings.Builder
	sb.WriteString("\n\nThe following skills provide specialized instructions for specific tasks.\n")
	sb.WriteString(fmt.Sprintf("Use %s to load a skill's full instructions when the task matches its description.\n", readTool))
	sb.WriteString("Resolve relative paths inside a skill against the skill's directory (parent of SKILL.md).\n\n")
	sb.WriteString("<available_skills>\n")
	for _, sk := range visible {
		sb.WriteString("  <skill>\n")
		sb.WriteString("    <name>" + escapeXML(sk.Name) + "</name>\n")
		sb.WriteString("    <description>" + escapeXML(sk.Description) + "</description>\n")
		sb.WriteString("    <location>" + escapeXML(sk.FilePath) + "</location>\n")
		sb.WriteString("  </skill>\n")
	}
	sb.WriteString("</available_skills>")
	return sb.String()
}

func escapeXML(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}
