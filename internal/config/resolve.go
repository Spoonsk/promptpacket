package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/Spoonsk/promptpacket/internal/orchestrator"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/version"
)

// PolicyStatus reports the committed orgPolicy pointer and its per-clone cache
// state. Configured is true whenever a pointer field is present (even if
// malformed); InForce is true only when the cache matches the pinned pointer,
// passes sha256 verification and parses as a valid policy. Reason is a
// value-free failure category when not in force.
type PolicyStatus struct {
	Configured bool                         `json:"configured"`
	InForce    bool                         `json:"inForce"`
	Reason     string                       `json:"reason,omitempty"`
	Pointer    *rulelayers.OrgPolicyPointer `json:"pointer,omitempty"`
	CachePath  string                       `json:"cachePath,omitempty"`
	MetaPath   string                       `json:"metaPath,omitempty"`
}

// PolicyBounds is the structured view of an org policy rule for inspection.
type PolicyBounds struct {
	Min        *int    `json:"min,omitempty"`
	Max        *int    `json:"max,omitempty"`
	Allowed    []bool  `json:"allowed,omitempty"`
	Locked     bool    `json:"locked,omitempty"`
	Required   *string `json:"required,omitempty"`
	MinVersion *string `json:"minVersion,omitempty"`
}

// SettingValue is one effective setting: its value, the layer that set it
// (default / repo / machine / org-policy) and any org policy constraint that
// applied. Values come from the built-in defaults, committed repo config,
// per-machine user config or an org policy clamp/lock/default enforcement.
type SettingValue struct {
	Key              string        `json:"key"`
	Kind             Kind          `json:"type"`
	IntValue         int           `json:"-"`
	BoolValue        bool          `json:"-"`
	StringValue      string        `json:"-"`
	Source           string        `json:"source"`
	PolicyConstraint string        `json:"policyConstraint,omitempty"`
	PolicyLocked     bool          `json:"policyLocked,omitempty"`
	PolicyBounds     *PolicyBounds `json:"policyBounds,omitempty"`
}

// Value returns the setting value as an int, bool or string for JSON output.
func (s SettingValue) Value() any {
	switch s.Kind {
	case KindBool:
		return s.BoolValue
	case KindInt:
		return s.IntValue
	default:
		return s.StringValue
	}
}

// DisplayValue renders the effective value for plain-language inspection
// (promptpacket config / doctor). String and version values are quoted so
// multi-line criteria text cannot break the line-oriented output.
func (s SettingValue) DisplayValue() string {
	switch s.Kind {
	case KindInt:
		return strconv.Itoa(s.IntValue)
	case KindBool:
		return strconv.FormatBool(s.BoolValue)
	default:
		return strconv.Quote(s.StringValue)
	}
}

// Effective is the resolved configuration for one repository/worktree/machine.
// Problems are hard configuration errors (unknown keys, wrong types, bad
// values, out-of-range numbers, out-of-policy explicit overrides, redaction
// floor attempts, malformed committed repo config/pointer). Strict callers
// (init, config) fail loud on them; hooks warn loudly and use the already
// computed safe per-setting fallback. Warnings are loud-but-continue messages
// (org policy not in force).
type Effective struct {
	Settings      []SettingValue
	ByKey         map[string]SettingValue
	RepoPath      string
	MachinePath   string
	RepoExists    bool
	MachineExists bool
	Policy        PolicyStatus
	// OrchestratorRules are the validated committed top-level
	// orchestratorCaptureRules matcher rules (ADR 0016). nil when absent or
	// invalid (invalid rules are reported in Problems and never applied).
	OrchestratorRules []orchestrator.Rule
	Problems          []string
	Warnings          []string
	policyData        *Policy
	repoLayer         RepoLayer
	machineLayer      MachineLayer
}

// LoadOptions locates the configuration layers. RepoRoot and CommonGitDir may
// be empty in pure unit tests (repo layer skipped / no org policy cache read).
// MachineConfigPath overrides the OS user config path for tests; production
// leaves it empty. BinaryVersion overrides the binary version used for the
// minPromptPacketVersion gate (test seam; production leaves it empty to use
// version.Version).
type LoadOptions struct {
	RepoRoot            string
	CommonGitDir        string
	MachineConfigPath   string
	ReviewSkillOverride *bool
	BinaryVersion       string
}

