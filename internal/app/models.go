package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/llsforset/blacklance/internal/config"
	"github.com/llsforset/blacklance/internal/console"
)

type appModelStore struct {
	app *App
}

func (s *appModelStore) extraDeniedEnvs() []string {
	return nil
}

func (s *appModelStore) ListModels() []console.ModelProfileView {
	if s.app.router == nil {
		return []console.ModelProfileView{}
	}
	profiles := s.app.router.Profiles()
	now := time.Now().Unix()
	out := make([]console.ModelProfileView, 0, len(profiles))
	for _, p := range profiles {
		cdUntil := s.app.router.CooldownUntil(p.ID)
		cdSec := int64(0)
		if cdUntil > now {
			cdSec = cdUntil - now
		}
		out = append(out, console.ModelProfileView{
			ID:              p.ID,
			Tier:            p.Tier,
			Model:           p.Model,
			BaseURL:         p.BaseURL,
			APIKeyEnv:       p.APIKeyEnv,
			HasAPIKey:       s.app.router.HasAPIKey(p),
			ContextWindow:   p.ContextWindow,
			MaxTokens:       p.MaxTokens,
			ThinkingType:    p.ThinkingType,
			ReasoningEffort: p.ReasoningEffort,
			EnableThinking:  p.EnableThinking,
			Family:          p.Family,
			InputCostPer1M:  p.InputCostPer1M,
			OutputCostPer1M: p.OutputCostPer1M,
			MaxConcurrency:  p.MaxConcurrency,
			StreamUsage:     p.StreamUsage,
			CooldownUntil:   cdUntil,
			CooldownSec:     cdSec,
		})
	}
	return out
}

func profileFromInput(in console.ModelProfileInput, fallbackID string) config.ModelProfile {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = strings.TrimSpace(fallbackID)
	}
	return config.ModelProfile{
		ID:              id,
		Tier:            strings.ToLower(strings.TrimSpace(in.Tier)),
		Model:           strings.TrimSpace(in.Model),
		BaseURL:         strings.TrimSpace(in.BaseURL),
		APIKeyEnv:       strings.TrimSpace(in.APIKeyEnv),
		ContextWindow:   in.ContextWindow,
		MaxTokens:       in.MaxTokens,
		ThinkingType:    strings.TrimSpace(in.ThinkingType),
		ReasoningEffort: strings.TrimSpace(in.ReasoningEffort),
		EnableThinking:  in.EnableThinking,
		Family:          strings.ToLower(strings.TrimSpace(in.Family)),
		InputCostPer1M:  in.InputCostPer1M,
		OutputCostPer1M: in.OutputCostPer1M,
		MaxConcurrency:  in.MaxConcurrency,
		StreamUsage:     in.StreamUsage,
	}
}

func (s *appModelStore) applyAndPersist(profiles []config.ModelProfile, keyUpdates map[string]string, keyClears map[string]bool) (string, error) {
	if err := config.ValidateModelProfiles(profiles, s.extraDeniedEnvs()...); err != nil {
		return "", err
	}
	// Apply API key changes first so hot-reloaded profiles immediately resolve.
	for id := range keyClears {
		s.app.router.SetAPIKey(id, "")
	}
	for id, k := range keyUpdates {
		s.app.router.SetAPIKey(id, k)
	}
	s.app.router.SetProfiles(profiles)

	maxWindow := 0
	for _, p := range profiles {
		if p.ContextWindow > maxWindow {
			maxWindow = p.ContextWindow
		}
	}

	s.app.mu.Lock()
	s.app.cfg.Models = append([]config.ModelProfile(nil), profiles...)
	s.app.mu.Unlock()
	if s.app.spawner != nil && maxWindow > 0 {
		if targetRoom := maxWindow * 7 / 10; targetRoom > s.app.spawner.HistoryRoom() {
			s.app.spawner.SetHistoryRoom(targetRoom)
		}
	}

	secrets := s.app.router.APIKeysSnapshot()
	// Prune secrets belonging to deleted profile IDs.
	liveIDs := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		liveIDs[p.ID] = true
	}
	for id := range secrets {
		if !liveIDs[id] {
			delete(secrets, id)
		}
	}
	if err := config.SaveModelSecrets(s.app.cfg.DataDir, secrets); err != nil {
		s.app.logf("[models] WARNING: could not persist inline secrets: %v", err)
	} else if s.app.cfg.DataDir != "" {
		s.app.sealCredentials(filepath.Join(s.app.cfg.DataDir, "models.secrets"))
	}

	savedPath, err := config.SaveModels(s.app.opts.ConfigPath, s.app.cfg.DataDir, profiles)
	if err != nil {
		return "", fmt.Errorf("hot-reloaded in memory, but failed to persist: %w", err)
	}
	if savedPath != "" {
		s.app.sealCredentials(savedPath)
	}
	s.app.logf("[models] updated %d profile(s) (saved to %s)", len(profiles), filepath.Base(savedPath))
	return filepath.Base(savedPath), nil
}

