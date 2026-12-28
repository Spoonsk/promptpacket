package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/capture"
	"github.com/Spoonsk/promptreceipts/internal/config"
	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
	"github.com/Spoonsk/promptreceipts/internal/strictjson"
	"github.com/Spoonsk/promptreceipts/internal/transport"
)

const doctorSchemaVersion = "promptreceipts-doctor/0.1"

// Doctor exit codes. Healthy is 0, degraded (warnings only) is 1, CLI usage
// errors keep the conventional exit code 2, and broken (a link that prevents
// prompt logs attaching or invalid committed configuration/acknowledgment) is
// 3. The mapping is documented in docs/doctor.md and the CLI help.
const (
	DoctorExitHealthy  = 0
	DoctorExitDegraded = 1
	DoctorExitUsage    = 2
	DoctorExitBroken   = 3
)

// Doctor check identifiers (stable JSON ids for scripting).
const (
	DoctorCheckHooks       = "hooks"
	DoctorCheckNotesConfig = "git-notes-config"
	DoctorCheckCapture     = "capture"
	DoctorCheckRedaction   = "redaction"
	DoctorCheckConfig      = "configuration"
	DoctorCheckLastCommit  = "last-commit"
	DoctorCheckVisibility  = "visibility-acknowledgment"
	DoctorStatusOK         = "ok"
	DoctorStatusWarn       = "warn"
	DoctorStatusBroken     = "broken"
	DoctorStatusDeferred   = "deferred"
	DoctorOverallHealthy   = "healthy"
	DoctorOverallDegraded  = "degraded"
	DoctorOverallBroken    = "broken"
)

// DoctorCheck is one diagnosed link in the chain from prompt capture to the
// commit note. Details are value-free and never contain prompt text, entry
// content, secrets, credentials or rules patterns.
type DoctorCheck struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Status      string   `json:"status"` // ok | warn | broken | deferred
	Summary     string   `json:"summary"`
	Fix         string   `json:"fix,omitempty"`
	AutoFixable bool     `json:"autoFixable,omitempty"`
	Details     []string `json:"details,omitempty"`
}

// DoctorFix is one safe repair applied by doctor --fix, announced in order.
type DoctorFix struct {
	Step        int    `json:"step"`
	CheckID     string `json:"checkId"`
	Description string `json:"description"`
	Applied     bool   `json:"applied"`
	Reason      string `json:"reason,omitempty"`
}

// DoctorReport is the structured doctor result (plain output renders the same
// information in readable form).
type DoctorReport struct {
	SchemaVersion  string        `json:"schemaVersion"`
	Status         string        `json:"status"` // healthy | degraded | broken
	ExitCode       int           `json:"exitCode"`
	RepoRoot       string        `json:"repoRoot"`
	RepositoryName string        `json:"repositoryName,omitempty"`
	Visibility     string        `json:"visibility,omitempty"`
	Checks         []DoctorCheck `json:"checks"`
	Fixes          []DoctorFix   `json:"fixes"`
	Deferred       []string      `json:"deferred"`
}

// DoctorOptions controls doctor. Fix enables only the safe, reversible repairs
// (managed hook reinstall and per-clone git-notes rewiring); read-only is the
// default. The unexported seams are for package tests only; the CLI never sets
// them and there is no environment variable that changes doctor behavior.
type DoctorOptions struct {
	Fix        bool
	Executable string // binary path for hook repairs; defaults to os.Executable()

	// VisibilityDetector overrides the best-effort forge visibility query
	// (same test seam pattern as init). A nil detector uses the built-in API.
	VisibilityDetector func(ctx context.Context, identity RemoteIdentity) Visibility

	// OpenCodeDBPath and CopilotUserDataDirs are explicit harness location
	// seams (tests and controlled setups). The CLI leaves them empty: doctor
	// honors the same OPENCODE_DB/default and local promptreceipts.copilotideUserDataDir
	// discovery the commit hooks use.
	OpenCodeDBPath      string
	CopilotUserDataDirs []string

	visibilityAPI *visibilityAPI
	binaryProbe   func(path string) (string, error)
	now           func() time.Time
}

// DeferredCaptureChecks returns capture-dependent checks that still cannot run.
// Capture integration is implemented (issue #50), so all five original
// capture-dependent checks are now live in the capture check and this list is
// empty.
func DeferredCaptureChecks() []string {
	return []string{}
}

type doctorRepairPlan struct {
	checkID     string
	description string
	apply       func() error
}

type doctorBase struct {
	now              time.Time
	eff              config.Effective
	commonGitDir     string
	remote           string
	identity         RemoteIdentity
	visibility       Visibility
	spool            doctorSpool
	ack              doctorAckState
	repoCfgErr       error
	hookProbeTimeout time.Duration
}

type doctorSpool struct {
	path            string
	exists          bool
	parseErr        bool
	total           int
	validCount      int
	invalidCount    int
	firstEntryErr   string
	staleCount      int
	staleWindowDays int
	staleSource     string
}

type doctorAckState struct {
	present   bool
	ack       *publicRepoAcknowledgment
	parseErr  error
	configErr bool
}

type doctorOrgRulesState struct {
	configured       bool
	pointer          *rulelayers.OrgRulesPointer
	inForce          bool
	ruleCount        int
	cacheReason      string
	pointerErr       error
	advisories       []string
	configUnreadable bool
}

// Doctor diagnoses each link in the chain that turns prompts into a commit
// note. It is read-only by default; opts.Fix applies only safe, reversible
// repairs (managed hook reinstall and per-clone git-notes config rewiring) and
// announces each one. Doctor never prints prompt text, entry content, secrets,
// credentials or rules patterns and never writes committed config, org
// rules/policy caches, review skill files or public-repo acknowledgments.
func Doctor(r gitutil.Repo, opts DoctorOptions) DoctorReport {
	now := time.Now().UTC()
	if opts.now != nil {
		now = opts.now().UTC()
	}
	common := r.CommonGitDir()
	eff := config.Load(config.LoadOptions{RepoRoot: r.Root, CommonGitDir: common})
	remote, _, _ := resolveRemote(r, "")
	remoteURL := ""
	if remote != "" {
		remoteURL = r.ConfigGet("remote." + remote + ".url")
	}
	identity := parseRemoteIdentity(remoteURL, r.Root)
	_, repoCfgErr := loadRepoConfig(r.Root)
	probeSeconds := eff.Int(config.SettingHookTimeoutSeconds)
	if probeSeconds <= 0 {
		probeSeconds = config.DefaultInt(config.SettingHookTimeoutSeconds)
	}
	base := doctorBase{
		now:              now,
		eff:              eff,
		commonGitDir:     common,
		remote:           remote,
		identity:         identity,
		visibility:       detectDoctorVisibility(opts, eff, identity),
		spool:            inspectDoctorSpool(r, eff, now),
		ack:              readDoctorAckState(r.Root),
		repoCfgErr:       repoCfgErr,
		hookProbeTimeout: time.Duration(probeSeconds) * time.Second,
	}

	checks, plans := buildDoctorChecks(r, base, opts)
	report := DoctorReport{
		SchemaVersion:  doctorSchemaVersion,
		RepoRoot:       r.Root,
		RepositoryName: identity.DisplayName,
		Visibility:     string(base.visibility),
		Checks:         checks,
		Fixes:          []DoctorFix{},
		Deferred:       DeferredCaptureChecks(),
	}
	if opts.Fix && len(plans) > 0 {
		fixes := make([]DoctorFix, 0, len(plans))
		for i, plan := range plans {
			fix := DoctorFix{
				Step:        i + 1,
				CheckID:     plan.checkID,
				Description: plan.description,
				Applied:     true,
			}
			if err := plan.apply(); err != nil {
				fix.Applied = false
				fix.Reason = "repair could not be applied (local write failed)"
			}
			fixes = append(fixes, fix)
		}
		// Repairs only touch hooks and per-clone git config; recompute the
		// checks against the new state while reusing the read-only snapshot
		// (capture/visibility/config state is unchanged and the visibility
		// query is not repeated).
		checks, _ = buildDoctorChecks(r, base, opts)
		report.Checks = checks
		report.Fixes = fixes
	}
	report.Status, report.ExitCode = overallDoctorStatus(report.Checks)
	return report
}

