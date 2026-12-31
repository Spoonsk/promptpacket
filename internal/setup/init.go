// Package setup implements the repository wiring done by `promptpacket
// init`: per-clone git-notes configuration (notes fetch refspec, rewrite
// ref/mode), warn-only hook installation, the public-repository lock
// (best-effort visibility detection and typed acknowledgment), committed
// reviewSkill/publicRepoAcknowledgment config and version-stamped embedded
// skill family installation (review and mining skills). It also implements the
// read-only `promptpacket doctor` diagnostics and their safe, reversible
// hook/git-notes repairs. Wrapper/pin installation remains planned.
package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/skill"
	"github.com/Spoonsk/promptpacket/internal/version"
)

const (
	hooksSentinelPrefix = "# promptpacket-managed-hook"
	hooksSentinelLine   = hooksSentinelPrefix + ": installed by `promptpacket init`; re-run init to update. Do not edit."

	notesRef          = "refs/notes/promptpacket"
	notesFetchRefspec = "+" + notesRef + ":" + notesRef
	notesRewriteRef   = notesRef
	notesRewriteMode  = "concatenate"
)

// Options controls init.
type Options struct {
	Remote           string
	DryRun           bool
	Executable       string // binary path embedded in hook shims; defaults to os.Executable()
	NoReviewSkill    bool   // opt out of the embedded skill family installation; recorded in .promptpacket.json
	ReviewSkill      bool   // explicitly re-enable/install the embedded skill family, overriding an opt-out
	Version          string // product version stamped into the skill; defaults to version.Version
	AcceptPublicRepo string // explicit typed acknowledgment matching the displayed repository name

	// VisibilityDetector overrides best-effort forge visibility detection.
	// It is a test seam only; the CLI never sets it and there is no environment
	// variable bypass. A nil detector uses the built-in forge API query.
	VisibilityDetector func(ctx context.Context, identity RemoteIdentity) Visibility
}

// PublicRepoGateError reports that init refused to proceed on a public or
// unknown-visibility repository without a matching typed acknowledgment.
// The CLI maps it to a usage exit code before any planned action is applied.
type PublicRepoGateError struct {
	Repository string
	Visibility Visibility
	Provided   string
	WrongValue bool
}

func (e *PublicRepoGateError) Error() string {
	var b strings.Builder
	switch {
	case e.WrongValue:
		fmt.Fprintf(&b, "--accept-public-repo value %q does not match the displayed repository name %q.\n", e.Provided, e.Repository)
	case e.Visibility == VisibilityUnknown:
		fmt.Fprintf(&b, "repository %q has unknown visibility (treated as public); explicit acknowledgment is required.\n", e.Repository)
	default:
		fmt.Fprintf(&b, "repository %q is public; explicit acknowledgment is required.\n", e.Repository)
	}
	b.WriteString(PublicRepoRiskStatement + "\n")
	fmt.Fprintf(&b, "Expected repository name: %s\n", e.Repository)
	fmt.Fprintf(&b, "To proceed, re-run with: promptpacket init --accept-public-repo %q", e.Repository)
	return b.String()
}

// Result reports what init did (or would do in dry-run).
type Result struct {
	RepoRoot               string
	Remote                 string
	HooksDir               string
	DryRun                 bool
	ReviewSkillEnabled     bool
	ReviewSkillVersion     string
	ReviewSkillPaths       []string
	Visibility             Visibility
	RepositoryName         string
	PublicRepoAcknowledged bool
	RepoRulesPresent       bool
	RepoRulesCount         int
	OrgRulesConfigured     bool
	OrgRulesInForce        bool
	OrgPolicyConfigured    bool
	OrgPolicyInForce       bool
	Actions                []string
	Warnings               []string
}

type plannedAction struct {
	description string
	apply       func() error
	warnOnly    bool
	onError     func(error)
	onSuccess   func()
}

type hookSpec struct {
	name      string
	invokeFmt string // arguments appended after `hook <name>`; empty for none
}