// Load resolves the effective configuration from the built-in defaults,
// committed repo config, per-machine user config and (cache-only, no network)
// org policy. Hooks call this on the commit path; it performs local file reads
// only (the policy cache lives under the common git dir already resolved by the
// caller) and never fetches.
func Load(opts LoadOptions) Effective {
	repo := loadRepoLayer(opts.RepoRoot)
	machine := loadMachineLayer(opts.MachineConfigPath)
	if opts.ReviewSkillOverride != nil && !repo.Invalid[SettingReviewSkill] {
		repo.Values[SettingReviewSkill] = boolLayerValue(*opts.ReviewSkillOverride)
	}

	problems := make([]string, 0, len(repo.Problems)+len(machine.Problems))
	problems = append(problems, repo.Problems...)
	problems = append(problems, machine.Problems...)

	status := PolicyStatus{}
	var policy *Policy
	var warnings []string
	switch {
	case repo.PolicyPointer != nil:
		pointer := *repo.PolicyPointer
		status.Configured = true
		status.Pointer = &pointer
		policyPath, metaPath := rulelayers.PolicyCachePaths(opts.CommonGitDir)
		status.CachePath = policyPath
		status.MetaPath = metaPath
		reason := ""
		var bytes []byte
		if strings.TrimSpace(opts.CommonGitDir) == "" {
			reason = rulelayers.OrgPolicyCacheReasonMissing
		} else {
			bytes, reason = rulelayers.CheckOrgPolicyCache(pointer, opts.CommonGitDir)
		}
		if reason == "" {
			parsed, err := ParsePolicyBytes(bytes)
			if err != nil {
				reason = "cached org policy file is not valid (" + err.Error() + ")"
			} else {
				policy = parsed
				status.InForce = true
			}
		}
		if !status.InForce {
			status.Reason = reason
			warnings = append(warnings, rulelayers.OrgPolicyNotInForce(pointer, reason))
		}
	case repo.PolicyPointerError != nil:
		status.Configured = true
		status.InForce = false
		status.Reason = "malformed committed orgPolicy pointer"
		if strings.TrimSpace(opts.CommonGitDir) != "" {
			policyPath, metaPath := rulelayers.PolicyCachePaths(opts.CommonGitDir)
			status.CachePath = policyPath
			status.MetaPath = metaPath
		}
		// The malformed-pointer banner is already in repo.Problems.
	}

	eff := Effective{
		ByKey:         map[string]SettingValue{},
		RepoPath:      repo.Path,
		MachinePath:   machine.Path,
		RepoExists:    repo.Exists,
		MachineExists: machine.Exists,
		Problems:      problems,
		Warnings:      warnings,
		policyData:    policy,
		repoLayer:     repo,
		machineLayer:  machine,
	}
	if !repo.OrchestratorRulesInvalid {
		eff.OrchestratorRules = append([]orchestrator.Rule(nil), repo.OrchestratorRules...)
	}
	eff.Policy = status

	repoScope := RepoConfigFile
	machineScope := "machine config promptpacket/config.json"

	for _, def := range settingDefs {
		repoVal, repoHas := repo.Values[def.Key]
		repoInv := repo.Invalid[def.Key]
		machVal, machHas := machine.Values[def.Key]
		machInv := machine.Invalid[def.Key]
		invalidAny := repoInv || machInv

		if status.InForce && policy != nil {
			if repoHas && !repoInv {
				if reason := policyViolation(def, repoVal, policy); reason != "" {
					eff.Problems = append(eff.Problems, fmt.Sprintf("%s: setting %q: %s", repoScope, def.Key, reason))
					invalidAny = true
				}
			}
			if machHas && !machInv {
				if reason := policyViolation(def, machVal, policy); reason != "" {
					eff.Problems = append(eff.Problems, fmt.Sprintf("%s: setting %q: %s", machineScope, def.Key, reason))
					invalidAny = true
				}
			}
		}

		sv := SettingValue{Key: def.Key, Kind: def.Kind}
		var baseInt int
		var baseBool bool
		var baseString string
		source := SourceDefault
		switch def.Kind {
		case KindInt:
			baseInt = def.DefaultInt
		case KindBool:
			baseBool = def.DefaultBool
		case KindString, KindVersion:
			baseString = def.DefaultString
		}

		if !invalidAny {
			switch {
			case machHas:
				if assignLayerValue(def, machVal, &baseInt, &baseBool, &baseString) {
					source = SourceMachine
				} else {
					invalidAny = true
				}
			case repoHas:
				if assignLayerValue(def, repoVal, &baseInt, &baseBool, &baseString) {
					source = SourceRepo
				} else {
					invalidAny = true
				}
			}
		}
		if invalidAny {
			source = SourceDefault
			switch def.Kind {
			case KindInt:
				baseInt = def.DefaultInt
			case KindBool:
				baseBool = def.DefaultBool
			case KindString, KindVersion:
				baseString = def.DefaultString
			}
		}

		if status.InForce && policy != nil {
			if rule, ok := policy.Rule(def.Key); ok {
				bounds := &PolicyBounds{}
				switch def.Kind {
				case KindInt:
					if def.Key == SettingNotesRetentionDays {
						applyNotesRetentionPolicy(rule, bounds, &baseInt, &source, &sv)
						break
					}
					if rule.HasMin {
						min := rule.Min
						bounds.Min = &min
					}
					if rule.HasMax {
						max := rule.Max
						bounds.Max = &max
					}
					locked := rule.HasMin && rule.HasMax && rule.Min == rule.Max
					bounds.Locked = locked
					switch {
					case locked:
						sv.PolicyLocked = true
						sv.PolicyConstraint = fmt.Sprintf("locked to %d by org policy", rule.Min)
						if baseInt != rule.Min {
							baseInt = rule.Min
							source = SourceOrgPolicy
						}
					case rule.HasMin && baseInt < rule.Min:
						baseInt = rule.Min
						source = SourceOrgPolicy
						sv.PolicyConstraint = fmt.Sprintf("clamped to org policy minimum %d", rule.Min)
					case rule.HasMax && baseInt > rule.Max:
						baseInt = rule.Max
						source = SourceOrgPolicy
						sv.PolicyConstraint = fmt.Sprintf("clamped to org policy maximum %d", rule.Max)
					default:
						sv.PolicyConstraint = boundsDescription(rule)
					}
				case KindBool:
					allowed := make([]bool, 0, len(rule.Allowed))
					if rule.Allowed[false] {
						allowed = append(allowed, false)
					}
					if rule.Allowed[true] {
						allowed = append(allowed, true)
					}
					bounds.Allowed = allowed
					if len(rule.Allowed) == 1 {
						forced := allowed[0]
						bounds.Locked = true
						sv.PolicyLocked = true
						if baseBool != forced {
							baseBool = forced
							source = SourceOrgPolicy
							sv.PolicyConstraint = fmt.Sprintf("forced to %t by org policy", forced)
						} else {
							sv.PolicyConstraint = fmt.Sprintf("locked to %t by org policy", forced)
						}
					}
				case KindString:
					required := rule.Required
					bounds.Required = &required
					if source == SourceRepo || source == SourceMachine {
						// Explicit lower-layer criteria may add text but can never
						// remove the org baseline. Trim trailing whitespace only for
						// the duplicate comparison; content is preserved.
						if strings.TrimRightFunc(baseString, unicode.IsSpace) == strings.TrimRightFunc(required, unicode.IsSpace) {
							baseString = required
							sv.PolicyConstraint = "org policy required baseline included (matching explicit criteria deduplicated)"
						} else {
							baseString = required + "\n" + baseString
							sv.PolicyConstraint = "org policy required baseline prepended"
						}
					} else {
						baseString = required
						source = SourceOrgPolicy
						sv.PolicyConstraint = "required org policy criteria baseline"
					}
				case KindVersion:
					minimum := rule.MinVersion
					bounds.MinVersion = &minimum
					if source == SourceRepo || source == SourceMachine {
						if cmp, err := version.CompareReleaseTags(baseString, minimum); err == nil && cmp >= 0 {
							if cmp == 0 {
								sv.PolicyConstraint = fmt.Sprintf("at org policy minimum version %s", minimum)
							} else {
								sv.PolicyConstraint = fmt.Sprintf("within org policy minimum version %s", minimum)
							}
						} else {
							baseString = minimum
							source = SourceOrgPolicy
							sv.PolicyConstraint = fmt.Sprintf("clamped to org policy minimum version %s", minimum)
						}
					} else {
						baseString = minimum
						source = SourceOrgPolicy
						sv.PolicyConstraint = fmt.Sprintf("clamped to org policy minimum version %s", minimum)
					}
				}
				sv.PolicyBounds = bounds
			}
		}

		switch def.Kind {
		case KindInt:
			sv.IntValue = baseInt
		case KindBool:
			sv.BoolValue = baseBool
		case KindString, KindVersion:
			sv.StringValue = baseString
		}
		sv.Source = source
		eff.Settings = append(eff.Settings, sv)
		eff.ByKey[def.Key] = sv
	}

	// Minimum PromptPacket version gate: when the effective minimum is set, the
	// running binary must be a release tag at or above it. Source builds report
	// "dev" and are fail-closed; an unparseable version is fail-closed too. The
	// problem flows through HardError (config/init/capture/backfill/doctor fail)
	// and HookWarnings (hooks warn but still exit 0).
	if minVersion := eff.ByKey[SettingMinPromptPacketVersion].StringValue; minVersion != "" {
		binaryVersion := opts.BinaryVersion
		if binaryVersion == "" {
			binaryVersion = version.Version
		}
		if reason := binaryVersionGateReason(binaryVersion, minVersion); reason != "" {
			eff.Problems = append(eff.Problems, fmt.Sprintf("setting %q: binary version %s does not satisfy the required minimum version %s (%s)", SettingMinPromptPacketVersion, binaryVersion, minVersion, reason))
		}
	}
	return eff
}