func overallDoctorStatus(checks []DoctorCheck) (string, int) {
	broken := false
	warn := false
	for _, c := range checks {
		switch c.Status {
		case DoctorStatusBroken:
			broken = true
		case DoctorStatusWarn:
			warn = true
		}
	}
	if broken {
		return DoctorOverallBroken, DoctorExitBroken
	}
	if warn {
		return DoctorOverallDegraded, DoctorExitDegraded
	}
	return DoctorOverallHealthy, DoctorExitHealthy
}

func buildDoctorChecks(r gitutil.Repo, base doctorBase, opts DoctorOptions) ([]DoctorCheck, []doctorRepairPlan) {
	hooksCheck, hookPlans := doctorHooksCheck(r, base, opts)
	notesCheck, notesPlans := doctorNotesConfigCheck(r, base)
	captureCheck := doctorCaptureCheck(r, base, opts)
	redactionCheck := doctorRedactionCheck(r, base)
	configCheck := doctorConfigCheck(base)
	lastCommitCheck := doctorLastCommitCheck(r, base, hooksCheck.Status, notesCheck.Status)
	visibilityCheck := doctorVisibilityCheck(base)
	checks := []DoctorCheck{
		hooksCheck,
		notesCheck,
		captureCheck,
		redactionCheck,
		configCheck,
		lastCommitCheck,
		visibilityCheck,
	}
	plans := make([]doctorRepairPlan, 0, len(hookPlans)+len(notesPlans))
	plans = append(plans, hookPlans...)
	plans = append(plans, notesPlans...)
	return checks, plans
}

func effectiveVisibilityTimeout(eff config.Effective) time.Duration {
	seconds := eff.Int(config.SettingVisibilityCheckTimeoutSeconds)
	if seconds <= 0 {
		seconds = config.DefaultInt(config.SettingVisibilityCheckTimeoutSeconds)
	}
	return time.Duration(seconds) * time.Second
}

func detectDoctorVisibility(opts DoctorOptions, eff config.Effective, identity RemoteIdentity) Visibility {
	timeout := effectiveVisibilityTimeout(eff)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var vis Visibility
	switch {
	case opts.VisibilityDetector != nil:
		vis = opts.VisibilityDetector(ctx, identity)
	case opts.visibilityAPI != nil:
		vis = opts.visibilityAPI.resolve(ctx, identity)
	default:
		vis = defaultVisibilityAPI(timeout).resolve(ctx, identity)
	}
	if vis != VisibilityPublic && vis != VisibilityPrivate {
		vis = VisibilityUnknown
	}
	return vis
}

func inspectDoctorSpool(r gitutil.Repo, eff config.Effective, now time.Time) doctorSpool {
	window := eff.Int(config.SettingAttachStaleWindowDays)
	if window <= 0 {
		window = config.DefaultInt(config.SettingAttachStaleWindowDays)
	}
	source := config.SourceDefault
	if sv, ok := eff.ByKey[config.SettingAttachStaleWindowDays]; ok && sv.Source != "" {
		source = sv.Source
	}
	info := doctorSpool{
		path:            transport.PendingPath(r),
		staleWindowDays: window,
		staleSource:     source,
	}
	entries, exists, err := transport.ReadPending(r)
	if err != nil {
		// Exists or not, the spool could not be read or parsed; the file is
		// reported as invalid/unreadable without echoing any content.
		info.exists = true
		info.parseErr = true
		return info
	}
	if !exists {
		return info
	}
	info.exists = true
	info.total = len(entries)
	cutoff := now.Add(-time.Duration(window) * 24 * time.Hour)
	for i, e := range entries {
		if verr := logschema.ValidateEntry(e); verr != nil {
			info.invalidCount++
			if info.firstEntryErr == "" {
				info.firstEntryErr = fmt.Sprintf("entry %d: %v", i+1, verr)
			}
			continue
		}
		info.validCount++
		if ts, perr := time.Parse(time.RFC3339Nano, e.Timestamp); perr == nil && ts.Before(cutoff) {
			info.staleCount++
		}
	}
	return info
}

func readDoctorAckState(root string) doctorAckState {
	data, err := os.ReadFile(filepath.Join(root, repoConfigFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doctorAckState{}
		}
		return doctorAckState{configErr: true}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || strictjson.ValidateObject(data) != nil {
		return doctorAckState{configErr: true}
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return doctorAckState{configErr: true}
	}
	rawAck, ok := raw[publicRepoAckField]
	if !ok {
		return doctorAckState{}
	}
	ack, err := parsePublicRepoAcknowledgment(rawAck)
	if err != nil {
		return doctorAckState{present: true, parseErr: err}
	}
	return doctorAckState{present: true, ack: ack}
}

func readDoctorOrgRulesState(root, commonGitDir string) doctorOrgRulesState {
	data, err := os.ReadFile(filepath.Join(root, repoConfigFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doctorOrgRulesState{}
		}
		return doctorOrgRulesState{configUnreadable: true}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || strictjson.ValidateObject(data) != nil {
		return doctorOrgRulesState{configUnreadable: true}
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return doctorOrgRulesState{configUnreadable: true}
	}
	orgRaw, ok := raw["orgRules"]
	if !ok {
		return doctorOrgRulesState{}
	}
	pointer, perr := rulelayers.ParseOrgRulesPointer(orgRaw)
	if perr != nil {
		return doctorOrgRulesState{configured: true, pointerErr: perr}
	}
	state := doctorOrgRulesState{configured: true, pointer: pointer}
	_, set, reason := rulelayers.CheckOrgCache(*pointer, commonGitDir)
	if reason != "" {
		state.cacheReason = reason
		return state
	}
	state.inForce = true
	if set != nil {
		state.ruleCount = set.RuleCount()
		state.advisories = append(state.advisories, set.Warnings...)
	}
	return state
}

func doctorSafeLabel(v string) string {
	if v == "" {
		return ""
	}
	var b strings.Builder
	truncated := false
	for _, r := range v {
		if b.Len() >= 64 {
			truncated = true
			break
		}
		if r <= 0x20 || r == 0x7f || r > 0x7e {
			b.WriteByte('?')
		} else {
			b.WriteRune(r)
		}
	}
	if truncated {
		return b.String() + "..."
	}
	return b.String()
}

func doctorConfigValueLabel(v string) string {
	if strings.TrimSpace(v) == "" {
		return "unset"
	}
	return `"` + doctorSafeLabel(v) + `"`
}

func doctorFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() < c.limit {
		remain := c.limit - c.buf.Len()
		if len(p) > remain {
			_, _ = c.buf.Write(p[:remain])
		} else {
			_, _ = c.buf.Write(p)
		}
	}
	return len(p), nil
}

func defaultDoctorBinaryProbe(timeout time.Duration) func(path string) (string, error) {
	return func(path string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "--version")
		out := &cappedBuffer{limit: 512}
		cmd.Stdout = out
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err != nil {
			return "", err
		}
		line := strings.TrimSpace(out.buf.String())
		if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if !strings.HasPrefix(line, "promptreceipts ") {
			return "", errors.New("unexpected version output")
		}
		version := strings.TrimSpace(strings.TrimPrefix(line, "promptreceipts "))
		if version == "" {
			version = "unknown"
		}
		return doctorSafeLabel(version), nil
	}
}

func getDoctorBinaryProbe(opts DoctorOptions, timeout time.Duration) func(path string) (string, error) {
	if opts.binaryProbe != nil {
		return opts.binaryProbe
	}
	return defaultDoctorBinaryProbe(timeout)
}

func decodeShellSingleQuoted(v string) (string, bool) {
	if len(v) < 2 || v[0] != '\'' || v[len(v)-1] != '\'' {
		return "", false
	}
	inner := v[1 : len(v)-1]
	return strings.ReplaceAll(inner, `'\''`, `'`), true
}

func parseManagedHookPaths(content []byte) (hookPath, binPath string, ok bool) {
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")
	var haveHook, haveBin bool
	for _, line := range strings.Split(normalized, "\n") {
		switch {
		case !haveHook && strings.HasPrefix(line, "hook_path="):
			v, decodeOK := decodeShellSingleQuoted(strings.TrimPrefix(line, "hook_path="))
			if !decodeOK {
				return "", "", false
			}
			hookPath = v
			haveHook = true
		case !haveBin && strings.HasPrefix(line, "bin="):
			v, decodeOK := decodeShellSingleQuoted(strings.TrimPrefix(line, "bin="))
			if !decodeOK {
				return "", "", false
			}
			binPath = v
			haveBin = true
		}
	}
	if !haveHook || !haveBin || strings.TrimSpace(binPath) == "" {
		return "", "", false
	}
	return hookPath, binPath, true
}

