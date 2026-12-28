// Package rulelayers loads the additive custom redaction layers (issue #14):
// the committed repository rules file, the pinned org rules cache and the
// local debugging env override. Built-in rules always run; layers only add
// rules. Warnings are value-free: they never include prompt text, rule
// patterns or credentials.
package rulelayers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/strictjson"
)

const (
	// OrgRulesCacheRulesName is the cached org rules file under the common
	// git dir's promptreceipts/ directory. Never committed or tracked.
	OrgRulesCacheRulesName = "org-rules.json"
	// OrgRulesCacheMetaName is the cache metadata file recording the pinned
	// pointer (source, path, commit, sha256) the cached rules came from.
	OrgRulesCacheMetaName = "org-rules.meta.json"
	// OrgPolicyCachePolicyName is the cached org policy file under the common
	// git dir's promptreceipts/ directory (shared by worktrees, not committed).
	OrgPolicyCachePolicyName = "org-policy.json"
	// OrgPolicyCacheMetaName records the pinned orgPolicy pointer the cached
	// policy came from.
	OrgPolicyCacheMetaName = "org-policy.meta.json"
)

// Fetch defaults/seams (package vars so tests can bound the timeout without
// waiting 30 seconds).
var (
	orgFetchTimeout   = 30 * time.Second
	orgFetchWaitDelay = 2 * time.Second
	orgGitExecutable  = "git"
	orgGitPrefixArgs  []string
)

// OrgRulesPointer is the committed include pointer under the top-level
// orgRules field of .promptreceipts.json.
type OrgRulesPointer struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Commit string `json:"commit"`
	SHA256 string `json:"sha256"`
}

// OrgPolicyPointer is the committed include pointer under the top-level
// orgPolicy field of .promptreceipts.json. It has the same pinned shape and
// validation rules as orgRules (no embedded credentials/userinfo, query or
// fragment).
type OrgPolicyPointer struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Commit string `json:"commit"`
	SHA256 string `json:"sha256"`
}

// OrgPolicyMeta is the cache metadata shape written next to org-policy.json.
type OrgPolicyMeta struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Commit string `json:"commit"`
	SHA256 string `json:"sha256"`
}

// OrgRulesMeta is the cache metadata shape written next to org-rules.json.
type OrgRulesMeta struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Commit string `json:"commit"`
	SHA256 string `json:"sha256"`
}

var (
	reFullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reSHA256Pin  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ParseOrgRulesPointer strictly parses and validates the committed orgRules
// pointer object. Errors are value-free: they never echo an embedded
// credential or the raw pointer value.
func ParseOrgRulesPointer(raw json.RawMessage) (*OrgRulesPointer, error) {
	p, err := parsePointerFields("orgRules", raw)
	if err != nil {
		return nil, err
	}
	return &OrgRulesPointer{Source: p.Source, Path: p.Path, Commit: p.Commit, SHA256: p.SHA256}, nil
}

// ParseOrgPolicyPointer strictly parses and validates the committed orgPolicy
// pointer object with the same rules as orgRules. Errors are value-free.
func ParseOrgPolicyPointer(raw json.RawMessage) (*OrgPolicyPointer, error) {
	p, err := parsePointerFields("orgPolicy", raw)
	if err != nil {
		return nil, err
	}
	return &OrgPolicyPointer{Source: p.Source, Path: p.Path, Commit: p.Commit, SHA256: p.SHA256}, nil
}

type pointerFields struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Commit string `json:"commit"`
	SHA256 string `json:"sha256"`
}

func parsePointerFields(field string, raw json.RawMessage) (pointerFields, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return pointerFields{}, fmt.Errorf("%s must be a JSON object with source, path, commit and sha256 strings", field)
	}
	var p pointerFields
	if err := strictjson.Decode(trimmed, &p); err != nil {
		return pointerFields{}, fmt.Errorf("%s is malformed: %v", field, err)
	}
	if err := validatePointerFields(field, p.Source, p.Path, p.Commit, p.SHA256); err != nil {
		return pointerFields{}, err
	}
	return p, nil
}