func assignLayerValue(def SettingDef, v layerValue, baseInt *int, baseBool *bool, baseString *string) bool {
	switch def.Kind {
	case KindInt:
		n, ok := v.asInt()
		if !ok {
			return false
		}
		*baseInt = n
		return true
	case KindBool:
		b, ok := v.asBool()
		if !ok {
			return false
		}
		*baseBool = b
		return true
	case KindString, KindVersion:
		s, ok := v.asString()
		if !ok {
			return false
		}
		*baseString = s
		return true
	default:
		return false
	}
}

// applyNotesRetentionPolicy applies notesRetentionDays keep-forever-aware
// policy bounds: 0 = keep forever sits above any finite max cap (cap = delete
// after no more than N days) and satisfies any min floor (floor = keep at
// least N days). The built-in default 0 therefore tightens to the cap when a
// max bound exists (source org-policy) but stays the default under a min-only
// floor.
func applyNotesRetentionPolicy(rule PolicyRule, bounds *PolicyBounds, baseInt *int, source *string, sv *SettingValue) {
	if rule.HasMin {
		min := rule.Min
		bounds.Min = &min
	}
	if rule.HasMax {
		max := rule.Max
		bounds.Max = &max
	}
	locked := rule.HasMin && rule.HasMax && rule.Min == rule.Max
	bounds.Locked = locked
	switch {
	case locked:
		sv.PolicyLocked = true
		sv.PolicyConstraint = fmt.Sprintf("locked to %d by org policy", rule.Min)
		if *baseInt != rule.Min {
			*baseInt = rule.Min
			*source = SourceOrgPolicy
		}
	case rule.HasMax && *baseInt == 0 && rule.Max > 0:
		// Built-in keep-forever default is above a finite cap: tighten to the cap.
		*baseInt = rule.Max
		*source = SourceOrgPolicy
		sv.PolicyConstraint = fmt.Sprintf("clamped to org policy maximum %d", rule.Max)
	case rule.HasMax && *baseInt > rule.Max:
		*baseInt = rule.Max
		*source = SourceOrgPolicy
		sv.PolicyConstraint = fmt.Sprintf("clamped to org policy maximum %d", rule.Max)
	case rule.HasMin && *baseInt > 0 && *baseInt < rule.Min:
		*baseInt = rule.Min
		*source = SourceOrgPolicy
		sv.PolicyConstraint = fmt.Sprintf("clamped to org policy minimum %d", rule.Min)
	default:
		sv.PolicyConstraint = boundsDescription(rule)
	}
}