func hasManagedChain(content []byte) bool {
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")
	return strings.Contains(normalized, `for prev in "$hook_path.pre-promptreceipts" "$hook_path".pre-promptreceipts.*; do`) &&
		strings.Contains(normalized, `"$prev" "$@" || true`)
}

func hookBackupPaths(hooksDir, hookName string) []string {
	entries, err := os.ReadDir(hooksDir)
	if err != nil {
		return nil
	}
	base := hookName + ".pre-promptreceipts"
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == base || strings.HasPrefix(name, base+".") {
			out = append(out, filepath.Join(hooksDir, name))
		}
	}
	sort.Strings(out)
	return out
}

func backupBaseNames(paths []string) string {
	names := make([]string, 0, len(paths))
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	return strings.Join(names, ", ")
}

func hookModeExecutable(info os.FileInfo) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

func doctorHooksCheck(r gitutil.Repo, base doctorBase, opts DoctorOptions) (DoctorCheck, []doctorRepairPlan) {
	chk := DoctorCheck{ID: DoctorCheckHooks, Title: "Git hooks"}
	hooksDir, err := r.HooksDir()
	if err != nil {
		chk.Status = DoctorStatusBroken
		chk.Summary = "Could not locate the git hooks directory."
		chk.Fix = "Check the git configuration (core.hooksPath) and run `promptreceipts init`."
		return chk, nil
	}
	hooksPathLabel := hooksDir
	if configured, cfgErr := r.RunString("config", "--get", "core.hooksPath"); cfgErr == nil && strings.TrimSpace(configured) != "" {
		hooksPathLabel += " (git core.hooksPath is set)"
	}
	chk.Details = append(chk.Details, "hooks directory: "+hooksPathLabel)

	exePath := opts.Executable
	if exePath == "" {
		if exe, exeErr := os.Executable(); exeErr == nil {
			exePath = exe
		}
	}
	binPath := ""
	if exePath != "" {
		if abs, absErr := filepath.Abs(exePath); absErr == nil {
			binPath = filepath.ToSlash(abs)
		} else {
			binPath = filepath.ToSlash(exePath)
		}
	}
	probe := getDoctorBinaryProbe(opts, base.hookProbeTimeout)

	var issues []string
	var warns []string
	var modePlans []doctorRepairPlan
	var plans []doctorRepairPlan
	for _, spec := range hooks {
		hookPath := filepath.Join(hooksDir, spec.name)
		backups := hookBackupPaths(hooksDir, spec.name)
		backupNote := ""
		if len(backups) > 0 {
			backupNote = "; preserved pre-existing hook(s): " + backupBaseNames(backups)
		}
		content, readErr := os.ReadFile(hookPath)
		exists := readErr == nil
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			issues = append(issues, fmt.Sprintf("%s hook could not be read (file error)", spec.name))
			chk.Details = append(chk.Details, spec.name+": could not be read"+backupNote)
			continue
		}
		if !exists {
			if len(backups) > 0 {
				issues = append(issues, fmt.Sprintf("%s hook is missing; the pre-existing hook preserved as %s is not running", spec.name, filepath.Base(backups[0])))
			} else {
				issues = append(issues, fmt.Sprintf("%s hook is missing (promptreceipts hooks are not installed)", spec.name))
			}
			chk.Details = append(chk.Details, spec.name+": missing"+backupNote)
			continue
		}
		if !isManagedHook(content) {
			issue := fmt.Sprintf("%s hook is not the promptreceipts managed hook (a user hook is installed or the managed hook was replaced)", spec.name)
			if len(backups) > 0 {
				issue += fmt.Sprintf("; the preserved hook %s is not chained", filepath.Base(backups[0]))
			}
			issues = append(issues, issue)
			chk.Details = append(chk.Details, spec.name+": not a managed promptreceipts hook"+backupNote)
			continue
		}

		parts := []string{"installed (managed shim)"}
		_, shimBin, parsed := parseManagedHookPaths(content)
		if !parsed || strings.TrimSpace(shimBin) == "" {
			issues = append(issues, fmt.Sprintf("%s hook is a managed shim but its binary path could not be read", spec.name))
			parts = append(parts, "binary path unreadable")
		} else if !doctorFileExists(shimBin) {
			issues = append(issues, fmt.Sprintf("%s hook points at a missing binary: %s", spec.name, shimBin))
			parts = append(parts, "binary missing: "+shimBin)
		} else if versionText, probeErr := probe(shimBin); probeErr != nil {
			issues = append(issues, fmt.Sprintf("%s hook binary exists but is not runnable (version check failed): %s", spec.name, shimBin))
			parts = append(parts, "binary not runnable: "+shimBin)
		} else {
			if strings.TrimSpace(versionText) == "" {
				versionText = "unknown"
			}
			parts = append(parts, fmt.Sprintf("binary %s runs (promptreceipts %s)", shimBin, doctorSafeLabel(versionText)))
		}

		if info, statErr := os.Stat(hookPath); statErr == nil && !hookModeExecutable(info) {
			issues = append(issues, fmt.Sprintf("%s hook is not executable", spec.name))
			parts = append(parts, "not executable")
			name := spec.name
			path := hookPath
			modePlans = append(modePlans, doctorRepairPlan{
				checkID:     DoctorCheckHooks,
				description: fmt.Sprintf("make %s hook executable", name),
				apply:       func() error { return os.Chmod(path, 0o755) },
			})
		}

		if len(backups) > 0 {
			if !hasManagedChain(content) {
				issues = append(issues, fmt.Sprintf("%s hook does not chain the preserved pre-existing hook(s): %s", spec.name, backupBaseNames(backups)))
				parts = append(parts, "preserved hook chain missing")
			} else {
				parts = append(parts, "chains preserved hook(s): "+backupBaseNames(backups))
			}
			for _, backup := range backups {
				if info, statErr := os.Stat(backup); statErr == nil && !hookModeExecutable(info) {
					warns = append(warns, fmt.Sprintf("preserved pre-existing %s hook %s is not executable and will be skipped by the managed hook chain", spec.name, filepath.Base(backup)))
				}
			}
		}
		chk.Details = append(chk.Details, spec.name+": "+strings.Join(parts, "; "))
	}

	var planned []plannedAction
	if binPath != "" {
		hacts, herr := planHooks(r, hooksDir, binPath)
		if herr != nil {
			issues = append(issues, "could not inspect hook files (file read failed)")
		} else {
			planned = hacts
		}
	}

	switch {
	case len(issues) > 0:
		chk.Status = DoctorStatusBroken
		chk.Summary = strings.Join(issues, "; ")
		fixParts := []string{"Reinstall the managed git hooks with `promptreceipts doctor --fix` (safe, reversible; existing user hooks are preserved as <hook>.pre-promptreceipts and chained) or `promptreceipts init`"}
		if len(warns) > 0 {
			fixParts = append(fixParts, "make preserved pre-existing hooks executable where they are skipped")
		}
		chk.Fix = strings.Join(fixParts, "; ") + "."
		chk.Details = append(chk.Details, warns...)
		if len(planned) > 0 || len(modePlans) > 0 {
			chk.AutoFixable = true
			for _, a := range planned {
				a := a
				plans = append(plans, doctorRepairPlan{checkID: DoctorCheckHooks, description: a.description, apply: a.apply})
			}
			plans = append(plans, modePlans...)
		}
	case len(warns) > 0:
		chk.Status = DoctorStatusWarn
		chk.Summary = strings.Join(warns, "; ")
		chk.Fix = "Make the preserved pre-existing hook executable (for example `chmod +x <hook>.pre-promptreceipts`); the managed hook chain skips non-executable hooks."
		chk.Details = append(chk.Details, warns...)
	default:
		chk.Status = DoctorStatusOK
		chk.Summary = "Hooks are installed and chained correctly for commit-msg, post-commit and pre-push."
	}
	return chk, plans
}

