package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/orchestrator"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/strictjson"
	"github.com/Spoonsk/promptpacket/internal/version"
)

// layerValue is one parsed setting value from a single configuration layer.
type layerValue struct {
	isBool   bool
	isString bool
	intVal   int
	boolVal  bool
	strVal   string
}

func intLayerValue(v int) layerValue       { return layerValue{intVal: v} }
func boolLayerValue(v bool) layerValue     { return layerValue{isBool: true, boolVal: v} }
func stringLayerValue(v string) layerValue { return layerValue{isString: true, strVal: v} }
func (v layerValue) asInt() (int, bool) {
	if v.isBool || v.isString {
		return 0, false
	}
	return v.intVal, true
}

func (v layerValue) asBool() (bool, bool) {
	if !v.isBool {
		return false, false
	}
	return v.boolVal, true
}

func (v layerValue) asString() (string, bool) {
	if !v.isString {
		return "", false
	}
	return v.strVal, true
}

func parseStrictInt(raw json.RawMessage) (int, bool) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return 0, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return 0, false
	}
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := num.String()
	if strings.ContainsAny(s, ".eE") {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 0)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

func parseStrictBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

// parseStrictString accepts only a JSON string value (rejecting null,
// numbers, booleans, arrays and objects).
func parseStrictString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

// validateStringSettingText validates an explicit string setting value or org
// policy required baseline. Returned reasons are value-free: they describe the
// failure category and never echo the text.
func validateStringSettingText(s string) string {
	if len(s) > MaxStringSettingBytes {
		return fmt.Sprintf("must not exceed the maximum size of %d bytes", MaxStringSettingBytes)
	}
	if strings.ContainsRune(s, 0) {
		return "must not contain NUL characters"
	}
	if !utf8.ValidString(s) {
		return "must be valid UTF-8"
	}
	if strings.TrimSpace(s) == "" {
		return "must not be empty or whitespace-only"
	}
	return ""
}

// validateVersionSettingValue validates a strict release tag value for the
// version setting kind. Returned reasons are value-free.
func validateVersionSettingValue(s string) string {
	if s == "" {
		return "must not be an empty string (omit the setting for the default; no minimum)"
	}
	if err := version.ValidateReleaseTag(s); err != nil {
		return "must be a strict release tag vMAJOR.MINOR.PATCH[-PRERELEASE]"
	}
	return ""
}

// parseSettingsLayer parses one `settings` object strictly. Unknown settings,
// wrong types, out-of-range numbers and redaction-floor attempts are recorded
// in problems (naming the setting) and marked invalid; valid values are kept so
// hooks can apply a safe per-setting fallback while strict callers fail loud.
//
// repoLayer restricts reviewSkill to the existing top-level repo field; the
// machine and policy layers accept reviewSkill under settings.
func parseSettingsLayer(raw json.RawMessage, scope string, repoLayer bool) (map[string]layerValue, map[string]bool, []string) {
	values := map[string]layerValue{}
	invalid := map[string]bool{}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return values, invalid, []string{fmt.Sprintf("%s: settings must be a JSON object", scope)}
	}
	if err := strictjson.ValidateObject(trimmed); err != nil {
		return values, invalid, []string{fmt.Sprintf("%s: settings is not valid strict JSON: %v", scope, err)}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return values, invalid, []string{fmt.Sprintf("%s: settings is not valid strict JSON", scope)}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var problems []string
	for _, key := range keys {
		label := safeKeyLabel(key)
		if isSecurityFloorKey(key) {
			problems = append(problems, securityFloorMessage(scope, key))
			invalid[key] = true
			continue
		}
		def, ok := Lookup(key)
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: unknown setting %q (not a documented behavior setting; see docs/configuration.md)", scope, label))
			invalid[key] = true
			continue
		}
		if repoLayer && key == SettingReviewSkill {
			problems = append(problems, fmt.Sprintf("%s: setting %q must be set as the top-level %q field in %s", scope, SettingReviewSkill, SettingReviewSkill, RepoConfigFile))
			invalid[key] = true
			continue
		}
		switch def.Kind {
		case KindInt:
			v, ok := parseStrictInt(obj[key])
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: setting %q must be an integer", scope, key))
				invalid[key] = true
				continue
			}
			if v < def.Min || v > def.Max {
				problems = append(problems, fmt.Sprintf("%s: setting %q is out of range: %d is outside the allowed range %d..%d", scope, key, v, def.Min, def.Max))
				invalid[key] = true
				continue
			}
			values[key] = intLayerValue(v)
		case KindBool:
			v, ok := parseStrictBool(obj[key])
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: setting %q must be true or false", scope, key))
				invalid[key] = true
				continue
			}
			values[key] = boolLayerValue(v)
		case KindString:
			v, ok := parseStrictString(obj[key])
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: setting %q must be a string", scope, key))
				invalid[key] = true
				continue
			}
			if reason := validateStringSettingText(v); reason != "" {
				problems = append(problems, fmt.Sprintf("%s: setting %q %s", scope, key, reason))
				invalid[key] = true
				continue
			}
			values[key] = stringLayerValue(v)
		case KindVersion:
			v, ok := parseStrictString(obj[key])
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: setting %q must be a string", scope, key))
				invalid[key] = true
				continue
			}
			if reason := validateVersionSettingValue(v); reason != "" {
				problems = append(problems, fmt.Sprintf("%s: setting %q %s", scope, key, reason))
				invalid[key] = true
				continue
			}
			values[key] = stringLayerValue(v)
		default:
			problems = append(problems, fmt.Sprintf("%s: setting %q has an unsupported definition", scope, key))
			invalid[key] = true
		}
	}
	return values, invalid, problems
}

