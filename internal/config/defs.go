// Package config defines the documented promptpacket behavior settings, their
// defaults, the layered configuration resolution (built-in default -> committed
// repository config -> per-machine user config -> org policy bounds/locks), the
// pinned orgPolicy cache reader and the effective-config inspection report.
//
// No configuration layer can disable or weaken built-in redaction. The
// redaction engine's thresholds and passes are a fixed, non-configurable
// security floor (see docs/configuration.md).
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Setting keys. These are the only documented behavior settings; unknown keys
// are rejected loudly by every layer.
const (
	SettingAttachStaleWindowDays         = "attachStaleWindowDays"
	SettingHookTimeoutSeconds            = "hookTimeoutSeconds"
	SettingReasoningTailLength           = "reasoningTailLength"
	SettingOrgRulesFetchTimeoutSeconds   = "orgRulesFetchTimeoutSeconds"
	SettingVisibilityCheckTimeoutSeconds = "visibilityCheckTimeoutSeconds"
	SettingLocalLogRetentionDays         = "localLogRetentionDays"
	SettingNotesRetentionDays            = "notesRetentionDays"
	SettingReviewSkill                   = "reviewSkill"
	SettingOrchestratorPromptCapture     = "orchestratorPromptCapture"
	SettingReviewCriteria                = "reviewCriteria"
	SettingReasoningTailCapture          = "reasoningTailCapture"
	SettingMinPromptPacketVersion        = "minPromptPacketVersion"
)

// Config surface paths and formats.
const (
	// RepoConfigFile is the committed repository config at the repo root.
	RepoConfigFile = ".promptpacket.json"
	// MachineConfigSubdir and MachineConfigFileName locate the per-machine
	// user config under the OS user config directory:
	// <UserConfigDir>/promptpacket/config.json (XDG_CONFIG_HOME / AppData).
	MachineConfigSubdir   = "promptpacket"
	MachineConfigFileName = "config.json"
	// PolicySchemaVersion is the org policy document schema identifier. It is
	// optional in the policy document (the example form is {"settings":{...}});
	// when present it must equal this value.
	PolicySchemaVersion = "promptpacket-policy/0.1"
	// MaxPolicyFileBytes bounds an org policy file at 1 MiB.
	MaxPolicyFileBytes = 1 << 20
	// MaxStringSettingBytes bounds string/version setting values and string
	// org policy baselines at 64 KiB.
	MaxStringSettingBytes = 64 << 10
)

// Layer source labels shown by effective-config inspection.
const (
	SourceDefault   = "default"
	SourceRepo      = "repo"
	SourceMachine   = "machine"
	SourceOrgPolicy = "org-policy"
)

// Kind is a setting's value type.
type Kind string

const (
	KindInt     Kind = "int"
	KindBool    Kind = "bool"
	KindString  Kind = "string"
	KindVersion Kind = "version"
)

// SettingDef is one canonical behavior setting definition. Definitions are the
// single source for defaults, hard allowed ranges and the generated table in
// docs/configuration.md (a drift test compares the doc against this table).
type SettingDef struct {
	Key           string
	Kind          Kind
	DefaultInt    int
	DefaultBool   bool
	DefaultString string
	// Min/Max are the built-in hard allowed range for integer settings.
	Min int
	Max int
	// Unit is the displayed unit for integer settings.
	Unit string
	// Layers, Effect and Tradeoff are documentation text rendered into the
	// canonical settings table.
	Layers   string
	Effect   string
	Tradeoff string
}