var hooks = []hookSpec{
	{name: "commit-msg", invokeFmt: ` "$@"`},
	{name: "post-commit", invokeFmt: ""},
	{name: "pre-push", invokeFmt: ` "$@"`},
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shimContent(hookPath, binPath, hookName, invokeFmt string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString(hooksSentinelLine + "\n")
	b.WriteString("# Existing hooks are preserved as <hook>.pre-promptpacket* and chained; failures are warn-only.\n")
	b.WriteString("hook_path=" + shQuote(hookPath) + "\n")
	b.WriteString("for prev in \"$hook_path.pre-promptpacket\" \"$hook_path\".pre-promptpacket.*; do\n")
	b.WriteString("  if [ -f \"$prev\" ] && [ -x \"$prev\" ]; then\n")
	b.WriteString("    \"$prev\" \"$@\" || true\n")
	b.WriteString("  fi\n")
	b.WriteString("done\n")
	b.WriteString("bin=" + shQuote(binPath) + "\n")
	b.WriteString("if [ ! -x \"$bin\" ]; then\n")
	b.WriteString("  echo \"promptpacket: warning: hook binary not found at $bin; prompt log not processed (re-run promptpacket init)\" >&2\n")
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("\"$bin\" hook " + hookName + invokeFmt + " || true\n")
	b.WriteString("exit 0\n")
	return b.String()
}

// isManagedHook matches the generated shim structurally: exact shebang and
// sentinel line plus the hook_path/bin invocation markers. A user hook that
// merely mentions the documented sentinel string is not treated as ours and is
// preserved/backed up instead of overwritten.
func isManagedHook(content []byte) bool {
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) < 3 || lines[0] != "#!/bin/sh" || lines[1] != hooksSentinelLine {
		return false
	}
	if !strings.HasPrefix(lines[2], "# Existing hooks are preserved as <hook>.pre-promptpacket* and chained") {
		return false
	}
	return strings.Contains(normalized, "\nhook_path=") &&
		strings.Contains(normalized, "\nbin=") &&
		strings.Contains(normalized, `"$bin" hook `)
}

func remoteExists(r gitutil.Repo, name string) bool {
	out, err := r.RunString("remote")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == name {
			return true
		}
	}
	return false
}

func resolveRemote(r gitutil.Repo, requested string) (remote string, warnings []string, err error) {
	if requested != "" {
		if !remoteExists(r, requested) {
			return "", nil, fmt.Errorf("remote %q not found", requested)
		}
		return requested, nil, nil
	}
	if branch, berr := r.RunString("symbolic-ref", "--quiet", "--short", "HEAD"); berr == nil && branch != "" {
		if brRemote := strings.TrimSpace(r.ConfigGet("branch." + branch + ".remote")); brRemote != "" && brRemote != "." {
			if remoteExists(r, brRemote) {
				return brRemote, nil, nil
			}
		}
	}
	if remoteExists(r, "origin") {
		return "origin", nil, nil
	}
	return "", []string{"no git remote found; notes fetch refspec wiring skipped (add a remote and re-run promptpacket init)"}, nil
}

// isConflictingNotesRefspec reports whether a fetch refspec names our notes
// ref on either side (e.g. an unforced mapping or a variant destination).
// Wildcard notes mappings like refs/notes/*:refs/notes/* are left untouched.
func isConflictingNotesRefspec(value string) bool {
	v := strings.TrimPrefix(strings.TrimSpace(value), "+")
	src, dst, hasColon := strings.Cut(v, ":")
	if src == notesRef {
		return true
	}
	return hasColon && dst == notesRef
}

