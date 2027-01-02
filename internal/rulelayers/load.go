package rulelayers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/strictjson"
)

const (
	// RepoRulesFile is the fixed committed repository rules file at the
	// repository root (layer 1, travels with clones, visible in review).
	RepoRulesFile = ".promptpacket-rules.json"
	// EnvRulesFile is the local debugging-only env override naming an extra
	// additive rules file (layer 3). Never the load-bearing mechanism.
	EnvRulesFile = "PROMPTPACKET_RULES_FILE"
	// repoConfigFile is the committed repository config carrying orgRules.
	repoConfigFile = ".promptpacket.json"
)

// Loaded is the additive custom rule layers in force for a repository, plus
// value-free warnings explaining any layer that could not be loaded.
type Loaded struct {
	RuleSets []*redaction.RuleSet
	Warnings []string
	// RequiredUnavailable is true when a configured required repository or
	// organization redaction layer cannot be verified (parse/load error,
	// malformed pointer or unavailable/stale/invalid org cache). Optional local
	// debugging rules remain advisory and never set this flag.
	RequiredUnavailable bool
}

// LoadForRepo loads the layered custom rules for a git repository using its
// root and its common git dir (shared across linked worktrees).
func LoadForRepo(r gitutil.Repo) Loaded {
	return LoadForRepoContext(context.Background(), r)
}

// LoadForRepoContext is LoadForRepo with cancellation for the commit-path hook
// timeout. Org rules are always served from the per-clone cache here; no
// network fetch happens on this path (refresh happens only in init). When the
// context is already expired it returns no rules and no warnings so the hook
// reports only its timeout banner, not a misleading missing-layer warning.
func LoadForRepoContext(ctx context.Context, r gitutil.Repo) Loaded {
	commonGitDir := r.CommonGitDirContext(ctx)
	if ctx.Err() != nil {
		return Loaded{}
	}
	return Load(r.Root, commonGitDir)
}

// Load loads repo rules, then org rules (from the per-clone cache pointed to
// by .promptpacket.json), then the local env override, all additively. Built-
// in rules are not part of this result and always run in the engine. Missing
// repo rules and unset env are silent; configured-but-unavailable layers warn
// loudly with value-free messages.
func Load(repoRoot, commonGitDir string) Loaded {
	var out Loaded

	// Layer 1: committed repo rules.
	repoSet, found, err := LoadRepoRules(repoRoot)
	if err != nil {
		out.RequiredUnavailable = true
		out.Warnings = append(out.Warnings, fmt.Sprintf("REPO REDACTION RULES ARE NOT IN FORCE: committed %s could not be loaded: %v", RepoRulesFile, err))
	} else if found && repoSet != nil {
		out.RuleSets = append(out.RuleSets, repoSet)
		for _, w := range repoSet.Warnings {
			out.Warnings = append(out.Warnings, "REPO REDACTION RULES ADVISORY: "+w)
		}
	}

	// Layer 2: org rules include from committed .promptpacket.json.
	if pointer, warn := loadOrgPointer(repoRoot); warn != "" {
		out.RequiredUnavailable = true
		out.Warnings = append(out.Warnings, warn)
	} else if pointer != nil {
		if _, set, reason := CheckOrgCache(*pointer, commonGitDir); reason != "" {
			out.RequiredUnavailable = true
			out.Warnings = append(out.Warnings, OrgNotInForce(*pointer, reason))
		} else if set != nil {
			out.RuleSets = append(out.RuleSets, set)
			for _, w := range set.Warnings {
				out.Warnings = append(out.Warnings, "ORG REDACTION RULES ADVISORY: "+w)
			}
		}
	}

	// Layer 3: local debugging-only env override (independent of any repo).
	if envSet, envWarnings := LoadLocalOverride(); envSet != nil || len(envWarnings) > 0 {
		if envSet != nil {
			out.RuleSets = append(out.RuleSets, envSet)
		}
		out.Warnings = append(out.Warnings, envWarnings...)
	}

	return out
}

// LoadLocalOverride loads the local debugging-only PROMPTPACKET_RULES_FILE
// override (layer 3) independently of any git repository. Unset env is a
// silent no-op; a configured-but-invalid/unreadable path returns a loud
// value-free LOCAL REDACTION RULES ARE NOT IN FORCE warning and no rule set.
// A valid file returns its rule set plus any value-free match-nothing
// advisories. Callers inside a repository use Load/LoadForRepo which include
// this layer in order after repo and org rules; callers outside a repository
// can apply this layer additively over built-ins.
func LoadLocalOverride() (set *redaction.RuleSet, warnings []string) {
	envPath := os.Getenv(EnvRulesFile)
	if envPath == "" {
		return nil, nil
	}
	envSet, err := redaction.LoadRulesFile(envPath)
	if err != nil {
		return nil, []string{fmt.Sprintf("LOCAL REDACTION RULES ARE NOT IN FORCE: %s could not be loaded: %v (local debugging override only)", EnvRulesFile, err)}
	}
	if envSet == nil {
		return nil, nil
	}
	for _, w := range envSet.Warnings {
		warnings = append(warnings, "LOCAL REDACTION RULES ADVISORY: "+w)
	}
	return envSet, warnings
}

// LoadRepoRules loads and validates the committed repository rules file.
// found is false when the file does not exist (the layer is optional). Any
// parse/validation error is returned for the caller to treat as fatal (init)
// or loud-warning (runtime).
func LoadRepoRules(repoRoot string) (set *redaction.RuleSet, found bool, err error) {
	path := filepath.Join(repoRoot, RepoRulesFile)
	if _, statErr := os.Stat(path); statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, false, nil
		}
		return nil, false, errors.New("committed repository rules file could not be accessed")
	}
	set, err = redaction.LoadRulesFile(path)
	if err != nil {
		return nil, true, err
	}
	return set, true, nil
}

func loadOrgPointer(repoRoot string) (*OrgRulesPointer, string) {
	path := filepath.Join(repoRoot, repoConfigFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ""
		}
		return nil, OrgConfigUnreadableNotInForce()
	}
	var raw map[string]json.RawMessage
	if err := strictjson.ValidateObject(data); err != nil {
		return nil, OrgConfigUnreadableNotInForce()
	}
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return nil, OrgConfigUnreadableNotInForce()
	}
	orgRaw, ok := raw["orgRules"]
	if !ok {
		return nil, ""
	}
	pointer, err := ParseOrgRulesPointer(orgRaw)
	if err != nil {
		return nil, OrgPointerNotInForce(err)
	}
	return pointer, ""
}