func doctorNotesConfigCheck(r gitutil.Repo, base doctorBase) (DoctorCheck, []doctorRepairPlan) {
	chk := DoctorCheck{ID: DoctorCheckNotesConfig, Title: "Git notes configuration"}
	var issues []string
	var warns []string
	var planned []doctorRepairPlan

	remote := base.remote
	if remote == "" {
		warns = append(warns, "no git remote is configured: the notes fetch refspec cannot be checked or wired, so a fresh clone will not fetch refs/notes/promptreceipts")
		chk.Details = append(chk.Details, "notes fetch refspec: skipped (no git remote configured)")
	} else {
		fetchAction, needFetch, ferr := planFetchRefspec(r, remote)
		if ferr != nil {
			issues = append(issues, fmt.Sprintf("could not read the fetch refspec for remote %s (git config read failed)", remote))
			chk.Details = append(chk.Details, fmt.Sprintf("notes fetch refspec: unreadable on remote %s", remote))
		} else if needFetch {
			values, _ := r.ConfigGetAll("remote." + remote + ".fetch")
			hasCanonical := false
			hasConflict := false
			for _, v := range values {
				trimmed := strings.TrimSpace(v)
				if trimmed == notesFetchRefspec {
					hasCanonical = true
				} else if isConflictingNotesRefspec(trimmed) {
					hasConflict = true
				}
			}
			if !hasCanonical && !hasConflict {
				issues = append(issues, fmt.Sprintf("missing notes fetch refspec on remote %s (fresh clones will not fetch refs/notes/promptreceipts)", remote))
				chk.Details = append(chk.Details, fmt.Sprintf("notes fetch refspec: missing on remote %s (expected %s)", remote, notesFetchRefspec))
			} else {
				issues = append(issues, fmt.Sprintf("notes fetch refspec on remote %s is conflicting or duplicated (expected exactly %s)", remote, notesFetchRefspec))
				chk.Details = append(chk.Details, fmt.Sprintf("notes fetch refspec: conflicting or duplicated on remote %s (expected exactly %s)", remote, notesFetchRefspec))
			}
			planned = append(planned, doctorRepairPlan{checkID: DoctorCheckNotesConfig, description: fetchAction.description, apply: fetchAction.apply})
		} else {
			chk.Details = append(chk.Details, fmt.Sprintf("notes fetch refspec: %s on remote %s (ok)", notesFetchRefspec, remote))
		}
	}

	rewriteRefs, rerr := r.ConfigGetAll("notes.rewriteRef")
	if rerr != nil {
		issues = append(issues, "could not read notes.rewriteRef (git config read failed)")
		chk.Details = append(chk.Details, "notes.rewriteRef: unreadable")
	} else {
		hasRef := false
		for _, v := range rewriteRefs {
			if strings.TrimSpace(v) == notesRewriteRef {
				hasRef = true
				break
			}
		}
		if !hasRef {
			issues = append(issues, "notes.rewriteRef does not include refs/notes/promptreceipts (amends and rebases will not copy prompt notes)")
			chk.Details = append(chk.Details, "notes.rewriteRef: missing refs/notes/promptreceipts")
		} else {
			chk.Details = append(chk.Details, "notes.rewriteRef: includes refs/notes/promptreceipts (ok)")
		}
	}

	mode := strings.TrimSpace(r.ConfigGet("notes.rewriteMode"))
	if mode != notesRewriteMode {
		issues = append(issues, fmt.Sprintf("notes.rewriteMode is not %s (currently %s)", notesRewriteMode, doctorConfigValueLabel(mode)))
		chk.Details = append(chk.Details, fmt.Sprintf("notes.rewriteMode: %s (expected %s)", doctorConfigValueLabel(mode), notesRewriteMode))
	} else {
		chk.Details = append(chk.Details, "notes.rewriteMode: concatenate (ok)")
	}

	rewriteActs, rwerr := planRewriteConfig(r)
	if rwerr != nil {
		issues = append(issues, "could not inspect notes rewrite configuration (git config read failed)")
	} else {
		for _, a := range rewriteActs {
			a := a
			planned = append(planned, doctorRepairPlan{checkID: DoctorCheckNotesConfig, description: a.description, apply: a.apply})
		}
	}

	switch {
	case len(issues) > 0:
		chk.Status = DoctorStatusBroken
		chk.Summary = strings.Join(issues, "; ")
		fixParts := []string{}
		if len(planned) > 0 {
			chk.AutoFixable = true
			fixParts = append(fixParts, "Rewire the per-clone git notes configuration with `promptreceipts doctor --fix` (safe, reversible local git config; no network) or `promptreceipts init`")
		} else {
			fixParts = append(fixParts, "Check the local git configuration and run `promptreceipts init`")
		}
		if len(warns) > 0 {
			fixParts = append(fixParts, "add a git remote (for example `git remote add origin <url>`) and run `promptreceipts init`")
		}
		chk.Fix = strings.Join(fixParts, "; ") + "."
		chk.Details = append(chk.Details, warns...)
	case len(warns) > 0:
		chk.Status = DoctorStatusWarn
		chk.Summary = strings.Join(warns, "; ")
		chk.Fix = "Add a git remote (for example `git remote add origin <url>`) and run `promptreceipts init`."
		chk.Details = append(chk.Details, warns...)
	default:
		chk.Status = DoctorStatusOK
		chk.Summary = "Git notes configuration is wired correctly: fetch refspec, notes.rewriteRef and notes.rewriteMode concatenate."
	}
	return chk, planned
}