var settingDefs = []SettingDef{
	{
		Key:        SettingAttachStaleWindowDays,
		Kind:       KindInt,
		DefaultInt: 30,
		Min:        1,
		Max:        3650,
		Unit:       "days",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "Pending entries older than N days are skipped and dropped from attach in both commit hooks (count-only warning).",
		Tradeoff:   "Smaller values drop older prompts and spool rows sooner; larger values keep delayed or suspended work eligible but retain older pending prompts longer.",
	},
	{
		Key:        SettingHookTimeoutSeconds,
		Kind:       KindInt,
		DefaultInt: 5,
		Min:        1,
		Max:        300,
		Unit:       "seconds",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "Hard internal timeout for each commit-msg and post-commit hook run; on timeout the hook warns value-free, stops promptly and exits 0 (the commit succeeds).",
		Tradeoff:   "Smaller bounds stall less but may skip trailer/note attach on slow machines; larger tolerates slow machines while stalling a commit longer.",
	},
	{
		Key:        SettingReasoningTailLength,
		Kind:       KindInt,
		DefaultInt: 2000,
		Min:        -1,
		Max:        10000,
		Unit:       "characters",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "Capture length of the optional reasoning tail: positive keeps the last N characters of the redacted reasoning text stored in the note (redact-then-truncate at a word boundary; capture bounds the raw reasoning suffix it redacts to keep the commit path fast); 0 or -1 keeps the whole redacted reasoning text untruncated. Rendering truncates the stored tail to display limits at render time; table/list display limits are pipeline environment variables read by review-table, not configuration settings.",
		Tradeoff:   "The default 2000 stores a longer redacted tail for review and mining while rendering shows only a per-view display slice; shorter tails reduce stored text, review tokens and redaction surface; whole text widens both.",
	},
	{
		Key:        SettingOrgRulesFetchTimeoutSeconds,
		Kind:       KindInt,
		DefaultInt: 30,
		Min:        1,
		Max:        600,
		Unit:       "seconds",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "Timeout for init's pinned git fetch of the orgRules and orgPolicy sources (local git executable, bounded wait; no network on the commit path).",
		Tradeoff:   "Shorter fails faster on slow or offline networks; longer tolerates slow networks while delaying init.",
	},
	{
		Key:        SettingVisibilityCheckTimeoutSeconds,
		Kind:       KindInt,
		DefaultInt: 5,
		Min:        1,
		Max:        300,
		Unit:       "seconds",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "HTTP timeout for init's (and doctor's) best-effort forge visibility check; timeout or error maps to unknown visibility (treated as public).",
		Tradeoff:   "Shorter fails closed to unknown/public faster; longer waits for slow forge APIs.",
	},
	{
		Key:        SettingLocalLogRetentionDays,
		Kind:       KindInt,
		DefaultInt: 30,
		Min:        1,
		Max:        3650,
		Unit:       "days",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "Local log retention target (~30-day architecture retention decision). No local log store exists yet; capture writes only the redacted per-worktree pending spool and the per-clone uncommitted watermark, so this setting stays reserved, validated and inspectable until a local log store lands.",
		Tradeoff:   "Shorter local retention limits local exposure; longer keeps local debugging data.",
	},
	{
		Key:        SettingNotesRetentionDays,
		Kind:       KindInt,
		DefaultInt: 0,
		Min:        0,
		Max:        36500,
		Unit:       "days",
		Layers:     "default, repo, machine, org-policy",
		Effect:     "Reserved retention cut-off for prompt notes; no pruning is implemented in v1; 0 keeps notes forever; positive values are validated/inspectable only until an opt-in prune/archive feature ships. Org policy bounds are keep-forever-aware: 0 is above any finite max cap (delete after no more than N days) and satisfies any min floor (keep at least N days).",
		Tradeoff:   "Keeping notes forever preserves long-tail coaching/audit history; a positive cut-off would bound notes growth and support privacy-driven retention once an opt-in feature ships, but cleanup carries history-rewrite and stale-clone resurrection risk when it is ever run.",
	},
	{
		Key:         SettingReviewSkill,
		Kind:        KindBool,
		DefaultBool: true,
		Layers:      "default, repo (top-level reviewSkill), machine (settings), org-policy",
		Effect:      "Whether init installs or updates the embedded version-stamped skill family (promptpacket-review and the mining skills promptpacket-skill-miner, promptpacket-decision-miner, promptpacket-friction-map and promptpacket-onboarding-tour); the existing reviewSkill boolean/flags govern the whole bundle; init --review-skill and --no-review-skill update the committed repo layer.",
		Tradeoff:    "Disabling keeps embedded skill files out of the repository; enabling keeps reviewers and mining skills matched to the pinned binary version.",
	},
	{
		Key:         SettingOrchestratorPromptCapture,
		Kind:        KindBool,
		DefaultBool: false,
		Layers:      "default, repo, machine, org-policy",
		Effect:      "Master opt-in for capturing direct-child orchestrator/subagent prompts. Default false keeps the human-first default (orchestrator prompts stay excluded with count warnings). When true, committed orchestratorCaptureRules (and local per-clone promptpacket.captureOrchestratorSession exact-session rules) select which direct-child sessions are captured as promptOrigin orchestrator; with no rules nothing is captured. Org policy can force/lock it off ({forced:false}/allowed:[false]); built-in redaction and visibility locks are unaffected.",
		Tradeoff:    "Enabling includes orchestrator-authored prompts in repo history (same visibility and capture-time redaction as human prompts) and can add volume; keeping false preserves human-only logs by default.",
	},
	{
		Key:      SettingReviewCriteria,
		Kind:     KindString,
		Layers:   "default, repo, machine, org-policy",
		Effect:   "Configured default acceptance criteria for the full `promptpacket review-table` output (never --table-only) when no --criteria/--criteria-file is supplied. Org policy can require an additive baseline ({required: ...}) that is always included ahead of repo/machine additions and can never be removed; criteria still come only from external flags/config, never from the prompt log.",
		Tradeoff: "A shared default keeps reviews on one bar without copy-pasting; criteria text is free-form and cannot be semantically scored, so org policy can enforce that the baseline is present but not its meaning.",
	},
	{
		Key:         SettingReasoningTailCapture,
		Kind:        KindBool,
		DefaultBool: true,
		Layers:      "default, repo, machine, org-policy",
		Effect:      "Whether capture records the optional redacted reasoning tail (length from reasoningTailLength). When false, capture/backfill omit reasoningTail entirely (no reasoning redaction/truncation) and both commit hooks strip any pre-existing spooled reasoningTail before attach/trailer hashing so an org-policy force-off cannot be bypassed.",
		Tradeoff:    "True keeps the optional reasoning hint for review while widening stored text, review tokens and redaction surface; forcing false reduces privacy exposure and note size but removes that review signal.",
	},
	{
		Key:      SettingMinPromptPacketVersion,
		Kind:     KindVersion,
		Layers:   "default, repo, machine, org-policy",
		Effect:   "Minimum PromptPacket binary version required for this repository. Org policy can set a floor ({min: vX.Y.Z[-pre]}); explicit repo/machine values below the floor fail loud (never clamped), and when effective minPromptPacketVersion is non-empty an older binary, a source build reporting dev, or an unparseable version gets a hard config problem (config/init/capture/backfill/doctor fail loud; hooks warn loudly but still exit 0). Pre-feature binaries reject the unknown policy setting and print ORG POLICY IS NOT IN FORCE.",
		Tradeoff: "A floor stops an old binary with weaker redaction from quietly running against policy; source builds report dev and are fail-closed under an explicit minimum, so release builds must be stamped with -ldflags and upgraded deliberately.",
	},
}