func planFetchRefspec(r gitutil.Repo, remote string) (plannedAction, bool, error) {
	key := "remote." + remote + ".fetch"
	values, err := r.ConfigGetAll(key)
	if err != nil {
		return plannedAction{}, false, err
	}
	kept := make([]string, 0, len(values)+1)
	hasExact := false
	removed := false
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed == notesFetchRefspec {
			if hasExact {
				removed = true // drop duplicate canonical refspec
				continue
			}
			hasExact = true
			kept = append(kept, v)
			continue
		}
		if isConflictingNotesRefspec(trimmed) {
			removed = true
			continue
		}
		kept = append(kept, v)
	}
	if hasExact && !removed {
		return plannedAction{}, false, nil
	}
	if !hasExact {
		kept = append(kept, notesFetchRefspec)
	}
	if !hasExact && !removed {
		return plannedAction{
			description: fmt.Sprintf("add %s -> %s notes fetch refspec", key, notesFetchRefspec),
			apply: func() error {
				_, _, err := r.Run("config", "--local", "--add", key, notesFetchRefspec)
				return err
			},
		}, true, nil
	}
	// Replace conflicting notes mappings with the canonical refspec while
	// preserving every other fetch refspec (e.g. the default heads wildcard).
	return plannedAction{
		description: fmt.Sprintf("replace conflicting %s notes refspec with %s (preserving other refspecs)", key, notesFetchRefspec),
		apply: func() error {
			if _, _, err := r.Run("config", "--local", "--unset-all", key); err != nil {
				return err
			}
			for _, v := range kept {
				if _, _, err := r.Run("config", "--local", "--add", key, v); err != nil {
					return err
				}
			}
			return nil
		},
	}, true, nil
}

func planRewriteConfig(r gitutil.Repo) ([]plannedAction, error) {
	var actions []plannedAction
	rewriteRefs, err := r.ConfigGetAll("notes.rewriteRef")
	if err != nil {
		return nil, err
	}
	hasRef := false
	for _, v := range rewriteRefs {
		if strings.TrimSpace(v) == notesRewriteRef {
			hasRef = true
			break
		}
	}
	if !hasRef {
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("add notes.rewriteRef %s", notesRewriteRef),
			apply: func() error {
				_, _, err := r.Run("config", "--local", "--add", "notes.rewriteRef", notesRewriteRef)
				return err
			},
		})
	}
	if strings.TrimSpace(r.ConfigGet("notes.rewriteMode")) != notesRewriteMode {
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("set notes.rewriteMode %s", notesRewriteMode),
			apply: func() error {
				_, _, err := r.Run("config", "--local", "--replace-all", "notes.rewriteMode", notesRewriteMode)
				return err
			},
		})
	}
	return actions, nil
}

func planHooks(r gitutil.Repo, hooksDir, binPath string) ([]plannedAction, error) {
	var actions []plannedAction
	for _, spec := range hooks {
		hookPath := filepath.Join(hooksDir, spec.name)
		content, readErr := os.ReadFile(hookPath)
		exists := readErr == nil
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return nil, readErr
		}
		if exists && !isManagedHook(content) {
			backupPath := hookPath + ".pre-promptpacket"
			if _, err := os.Stat(backupPath); err == nil {
				for n := 2; ; n++ {
					candidate := hookPath + ".pre-promptpacket." + strconv.Itoa(n)
					if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
						backupPath = candidate
						break
					}
				}
			}
			src := hookPath
			dst := backupPath
			actions = append(actions, plannedAction{
				description: fmt.Sprintf("preserve existing %s hook as %s", spec.name, filepath.Base(dst)),
				apply:       func() error { return os.Rename(src, dst) },
			})
		}
		desired := shimContent(hookPath, binPath, spec.name, spec.invokeFmt)
		if exists && isManagedHook(content) && string(content) == desired {
			continue
		}
		verb := "install"
		if exists && isManagedHook(content) {
			verb = "update"
		} else if exists {
			verb = "replace (preserving original)"
		}
		path := hookPath
		body := desired
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("%s %s hook", verb, spec.name),
			apply: func() error {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					return err
				}
				return os.Chmod(path, 0o755)
			},
		})
	}
	return actions, nil
}