func doctorCaptureCheck(r gitutil.Repo, base doctorBase, opts DoctorOptions) DoctorCheck {
	chk := DoctorCheck{ID: DoctorCheckCapture, Title: "Prompt capture"}
	spool := base.spool
	chk.Details = append(chk.Details, fmt.Sprintf("stale-entry window (attachStaleWindowDays): %d days (source: %s)", spool.staleWindowDays, spool.staleSource))
	chk.Details = append(chk.Details, "capture integration: active (opencode + copilotide providers read local session data at hook time; no daemon/watch and no network on the commit path)")

	ctx := context.Background()
	if base.hookProbeTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, base.hookProbeTimeout)
		defer cancel()
	}
	inspect := capture.InspectForDoctor(ctx, capture.DoctorInspectOptions{
		Repo:                r,
		CommonGitDir:        base.commonGitDir,
		Now:                 base.now,
		StaleWindowDays:     spool.staleWindowDays,
		OpenCodeDBPath:      opts.OpenCodeDBPath,
		CopilotUserDataDirs: opts.CopilotUserDataDirs,
	})

	// Harness session locations and recent sessions visible.
	openCodeLoc := inspect.OpenCodePath
	if openCodeLoc == "" {
		openCodeLoc = "(unresolved)"
	}
	switch {
	case inspect.OpenCodeFound && !inspect.OpenCodeUnreadable:
		chk.Details = append(chk.Details, fmt.Sprintf("opencode session database: %s (present; %d top-level session(s) visible for this repository, %d updated in the last 24h)", openCodeLoc, inspect.OpenCodeVisibleSessions, inspect.OpenCodeRecentSessions))
	case inspect.OpenCodeUnreadable:
		chk.Details = append(chk.Details, fmt.Sprintf("opencode session database: %s (unreadable: %s)", openCodeLoc, inspect.OpenCodeUnreadableReason))
	case inspect.OpenCodeMissingConfigured:
		chk.Details = append(chk.Details, fmt.Sprintf("opencode session database: %s (configured path missing or inaccessible)", openCodeLoc))
	default:
		chk.Details = append(chk.Details, fmt.Sprintf("opencode session database: %s (not found; OpenCode not installed or not used on this machine)", openCodeLoc))
	}
	if len(inspect.CopilotStorageRoots) == 0 {
		chk.Details = append(chk.Details, "VS Code Copilot workspaceStorage: no location found (VS Code not installed or storage not visible)")
	} else {
		chk.Details = append(chk.Details, fmt.Sprintf("VS Code Copilot workspaceStorage: %s (override(s) configured: %s)", strings.Join(inspect.CopilotStorageRoots, ", "), boolLabel(inspect.CopilotOverridesConfigured)))
	}
	for _, m := range inspect.CopilotMissingOverridePaths {
		chk.Details = append(chk.Details, "configured VS Code user-data override missing/unreadable: "+m)
	}
	chk.Details = append(chk.Details, fmt.Sprintf("copilotide workspaces matching this repository: %d; session files visible: %d (%d updated in the last 24h)", inspect.CopilotWorkspacesMatched, inspect.CopilotSessionFiles, inspect.CopilotRecentSessionFiles))

	// Capture watermark state sane / not stuck / not ahead of reality.
	switch {
	case !inspect.WatermarkExists:
		chk.Details = append(chk.Details, fmt.Sprintf("capture watermark: not present yet at %s (the first successful capture establishes it; nothing is stuck)", inspect.WatermarkPath))
	case inspect.WatermarkInvalid:
		chk.Details = append(chk.Details, fmt.Sprintf("capture watermark: invalid or unreadable at %s", inspect.WatermarkPath))
	default:
		updated := inspect.WatermarkUpdatedAt
		if updated == "" {
			updated = "(no timestamp)"
		}
		chk.Details = append(chk.Details, fmt.Sprintf("capture watermark: %d conversation cursor(s) at %s, updated %s", inspect.WatermarkConversations, inspect.WatermarkPath, updated))
		if inspect.WatermarkStale {
			chk.Details = append(chk.Details, fmt.Sprintf("capture watermark staleness: last updated %s ago, older than the %d-day stale window (capture may be stuck)", inspect.WatermarkAge.Round(time.Second), spool.staleWindowDays))
		}
		if inspect.WatermarkAhead {
			chk.Details = append(chk.Details, "capture watermark ahead of reality: "+strings.Join(inspect.AheadReasons, "; "))
		}
	}

	// Pending spool validity/count and staleness cutoff (no prompt content).
	var issues []string
	issues = append(issues, inspect.Warnings...)
	var fixParts []string
	spoolBroken := false
	switch {
	case spool.parseErr:
		spoolBroken = true
		chk.Details = append(chk.Details, "pending spool: present but not a valid promptreceipts container")
	case spool.exists && spool.invalidCount > 0:
		spoolBroken = true
		chk.Details = append(chk.Details, fmt.Sprintf("pending spool: present, %d valid, %d invalid entries", spool.validCount, spool.invalidCount))
		if spool.firstEntryErr != "" {
			chk.Details = append(chk.Details, "first invalid entry: "+spool.firstEntryErr)
		}
	case spool.exists && spool.total == 0:
		chk.Details = append(chk.Details, "pending spool: present, 0 entries (valid empty spool; drained on the next commit)")
		chk.Details = append(chk.Details, fmt.Sprintf("stale entries: none older than the %d-day stale window", spool.staleWindowDays))
	case spool.exists && spool.total > 0:
		chk.Details = append(chk.Details, fmt.Sprintf("pending spool: present, %d valid entry(ies) waiting for the next ordinary commit", spool.validCount))
		if spool.staleCount == spool.validCount {
			issues = append(issues, fmt.Sprintf("all %d pending entries are older than the %d-day stale window; the next commit will skip and drop them", spool.validCount, spool.staleWindowDays))
			chk.Details = append(chk.Details, fmt.Sprintf("stale entries: all %d are older than the %d-day stale window (the staleness cutoff would exclude every pending entry)", spool.staleCount, spool.staleWindowDays))
			fixParts = append(fixParts, "Capture a fresh prompt within the attach window or raise attachStaleWindowDays in configuration")
		} else if spool.staleCount > 0 {
			chk.Details = append(chk.Details, fmt.Sprintf("stale entries: %d of %d are older than the %d-day stale window and will be skipped", spool.staleCount, spool.validCount, spool.staleWindowDays))
		} else {
			chk.Details = append(chk.Details, fmt.Sprintf("stale entries: none older than the %d-day stale window (staleness cutoff does not exclude pending entries)", spool.staleWindowDays))
		}
	default:
		chk.Details = append(chk.Details, "pending spool: not present")
		chk.Details = append(chk.Details, fmt.Sprintf("stale entries: none older than the %d-day stale window", spool.staleWindowDays))
	}

	if inspect.OpenCodeUnreadable {
		fixParts = append(fixParts, "Make the OpenCode session database readable (OpenCode 2.0.14+ session_v2/session_message schema) or fix OPENCODE_DB/the path; capture captures no raw prompt and attaches nothing when the database is unreadable")
	}
	if inspect.OpenCodeMissingConfigured {
		fixParts = append(fixParts, "Point OPENCODE_DB (or the installed OpenCode data directory) at an existing readable opencode.db")
	}
	if len(inspect.CopilotMissingOverridePaths) > 0 || (inspect.CopilotOverridesConfigured && inspect.CopilotWorkspacesMatched == 0) || (len(inspect.CopilotStorageRoots) == 0 && len(inspect.Warnings) > 0) {
		fixParts = append(fixParts, fmt.Sprintf("Mount the host VS Code user-data directory (the parent of User) and set local config: git config --local --add %s <mount>/Code; in a dev container or Remote-SSH checkout the hooks read that mount for workspaceStorage", capture.CopilotUserDataDirConfigKey))
	}
	if inspect.WatermarkInvalid {
		fixParts = append(fixParts, fmt.Sprintf("Remove or repair the invalid capture watermark at %s to reset capture cursors (the next capture reprocesses safely; transport deduplicates); doctor --fix never edits local capture state", inspect.WatermarkPath))
	}
	if inspect.WatermarkStale {
		fixParts = append(fixParts, "Make a new commit after an agent prompt to refresh capture; if no prompts are being captured, check the harness session locations above and the capture hook")
	}
	if inspect.WatermarkAhead {
		fixParts = append(fixParts, fmt.Sprintf("If the session store was reset/replaced, remove the capture watermark at %s to reset cursors (transport deduplicates); otherwise check the clock and session database", inspect.WatermarkPath))
	}

	switch {
	case spool.parseErr:
		chk.Status = DoctorStatusBroken
		chk.Summary = "The pending prompt spool is present but is invalid or unreadable, so the commit hooks cannot attach a prompt log from it."
		chk.Fix = fmt.Sprintf("Fix or remove the pending spool file at %s; it must be one or more JSON containers of already-redacted entries (see docs/transport.md). `promptreceipts doctor --fix` does not change prompt data.", spool.path)
	case spool.exists && spool.invalidCount > 0:
		chk.Status = DoctorStatusBroken
		chk.Summary = fmt.Sprintf("The pending prompt spool is present (%d entries) but %d entry(ies) are invalid, so the hooks reject the prompt log and attach nothing.", spool.total, spool.invalidCount)
		chk.Fix = fmt.Sprintf("Fix or remove the invalid entries in the pending spool at %s (see docs/transport.md for the entry schema). `promptreceipts doctor --fix` does not change prompt data.", spool.path)
	case len(issues) > 0:
		chk.Status = DoctorStatusWarn
		chk.Summary = "Prompt capture needs attention: " + strings.Join(issues, "; ") + "."
		chk.Fix = strings.Join(fixParts, "; ") + "."
	case spoolBroken:
		chk.Status = DoctorStatusBroken
	default:
		chk.Status = DoctorStatusOK
		chk.Summary = fmt.Sprintf("Prompt capture is healthy: harness session locations are readable, %d recent OpenCode and %d recent Copilot session(s) are visible, the capture watermark is %s, and pending entries are within the %d-day attach window.", inspect.OpenCodeRecentSessions, inspect.CopilotRecentSessionFiles, watermarkHealthLabel(inspect), spool.staleWindowDays)
	}
	return chk
}