func init() {
	// Defensive: fail fast at package init on a malformed definition table.
	if len(settingDefs) != 12 {
		panic("config: unexpected setting definition count")
	}
	seen := map[string]bool{}
	for _, d := range settingDefs {
		if d.Key == "" || seen[d.Key] {
			panic("config: duplicate or empty setting definition")
		}
		seen[d.Key] = true
	}
}

// Definitions returns the canonical settings in table order.
func Definitions() []SettingDef {
	out := make([]SettingDef, len(settingDefs))
	copy(out, settingDefs)
	return out
}

// Lookup returns the definition for key.
func Lookup(key string) (SettingDef, bool) {
	for _, d := range settingDefs {
		if d.Key == key {
			return d, true
		}
	}
	return SettingDef{}, false
}

// DefaultInt returns the built-in default for an integer setting (0 if unknown).
func DefaultInt(key string) int {
	if d, ok := Lookup(key); ok && d.Kind == KindInt {
		return d.DefaultInt
	}
	return 0
}

// DefaultBool returns the built-in default for a boolean setting (false if
// unknown).
func DefaultBool(key string) bool {
	if d, ok := Lookup(key); ok && d.Kind == KindBool {
		return d.DefaultBool
	}
	return false
}

// DefaultString returns the built-in default for a string or version setting
// (empty if unknown). The built-in default for both kinds is empty.
func DefaultString(key string) string {
	if d, ok := Lookup(key); ok && (d.Kind == KindString || d.Kind == KindVersion) {
		return d.DefaultString
	}
	return ""
}

