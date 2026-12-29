package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var reEnvVarName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

var deniedModelAPIKeyEnvs = map[string]bool{
	"ARENA_TOKEN":                   true,
	"BENCHMARK_TOKEN":               true,
	"BLACKLANCE_UI_PASSWORD":        true,
	"BLACKLANCE_TRANSLATE_API_KEY":  true,
	"BLACKLANCE_TRANSLATE_BASE_URL": true,
	"UI_PASSWORD":                   true,
	"CONSOLE_PASSWORD":              true,
	"ARENA_BASE_URL":                true,
	"BENCHMARK_BASE_URL":            true,
}

// ValidateModelAPIKeyEnv rejects environment variable names that refer to
// engine/platform credentials or do not follow POSIX uppercase env naming.
func ValidateModelAPIKeyEnv(envName string, extraDenied ...string) error {
	envName = strings.TrimSpace(envName)
	if envName == "" {
		return nil
	}
	if !reEnvVarName.MatchString(envName) {
		return fmt.Errorf("invalid api_key_env %q: must match ^[A-Z_][A-Z0-9_]*$", envName)
	}
	if deniedModelAPIKeyEnvs[envName] {
		return fmt.Errorf("api_key_env %q is reserved and cannot be used as a model key", envName)
	}
	for _, d := range extraDenied {
		if d != "" && strings.EqualFold(strings.TrimSpace(d), envName) {
			return fmt.Errorf("api_key_env %q is reserved and cannot be used as a model key", envName)
		}
	}
	return nil
}

// ValidateModelProfiles checks a candidate model profile list before hot-reload
// or persistence.
func ValidateModelProfiles(profiles []ModelProfile, extraDenied ...string) error {
	if len(profiles) == 0 {
		return errors.New("at least one model profile is required")
	}
	seen := make(map[string]bool, len(profiles))
	hasFast := false
	for i, p := range profiles {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return fmt.Errorf("profile #%d has empty id", i+1)
		}
		if seen[id] {
			return fmt.Errorf("duplicate model profile id %q", id)
		}
		seen[id] = true
		switch p.Tier {
		case "fast":
			hasFast = true
		case "code", "reason":
		default:
			return fmt.Errorf("profile %q has invalid tier %q (want fast, code, or reason)", id, p.Tier)
		}
		if strings.TrimSpace(p.Model) == "" {
			return fmt.Errorf("profile %q has empty model name", id)
		}
		if bu := strings.TrimSpace(p.BaseURL); bu != "" {
			u, err := url.Parse(bu)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("profile %q has invalid base_url %q", id, bu)
			}
		}
		if err := ValidateModelAPIKeyEnv(p.APIKeyEnv, extraDenied...); err != nil {
			return fmt.Errorf("profile %q: %w", id, err)
		}
		if p.MaxConcurrency < 0 || p.MaxTokens < 0 || p.ContextWindow < 0 || p.InputCostPer1M < 0 || p.OutputCostPer1M < 0 {
			return fmt.Errorf("profile %q has negative numeric limit or price", id)
		}
	}
	if !hasFast {
		return errors.New("at least one profile in tier \"fast\" is required")
	}
	return nil
}

// SaveModels persists profiles either by updating only the `models` node in
// configPath (preserving YAML comments and surrounding keys) when writable, or
// falling back to `<dataDir>/models.yaml` with mode 0600.
func SaveModels(configPath, dataDir string, profiles []ModelProfile) (string, error) {
	if strings.TrimSpace(configPath) != "" {
		if err := updateModelsInYAML(configPath, profiles); err == nil {
			return configPath, nil
		}
	}
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("no writable config path or data_dir configured")
	}
	overlayPath := filepath.Join(dataDir, "models.yaml")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", err
	}
	wrapper := struct {
		Models []ModelProfile `yaml:"models"`
	}{Models: profiles}
	raw, err := yaml.Marshal(&wrapper)
	if err != nil {
		return "", err
	}
	if err := WriteFileAtomic(overlayPath, raw, 0o600); err != nil {
		return "", err
	}
	return overlayPath, nil
}

func updateModelsInYAML(configPath string, profiles []ModelProfile) error {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	var root *yaml.Node
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 && doc.Content[0].Kind == yaml.MappingNode {
		root = doc.Content[0]
	} else {
		return errors.New("config root is not a YAML mapping")
	}
	var modelsNode yaml.Node
	if err := modelsNode.Encode(profiles); err != nil {
		return err
	}
	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "models" {
			root.Content[i+1] = &modelsNode
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "models"},
			&modelsNode,
		)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return WriteFileAtomic(configPath, out, 0o600)
}

// LoadModelsOverlay returns profiles stored in `<dataDir>/models.yaml` if it exists.
func LoadModelsOverlay(dataDir string) ([]ModelProfile, bool, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, false, nil
	}
	p := filepath.Join(dataDir, "models.yaml")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var wrapper struct {
		Models []ModelProfile `yaml:"models"`
	}
	if err := yaml.Unmarshal(raw, &wrapper); err != nil {
		return nil, false, err
	}
	return wrapper.Models, true, nil
}

// LoadModelSecrets reads inline API keys stored separately in `<dataDir>/models.secrets` (0600).
func LoadModelSecrets(dataDir string) (map[string]string, error) {
	out := map[string]string{}
	if strings.TrimSpace(dataDir) == "" {
		return out, nil
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "models.secrets"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

// SaveModelSecrets writes inline API keys atomically to `<dataDir>/models.secrets` with mode 0600.
func SaveModelSecrets(dataDir string, secrets map[string]string) error {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	clean := map[string]string{}
	for k, v := range secrets {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			clean[k] = v
		}
	}
	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(dataDir, "models.secrets"), raw, 0o600)
}

// WriteFileAtomic writes data to a temporary file in path's parent directory,
// sets mode, and atomically renames it into place.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