// Init wires per-clone notes configuration and hooks for repo. It is
// idempotent and preserves pre-existing hooks by moving them aside and
// chaining them from the managed shim. DryRun plans without applying.
func Init(r gitutil.Repo, opts Options) (Result, error) {
	res := Result{RepoRoot: r.Root, DryRun: opts.DryRun}
	if opts.NoReviewSkill && opts.ReviewSkill {
		return res, errors.New("--no-review-skill and --review-skill cannot be combined")
	}
	productVersion := opts.Version
	if productVersion == "" {
		productVersion = version.Version
	}
	if err := version.ValidateProductVersion(productVersion); err != nil {
		return res, err
	}
	res.ReviewSkillVersion = productVersion
	for _, rel := range skill.TargetPaths() {
		res.ReviewSkillPaths = append(res.ReviewSkillPaths, rel)
	}
	exePath := opts.Executable
	if exePath == "" {
		exe, err := os.Executable()
		if err != nil {
			return res, fmt.Errorf("could not resolve executable path: %w", err)
		}
		exePath = exe
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return res, err
	}
	binPath := filepath.ToSlash(absExe)

	remote, warnings, err := resolveRemote(r, opts.Remote)
	if err != nil {
		return res, err
	}
	res.Remote = remote
	res.Warnings = append(res.Warnings, warnings...)

	remoteURL := ""
	if remote != "" {
		remoteURL = r.ConfigGet("remote." + remote + ".url")
	}
	identity := parseRemoteIdentity(remoteURL, r.Root)
	res.RepositoryName = identity.DisplayName

	cfg, err := loadRepoConfig(r.Root)
	if err != nil {
		return res, err
	}
	commonGitDir := r.CommonGitDir()
	loadConfig := func(reviewSkillOverride *bool) config.Effective {
		lo := config.LoadOptions{RepoRoot: r.Root, CommonGitDir: commonGitDir, BinaryVersion: productVersion}
		if reviewSkillOverride != nil {
			lo.ReviewSkillOverride = reviewSkillOverride
		}
		return config.Load(lo)
	}
	pre := loadConfig(nil)
	if err := pre.HardError(); err != nil {
		return res, err
	}

	// Visibility check uses the effective visibilityCheckTimeoutSeconds from
	// defaults -> repo -> machine -> any already-cached valid org policy.
	visSeconds := pre.Int(config.SettingVisibilityCheckTimeoutSeconds)
	if visSeconds <= 0 {
		visSeconds = config.DefaultInt(config.SettingVisibilityCheckTimeoutSeconds)
	}
	visTimeout := time.Duration(visSeconds) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), visTimeout)
	if opts.VisibilityDetector != nil {
		res.Visibility = opts.VisibilityDetector(ctx, identity)
	} else {
		res.Visibility = defaultVisibilityAPI(visTimeout).resolve(ctx, identity)
	}
	cancel()
	if res.Visibility != VisibilityPublic && res.Visibility != VisibilityPrivate {
		res.Visibility = VisibilityUnknown
	}

	repoRulesSet, repoRulesFound, err := rulelayers.LoadRepoRules(r.Root)
	if err != nil {
		return res, fmt.Errorf("committed %s is invalid: %w", rulelayers.RepoRulesFile, err)
	}
	res.RepoRulesPresent = repoRulesFound
	if repoRulesSet != nil {
		res.RepoRulesCount = repoRulesSet.RuleCount()
		for _, w := range repoRulesSet.Warnings {
			res.Warnings = append(res.Warnings, "REPO REDACTION RULES ADVISORY: "+w)
		}
	}
	var desiredAck *publicRepoAcknowledgment
	if res.Visibility != VisibilityPrivate {
		expected := identity.DisplayName
		provided := opts.AcceptPublicRepo
		existingMatches := cfg.ack != nil && cfg.ack.Repository == expected
		if provided != "" && provided != expected {
			return res, &PublicRepoGateError{
				Repository: expected,
				Visibility: res.Visibility,
				Provided:   provided,
				WrongValue: true,
			}
		}
		switch {
		case existingMatches:
			res.PublicRepoAcknowledged = true
		case provided == expected:
			res.PublicRepoAcknowledged = true
			desiredAck = &publicRepoAcknowledgment{
				Acknowledged: true,
				Repository:   expected,
				Risk:         PublicRepoRiskStatement,
			}
		default:
			return res, &PublicRepoGateError{
				Repository: expected,
				Visibility: res.Visibility,
			}
		}
	}

	hooksDir, err := r.HooksDir()
	if err != nil {
		return res, err
	}
	res.HooksDir = hooksDir

	// Org policy: a pinned orgPolicy pointer is fetched/verified into the
	// common git dir cache by init (warn-only on failure, like orgRules).
	// Hooks only read the cache; no network happens on the commit path.
	eff := pre
	res.OrgPolicyConfigured = cfg.orgPolicy != nil
	policyDryRunDesc := ""
	if cfg.orgPolicy != nil {
		pointer := *cfg.orgPolicy
		switch {
		case pre.Policy.InForce:
			eff = pre
			res.Warnings = append(res.Warnings, pre.Warnings...)
		case opts.DryRun:
			eff = pre
			policyDryRunDesc = fmt.Sprintf("fetch org policy from %s (path %s, commit %s) into git-common-dir promptpacket/%s", pointer.Source, pointer.Path, pointer.Commit, rulelayers.OrgPolicyCachePolicyName)
		default:
			desc := fmt.Sprintf("fetch org policy from %s (path %s, commit %s) into git-common-dir promptpacket/%s", pointer.Source, pointer.Path, pointer.Commit, rulelayers.OrgPolicyCachePolicyName)
			fetchSeconds := pre.Int(config.SettingOrgRulesFetchTimeoutSeconds)
			if fetchSeconds <= 0 {
				fetchSeconds = config.DefaultInt(config.SettingOrgRulesFetchTimeoutSeconds)
			}
			blob, ferr := rulelayers.FetchOrgPolicyWithTimeout(pointer, time.Duration(fetchSeconds)*time.Second)
			if ferr != nil {
				rulelayers.RemoveOrgPolicyCache(commonGitDir)
				res.Warnings = append(res.Warnings, rulelayers.OrgPolicyNotInForce(pointer, ferr.Error()))
			} else if _, perr := config.ParsePolicyBytes(blob); perr != nil {
				rulelayers.RemoveOrgPolicyCache(commonGitDir)
				res.Warnings = append(res.Warnings, rulelayers.OrgPolicyNotInForce(pointer, "policy file failed validation: "+perr.Error()))
			} else {
				if werr := rulelayers.WriteOrgPolicyCache(commonGitDir, pointer, blob); werr != nil {
					rulelayers.RemoveOrgPolicyCache(commonGitDir)
					res.Warnings = append(res.Warnings, rulelayers.OrgPolicyNotInForce(pointer, rulelayers.OrgPolicyWriteReason))
				} else {
					eff = loadConfig(nil)
					if err := eff.HardError(); err != nil {
						rulelayers.RemoveOrgPolicyCache(commonGitDir)
						return res, err
					}
					res.Actions = append(res.Actions, desc)
					res.Warnings = append(res.Warnings, eff.Warnings...)
				}
			}
		}
		res.OrgPolicyInForce = eff.Policy.InForce
	} else {
		eff = pre
		res.Warnings = append(res.Warnings, pre.Warnings...)
	}

	// Resolve the desired committed reviewSkill value from flags/repo config;
	// when the repo has no explicit value, keep it inside an in-force org
	// policy constraint instead of writing an out-of-policy value. Explicit
	// flag requests outside policy fail loud naming reviewSkill.
	desiredReviewSkill := cfg.reviewSkill
	flagReviewSkill := false
	switch {
	case opts.NoReviewSkill:
		desiredReviewSkill = false
		flagReviewSkill = true
	case opts.ReviewSkill:
		desiredReviewSkill = true
		flagReviewSkill = true
	}
	if !cfg.reviewSkillPresent && !flagReviewSkill {
		desiredReviewSkill = eff.PolicyAdjustedBool(config.SettingReviewSkill, desiredReviewSkill)
	}
	if reason := eff.PolicyViolationBool(config.SettingReviewSkill, desiredReviewSkill); reason != "" {
		return res, fmt.Errorf("%s: setting %q: %s", config.RepoConfigFile, config.SettingReviewSkill, reason)
	}
	effDesired := loadConfig(&desiredReviewSkill)
	if err := effDesired.HardError(); err != nil {
		return res, err
	}
	effectiveReviewSkill := effDesired.Bool(config.SettingReviewSkill)

	var actions []plannedAction
	if opts.DryRun && policyDryRunDesc != "" {
		actions = append(actions, plannedAction{description: policyDryRunDesc})
	}
	if remote != "" {
		a, ok, err := planFetchRefspec(r, remote)
		if err != nil {
			return res, err
		}
		if ok {
			actions = append(actions, a)
		}
	}
	rewriteActions, err := planRewriteConfig(r)
	if err != nil {
		return res, err
	}
	actions = append(actions, rewriteActions...)
	hookActions, err := planHooks(r, hooksDir, binPath)
	if err != nil {
		return res, err
	}
	actions = append(actions, hookActions...)
	cfgPlan, err := planRepoConfig(cfg, desiredReviewSkill, desiredAck)
	if err != nil {
		return res, err
	}
	res.ReviewSkillEnabled = effectiveReviewSkill
	if cfgPlan.action != nil {
		actions = append(actions, *cfgPlan.action)
	}
	if effectiveReviewSkill {
		skillActions, skillWarnings, err := planReviewSkill(r.Root, productVersion)
		if err != nil {
			return res, err
		}
		res.Warnings = append(res.Warnings, skillWarnings...)
		actions = append(actions, skillActions...)
	}

	if cfg.orgRules != nil {
		res.OrgRulesConfigured = true
		pointer := *cfg.orgRules
		common := r.CommonGitDir()
		if _, existingSet, reason := rulelayers.CheckOrgCache(pointer, common); reason == "" {
			res.OrgRulesInForce = true
			if existingSet != nil {
				for _, w := range existingSet.Warnings {
					res.Warnings = append(res.Warnings, "ORG REDACTION RULES ADVISORY: "+w)
				}
			}
		} else {
			var fetchedSet *redaction.RuleSet
			desc := fmt.Sprintf("fetch org redaction rules from %s (path %s, commit %s) into git-common-dir promptpacket/%s", pointer.Source, pointer.Path, pointer.Commit, rulelayers.OrgRulesCacheRulesName)
			actions = append(actions, plannedAction{
				description: desc,
				warnOnly:    true,
				apply: func() error {
					blob, err := rulelayers.FetchOrgRulesWithTimeout(pointer, time.Duration(eff.Int(config.SettingOrgRulesFetchTimeoutSeconds))*time.Second)
					if err != nil {
						return err
					}
					set, err := redaction.ParseRulesBytes(blob)
					if err != nil {
						return fmt.Errorf("rules file failed validation: %w", err)
					}
					if err := rulelayers.WriteOrgCache(common, pointer, blob); err != nil {
						// Normalize any cache-write failure (including raw OS
						// path errors) to a fixed value-free reason category.
						return rulelayers.ErrOrgCacheWrite
					}
					fetchedSet = set
					return nil
				},
				onSuccess: func() {
					res.OrgRulesInForce = true
					if fetchedSet != nil {
						for _, w := range fetchedSet.Warnings {
							res.Warnings = append(res.Warnings, "ORG REDACTION RULES ADVISORY: "+w)
						}
					}
				},
				onError: func(err error) {
					rulelayers.RemoveOrgCache(common)
					res.Warnings = append(res.Warnings, rulelayers.OrgNotInForce(pointer, err.Error()))
				},
			})
		}
	}

	for _, a := range actions {
		if opts.DryRun {
			res.Actions = append(res.Actions, a.description)
			continue
		}
		if err := a.apply(); err != nil {
			if a.warnOnly {
				if a.onError != nil {
					a.onError(err)
				} else {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", a.description, err))
				}
				continue
			}
			return res, fmt.Errorf("%s: %w", a.description, err)
		}
		res.Actions = append(res.Actions, a.description)
		if a.onSuccess != nil {
			a.onSuccess()
		}
	}
	return res, nil
}