func validatePointerFields(field, source, path, commit, sha string) error {
	if source == "" {
		return fmt.Errorf("%s.source is required and must be non-empty", field)
	}
	if err := validateOrgSource(field, source); err != nil {
		return err
	}
	if err := validateOrgPath(field, path); err != nil {
		return err
	}
	if !reFullCommit.MatchString(commit) {
		return fmt.Errorf("%s.commit must be a full 40-character lowercase hex git commit SHA", field)
	}
	if !reSHA256Pin.MatchString(sha) {
		return fmt.Errorf("%s.sha256 must be sha256:<64 lowercase hex characters>", field)
	}
	return nil
}

// Validate checks all four required fields, the source credential rules, the
// repository-relative path shape, the full pinned commit SHA and the sha256
// digest format.
func (p OrgRulesPointer) Validate() error {
	return validatePointerFields("orgRules", p.Source, p.Path, p.Commit, p.SHA256)
}

// Validate checks the orgPolicy pointer with the same rules as orgRules.
func (p OrgPolicyPointer) Validate() error {
	return validatePointerFields("orgPolicy", p.Source, p.Path, p.Commit, p.SHA256)
}

func validateOrgSource(field, source string) error {
	if strings.TrimSpace(source) != source {
		return fmt.Errorf("%s.source must not have leading or trailing whitespace", field)
	}
	if strings.HasPrefix(source, "-") {
		return fmt.Errorf("%s.source must not start with '-'", field)
	}
	for _, r := range source {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("%s.source must not contain whitespace or control characters", field)
		}
	}
	// Query strings and fragments are rejected outright: source is committed
	// config and printed in init/warning banners, so credential-like query
	// parameters or fragment tokens must never be embedded in it.
	if strings.ContainsAny(source, "?#") {
		return fmt.Errorf("%s.source must not include a query string or fragment (never embed credentials in source)", field)
	}
	// Reject git remote-helper syntax (ext::, fd::, ...) so a committed
	// pointer can never cause local command execution through git helpers.
	if strings.Contains(source, "::") {
		return fmt.Errorf("%s.source must be an http(s), ssh, git, file URL or local path, not a git remote-helper specification", field)
	}
	if strings.Contains(source, "://") {
		u, err := url.Parse(source)
		if err != nil || u.Scheme == "" {
			return fmt.Errorf("%s.source is not a valid URL", field)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "ssh", "git":
			if u.Host == "" {
				return fmt.Errorf("%s.source URL must include a host", field)
			}
		case "file":
			// local file URL; empty host allowed.
		default:
			return fmt.Errorf("%s.source URL scheme is not allowed (use http, https, ssh, git or file)", field)
		}
		if u.User != nil {
			// Allow only the conventional passwordless SSH username "git";
			// reject user:pass@ and token-only userinfo so credentials are
			// never committed in config.
			_, hasPassword := u.User.Password()
			if strings.EqualFold(u.Scheme, "ssh") && !hasPassword && u.User.Username() == "git" {
				return nil
			}
			return fmt.Errorf("%s.source must not embed credentials or userinfo; use the git credential helper, SSH (git@host:path/ssh://git@host/...) or CI GIT_ASKPASS instead", field)
		}
		return nil
	}
	// SCP-like git@host:path form is allowed for SSH; any other userinfo form
	// (user:pass@, token@) is rejected.
	if at := strings.Index(source, "@"); at >= 0 {
		user := source[:at]
		rest := source[at+1:]
		if user == "git" && strings.ContainsAny(rest, ":") && !strings.ContainsAny(user, "/\\:") && !strings.HasPrefix(rest, ":") {
			return nil
		}
		return fmt.Errorf("%s.source must not embed credentials or userinfo; use the git credential helper, SSH (git@host:path/ssh://git@host/...) or CI GIT_ASKPASS instead", field)
	}
	return nil
}

