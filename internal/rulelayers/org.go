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
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("orgRules must be a JSON object with source, path, commit and sha256 strings")
	}
	var p OrgRulesPointer
	if err := strictjson.Decode(trimmed, &p); err != nil {
		return nil, fmt.Errorf("orgRules is malformed: %v", err)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// Validate checks all four required fields, the source credential rules, the
// repository-relative path shape, the full pinned commit SHA and the sha256
// digest format.
func (p OrgRulesPointer) Validate() error {
	if p.Source == "" {
		return errors.New("orgRules.source is required and must be non-empty")
	}
	if err := validateOrgSource(p.Source); err != nil {
		return err
	}
	if err := validateOrgPath(p.Path); err != nil {
		return err
	}
	if !reFullCommit.MatchString(p.Commit) {
		return errors.New("orgRules.commit must be a full 40-character lowercase hex git commit SHA")
	}
	if !reSHA256Pin.MatchString(p.SHA256) {
		return errors.New("orgRules.sha256 must be sha256:<64 lowercase hex characters>")
	}
	return nil
}

func validateOrgSource(source string) error {
	if strings.TrimSpace(source) != source {
		return errors.New("orgRules.source must not have leading or trailing whitespace")
	}
	if strings.HasPrefix(source, "-") {
		return errors.New("orgRules.source must not start with '-'")
	}
	for _, r := range source {
		if r <= 0x20 || r == 0x7f {
			return errors.New("orgRules.source must not contain whitespace or control characters")
		}
	}
	// Query strings and fragments are rejected outright: source is committed
	// config and printed in init/warning banners, so credential-like query
	// parameters or fragment tokens must never be embedded in it.
	if strings.ContainsAny(source, "?#") {
		return errors.New("orgRules.source must not include a query string or fragment (never embed credentials in source)")
	}
	// Reject git remote-helper syntax (ext::, fd::, ...) so a committed
	// pointer can never cause local command execution through git helpers.
	if strings.Contains(source, "::") {
		return errors.New("orgRules.source must be an http(s), ssh, git, file URL or local path, not a git remote-helper specification")
	}
	if strings.Contains(source, "://") {
		u, err := url.Parse(source)
		if err != nil || u.Scheme == "" {
			return errors.New("orgRules.source is not a valid URL")
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "ssh", "git":
			if u.Host == "" {
				return errors.New("orgRules.source URL must include a host")
			}
		case "file":
			// local file URL; empty host allowed.
		default:
			return errors.New("orgRules.source URL scheme is not allowed (use http, https, ssh, git or file)")
		}
		if u.User != nil {
			// Allow only the conventional passwordless SSH username "git";
			// reject user:pass@ and token-only userinfo so credentials are
			// never committed in config.
			_, hasPassword := u.User.Password()
			if strings.EqualFold(u.Scheme, "ssh") && !hasPassword && u.User.Username() == "git" {
				return nil
			}
			return errors.New("orgRules.source must not embed credentials or userinfo; use the git credential helper, SSH (git@host:path/ssh://git@host/...) or CI GIT_ASKPASS instead")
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
		return errors.New("orgRules.source must not embed credentials or userinfo; use the git credential helper, SSH (git@host:path/ssh://git@host/...) or CI GIT_ASKPASS instead")
	}
	return nil
}

func validateOrgPath(p string) error {
	if p == "" {
		return errors.New("orgRules.path is required and must be non-empty")
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") {
		return errors.New("orgRules.path must be repository-relative, not absolute")
	}
	if strings.ContainsAny(p, "\\:") {
		return errors.New("orgRules.path must use forward slashes and must not contain ':' or backslashes")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return errors.New("orgRules.path must not contain control characters")
		}
	}
	if strings.HasSuffix(p, "/") {
		return errors.New("orgRules.path must name a file, not a directory")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return errors.New("orgRules.path must be a clean repository-relative path without empty, '.' or '..' segments")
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
	if err := pointer.Validate(); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "promptreceipts-org-rules-*")
	if err != nil {
		return nil, &OrgFetchError{Reason: "could not create a temporary directory for the org rules fetch"}
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	ctx, cancel := context.WithTimeout(context.Background(), orgFetchTimeout)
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
			return nil, &OrgFetchError{Reason: fmt.Sprintf("git command timed out after %s", orgFetchTimeout)}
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
	if _, err := run("fetch", "--quiet", "--no-tags", pointer.Source,
		"+refs/heads/*:refs/remotes/orgrules/*",
		"+refs/tags/*:refs/tags/*",
	); err != nil {
		reason := "download failed (git fetch failed; check network access and git credentials for the source)"
		if strings.Contains(err.Error(), "timed out") {
			reason = fmt.Sprintf("download failed (git fetch timed out after %s; check network access and git credentials for the source)", orgFetchTimeout)
		}
		return nil, &OrgFetchError{Reason: reason}
	}
	if _, err := run("cat-file", "-e", pointer.Commit+"^{commit}"); err != nil {
		return nil, &OrgFetchError{Reason: "pinned commit is not available in the fetched repository"}
	}
	blob, err := run("cat-file", "blob", pointer.Commit+":"+pointer.Path)
	if err != nil {
		return nil, &OrgFetchError{Reason: "rules file path was not found as a file at the pinned commit"}
	}
	sum := sha256.Sum256(blob)
	if "sha256:"+hex.EncodeToString(sum[:]) != pointer.SHA256 {
		return nil, &OrgFetchError{Reason: "content digest does not match the pinned sha256 (stale pin or changed content)"}
	}
	return blob, nil
}