func (s *appModelStore) SaveModels(inputs []console.ModelProfileInput) (string, error) {
	profiles := make([]config.ModelProfile, 0, len(inputs))
	updates := map[string]string{}
	clears := map[string]bool{}
	for _, in := range inputs {
		p := profileFromInput(in, "")
		profiles = append(profiles, p)
		if in.ClearAPIKey {
			clears[p.ID] = true
		} else if strings.TrimSpace(in.APIKey) != "" {
			updates[p.ID] = strings.TrimSpace(in.APIKey)
		}
	}
	return s.applyAndPersist(profiles, updates, clears)
}

func (s *appModelStore) UpsertModel(id string, in console.ModelProfileInput) (string, error) {
	cur := s.app.router.Profiles()
	p := profileFromInput(in, id)
	if p.ID == "" {
		return "", errors.New("profile id is required")
	}
	replaced := false
	next := make([]config.ModelProfile, 0, len(cur)+1)
	for _, existing := range cur {
		if existing.ID == id {
			next = append(next, p)
			replaced = true
		} else {
			next = append(next, existing)
		}
	}
	if !replaced {
		next = append(next, p)
	}
	updates := map[string]string{}
	clears := map[string]bool{}
	if in.ClearAPIKey {
		clears[p.ID] = true
	} else if strings.TrimSpace(in.APIKey) != "" {
		updates[p.ID] = strings.TrimSpace(in.APIKey)
	} else if id != p.ID {
		// Preserve inline key on rename.
		if old := s.app.router.APIKeysSnapshot()[id]; old != "" {
			updates[p.ID] = old
		}
	}
	return s.applyAndPersist(next, updates, clears)
}

func (s *appModelStore) DeleteModel(id string) (string, error) {
	cur := s.app.router.Profiles()
	next := make([]config.ModelProfile, 0, len(cur))
	found := false
	for _, existing := range cur {
		if existing.ID == id {
			found = true
			continue
		}
		next = append(next, existing)
	}
	if !found {
		return "", fmt.Errorf("profile %q not found", id)
	}
	return s.applyAndPersist(next, nil, map[string]bool{id: true})
}

func (s *appModelStore) TestModel(ctx context.Context, id string, override *console.ModelProfileInput) (int64, error) {
	var target config.ModelProfile
	found := false
	for _, p := range s.app.router.Profiles() {
		if p.ID == id {
			target = p
			found = true
			break
		}
	}
	keyOverride := ""
	if override != nil {
		if !found {
			target = profileFromInput(*override, id)
			found = true
		} else {
			ov := profileFromInput(*override, id)
			if ov.Model != "" {
				target.Model = ov.Model
			}
			if ov.BaseURL != "" {
				target.BaseURL = ov.BaseURL
			}
			if ov.APIKeyEnv != "" {
				target.APIKeyEnv = ov.APIKeyEnv
			}
			if ov.Tier != "" {
				target.Tier = ov.Tier
			}
			if ov.ThinkingType != "" {
				target.ThinkingType = ov.ThinkingType
			}
			if ov.EnableThinking != nil {
				target.EnableThinking = ov.EnableThinking
			}
		}
		if strings.TrimSpace(override.APIKey) != "" {
			keyOverride = strings.TrimSpace(override.APIKey)
		}
	}
	if !found || strings.TrimSpace(target.Model) == "" {
		return 0, fmt.Errorf("profile %q not found", id)
	}
	if err := config.ValidateModelAPIKeyEnv(target.APIKeyEnv, s.extraDeniedEnvs()...); err != nil {
		return 0, err
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	lat, err := s.app.router.TestProfile(tctx, target, keyOverride)
	return lat.Milliseconds(), err
}