func validateOrgPath(field, p string) error {
	if p == "" {
		return fmt.Errorf("%s.path is required and must be non-empty", field)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return fmt.Errorf("%s.path must be repository-relative, not absolute", field)
	}
	if strings.ContainsAny(p, "\\:") {
		return fmt.Errorf("%s.path must use forward slashes and must not contain ':' or backslashes", field)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s.path must not contain control characters", field)
		}
	}
	if strings.HasSuffix(p, "/") {
		return fmt.Errorf("%s.path must name a file, not a directory", field)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%s.path must be a clean repository-relative path without empty, '.' or '..' segments", field)
		}
	}
	return nil
}

// CachePaths returns the deterministic per-clone org rules cache paths under
// the repository common git dir so linked worktrees share the cache.
func CachePaths(commonGitDir string) (rulesPath, metaPath string) {
	dir := filepath.Join(commonGitDir, "promptreceipts")
	return filepath.Join(dir, OrgRulesCacheRulesName), filepath.Join(dir, OrgRulesCacheMetaName)
}

// Cache reason categories (value-free, safe to print in warnings).
const (
	OrgCacheReasonMissing      = "cached org rules are missing (run promptreceipts init)"
	OrgCacheReasonMetaInvalid  = "cached org rules metadata is invalid (run promptreceipts init)"
	OrgCacheReasonStale        = "cached org rules do not match the committed orgRules pointer (stale pin; run promptreceipts init)"
	OrgCacheReasonDigest       = "cached org rules content digest does not match the pinned sha256 (run promptreceipts init)"
	OrgCacheReasonInvalidRules = "cached org rules file is not a valid rules file (run promptreceipts init)"
)

// OrgCacheWriteReason is the fixed, value-free reason category reported for
// any org rules cache filesystem write failure. Raw OS/path error text is
// never included in warnings or init output.
const OrgCacheWriteReason = "could not write org rules cache (filesystem error; check permissions and re-run promptreceipts init)"

// ErrOrgCacheWrite normalizes all cache-write filesystem failures.
var ErrOrgCacheWrite = errors.New(OrgCacheWriteReason)

// OrgNotInForce renders the unmistakable runtime/init warning banner. It names
// only source, path, commit and a reason category — never the rules content,
// patterns or credentials.
func OrgNotInForce(pointer OrgRulesPointer, reason string) string {
	return fmt.Sprintf("ORG REDACTION RULES ARE NOT IN FORCE: org rules source %q path %q commit %s: %s", pointer.Source, pointer.Path, pointer.Commit, reason)
}

// OrgPointerNotInForce renders the banner when the committed orgRules pointer
// itself is malformed (the error is value-free).
func OrgPointerNotInForce(err error) string {
	return fmt.Sprintf("ORG REDACTION RULES ARE NOT IN FORCE: .promptreceipts.json orgRules pointer is malformed (%v); fix the committed config and re-run promptreceipts init", err)
}

// OrgConfigUnreadableNotInForce renders the banner when .promptreceipts.json
// exists but cannot be read or parsed, so the org layer configuration is
// unknown.
func OrgConfigUnreadableNotInForce() string {
	return "ORG REDACTION RULES ARE NOT IN FORCE: .promptreceipts.json could not be read or parsed as JSON, so the org rules configuration is unknown"
}

