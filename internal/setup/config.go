package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

const repoConfigFile = ".promptreceipts.json"

type repoConfig struct {
	path               string
	exists             bool
	raw                map[string]json.RawMessage
	reviewSkill        bool
	reviewSkillPresent bool
}

func loadRepoConfig(root string) (repoConfig, error) {
	cfg := repoConfig{
		path:        filepath.Join(root, repoConfigFile),
		raw:         make(map[string]json.RawMessage),
		reviewSkill: true,
	}
	data, err := os.ReadFile(cfg.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return repoConfig{}, fmt.Errorf("reading %s: %w", repoConfigFile, err)
	}
	cfg.exists = true
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return repoConfig{}, fmt.Errorf("%s must be a JSON object", repoConfigFile)
	}
	if err := json.Unmarshal(data, &cfg.raw); err != nil {
		return repoConfig{}, fmt.Errorf("%s is not valid JSON: %w", repoConfigFile, err)
	}
	if cfg.raw == nil {
		cfg.raw = make(map[string]json.RawMessage)
	}
	if rv, ok := cfg.raw["reviewSkill"]; ok {
		var enabled bool
		if err := json.Unmarshal(rv, &enabled); err != nil {
			return repoConfig{}, fmt.Errorf("%s: reviewSkill must be true or false", repoConfigFile)
		}
		cfg.reviewSkill = enabled
		cfg.reviewSkillPresent = true
	}
	return cfg, nil
}

func encodeRepoConfig(raw map[string]json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(raw); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type configPlan struct {
	reviewSkill bool
	action      *plannedAction
}

// planRepoConfig determines the effective reviewSkill setting (flag overrides
// config; config false is respected; default true) and plans a minimal config
// update that preserves other fields.
func planRepoConfig(root string, opts Options) (configPlan, error) {
	if opts.NoReviewSkill && opts.ReviewSkill {
		return configPlan{}, errors.New("--no-review-skill and --review-skill cannot be combined")
	}
	cfg, err := loadRepoConfig(root)
	if err != nil {
		return configPlan{}, err
	}
	desired := cfg.reviewSkill
	switch {
	case opts.NoReviewSkill:
		desired = false
	case opts.ReviewSkill:
		desired = true
	}
	plan := configPlan{reviewSkill: desired}
	needsWrite := !cfg.exists || !cfg.reviewSkillPresent || cfg.reviewSkill != desired
	if !needsWrite {
		return plan, nil
	}
	next := make(map[string]json.RawMessage, len(cfg.raw)+1)
	for k, v := range cfg.raw {
		next[k] = v
	}
	next["reviewSkill"] = json.RawMessage(strconv.FormatBool(desired))
	body, err := encodeRepoConfig(next)
	if err != nil {
		return configPlan{}, fmt.Errorf("encoding %s: %w", repoConfigFile, err)
	}
	verb := "update"
	if !cfg.exists {
		verb = "write"
	}
	cfgPath := cfg.path
	plan.action = &plannedAction{
		description: fmt.Sprintf("%s %s (reviewSkill: %t)", verb, repoConfigFile, desired),
		apply: func() error {
			if err := os.WriteFile(cfgPath, body, 0o644); err != nil {
				return err
			}
			return nil
		},
	}
	return plan, nil
}