// RepoLayer is the committed .promptpacket.json layer for behavior settings,
// reviewSkill and the pinned orgPolicy pointer. Unrelated top-level fields are
// preserved for forward compatibility (version, ecosystem, harnesses,
// publicRepoAcknowledgment, orgRules, custom fields).
type RepoLayer struct {
	Path                     string
	Exists                   bool
	Values                   map[string]layerValue
	Invalid                  map[string]bool
	PolicyPointer            *rulelayers.OrgPolicyPointer
	PolicyPointerError       error
	OrchestratorRules        []orchestrator.Rule
	OrchestratorRulesInvalid bool
	Problems                 []string
}

func loadRepoLayer(root string) RepoLayer {
	layer := RepoLayer{Path: filepath.Join(root, RepoConfigFile), Values: map[string]layerValue{}, Invalid: map[string]bool{}}
	if strings.TrimSpace(root) == "" {
		return layer
	}
	data, err := os.ReadFile(layer.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return layer
		}
		layer.Problems = append(layer.Problems, fmt.Sprintf("reading %s: file could not be read (inaccessible)", RepoConfigFile))
		return layer
	}
	layer.Exists = true
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		layer.Problems = append(layer.Problems, fmt.Sprintf("%s must be a JSON object", RepoConfigFile))
		return layer
	}
	if err := strictjson.ValidateObject(trimmed); err != nil {
		layer.Problems = append(layer.Problems, fmt.Sprintf("%s is not valid JSON: %v", RepoConfigFile, err))
		return layer
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil || raw == nil {
		layer.Problems = append(layer.Problems, fmt.Sprintf("%s is not valid JSON", RepoConfigFile))
		return layer
	}
	topKeys := make([]string, 0, len(raw))
	for k := range raw {
		topKeys = append(topKeys, k)
	}
	sort.Strings(topKeys)
	for _, key := range topKeys {
		switch key {
		case "settings":
			continue
		case SettingReviewSkill:
			v, ok := parseStrictBool(raw[key])
			if !ok {
				layer.Problems = append(layer.Problems, fmt.Sprintf("%s: setting %q must be true or false", RepoConfigFile, SettingReviewSkill))
				layer.Invalid[SettingReviewSkill] = true
				continue
			}
			layer.Values[SettingReviewSkill] = boolLayerValue(v)
		case "orgPolicy":
			pointer, err := rulelayers.ParseOrgPolicyPointer(raw[key])
			if err != nil {
				layer.PolicyPointerError = err
				layer.Problems = append(layer.Problems, rulelayers.OrgPolicyPointerNotInForce(err))
				continue
			}
			layer.PolicyPointer = pointer
		case "orchestratorCaptureRules":
			rules, err := orchestrator.ParseRulesArray(raw[key])
			if err != nil {
				layer.OrchestratorRulesInvalid = true
				layer.Problems = append(layer.Problems, fmt.Sprintf("%s: %q: %v", RepoConfigFile, "orchestratorCaptureRules", err))
				continue
			}
			layer.OrchestratorRules = rules
		default:
			if isSecurityFloorKey(key) {
				layer.Problems = append(layer.Problems, securityFloorMessage(RepoConfigFile, key))
				layer.Invalid[key] = true
				continue
			}
			if _, ok := Lookup(key); ok {
				layer.Problems = append(layer.Problems, fmt.Sprintf("%s: setting %q must be placed in the \"settings\" object", RepoConfigFile, key))
				layer.Invalid[key] = true
			}
			// Other unknown top-level fields are preserved for forward
			// compatibility (documented init-design.json config fields).
		}
	}
	if rawSettings, ok := raw["settings"]; ok {
		vals, inv, problems := parseSettingsLayer(rawSettings, RepoConfigFile+" settings", true)
		for k, v := range vals {
			layer.Values[k] = v
		}
		for k := range inv {
			layer.Invalid[k] = true
		}
		layer.Problems = append(layer.Problems, problems...)
	}
	return layer
}