// CheckOrgCache reads and validates the cached org rules against the pointer.
// It returns the cached bytes, the compiled rule set and an empty reason on
// success; otherwise reason is a value-free failure category and the cache is
// refused (ignored, never treated as in force).
func CheckOrgCache(pointer OrgRulesPointer, commonGitDir string) ([]byte, *redaction.RuleSet, string) {
	rulesPath, metaPath := CachePaths(commonGitDir)
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, nil, OrgCacheReasonMissing
	}
	rulesBytes, err := os.ReadFile(rulesPath)
	if err != nil {
		return nil, nil, OrgCacheReasonMissing
	}
	meta, err := parseOrgMeta(metaBytes)
	if err != nil {
		return nil, nil, OrgCacheReasonMetaInvalid
	}
	if meta.Source != pointer.Source || meta.Path != pointer.Path || meta.Commit != pointer.Commit || meta.SHA256 != pointer.SHA256 {
		return nil, nil, OrgCacheReasonStale
	}
	sum := sha256.Sum256(rulesBytes)
	if "sha256:"+hex.EncodeToString(sum[:]) != pointer.SHA256 {
		return nil, nil, OrgCacheReasonDigest
	}
	set, err := redaction.ParseRulesBytes(rulesBytes)
	if err != nil {
		return nil, nil, OrgCacheReasonInvalidRules
	}
	return rulesBytes, set, ""
}

func parseOrgMeta(data []byte) (OrgRulesMeta, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return OrgRulesMeta{}, errors.New("metadata is not a JSON object")
	}
	var meta OrgRulesMeta
	if err := strictjson.Decode(trimmed, &meta); err != nil {
		return OrgRulesMeta{}, err
	}
	if meta.Source == "" || meta.Path == "" || meta.Commit == "" || meta.SHA256 == "" {
		return OrgRulesMeta{}, errors.New("metadata is missing required fields")
	}
	return meta, nil
}

// WriteOrgCache atomically writes the org rules cache and its metadata under
// the common git dir (0o600, not committed/tracked).
func WriteOrgCache(commonGitDir string, pointer OrgRulesPointer, rulesBytes []byte) error {
	if err := pointer.Validate(); err != nil {
		return err
	}
	if _, _, reason := verifyCacheBytes(pointer, rulesBytes); reason != "" {
		return errors.New(reason)
	}
	rulesPath, metaPath := CachePaths(commonGitDir)
	meta := OrgRulesMeta{
		Source: pointer.Source,
		Path:   pointer.Path,
		Commit: pointer.Commit,
		SHA256: pointer.SHA256,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return ErrOrgCacheWrite
	}
	metaBytes = append(metaBytes, '\n')
	if err := writeFileAtomic(rulesPath, rulesBytes, 0o600); err != nil {
		return ErrOrgCacheWrite
	}
	if err := writeFileAtomic(metaPath, metaBytes, 0o600); err != nil {
		// Metadata is the validity marker; never leave rules without matching
		// metadata on a failed write.
		_ = os.Remove(rulesPath)
		_ = os.Remove(metaPath)
		return ErrOrgCacheWrite
	}
	return nil
}

func verifyCacheBytes(pointer OrgRulesPointer, rulesBytes []byte) ([]byte, *redaction.RuleSet, string) {
	sum := sha256.Sum256(rulesBytes)
	if "sha256:"+hex.EncodeToString(sum[:]) != pointer.SHA256 {
		return nil, nil, OrgCacheReasonDigest
	}
	set, err := redaction.ParseRulesBytes(rulesBytes)
	if err != nil {
		return nil, nil, OrgCacheReasonInvalidRules
	}
	return rulesBytes, set, ""
}

// RemoveOrgCache deletes cached org rules and metadata if present.
func RemoveOrgCache(commonGitDir string) {
	rulesPath, metaPath := CachePaths(commonGitDir)
	_ = os.Remove(rulesPath)
	_ = os.Remove(metaPath)
}

// PolicyCachePaths returns the deterministic per-clone org policy cache paths
// under the common git dir, beside the org-rules cache (shared by worktrees,
// never committed or tracked).
func PolicyCachePaths(commonGitDir string) (policyPath, metaPath string) {
	dir := filepath.Join(commonGitDir, "promptreceipts")
	return filepath.Join(dir, OrgPolicyCachePolicyName), filepath.Join(dir, OrgPolicyCacheMetaName)
}