func boolLabel(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func watermarkHealthLabel(inspect capture.DoctorInspection) string {
	switch {
	case !inspect.WatermarkExists:
		return "not established yet (no capture write since init)"
	case inspect.WatermarkInvalid:
		return "invalid (will reprocess safely)"
	case inspect.WatermarkStale:
		return "stale"
	case inspect.WatermarkAhead:
		return "ahead of reality"
	default:
		return fmt.Sprintf("sane (%d conversation cursor(s))", inspect.WatermarkConversations)
	}
}

func doctorRedactionCheck(r gitutil.Repo, base doctorBase) DoctorCheck {
	chk := DoctorCheck{ID: DoctorCheckRedaction, Title: "Redaction layers"}
	var issues []string
	var warns []string
	var fixParts []string

	// Built-in redaction sanity self-check using a synthetic probe only. The
	// probe value is public synthetic test data and is never printed.
	const probe = "synthetic check: sk-CORPUSfakekey000000000000000000000000"
	if res, err := redaction.Redact(probe); err != nil || res.Total() == 0 || strings.Contains(res.Text, "CORPUSfakekey") || !strings.Contains(res.Text, "[REDACTED:") {
		issues = append(issues, "built-in redaction self-check failed")
		chk.Details = append(chk.Details, "built-in redaction: self-check FAILED on a synthetic probe")
		fixParts = append(fixParts, "Do not store prompts with this build; reinstall the pinned promptreceipts binary")
	} else {
		chk.Details = append(chk.Details, "built-in redaction: active (synthetic self-check passed; immutable floor)")
	}

	repoSet, repoFound, repoErr := rulelayers.LoadRepoRules(r.Root)
	switch {
	case repoErr != nil:
		issues = append(issues, "committed repo redaction rules are invalid and NOT in force")
		chk.Details = append(chk.Details, fmt.Sprintf("REPO REDACTION RULES ARE NOT IN FORCE: committed %s could not be loaded: %v", rulelayers.RepoRulesFile, repoErr))
		fixParts = append(fixParts, "Fix or remove the committed .promptreceipts-rules.json (validate with `promptreceipts rules test <rules-file> <samples-file>`)")
	case repoFound && repoSet != nil:
		chk.Details = append(chk.Details, fmt.Sprintf("repo redaction rules: committed %s valid (%d rule(s))", rulelayers.RepoRulesFile, repoSet.RuleCount()))
		for _, w := range repoSet.Warnings {
			warns = append(warns, "committed repo redaction rules have advisory warning: "+w)
			chk.Details = append(chk.Details, "REPO REDACTION RULES ADVISORY: "+w)
		}
		if len(repoSet.Warnings) > 0 {
			fixParts = append(fixParts, "Verify the named match-nothing rule with `promptreceipts rules test <rules-file> <samples-file>`")
		}
	default:
		chk.Details = append(chk.Details, fmt.Sprintf("repo redaction rules: no committed %s (optional; built-in rules always run)", rulelayers.RepoRulesFile))
	}

	org := readDoctorOrgRulesState(r.Root, base.commonGitDir)
	switch {
	case org.configUnreadable:
		issues = append(issues, "org redaction rules state cannot be determined because .promptreceipts.json is not valid JSON")
		chk.Details = append(chk.Details, rulelayers.OrgConfigUnreadableNotInForce())
		fixParts = append(fixParts, "Fix the committed .promptreceipts.json (see the configuration check) and re-run `promptreceipts init`")
	case org.pointerErr != nil:
		issues = append(issues, "committed orgRules pointer is malformed, so org redaction rules are NOT in force")
		chk.Details = append(chk.Details, rulelayers.OrgPointerNotInForce(org.pointerErr))
		fixParts = append(fixParts, "Fix the committed orgRules pointer in .promptreceipts.json and re-run `promptreceipts init`")
	case org.configured && org.inForce:
		chk.Details = append(chk.Details, fmt.Sprintf("org redaction rules: in force (%d rule(s) from the pinned per-clone cache)", org.ruleCount))
		for _, w := range org.advisories {
			warns = append(warns, "org redaction rules have advisory warning: "+w)
			chk.Details = append(chk.Details, "ORG REDACTION RULES ADVISORY: "+w)
		}
		if len(org.advisories) > 0 {
			fixParts = append(fixParts, "Verify the named match-nothing rule with `promptreceipts rules test <rules-file> <samples-file>`")
		}
	case org.configured:
		warns = append(warns, "org redaction rules are configured but NOT in force")
		chk.Details = append(chk.Details, rulelayers.OrgNotInForce(*org.pointer, org.cacheReason))
		fixParts = append(fixParts, "Run `promptreceipts init` to fetch and pin the org rules into the per-clone cache (`promptreceipts doctor --fix` does not use the network); if the source is unreachable, fix access or credentials first")
	default:
		chk.Details = append(chk.Details, "org redaction rules: not configured (.promptreceipts.json has no orgRules pointer)")
	}

	if envPath := os.Getenv(rulelayers.EnvRulesFile); envPath != "" {
		if envSet, envErr := redaction.LoadRulesFile(envPath); envErr != nil {
			warns = append(warns, "local PROMPTRECEIPTS_RULES_FILE debug override is set but could not be loaded (NOT in force)")
			chk.Details = append(chk.Details, "LOCAL REDACTION RULES ARE NOT IN FORCE: PROMPTRECEIPTS_RULES_FILE could not be loaded (local debugging override only)")
			fixParts = append(fixParts, "Fix or unset PROMPTRECEIPTS_RULES_FILE (local debugging-only additive layer; it never weakens built-in, repo or org rules)")
		} else {
			count := 0
			if envSet != nil {
				count = envSet.RuleCount()
			}
			chk.Details = append(chk.Details, fmt.Sprintf("local debug override: PROMPTRECEIPTS_RULES_FILE is set (%d rule(s); local debugging-only additive layer, not load-bearing)", count))
			for _, w := range envSet.Warnings {
				warns = append(warns, "local debug override has advisory warning: "+w)
				chk.Details = append(chk.Details, "LOCAL REDACTION RULES ADVISORY: "+w)
			}
			if envSet != nil && len(envSet.Warnings) > 0 {
				fixParts = append(fixParts, "Verify the local PROMPTRECEIPTS_RULES_FILE match-nothing rule with `promptreceipts rules test <rules-file> <samples-file>`")
			}
		}
	}

	switch {
	case len(issues) > 0:
		chk.Status = DoctorStatusBroken
		chk.Summary = strings.Join(issues, "; ")
	case len(warns) > 0:
		chk.Status = DoctorStatusWarn
		chk.Summary = strings.Join(warns, "; ")
	default:
		chk.Status = DoctorStatusOK
		chk.Summary = "Redaction layers are healthy: built-in rules are active and no configured layer is failing."
	}
	if len(fixParts) > 0 && chk.Status != DoctorStatusOK {
		chk.Fix = strings.Join(fixParts, "; ") + "."
	}
	return chk
}

func doctorConfigCheck(base doctorBase) DoctorCheck {
	chk := DoctorCheck{ID: DoctorCheckConfig, Title: "Configuration"}
	eff := base.eff
	problems := make([]string, 0, len(eff.Problems)+1)
	problems = append(problems, eff.Problems...)
	if base.repoCfgErr != nil {
		msg := base.repoCfgErr.Error()
		duplicate := false
		for _, p := range problems {
			if p == msg || strings.Contains(p, msg) || strings.Contains(msg, p) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			problems = append(problems, msg)
		}
	}
	warnings := append([]string(nil), eff.Warnings...)

	chk.Details = append(chk.Details, fmt.Sprintf("repo config: %s (%s)", eff.RepoPath, doctorPresenceLabel(eff.RepoExists)))
	chk.Details = append(chk.Details, fmt.Sprintf("machine config: %s (%s)", eff.MachinePath, doctorPresenceLabel(eff.MachineExists)))
	for _, sv := range eff.Settings {
		value := fmt.Sprintf("%d", sv.IntValue)
		if sv.Kind == config.KindBool {
			value = fmt.Sprintf("%t", sv.BoolValue)
		}
		line := fmt.Sprintf("effective setting: %s = %s (source: %s", sv.Key, value, sv.Source)
		if sv.PolicyConstraint != "" {
			line += "; org policy: " + sv.PolicyConstraint
		}
		line += ")"
		chk.Details = append(chk.Details, line)
	}
	switch {
	case !eff.Policy.Configured:
		chk.Details = append(chk.Details, "org policy: not configured (.promptreceipts.json has no orgPolicy pointer)")
	case eff.Policy.InForce:
		paths := policyCachePathsForDoctor(eff.Policy)
		if p := eff.Policy.Pointer; p != nil {
			chk.Details = append(chk.Details, fmt.Sprintf("org policy: in force (source %s path %s commit %s%s)", p.Source, p.Path, p.Commit, paths))
		} else {
			chk.Details = append(chk.Details, "org policy: in force"+paths)
		}
	default:
		reason := eff.Policy.Reason
		if reason == "" {
			reason = "not in force"
		}
		chk.Details = append(chk.Details, fmt.Sprintf("org policy: configured but NOT IN FORCE (%s%s)", reason, policyCachePathsForDoctor(eff.Policy)))
	}
	for _, p := range problems {
		chk.Details = append(chk.Details, "configuration problem: "+p)
	}
	for _, w := range warnings {
		chk.Details = append(chk.Details, "configuration warning: "+w)
	}

	switch {
	case len(problems) > 0:
		chk.Status = DoctorStatusBroken
		chk.Summary = "Configuration is invalid: " + strings.Join(problems, "; ")
		chk.Fix = "Fix the named setting or org-policy conflict in .promptreceipts.json or the machine config (run `promptreceipts config` for the same effective view). `promptreceipts doctor --fix` does not edit configuration, org policy or committed files."
	case len(warnings) > 0:
		chk.Status = DoctorStatusWarn
		chk.Summary = "Configuration loads with warnings: " + strings.Join(warnings, "; ")
		chk.Fix = "Run `promptreceipts init` to fetch and pin the org policy into the per-clone cache (`promptreceipts doctor --fix` does not use the network)."
	default:
		chk.Status = DoctorStatusOK
		chk.Summary = "Effective configuration is valid (defaults, repo, machine and org policy resolved)."
	}
	return chk
}

func doctorPresenceLabel(present bool) string {
	if present {
		return "present"
	}
	return "not present"
}

func policyCachePathsForDoctor(status config.PolicyStatus) string {
	orUnavailable := func(path string) string {
		if strings.TrimSpace(path) == "" {
			return "(unavailable)"
		}
		return path
	}
	return fmt.Sprintf("; cache %s; meta %s", orUnavailable(status.CachePath), orUnavailable(status.MetaPath))
}

func noteTrailerHashMatches(body []byte, hashes []string) bool {
	if len(hashes) == 0 {
		return false
	}
	wanted := make(map[string]bool, len(hashes))
	for _, h := range hashes {
		wanted[h] = true
	}
	if wanted[logschema.HashNoteBody(body)] {
		return true
	}
	normalized := strings.ReplaceAll(string(body), "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "{") {
			continue
		}
		if wanted[logschema.HashNoteBody([]byte(strings.TrimRight(line, "\r")+"\n"))] {
			return true
		}
	}
	return false
}

func latestDoctorReflogAction(r gitutil.Repo) string {
	data, err := os.ReadFile(filepath.Join(r.GitDir, "logs", "HEAD"))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		_, action, ok := strings.Cut(line, "\t")
		if !ok {
			return ""
		}
		return action
	}
	return ""
}