// MachineLayer is the per-machine user config layer at
// <UserConfigDir>/promptpacket/config.json. The root allows only `settings`.
type MachineLayer struct {
	Path     string
	Exists   bool
	Values   map[string]layerValue
	Invalid  map[string]bool
	Problems []string
}

func resolveMachineConfigPath(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return override, nil
	}
	return MachineConfigPath()
}

func loadMachineLayer(pathOverride string) MachineLayer {
	layer := MachineLayer{Values: map[string]layerValue{}, Invalid: map[string]bool{}}
	path, err := resolveMachineConfigPath(pathOverride)
	if err != nil || strings.TrimSpace(path) == "" {
		layer.Path = ""
		layer.Problems = append(layer.Problems, "machine config could not be located: OS user config directory is unavailable")
		return layer
	}
	layer.Path = path
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return layer
		}
		layer.Problems = append(layer.Problems, "reading machine config promptpacket/config.json: file could not be read (inaccessible)")
		return layer
	}
	layer.Exists = true
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		layer.Problems = append(layer.Problems, "machine config promptpacket/config.json must be a JSON object")
		return layer
	}
	if err := strictjson.ValidateObject(trimmed); err != nil {
		layer.Problems = append(layer.Problems, fmt.Sprintf("machine config promptpacket/config.json is not valid JSON: %v", err))
		return layer
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil || raw == nil {
		layer.Problems = append(layer.Problems, "machine config promptpacket/config.json is not valid JSON")
		return layer
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "settings" {
			continue
		}
		if isSecurityFloorKey(key) {
			layer.Problems = append(layer.Problems, securityFloorMessage("machine config", key))
			layer.Invalid[key] = true
			continue
		}
		if _, ok := Lookup(key); ok {
			layer.Problems = append(layer.Problems, fmt.Sprintf("machine config: setting %q must be placed in the \"settings\" object", key))
			layer.Invalid[key] = true
			continue
		}
		layer.Problems = append(layer.Problems, fmt.Sprintf("machine config: unknown key %q (only \"settings\" is allowed)", safeKeyLabel(key)))
		layer.Invalid[key] = true
	}
	if rawSettings, ok := raw["settings"]; ok {
		vals, inv, problems := parseSettingsLayer(rawSettings, "machine config promptpacket/config.json settings", false)
		for k, v := range vals {
			layer.Values[k] = v
		}
		for k := range inv {
			layer.Invalid[k] = true
		}
		layer.Problems = append(layer.Problems, problems...)
	}
	return layer
}

// PolicyRule is one parsed org policy constraint for a setting.
type PolicyRule struct {
	Kind   Kind
	HasMin bool
	Min    int
	HasMax bool
	Max    int
	// Allowed is set for boolean rules; a map with both true and false is an
	// unrestricted rule. A singleton allowed set (or forced) locks the value.
	Allowed map[bool]bool
	// Required is the additive baseline for string settings (kind string).
	Required string
	// MinVersion is the minimum release tag floor for version settings.
	MinVersion string
}

// Policy is a validated org policy document. Rules are keyed by setting.
type Policy struct {
	rules map[string]PolicyRule
}