// Org policy cache reason categories (value-free, safe to print in warnings).
const (
	OrgPolicyCacheReasonMissing     = "cached org policy is missing (run promptreceipts init)"
	OrgPolicyCacheReasonMetaInvalid = "cached org policy metadata is invalid (run promptreceipts init)"
	OrgPolicyCacheReasonStale       = "cached org policy does not match the committed orgPolicy pointer (stale pin; run promptreceipts init)"
	OrgPolicyCacheReasonDigest      = "cached org policy content digest does not match the pinned sha256 (run promptreceipts init)"
)

// OrgPolicyWriteReason is the fixed value-free reason category for any org
// policy cache filesystem write failure.
const OrgPolicyWriteReason = "could not write org policy cache (filesystem error; check permissions and re-run promptreceipts init)"

// ErrOrgPolicyWrite normalizes all policy cache-write filesystem failures.
var ErrOrgPolicyWrite = errors.New(OrgPolicyWriteReason)

// OrgPolicyNotInForce renders the unmistakable runtime/init warning banner. It
// names only source, path, commit and a value-free reason category.
func OrgPolicyNotInForce(pointer OrgPolicyPointer, reason string) string {
	return fmt.Sprintf("ORG POLICY IS NOT IN FORCE: org policy source %q path %q commit %s: %s", pointer.Source, pointer.Path, pointer.Commit, reason)
}

// OrgPolicyPointerNotInForce renders the banner when the committed orgPolicy
// pointer itself is malformed (the error is value-free).
func OrgPolicyPointerNotInForce(err error) string {
	return fmt.Sprintf("ORG POLICY IS NOT IN FORCE: .promptreceipts.json orgPolicy pointer is malformed (%v); fix the committed config and re-run promptreceipts init", err)
}

// OrgPolicyConfigUnreadableNotInForce renders the banner when
// .promptreceipts.json exists but cannot be read or parsed, so the org policy
// configuration is unknown.
func OrgPolicyConfigUnreadableNotInForce() string {
	return "ORG POLICY IS NOT IN FORCE: .promptreceipts.json could not be read or parsed as JSON, so the org policy configuration is unknown"
}

// CheckOrgPolicyCache reads and verifies the cached org policy bytes against
// the pinned committed pointer. It returns the cached bytes and an empty
// reason on success; otherwise reason is a value-free failure category and the
// cache is refused (never treated as in force). Policy document validation is
// performed by the config package on the returned bytes.
func CheckOrgPolicyCache(pointer OrgPolicyPointer, commonGitDir string) ([]byte, string) {
	policyPath, metaPath := PolicyCachePaths(commonGitDir)
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, OrgPolicyCacheReasonMissing
	}
	policyBytes, err := os.ReadFile(policyPath)
	if err != nil {
		return nil, OrgPolicyCacheReasonMissing
	}
	meta, err := parseOrgPolicyMeta(metaBytes)
	if err != nil {
		return nil, OrgPolicyCacheReasonMetaInvalid
	}
	if meta.Source != pointer.Source || meta.Path != pointer.Path || meta.Commit != pointer.Commit || meta.SHA256 != pointer.SHA256 {
		return nil, OrgPolicyCacheReasonStale
	}
	sum := sha256.Sum256(policyBytes)
	if "sha256:"+hex.EncodeToString(sum[:]) != pointer.SHA256 {
		return nil, OrgPolicyCacheReasonDigest
	}
	return policyBytes, ""
}

func parseOrgPolicyMeta(data []byte) (OrgPolicyMeta, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return OrgPolicyMeta{}, errors.New("metadata is not a JSON object")
	}
	var meta OrgPolicyMeta
	if err := strictjson.Decode(trimmed, &meta); err != nil {
		return OrgPolicyMeta{}, err
	}
	if meta.Source == "" || meta.Path == "" || meta.Commit == "" || meta.SHA256 == "" {
		return OrgPolicyMeta{}, errors.New("metadata is missing required fields")
	}
	return meta, nil
}