// binaryVersionGateReason returns a value-free reason when binaryVersion does
// not satisfy the required minimum release-tag version (empty when satisfied).
func binaryVersionGateReason(binaryVersion, minVersion string) string {
	if binaryVersion == "dev" {
		return "source builds report dev and cannot satisfy a minimum version; build/release with -ldflags to stamp the release tag"
	}
	if _, err := version.ParseReleaseTag(binaryVersion); err != nil {
		return "binary version is not a valid release tag"
	}
	cmp, err := version.CompareReleaseTags(binaryVersion, minVersion)
	if err != nil {
		return "binary version could not be compared with the required minimum version"
	}
	if cmp < 0 {
		return "binary is older than the minimum; upgrade PromptPacket"
	}
	return ""
}

func boundsDescription(rule PolicyRule) string {
	switch {
	case rule.HasMin && rule.HasMax:
		return fmt.Sprintf("within org policy bounds (min %d, max %d)", rule.Min, rule.Max)
	case rule.HasMin:
		return fmt.Sprintf("within org policy minimum %d", rule.Min)
	case rule.HasMax:
		return fmt.Sprintf("within org policy maximum %d", rule.Max)
	default:
		return ""
	}
}

func policyViolation(def SettingDef, v layerValue, policy *Policy) string {
	rule, ok := policy.Rule(def.Key)
	if !ok {
		return ""
	}
	switch def.Kind {
	case KindInt:
		n, ok := v.asInt()
		if !ok {
			return "value must be an integer"
		}
		if def.Key == SettingNotesRetentionDays {
			return notesRetentionPolicyViolation(rule, n)
		}
		if rule.HasMin && rule.HasMax && rule.Min == rule.Max {
			if n != rule.Min {
				return fmt.Sprintf("value %d does not match the org policy locked value %d (explicit out-of-policy overrides are refused, never clamped)", n, rule.Min)
			}
			return ""
		}
		if rule.HasMin && n < rule.Min {
			return fmt.Sprintf("value %d is below the org policy minimum %d (explicit out-of-policy overrides are refused, never clamped)", n, rule.Min)
		}
		if rule.HasMax && n > rule.Max {
			return fmt.Sprintf("value %d is above the org policy maximum %d (explicit out-of-policy overrides are refused, never clamped)", n, rule.Max)
		}
	case KindBool:
		b, ok := v.asBool()
		if !ok {
			return "value must be true or false"
		}
		if rule.Allowed != nil && !rule.Allowed[b] {
			if len(rule.Allowed) == 1 {
				var forced bool
				for f := range rule.Allowed {
					forced = f
				}
				return fmt.Sprintf("value %t is not allowed by org policy (forced to %t; explicit out-of-policy overrides are refused)", b, forced)
			}
			return fmt.Sprintf("value %t is not allowed by org policy", b)
		}
	case KindString:
		// String settings are tighten-only additive: the org required baseline
		// is always included, so an explicit lower-layer value can never loosen
		// or violate the policy.
		if _, ok := v.asString(); !ok {
			return "value must be a string"
		}
	case KindVersion:
		s, ok := v.asString()
		if !ok {
			return "value must be a string"
		}
		cmp, err := version.CompareReleaseTags(s, rule.MinVersion)
		if err != nil {
			return "value must be a strict release tag vMAJOR.MINOR.PATCH[-PRERELEASE]"
		}
		if cmp < 0 {
			return fmt.Sprintf("value is below the org policy minimum version %s (explicit out-of-policy overrides are refused, never clamped)", rule.MinVersion)
		}
	}
	return ""
}