func automatedDoctorSequenceKind(r gitutil.Repo) string {
	action := latestDoctorReflogAction(r)
	switch {
	case strings.HasPrefix(action, "cherry-pick:"):
		return "cherry-pick"
	case strings.HasPrefix(action, "revert:"):
		return "revert"
	case strings.HasPrefix(action, "rebase"):
		return "rebase"
	}
	return ""
}

func doctorLastCommitCheck(r gitutil.Repo, base doctorBase, hooksStatus, notesStatus string) DoctorCheck {
	chk := DoctorCheck{ID: DoctorCheckLastCommit, Title: "Last commit"}
	spool := base.spool
	spoolDetail := func() string {
		switch {
		case spool.parseErr:
			return "pending spool: present but invalid or unreadable"
		case spool.exists && spool.invalidCount > 0:
			return fmt.Sprintf("pending spool: present with %d invalid entry(ies)", spool.invalidCount)
		case spool.exists:
			return fmt.Sprintf("pending spool: present with %d entry(ies)", spool.total)
		default:
			return "pending spool: not present"
		}
	}

	head, headErr := r.RunString("rev-parse", "--verify", "HEAD^{commit}")
	if headErr != nil {
		if any, listErr := r.RunString("rev-list", "-n", "1", "--all"); listErr == nil && strings.TrimSpace(any) == "" {
			chk.Status = DoctorStatusOK
			chk.Summary = "No commits yet; there is no last commit to inspect."
			chk.Details = append(chk.Details, spoolDetail())
			return chk
		}
		chk.Status = DoctorStatusBroken
		chk.Summary = "Could not inspect the last commit (HEAD could not be resolved)."
		chk.Fix = "Check the repository state (git status) and retry."
		chk.Details = append(chk.Details, spoolDetail())
		return chk
	}
	message, msgErr := r.RunString("log", "-1", "--format=%B", head)
	if msgErr != nil {
		chk.Status = DoctorStatusBroken
		chk.Summary = "Could not read the last commit message (git error)."
		chk.Fix = "Check repository permissions and retry."
		chk.Details = append(chk.Details, spoolDetail())
		return chk
	}
	trailers := transport.ParseTrailers(message)
	hasTrailer := transport.HasPromptreceiptsTrailer(message)
	noteBody, noteExists, noteErr := r.ReadNote(logschema.NoteRef, head)
	chk.Details = append(chk.Details, fmt.Sprintf("HEAD: %s", shortSHAForDoctor(head)))
	chk.Details = append(chk.Details, spoolDetail())
	if noteErr != nil {
		chk.Status = DoctorStatusBroken
		chk.Summary = "Could not read the prompt log note for HEAD (git notes read error)."
		chk.Fix = "Check that the refs/notes/promptreceipts ref is readable and run `promptreceipts init`."
		return chk
	}

	fixHook := "Reinstall the managed hooks with `promptreceipts doctor --fix` (or `promptreceipts init`) so future commits are consistent."
	switch {
	case noteExists && hasTrailer:
		entries, parseErr := logschema.ParseStream(noteBody)
		if parseErr != nil {
			chk.Status = DoctorStatusBroken
			chk.Summary = "HEAD has a prompt log note attached, but the note content is not a valid promptreceipts container (malformed note)."
			chk.Fix = "Authors may edit their own notes; repair or replace the note on HEAD (doctor never prints note content)."
			chk.Details = append(chk.Details, "note: present but not a valid promptreceipts container")
			return chk
		}
		chk.Details = append(chk.Details, fmt.Sprintf("note: attached (%d entry(ies))", len(entries)))
		chk.Details = append(chk.Details, "trailer: present")
		if len(entries) == 0 {
			chk.Status = DoctorStatusWarn
			chk.Summary = "HEAD has a promptreceipts note attached but it contains 0 entries (empty prompt log)."
			chk.Fix = "If this was unexpected, check the hooks and pending spool; an empty note is a finding, not an error."
			return chk
		}
		if !noteTrailerHashMatches(noteBody, trailers[transport.TrailerHash]) {
			chk.Status = DoctorStatusWarn
			chk.Summary = "HEAD has a prompt log note and a Promptreceipts trailer, but the trailer hash does not match the note body; the note may have been edited or the two hooks ran differently."
			chk.Fix = "If the note was not manually edited, reinstall the managed hooks with `promptreceipts doctor --fix` (or `promptreceipts init`); author-edited notes are allowed (trust-based)."
			chk.Details = append(chk.Details, "trailer hash: does not match the note body")
			return chk
		}
		chk.Status = DoctorStatusOK
		chk.Summary = fmt.Sprintf("HEAD has a prompt log note attached and a matching Promptreceipts trailer (%d entry(ies)).", len(entries))
		chk.Details = append(chk.Details, "trailer hash: matches the note body")
		chk.Details = append(chk.Details, "note trailer: consistent")
	case noteExists && !hasTrailer:
		chk.Status = DoctorStatusBroken
		chk.Summary = "HEAD has a prompt log note attached but the commit message has no Promptreceipts trailer; the commit-msg hook likely did not run when the commit was created, or the commit was rewritten/copied without the trailer."
		chk.Fix = fixHook + " This commit's note remains attached."
		chk.Details = append(chk.Details, "note: attached")
		chk.Details = append(chk.Details, "trailer: absent")
	case !noteExists && hasTrailer:
		chk.Status = DoctorStatusBroken
		chk.Summary = "HEAD has a Promptreceipts trailer but no prompt log note attached; the post-commit hook likely did not run or the note write failed (or this commit was copied/rewritten without its note)."
		chk.Fix = fixHook + " Doctor does not rewrite history to attach a missing note."
		chk.Details = append(chk.Details, "note: absent")
		chk.Details = append(chk.Details, "trailer: present")
	default:
		chk.Details = append(chk.Details, "note: absent")
		chk.Details = append(chk.Details, "trailer: absent")
		parents, _ := r.RunString("rev-list", "--parents", "-n", "1", head)
		isMerge := len(strings.Fields(parents)) > 2
		sequenceKind := automatedDoctorSequenceKind(r)
		switch {
		case hooksStatus == DoctorStatusBroken || notesStatus == DoctorStatusBroken:
			chk.Status = DoctorStatusBroken
			chk.Summary = "HEAD has no prompt log attached (no note and no trailer). The likely broken link is the hook or git-notes configuration reported above, so the hooks did not attach a log."
			chk.Fix = "Fix the broken link above with `promptreceipts doctor --fix` or `promptreceipts init`, then make a new commit."
		case spool.parseErr:
			chk.Status = DoctorStatusBroken
			chk.Summary = "HEAD has no prompt log attached because the pending prompt spool was invalid or unreadable and the commit hook rejected it."
			chk.Fix = "Fix or remove the invalid pending spool, then make a new commit; `promptreceipts doctor --fix` does not change prompt data."
		case spool.exists && spool.invalidCount > 0:
			chk.Status = DoctorStatusBroken
			chk.Summary = "HEAD has no prompt log attached because the pending prompt spool contains invalid entries and the commit hook rejected them."
			chk.Fix = "Fix or remove the invalid pending spool entries, then make a new commit; `promptreceipts doctor --fix` does not change prompt data."
		case spool.exists && spool.total > 0 && isMerge:
			chk.Status = DoctorStatusWarn
			chk.Summary = fmt.Sprintf("HEAD is a merge commit; prompt logs are skipped on merge commits by design, and the %d pending entries stay in the spool for the next ordinary commit.", spool.total)
			chk.Fix = "No repair needed: make the next ordinary commit to attach the pending entries."
		case spool.exists && spool.total > 0 && sequenceKind != "":
			chk.Status = DoctorStatusWarn
			chk.Summary = fmt.Sprintf("HEAD is an automatic %s commit; prompt logs are skipped on automatic %s commits, and the %d pending entries stay in the spool for the next ordinary commit.", sequenceKind, sequenceKind, spool.total)
			chk.Fix = "No repair needed: make the next ordinary commit to attach the pending entries."
		case spool.exists && spool.total > 0 && spool.invalidCount == 0 && spool.staleCount == spool.validCount:
			chk.Status = DoctorStatusWarn
			chk.Summary = fmt.Sprintf("HEAD has no prompt log attached, and all %d pending entries are older than the %d-day stale window, so the next commit will skip and drop them.", spool.validCount, spool.staleWindowDays)
			chk.Fix = "Supply fresh pending entries within the attach window or raise attachStaleWindowDays in configuration."
		case spool.exists && spool.total > 0:
			chk.Status = DoctorStatusBroken
			chk.Summary = fmt.Sprintf("HEAD has no prompt log attached even though %d valid pending prompt entries are waiting in the spool; the hooks may not have run for this commit or the note write/attach failed (for example if the commit was created before the hooks were wired).", spool.total)
			chk.Fix = "If the hooks and git-notes configuration are wired, make a new ordinary commit (pending entries stay for the next commit) or re-run with `promptreceipts doctor --fix` if a hook/config repair is listed above."
		default:
			chk.Status = DoctorStatusWarn
			chk.Summary = "HEAD has no prompt log attached (no note and no trailer). Hooks and git-notes configuration are not the named cause here: capture found no new human prompts in the readable harness session locations for this repository (or no OpenCode/Copilot session data is visible here), and there is nothing in the pending spool."
			chk.Fix = "No configuration repair is needed for this cause: make the next commit after an OpenCode or Copilot prompt for this repository; see the capture check above for session locations, and configure promptreceipts.copilotideUserDataDir for a Remote-SSH/dev-container checkout if the VS Code user-data directory is not visible."
		}
	}
	return chk
}