// WriteOrgPolicyCache atomically writes the org policy cache and its metadata
// under the common git dir (0o600, not committed/tracked). Callers validate
// the policy document before writing.
func WriteOrgPolicyCache(commonGitDir string, pointer OrgPolicyPointer, policyBytes []byte) error {
	if err := pointer.Validate(); err != nil {
		return err
	}
	sum := sha256.Sum256(policyBytes)
	if "sha256:"+hex.EncodeToString(sum[:]) != pointer.SHA256 {
		return ErrOrgPolicyWrite
	}
	policyPath, metaPath := PolicyCachePaths(commonGitDir)
	meta := OrgPolicyMeta{
		Source: pointer.Source,
		Path:   pointer.Path,
		Commit: pointer.Commit,
		SHA256: pointer.SHA256,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return ErrOrgPolicyWrite
	}
	metaBytes = append(metaBytes, '\n')
	if err := writeFileAtomic(policyPath, policyBytes, 0o600); err != nil {
		return ErrOrgPolicyWrite
	}
	if err := writeFileAtomic(metaPath, metaBytes, 0o600); err != nil {
		_ = os.Remove(policyPath)
		_ = os.Remove(metaPath)
		return ErrOrgPolicyWrite
	}
	return nil
}

// RemoveOrgPolicyCache deletes cached org policy and metadata if present.
func RemoveOrgPolicyCache(commonGitDir string) {
	policyPath, metaPath := PolicyCachePaths(commonGitDir)
	_ = os.Remove(policyPath)
	_ = os.Remove(metaPath)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ErrOrgCacheWrite
	}
	tmp, err := os.CreateTemp(dir, ".promptreceipts-org-rules-*")
	if err != nil {
		return ErrOrgCacheWrite
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return ErrOrgCacheWrite
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return ErrOrgCacheWrite
	}
	if err := tmp.Close(); err != nil {
		return ErrOrgCacheWrite
	}
	if err := os.Rename(tmpName, path); err != nil {
		return ErrOrgCacheWrite
	}
	return nil
}

// OrgFetchError carries a value-free failure reason for org rules fetching.
type OrgFetchError struct {
	Reason string
}

func (e *OrgFetchError) Error() string { return e.Reason }

// FetchOrgRules fetches the pinned org rules file from the configured source
// using the local git executable and the credentials already configured in
// the user's environment/git config (no shell, bounded timeout, interactive
// prompts disabled). It verifies the pinned commit exists, reads the exact
// blob bytes at <commit>:<path> and verifies the sha256 digest. It never logs
// credentials or raw git stderr.
func FetchOrgRules(pointer OrgRulesPointer) ([]byte, error) {
	return FetchOrgRulesWithTimeout(pointer, 0)
}

// FetchOrgRulesWithTimeout is FetchOrgRules with an explicit fetch timeout
// (from orgRulesFetchTimeoutSeconds; 0 keeps the package default for tests).
func FetchOrgRulesWithTimeout(pointer OrgRulesPointer, timeout time.Duration) ([]byte, error) {
	if err := pointer.Validate(); err != nil {
		return nil, err
	}
	return fetchPinnedOrgBlob("org rules", "rules file", pointer.Source, pointer.Path, pointer.Commit, pointer.SHA256, timeout)
}

// FetchOrgPolicyWithTimeout fetches the pinned org policy file with the same
// bounded local-git pin/verify mechanics as FetchOrgRules. Init-only: commit
// hooks only read the per-clone cache.
func FetchOrgPolicyWithTimeout(pointer OrgPolicyPointer, timeout time.Duration) ([]byte, error) {
	if err := pointer.Validate(); err != nil {
		return nil, err
	}
	return fetchPinnedOrgBlob("org policy", "policy file", pointer.Source, pointer.Path, pointer.Commit, pointer.SHA256, timeout)
}

