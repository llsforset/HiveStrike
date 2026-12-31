package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/llsforset/blacklance/internal/llm"
	"github.com/llsforset/blacklance/internal/skills"
)

// LoadSkillTool exposes Pi-style progressive-disclosure skill loading inside the
// workspace sandbox: the model receives only concise <available_skills> metadata
// in the system prompt and fetches the full SKILL.md body on demand by name.
type LoadSkillTool struct {
	byName map[string]skills.Skill
	names  []string
}

func NewLoadSkillTool(list []skills.Skill) *LoadSkillTool {
	byName := make(map[string]skills.Skill, len(list))
	names := make([]string, 0, len(list))
	for _, sk := range list {
		if sk.DisableModelInvocation {
			continue
		}
		if _, dup := byName[sk.Name]; dup {
			continue
		}
		byName[sk.Name] = sk
		names = append(names, sk.Name)
	}
	sort.Strings(names)
	return &LoadSkillTool{byName: byName, names: names}
}

func (l *LoadSkillTool) Def() llm.ToolDef {
	return llm.ToolDef{
		Name:        "load_skill",
		Description: "Load the full instructions of an available skill listed in <available_skills> by name.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "Exact skill <name> from <available_skills>.",
				},
			},
			"required": []string{"name"},
		},
	}
}

func (l *LoadSkillTool) IsReadOnly() bool { return true }

func (l *LoadSkillTool) Execute(_ context.Context, argsJSON string) (string, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &in); err != nil {
		return "", fmt.Errorf("invalid load_skill args: %w", err)
	}
	name := strings.TrimSpace(in.Name)
	sk, ok := l.byName[name]
	if !ok {
		return fmt.Sprintf("unknown skill %q; available skills: %s", name, strings.Join(l.names, ", ")), nil
	}
	raw, err := os.ReadFile(sk.FilePath)
	if err != nil {
		return fmt.Sprintf("failed to read skill %q: %v", name, err), nil
	}
	_, body, _ := skills.ParseFrontmatter(string(raw))
	if body == "" {
		body = strings.TrimSpace(string(raw))
	}
	return fmt.Sprintf("<skill name=%q base_dir=%q location=%q>\n%s\n</skill>", sk.Name, sk.BaseDir, sk.FilePath, body), nil
}