func shortSHAForDoctor(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func doctorVisibilityCheck(base doctorBase) DoctorCheck {
	chk := DoctorCheck{ID: DoctorCheckVisibility, Title: "Repository visibility and public-repo acknowledgment"}
	timeout := effectiveVisibilityTimeout(base.eff)
	timeoutSource := config.SourceDefault
	if sv, ok := base.eff.ByKey[config.SettingVisibilityCheckTimeoutSeconds]; ok && sv.Source != "" {
		timeoutSource = sv.Source
	}
	visLabel := string(base.visibility)
	if base.visibility == VisibilityUnknown {
		visLabel = "unknown (treated as public)"
	}
	remoteLabel := base.remote
	if remoteLabel == "" {
		remoteLabel = "(none)"
	}
	expected := base.identity.DisplayName
	chk.Details = append(chk.Details, fmt.Sprintf("repository: %s (remote %s)", expected, remoteLabel))
	chk.Details = append(chk.Details, fmt.Sprintf("detectable visibility: %s (check timeout %ds, source: %s)", visLabel, int(timeout/time.Second), timeoutSource))
	ack := base.ack

	switch {
	case ack.configErr:
		chk.Status = DoctorStatusBroken
		chk.Summary = "Could not determine the public-repo acknowledgment state because .promptreceipts.json is not valid JSON."
		chk.Fix = "Fix the committed .promptreceipts.json (see the configuration check) and run `promptreceipts init` if the repository is public or visibility is unknown."
		return chk
	case ack.parseErr != nil:
		chk.Status = DoctorStatusBroken
		chk.Summary = "The committed publicRepoAcknowledgment is malformed; the public-repository lock will refuse init on a public or unknown-visibility repository."
		chk.Fix = fmt.Sprintf("Fix the publicRepoAcknowledgment object in .promptreceipts.json (acknowledged: true, repository, risk) or run `promptreceipts init --accept-public-repo %q` after removing it. `promptreceipts doctor --fix` never writes acknowledgment or committed config.", expected)
		return chk
	}

	if base.visibility != VisibilityPrivate {
		if ack.present && ack.ack != nil && ack.ack.Repository == expected {
			chk.Status = DoctorStatusOK
			chk.Summary = fmt.Sprintf("Repository visibility is %s, and a valid committed public-repo acknowledgment names %s.", visLabel, expected)
			chk.Details = append(chk.Details, fmt.Sprintf("public-repo acknowledgment: present and consistent for %s", expected))
			return chk
		}
		if ack.present && ack.ack != nil {
			chk.Status = DoctorStatusBroken
			chk.Summary = fmt.Sprintf("The committed public-repo acknowledgment names %q but this repository is %q, so it does not satisfy the public-repository lock (visibility %s).", ack.ack.Repository, expected, visLabel)
			chk.Fix = fmt.Sprintf("Run `promptreceipts init --accept-public-repo %q` to record the acknowledgment for this repository. `promptreceipts doctor --fix` never writes acknowledgment or committed config.", expected)
			chk.Details = append(chk.Details, fmt.Sprintf("public-repo acknowledgment: present for %q, expected %q", ack.ack.Repository, expected))
			return chk
		}
		chk.Status = DoctorStatusBroken
		chk.Summary = fmt.Sprintf("This repository is %s (%q) and has no committed public-repo acknowledgment; the public-repository lock will refuse init until acknowledged. Anyone who can read the repository can read the redacted prompts stored in its git notes.", visLabel, expected)
		chk.Fix = fmt.Sprintf("Run `promptreceipts init --accept-public-repo %q` to record the acknowledgment. `promptreceipts doctor --fix` never writes acknowledgment or committed config.", expected)
		chk.Details = append(chk.Details, "public-repo acknowledgment: not present")
		chk.Details = append(chk.Details, "risk: "+PublicRepoRiskStatement)
		return chk
	}

	switch {
	case !ack.present:
		chk.Status = DoctorStatusOK
		chk.Summary = fmt.Sprintf("Detectable private repository (%s); no public-repo acknowledgment is required.", expected)
		chk.Details = append(chk.Details, "public-repo acknowledgment: not present (not required while private)")
	case ack.ack != nil && ack.ack.Repository == expected:
		chk.Status = DoctorStatusOK
		chk.Summary = fmt.Sprintf("Detectable private repository (%s); a committed public-repo acknowledgment for this repository is present and consistent (not required while private, and it satisfies the lock if the repository becomes public).", expected)
		chk.Details = append(chk.Details, fmt.Sprintf("public-repo acknowledgment: present and consistent for %s", expected))
	default:
		oldName := ""
		if ack.ack != nil {
			oldName = ack.ack.Repository
		}
		chk.Status = DoctorStatusWarn
		chk.Summary = fmt.Sprintf("Detectable private repository (%s), but the committed public-repo acknowledgment names %q instead; no action is needed while private, but it will not satisfy the gate if the repository becomes public.", expected, oldName)
		chk.Fix = fmt.Sprintf("Refresh it with `promptreceipts init --accept-public-repo %q` if the repository could become public. `promptreceipts doctor --fix` never writes acknowledgment or committed config.", expected)
		chk.Details = append(chk.Details, fmt.Sprintf("public-repo acknowledgment: present for %q, expected %q", oldName, expected))
	}
	return chk
}