// notesRetentionPolicyViolation applies keep-forever-aware retention bounds:
// explicit 0 (keep forever) is above any finite max cap (Max > 0) and satisfies
// any min floor; positive values are compared arithmetically.
func notesRetentionPolicyViolation(rule PolicyRule, n int) string {
	if n == 0 {
		if rule.HasMax && rule.Max > 0 {
			return fmt.Sprintf("value 0 (keep forever) is above the org policy maximum %d (keep-forever exceeds the org policy maximum cap; explicit out-of-policy overrides are refused, never clamped)", rule.Max)
		}
		return ""
	}
	if rule.HasMin && n < rule.Min {
		return fmt.Sprintf("value %d is below the org policy minimum %d (explicit out-of-policy overrides are refused, never clamped)", n, rule.Min)
	}
	if rule.HasMax && n > rule.Max {
		return fmt.Sprintf("value %d is above the org policy maximum %d (explicit out-of-policy overrides are refused, never clamped)", n, rule.Max)
	}
	return ""
}

// DefaultEffective returns the built-in defaults with no configuration layers
// (used by pure hook seam tests with no repository).
func DefaultEffective() Effective {
	return resolveDefaultsOnly()
}

func resolveDefaultsOnly() Effective {
	eff := Effective{ByKey: map[string]SettingValue{}}
	for _, def := range settingDefs {
		sv := SettingValue{Key: def.Key, Kind: def.Kind, Source: SourceDefault}
		switch def.Kind {
		case KindInt:
			sv.IntValue = def.DefaultInt
		case KindBool:
			sv.BoolValue = def.DefaultBool
		case KindString, KindVersion:
			sv.StringValue = def.DefaultString
		}
		eff.Settings = append(eff.Settings, sv)
		eff.ByKey[def.Key] = sv
	}
	return eff
}