// Rule returns the policy rule for key, if present.
func (p *Policy) Rule(key string) (PolicyRule, bool) {
	if p == nil {
		return PolicyRule{}, false
	}
	r, ok := p.rules[key]
	return r, ok
}

// RuleCount returns the number of constrained settings in the policy.
func (p *Policy) RuleCount() int {
	if p == nil {
		return 0
	}
	return len(p.rules)
}

// parsePolicyObject is a strict object decoder that keeps key names for
// diagnostics (value-free: keys are sanitized/truncated, never raw values).
func parsePolicyObject(raw json.RawMessage, what string) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%s must be a JSON object", what)
	}
	if err := strictjson.ValidateObject(trimmed); err != nil {
		return nil, fmt.Errorf("%s is not valid strict JSON: %v", what, err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s is not valid strict JSON", what)
	}
	return obj, nil
}

// ParsePolicyBytes strictly parses and validates an org policy document:
//
//	{"schemaVersion":"promptpacket-policy/0.1","settings":{
//	   "attachStaleWindowDays":{"min":7,"max":30},
//	   "hookTimeoutSeconds":{"min":1,"max":10},
//	   "reviewSkill":{"forced":false}}}
//
// schemaVersion is optional; settings is a required JSON object (empty is a
// no-op). Unknown keys, unknown settings, wrong types, out-of-range bounds and
// redaction-floor attempts are rejected loudly naming the setting/key. Errors
// never contain untrusted values beyond sanitized key names.
func ParsePolicyBytes(data []byte) (*Policy, error) {
	if len(data) > MaxPolicyFileBytes {
		return nil, fmt.Errorf("org policy file exceeds the maximum size of %d bytes", MaxPolicyFileBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("org policy file is empty; expected a JSON object")
	}
	root, err := parsePolicyObject(trimmed, "org policy file")
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(root))
	for k := range root {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch key {
		case "schemaVersion":
			v, ok := parseStrictPolicyString(root[key])
			if !ok || v != PolicySchemaVersion {
				return nil, fmt.Errorf("org policy schemaVersion must be %q", PolicySchemaVersion)
			}
		case "settings":
			// validated below
		default:
			if isSecurityFloorKey(key) {
				return nil, errors.New(securityFloorMessage("org policy", key))
			}
			return nil, fmt.Errorf("org policy: unknown key %q (allowed keys: schemaVersion, settings)", safeKeyLabel(key))
		}
	}
	rawSettings, ok := root["settings"]
	if !ok {
		return nil, errors.New("org policy: settings is required and must be a JSON object")
	}
	settingsObj, err := parsePolicyObject(rawSettings, "org policy settings")
	if err != nil {
		return nil, err
	}
	policy := &Policy{rules: map[string]PolicyRule{}}
	settingKeys := make([]string, 0, len(settingsObj))
	for k := range settingsObj {
		settingKeys = append(settingKeys, k)
	}
	sort.Strings(settingKeys)
	for _, key := range settingKeys {
		label := safeKeyLabel(key)
		if isSecurityFloorKey(key) {
			return nil, errors.New(securityFloorMessage("org policy", key))
		}
		def, ok := Lookup(key)
		if !ok {
			return nil, fmt.Errorf("org policy: unknown setting %q (not a documented behavior setting)", label)
		}
		rule, err := parsePolicyRule(def, settingsObj[key])
		if err != nil {
			return nil, fmt.Errorf("org policy: setting %q: %v", key, err)
		}
		policy.rules[key] = rule
	}
	return policy, nil
}

func parseStrictPolicyString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(bytes.TrimSpace(raw), &s); err != nil {
		return "", false
	}
	return s, true
}