// fetchPinnedOrgBlob fetches a pinned file at <commit>:<path> from source into
// a temporary repository, verifies the pinned commit and sha256 digest, and
// returns the exact bytes. It never logs credentials or raw git stderr.
func fetchPinnedOrgBlob(kind, fileLabel, source, path, commit, sha string, timeout time.Duration) ([]byte, error) {
	effectiveTimeout := timeout
	if effectiveTimeout <= 0 {
		effectiveTimeout = orgFetchTimeout
	}
	tmp, err := os.MkdirTemp("", "promptreceipts-org-fetch-*")
	if err != nil {
		return nil, &OrgFetchError{Reason: fmt.Sprintf("could not create a temporary directory for the %s fetch", kind)}
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	ctx, cancel := context.WithTimeout(context.Background(), effectiveTimeout)
	defer cancel()

	run := func(args ...string) ([]byte, error) {
		allArgs := make([]string, 0, len(orgGitPrefixArgs)+len(args))
		allArgs = append(allArgs, orgGitPrefixArgs...)
		allArgs = append(allArgs, args...)
		cmd := exec.CommandContext(ctx, orgGitExecutable, allArgs...)
		cmd.Dir = tmp
		// Bound how long Wait waits on stdout/stderr pipes still held by
		// killed git child processes (for example git-remote-https helpers).
		cmd.WaitDelay = orgFetchWaitDelay
		env := make([]string, 0, len(os.Environ())+1)
		for _, kv := range os.Environ() {
			key := kv
			if idx := strings.Index(kv, "="); idx >= 0 {
				key = kv[:idx]
			}
			if strings.EqualFold(key, "GIT_TERMINAL_PROMPT") {
				continue
			}
			env = append(env, kv)
		}
		cmd.Env = append(env, "GIT_TERMINAL_PROMPT=0")
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if err != nil && ctx.Err() != nil {
			return nil, &OrgFetchError{Reason: fmt.Sprintf("git command timed out after %s", effectiveTimeout)}
		}
		if err != nil {
			return nil, &OrgFetchError{Reason: "git command failed"}
		}
		return stdout.Bytes(), nil
	}

	if _, err := run("init", "-q"); err != nil {
		return nil, &OrgFetchError{Reason: "could not initialise temporary git repository"}
	}
	// Fetch all heads and tags into the private temp repo; the pinned commit
	// must be reachable from a branch or tag, so arbitrary unreachable objects
	// are not accepted. Credentials come from the user's existing git config,
	// credential helper, SSH agent or CI GIT_ASKPASS/token environment.
	if _, err := run("fetch", "--quiet", "--no-tags", source,
		"+refs/heads/*:refs/remotes/orgfetch/*",
		"+refs/tags/*:refs/tags/*",
	); err != nil {
		reason := "download failed (git fetch failed; check network access and git credentials for the source)"
		if strings.Contains(err.Error(), "timed out") {
			reason = fmt.Sprintf("download failed (git fetch timed out after %s; check network access and git credentials for the source)", effectiveTimeout)
		}
		return nil, &OrgFetchError{Reason: reason}
	}
	if _, err := run("cat-file", "-e", commit+"^{commit}"); err != nil {
		return nil, &OrgFetchError{Reason: "pinned commit is not available in the fetched repository"}
	}
	blob, err := run("cat-file", "blob", commit+":"+path)
	if err != nil {
		return nil, &OrgFetchError{Reason: fileLabel + " path was not found as a file at the pinned commit"}
	}
	sum := sha256.Sum256(blob)
	if "sha256:"+hex.EncodeToString(sum[:]) != sha {
		return nil, &OrgFetchError{Reason: "content digest does not match the pinned sha256 (stale pin or changed content)"}
	}
	return blob, nil
}