// Int returns the effective integer value for key (0 when unknown).
func (e Effective) Int(key string) int {
	sv, ok := e.ByKey[key]
	if !ok {
		return 0
	}
	return sv.IntValue
}

// Bool returns the effective boolean value for key (false when unknown).
func (e Effective) Bool(key string) bool {
	sv, ok := e.ByKey[key]
	if !ok {
		return false
	}
	return sv.BoolValue
}

// String returns the effective string/version value for key (empty when
// unknown).
func (e Effective) String(key string) string {
	sv, ok := e.ByKey[key]
	if !ok {
		return ""
	}
	if sv.Kind != KindString && sv.Kind != KindVersion {
		return ""
	}
	return sv.StringValue
}

// OrgPolicyRequiredString returns the additive org policy required baseline for
// a string setting when an in-force policy rule sets one.
func (e Effective) OrgPolicyRequiredString(key string) (string, bool) {
	sv, ok := e.ByKey[key]
	if !ok || sv.PolicyBounds == nil || sv.PolicyBounds.Required == nil {
		return "", false
	}
	return *sv.PolicyBounds.Required, true
}

// PolicyAdjustedBool returns candidate adjusted only when an in-force org
// policy forces/locks a boolean setting to the single allowed value. Used by
// init to avoid persisting a repo reviewSkill value outside the org policy
// when the repo has no explicit setting yet. Machine overrides are ignored
// here (they are per-machine, not committed repo config).
func (e Effective) PolicyAdjustedBool(key string, candidate bool) bool {
	if !e.Policy.InForce || e.policyData == nil {
		return candidate
	}
	rule, ok := e.policyData.Rule(key)
	if !ok || rule.Kind != KindBool || len(rule.Allowed) != 1 {
		return candidate
	}
	for forced := range rule.Allowed {
		return forced
	}
	return candidate
}

// PolicyViolationBool reports a value-free org policy violation reason for an
// explicit boolean candidate (empty when allowed, no rule, or policy not in
// force).
func (e Effective) PolicyViolationBool(key string, candidate bool) string {
	if !e.Policy.InForce || e.policyData == nil {
		return ""
	}
	def, ok := Lookup(key)
	if !ok || def.Kind != KindBool {
		return ""
	}
	return policyViolation(def, boolLayerValue(candidate), e.policyData)
}

// HardError returns the hard configuration problems joined for strict callers
// (init and config fail loud naming the setting/key); nil when none.
func (e Effective) HardError() error {
	if len(e.Problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(e.Problems, "; "))
}

// HookWarnings returns every message a hook must print loudly (hard config
// problems and org-policy-not-in-force warnings) before using the safe
// per-setting fallback already present in the Effective values.
func (e Effective) HookWarnings() []string {
	out := make([]string, 0, len(e.Problems)+len(e.Warnings))
	out = append(out, e.Problems...)
	out = append(out, e.Warnings...)
	return out
}

// PrivacyLayerUnavailable is the shared predicate for "configured required
// privacy layer is not in force": a committed orgPolicy pointer is configured
// but not verified/in force (missing cache, malformed metadata or pointer,
// stale pin, digest mismatch or invalid cached policy), or loaded reports a
// configured required repository/organization redaction layer could not be
// loaded or verified. Optional local debugging rules (PROMPTPACKET_RULES_FILE)
// are advisory and never make this true. No network call is performed.
func (e Effective) PrivacyLayerUnavailable(loaded rulelayers.Loaded) bool {
	return loaded.RequiredUnavailable || (e.Policy.Configured && !e.Policy.InForce)
}