func parsePolicyRule(def SettingDef, raw json.RawMessage) (PolicyRule, error) {
	obj, err := parsePolicyObject(raw, "policy rule")
	if err != nil {
		return PolicyRule{}, err
	}
	rule := PolicyRule{Kind: def.Kind}
	switch def.Kind {
	case KindInt:
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "min" && k != "max" {
				return PolicyRule{}, fmt.Errorf("unknown policy key %q (allowed: min, max)", safeKeyLabel(k))
			}
		}
		if len(obj) == 0 {
			return PolicyRule{}, errors.New("policy rule must set min and/or max")
		}
		if v, ok := obj["min"]; ok {
			n, ok := parseStrictInt(v)
			if !ok {
				return PolicyRule{}, errors.New("min must be an integer")
			}
			if n < def.Min || n > def.Max {
				return PolicyRule{}, fmt.Errorf("min %d is outside the built-in allowed range %d..%d", n, def.Min, def.Max)
			}
			rule.HasMin = true
			rule.Min = n
		}
		if v, ok := obj["max"]; ok {
			n, ok := parseStrictInt(v)
			if !ok {
				return PolicyRule{}, errors.New("max must be an integer")
			}
			if n < def.Min || n > def.Max {
				return PolicyRule{}, fmt.Errorf("max %d is outside the built-in allowed range %d..%d", n, def.Min, def.Max)
			}
			rule.HasMax = true
			rule.Max = n
		}
		if rule.HasMin && rule.HasMax && rule.Min > rule.Max {
			return PolicyRule{}, fmt.Errorf("min %d must not exceed max %d", rule.Min, rule.Max)
		}
	case KindBool:
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "allowed" && k != "forced" {
				return PolicyRule{}, fmt.Errorf("unknown policy key %q (allowed: allowed, forced)", safeKeyLabel(k))
			}
		}
		_, hasAllowed := obj["allowed"]
		_, hasForced := obj["forced"]
		if hasAllowed && hasForced {
			return PolicyRule{}, errors.New("specify either allowed or forced, not both (allowed:[true] and forced:true are equivalent)")
		}
		if !hasAllowed && !hasForced {
			return PolicyRule{}, errors.New("policy rule must set allowed or forced")
		}
		if hasForced {
			v, ok := parseStrictBool(obj["forced"])
			if !ok {
				return PolicyRule{}, errors.New("forced must be true or false")
			}
			rule.Allowed = map[bool]bool{v: true}
			return rule, nil
		}
		allowedRaw := bytes.TrimSpace(obj["allowed"])
		if len(allowedRaw) == 0 || allowedRaw[0] != '[' {
			return PolicyRule{}, errors.New("allowed must be an array of booleans (for example [true])")
		}
		var rawItems []json.RawMessage
		if err := json.Unmarshal(allowedRaw, &rawItems); err != nil {
			return PolicyRule{}, errors.New("allowed must be an array of booleans")
		}
		if len(rawItems) == 0 || len(rawItems) > 2 {
			return PolicyRule{}, errors.New("allowed must contain one or two boolean values")
		}
		rule.Allowed = map[bool]bool{}
		for _, item := range rawItems {
			v, ok := parseStrictBool(item)
			if !ok {
				return PolicyRule{}, errors.New("allowed must contain only true/false booleans")
			}
			if rule.Allowed[v] {
				return PolicyRule{}, errors.New("allowed contains a duplicate boolean value")
			}
			rule.Allowed[v] = true
		}
	case KindString:
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "required" {
				return PolicyRule{}, fmt.Errorf("unknown policy key %q (allowed: required)", safeKeyLabel(k))
			}
		}
		rawRequired, present := obj["required"]
		if !present {
			return PolicyRule{}, errors.New("policy rule must set required")
		}
		s, ok := parseStrictString(rawRequired)
		if !ok {
			return PolicyRule{}, errors.New("required must be a non-empty string")
		}
		if reason := validateStringSettingText(s); reason != "" {
			return PolicyRule{}, fmt.Errorf("required %s", reason)
		}
		rule.Required = s
	case KindVersion:
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k != "min" {
				return PolicyRule{}, fmt.Errorf("unknown policy key %q (allowed: min)", safeKeyLabel(k))
			}
		}
		rawMin, present := obj["min"]
		if !present {
			return PolicyRule{}, errors.New("policy rule must set min")
		}
		s, ok := parseStrictString(rawMin)
		if !ok {
			return PolicyRule{}, errors.New("min must be a strict release tag vMAJOR.MINOR.PATCH[-PRERELEASE]")
		}
		if err := version.ValidateReleaseTag(s); err != nil {
			return PolicyRule{}, errors.New("min must be a strict release tag vMAJOR.MINOR.PATCH[-PRERELEASE]")
		}
		rule.MinVersion = s
	default:
		return PolicyRule{}, errors.New("unsupported setting kind")
	}
	return rule, nil
}