// MachineConfigPath returns the per-machine user config path under the OS user
// config directory (inspectable, per-machine; no environment override layer).
func MachineConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, MachineConfigSubdir, MachineConfigFileName), nil
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// SettingsMarkdownTable renders the canonical settings table. The drift test
// requires docs/configuration.md to contain this exact table.
func SettingsMarkdownTable() string {
	var b strings.Builder
	b.WriteString("| Setting | Type | Default | Built-in range | Layer(s) | Effect | Tradeoff |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, d := range settingDefs {
		typ := string(d.Kind)
		def := boolText(d.DefaultBool)
		rng := "true or false"
		switch d.Kind {
		case KindInt:
			typ = "integer"
			if d.Unit != "" {
				typ = "integer (" + d.Unit + ")"
			}
			def = fmt.Sprintf("%d", d.DefaultInt)
			rng = fmt.Sprintf("%d..%d", d.Min, d.Max)
			if d.Key == SettingReasoningTailLength {
				rng = "-1..10000 (0 or -1 = whole)"
			}
			if d.Key == SettingNotesRetentionDays {
				rng = "0..36500 (0 = keep forever)"
			}
		case KindBool:
			typ = "boolean"
		case KindString:
			typ = "string"
			def = "empty"
			rng = "non-empty string up to 64 KiB (default empty = no configured default)"
		case KindVersion:
			typ = "version"
			def = "empty"
			rng = "strict release tag vMAJOR.MINOR.PATCH[-PRERELEASE] (default empty = no minimum)"
		default:
			typ = "boolean"
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s | %s |\n",
			d.Key, typ, def, rng, d.Layers, d.Effect, d.Tradeoff)
	}
	return b.String()
}

// isSecurityFloorKey reports whether a configuration key attempts to touch the
// immutable built-in redaction floor. Such attempts are refused loudly by every
// layer instead of being silently ignored or applied.
func isSecurityFloorKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if strings.Contains(lower, "redact") {
		return true
	}
	switch lower {
	case "rawprompt", "rawprompts", "rawlog", "rawlogs", "quarantine", "maxpasses", "entropythreshold", "entropythresholds":
		return true
	}
	return false
}

func safeKeyLabel(key string) string {
	var b strings.Builder
	for _, r := range key {
		switch {
		case r <= 0x20 || r == 0x7f || r > 0x7e:
			b.WriteByte('?')
		default:
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return "(empty)"
	}
	if len([]rune(key)) > 64 {
		return b.String() + "..."
	}
	return b.String()
}

func securityFloorMessage(scope, key string) string {
	return fmt.Sprintf("%s: setting %q: built-in redaction is an immutable security floor; no configuration layer can disable or weaken it", scope, safeKeyLabel(key))
}
