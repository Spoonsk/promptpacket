package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/strictjson"
)

const (
	repoConfigFile              = ".promptpacket.json"
	publicRepoAckField          = "publicRepoAcknowledgment"
	publicRepoAcknowledgmentDoc = publicRepoAckField + " must be a JSON object with acknowledged: true, repository and risk strings"
)

type publicRepoAcknowledgment struct {
	Acknowledged bool   `json:"acknowledged"`
	Repository   string `json:"repository"`
	Risk         string `json:"risk"`
}

type repoConfig struct {
	path               string
	exists             bool
	raw                map[string]json.RawMessage
	reviewSkill        bool
	reviewSkillPresent bool
	ack                *publicRepoAcknowledgment
	orgRules           *rulelayers.OrgRulesPointer
	orgPolicy          *rulelayers.OrgPolicyPointer
}

func parsePublicRepoAcknowledgment(raw json.RawMessage) (*publicRepoAcknowledgment, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New(publicRepoAcknowledgmentDoc)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, errors.New(publicRepoAcknowledgmentDoc)
	}
	rawAck, ok := obj["acknowledged"]
	if !ok {
		return nil, fmt.Errorf("acknowledged is required and must be true (%s)", publicRepoAcknowledgmentDoc)
	}
	var acknowledged bool
	if err := json.Unmarshal(rawAck, &acknowledged); err != nil || !acknowledged {
		return nil, fmt.Errorf("acknowledged must be true (%s)", publicRepoAcknowledgmentDoc)
	}
	rawRepo, ok := obj["repository"]
	if !ok {
		return nil, fmt.Errorf("repository is required (%s)", publicRepoAcknowledgmentDoc)
	}
	var repository string
	if err := json.Unmarshal(rawRepo, &repository); err != nil || strings.TrimSpace(repository) == "" {
		return nil, fmt.Errorf("repository must be a non-empty string (%s)", publicRepoAcknowledgmentDoc)
	}
	rawRisk, ok := obj["risk"]
	if !ok {
		return nil, fmt.Errorf("risk is required (%s)", publicRepoAcknowledgmentDoc)
	}
	var risk string
	if err := json.Unmarshal(rawRisk, &risk); err != nil || strings.TrimSpace(risk) == "" {
		return nil, fmt.Errorf("risk must be a non-empty string (%s)", publicRepoAcknowledgmentDoc)
	}
	return &publicRepoAcknowledgment{
		Acknowledged: true,
		Repository:   repository,
		Risk:         risk,
	}, nil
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
		return repoConfig{}, fmt.Errorf("reading %s: file could not be read (inaccessible)", repoConfigFile)
	}
	cfg.exists = true
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return repoConfig{}, fmt.Errorf("%s must be a JSON object", repoConfigFile)
	}
	if err := strictjson.ValidateObject(data); err != nil {
		return repoConfig{}, fmt.Errorf("%s is not valid JSON: %v", repoConfigFile, err)
	}
	if err := json.Unmarshal(data, &cfg.raw); err != nil {
		return repoConfig{}, fmt.Errorf("%s is not valid JSON", repoConfigFile)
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
	if ackRaw, ok := cfg.raw[publicRepoAckField]; ok {
		ack, err := parsePublicRepoAcknowledgment(ackRaw)
		if err != nil {
			return repoConfig{}, fmt.Errorf("%s: %s: %w", repoConfigFile, publicRepoAckField, err)
		}
		cfg.ack = ack
	}
	if orgRaw, ok := cfg.raw["orgRules"]; ok {
		pointer, err := rulelayers.ParseOrgRulesPointer(orgRaw)
		if err != nil {
			return repoConfig{}, fmt.Errorf("%s: orgRules: %w", repoConfigFile, err)
		}
		cfg.orgRules = pointer
	}
	if orgPolicyRaw, ok := cfg.raw["orgPolicy"]; ok {
		pointer, err := rulelayers.ParseOrgPolicyPointer(orgPolicyRaw)
		if err != nil {
			return repoConfig{}, fmt.Errorf("%s: orgPolicy: %w", repoConfigFile, err)
		}
		cfg.orgPolicy = pointer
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

// repoConfigHasManagedFields reports whether the committed repository config
// carries init-managed fields (reviewSkill, publicRepoAcknowledgment). Missing
// config is false; unreadable or malformed config is true so callers never
// assume an uninstalled state when the config cannot be inspected.
func repoConfigHasManagedFields(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, repoConfigFile))
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || strictjson.ValidateObject(data) != nil {
		return true
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return true
	}
	if _, ok := raw["reviewSkill"]; ok {
		return true
	}
	if _, ok := raw[publicRepoAckField]; ok {
		return true
	}
	return false
}

func ackMatches(a *publicRepoAcknowledgment, desired *publicRepoAcknowledgment) bool {
	if a == nil || desired == nil {
		return false
	}
	return a.Acknowledged == desired.Acknowledged &&
		a.Repository == desired.Repository &&
		a.Risk == desired.Risk
}

type configPlan struct {
	reviewSkill bool
	action      *plannedAction
}

// planRepoConfig plans the committed reviewSkill value (flags/policy already
// resolved by the caller; config false is respected; default true), records or
// refreshes the public-repo acknowledgment when desiredAck is non-nil, and
// plans a minimal config update that preserves other fields.
func planRepoConfig(cfg repoConfig, desired bool, desiredAck *publicRepoAcknowledgment) (configPlan, error) {
	plan := configPlan{reviewSkill: desired}
	needsAckWrite := desiredAck != nil && !ackMatches(cfg.ack, desiredAck)
	needsWrite := !cfg.exists || !cfg.reviewSkillPresent || cfg.reviewSkill != desired || needsAckWrite
	if !needsWrite {
		return plan, nil
	}
	next := make(map[string]json.RawMessage, len(cfg.raw)+2)
	for k, v := range cfg.raw {
		next[k] = v
	}
	next["reviewSkill"] = json.RawMessage(strconv.FormatBool(desired))
	if needsAckWrite {
		encoded, err := json.Marshal(desiredAck)
		if err != nil {
			return configPlan{}, fmt.Errorf("encoding %s: %w", publicRepoAckField, err)
		}
		next[publicRepoAckField] = encoded
	}
	body, err := encodeRepoConfig(next)
	if err != nil {
		return configPlan{}, fmt.Errorf("encoding %s: %w", repoConfigFile, err)
	}
	verb := "update"
	if !cfg.exists {
		verb = "write"
	}
	desc := fmt.Sprintf("%s %s (reviewSkill: %t)", verb, repoConfigFile, desired)
	if needsAckWrite {
		desc += fmt.Sprintf(" with public-repo acknowledgment for %s", desiredAck.Repository)
	}
	cfgPath := cfg.path
	plan.action = &plannedAction{
		description: desc,
		apply: func() error {
			if err := os.WriteFile(cfgPath, body, 0o644); err != nil {
				return err
			}
			return nil
		},
	}
	return plan, nil
}
