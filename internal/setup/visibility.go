package setup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/config"
)

// Visibility is the best-effort result of checking whether the repository is
// publicly readable. Anything other than a definitive API answer is Unknown,
// and Unknown is treated exactly like Public by the init gate.
type Visibility string

const (
	VisibilityPublic  Visibility = "public"
	VisibilityPrivate Visibility = "private"
	VisibilityUnknown Visibility = "unknown"
)

// PublicRepoRiskStatement is the fixed plain-language risk recorded in
// committed config when the public-repository lock is acknowledged (and shown
// when init refuses to proceed without the typed acknowledgment).
const PublicRepoRiskStatement = "This is a public repository (or its visibility could not be determined): anyone who can read this repository can read the redacted prompts stored in its git notes. Redaction reduces the risk of leaking secrets, but it does not eliminate it."

func defaultVisibilityTimeout() time.Duration {
	return time.Duration(config.DefaultInt(config.SettingVisibilityCheckTimeoutSeconds)) * time.Second
}

// RemoteIdentity is the forge identity parsed from the selected git remote.
// Forge is empty when the remote URL is absent or not a supported forge; the
// DisplayName then falls back to the repository directory basename.
type RemoteIdentity struct {
	Forge        string // "github", "azuredevops", or ""
	Organization string // GitHub owner, or Azure DevOps organization
	Project      string // Azure DevOps project (empty for GitHub)
	Repository   string // GitHub or Azure DevOps repository name
	DisplayName  string // owner/repo, project/repo, or fallback basename
}

var githubSegmentRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func fallbackDisplayName(root string) string {
	base := strings.TrimSpace(filepath.Base(filepath.Clean(root)))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "repository"
	}
	return base
}

func validGitHubSegment(segment string) bool {
	return segment != "" && segment != "." && segment != ".." && githubSegmentRE.MatchString(segment)
}

func stripGitSuffix(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".git") {
		return name[:len(name)-4]
	}
	return name
}

func validADOSegment(segment string) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	return !strings.ContainsAny(segment, `/\`+"\x00")
}

func splitURLPath(rawPath string) []string {
	trimmed := strings.Trim(rawPath, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func unescapeSegments(segments []string) ([]string, bool) {
	out := make([]string, len(segments))
	for i, segment := range segments {
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return nil, false
		}
		out[i] = decoded
	}
	return out, true
}

// parseSCPRemote parses a scp-like git remote such as
// git@github.com:owner/repo.git. Local Windows paths like C:/repo do not carry
// a user@host prefix and are intentionally not treated as scp-style remotes.
func parseSCPRemote(raw string) (host, path string, ok bool) {
	if strings.Contains(raw, "://") {
		return "", "", false
	}
	at := strings.Index(raw, "@")
	if at <= 0 {
		return "", "", false
	}
	rest := raw[at+1:]
	colon := strings.Index(rest, ":")
	if colon <= 0 {
		return "", "", false
	}
	host = rest[:colon]
	path = rest[colon+1:]
	if host == "" || path == "" || strings.ContainsAny(host, `/\`) {
		return "", "", false
	}
	return host, path, true
}

// parseRemoteIdentity parses the selected remote URL into a forge identity.
// Recognised GitHub and Azure DevOps HTTPS/SSH remotes yield their owner/repo
// or project/repo display name; everything else (including no remote, local
// paths, malformed URLs and unrecognised hosts) yields the fallback basename
// with an empty Forge, which is later treated as unknown visibility.
func parseRemoteIdentity(rawURL, repoRoot string) RemoteIdentity {
	fallback := RemoteIdentity{DisplayName: fallbackDisplayName(repoRoot)}
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return fallback
	}

	var host string
	var segments []string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return fallback
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "https" && scheme != "http" && scheme != "ssh" {
			return fallback
		}
		host = strings.ToLower(u.Hostname())
		decoded, ok := unescapeSegments(splitURLPath(u.Path))
		if !ok {
			return fallback
		}
		segments = decoded
	} else {
		scpHost, scpPath, ok := parseSCPRemote(raw)
		if !ok {
			return fallback
		}
		host = strings.ToLower(scpHost)
		segments = splitURLPath(scpPath)
	}
	if host == "" || len(segments) == 0 {
		return fallback
	}

	switch {
	case host == "github.com":
		if len(segments) != 2 {
			return fallback
		}
		owner := segments[0]
		repo := stripGitSuffix(segments[1])
		if !validGitHubSegment(owner) || !validGitHubSegment(repo) {
			return fallback
		}
		return RemoteIdentity{
			Forge:        "github",
			Organization: owner,
			Repository:   repo,
			DisplayName:  owner + "/" + repo,
		}
	case host == "dev.azure.com":
		return parseAzureDevOpsNew(segments, fallback)
	case host == "ssh.dev.azure.com":
		return parseAzureDevOpsSSH(segments, fallback)
	case host == "vs-ssh.visualstudio.com":
		return parseAzureDevOpsSSH(segments, fallback)
	case strings.HasSuffix(host, ".visualstudio.com"):
		org := strings.TrimSuffix(host, ".visualstudio.com")
		if org == "" || strings.Contains(org, ".") || !validADOSegment(org) {
			return fallback
		}
		return parseAzureDevOpsLegacyHTTPS(org, segments, fallback)
	default:
		return fallback
	}
}

func parseAzureDevOpsNew(segments []string, fallback RemoteIdentity) RemoteIdentity {
	// https://dev.azure.com/{org}/{project}/_git/{repo}
	if len(segments) != 4 || !strings.EqualFold(segments[2], "_git") {
		return fallback
	}
	org := segments[0]
	project := segments[1]
	repo := stripGitSuffix(segments[3])
	if !validADOSegment(org) || !validADOSegment(project) || !validADOSegment(repo) {
		return fallback
	}
	return RemoteIdentity{
		Forge:        "azuredevops",
		Organization: org,
		Project:      project,
		Repository:   repo,
		DisplayName:  project + "/" + repo,
	}
}

func parseAzureDevOpsLegacyHTTPS(org string, segments []string, fallback RemoteIdentity) RemoteIdentity {
	// https://{org}.visualstudio.com[/DefaultCollection]/{project}/_git/{repo}
	if len(segments) == 4 && strings.EqualFold(segments[0], "DefaultCollection") {
		segments = segments[1:]
	}
	if len(segments) != 3 || !strings.EqualFold(segments[1], "_git") {
		return fallback
	}
	project := segments[0]
	repo := stripGitSuffix(segments[2])
	if !validADOSegment(project) || !validADOSegment(repo) {
		return fallback
	}
	return RemoteIdentity{
		Forge:        "azuredevops",
		Organization: org,
		Project:      project,
		Repository:   repo,
		DisplayName:  project + "/" + repo,
	}
}

func parseAzureDevOpsSSH(segments []string, fallback RemoteIdentity) RemoteIdentity {
	// git@ssh.dev.azure.com:v3/{org}/{project}/{repo}
	// org@vs-ssh.visualstudio.com:v3/{org}/{project}/{repo}
	if len(segments) != 4 || !strings.EqualFold(segments[0], "v3") {
		return fallback
	}
	org := segments[1]
	project := segments[2]
	repo := stripGitSuffix(segments[3])
	if !validADOSegment(org) || !validADOSegment(project) || !validADOSegment(repo) {
		return fallback
	}
	return RemoteIdentity{
		Forge:        "azuredevops",
		Organization: org,
		Project:      project,
		Repository:   repo,
		DisplayName:  project + "/" + repo,
	}
}

// visibilityAPI performs the best-effort forge API query. Endpoints, client
// and token lookup are injectable for package tests; production uses the
// public GitHub/Azure DevOps APIs with a short timeout and optional standard
// environment tokens. There is deliberately no environment variable that
// bypasses the gate.
type visibilityAPI struct {
	client     *http.Client
	githubBase string
	azureBase  string
	getenv     func(string) string
	timeout    time.Duration
}

func defaultVisibilityAPI(timeouts ...time.Duration) visibilityAPI {
	timeout := defaultVisibilityTimeout()
	if len(timeouts) > 0 && timeouts[0] > 0 {
		timeout = timeouts[0]
	}
	return visibilityAPI{
		client:     &http.Client{Timeout: timeout},
		githubBase: "https://api.github.com",
		azureBase:  "https://dev.azure.com",
		getenv:     os.Getenv,
		timeout:    timeout,
	}
}

func firstEnv(getenv func(string) string, keys ...string) string {
	if getenv == nil {
		return ""
	}
	for _, key := range keys {
		if value := strings.TrimSpace(getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func (a visibilityAPI) resolve(ctx context.Context, identity RemoteIdentity) Visibility {
	switch identity.Forge {
	case "github":
		return a.resolveGitHub(ctx, identity)
	case "azuredevops":
		return a.resolveAzureDevOps(ctx, identity)
	default:
		return VisibilityUnknown
	}
}

func (a visibilityAPI) httpClient() *http.Client {
	if a.client != nil {
		return a.client
	}
	timeout := a.timeout
	if timeout <= 0 {
		timeout = defaultVisibilityTimeout()
	}
	return &http.Client{Timeout: timeout}
}

func (a visibilityAPI) resolveGitHub(ctx context.Context, identity RemoteIdentity) Visibility {
	if !validGitHubSegment(identity.Organization) || !validGitHubSegment(identity.Repository) {
		return VisibilityUnknown
	}
	base := strings.TrimRight(a.githubBase, "/")
	if base == "" {
		return VisibilityUnknown
	}
	endpoint := base + "/repos/" + url.PathEscape(identity.Organization) + "/" + url.PathEscape(identity.Repository)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return VisibilityUnknown
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "promptreceipts")
	if token := firstEnv(a.getenv, "GITHUB_TOKEN", "GH_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return VisibilityUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return VisibilityUnknown
	}
	var payload struct {
		Private    *bool  `json:"private"`
		Visibility string `json:"visibility"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return VisibilityUnknown
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return VisibilityUnknown
	}
	switch strings.ToLower(payload.Visibility) {
	case "public":
		if payload.Private != nil && *payload.Private {
			return VisibilityUnknown
		}
		return VisibilityPublic
	case "private":
		if payload.Private != nil && !*payload.Private {
			return VisibilityUnknown
		}
		return VisibilityPrivate
	case "internal":
		return VisibilityUnknown
	case "":
		if payload.Private == nil {
			return VisibilityUnknown
		}
		if *payload.Private {
			return VisibilityPrivate
		}
		return VisibilityPublic
	default:
		return VisibilityUnknown
	}
}

func (a visibilityAPI) resolveAzureDevOps(ctx context.Context, identity RemoteIdentity) Visibility {
	if !validADOSegment(identity.Organization) || !validADOSegment(identity.Project) {
		return VisibilityUnknown
	}
	base := strings.TrimRight(a.azureBase, "/")
	if base == "" {
		return VisibilityUnknown
	}
	endpoint := base + "/" + url.PathEscape(identity.Organization) +
		"/_apis/projects/" + url.PathEscape(identity.Project) + "?api-version=7.1"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return VisibilityUnknown
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "promptreceipts")
	if token := firstEnv(a.getenv, "AZURE_DEVOPS_EXT_PAT", "AZURE_DEVOPS_PAT"); token != "" {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(":"+token)))
	}
	resp, err := a.httpClient().Do(req)
	if err != nil {
		return VisibilityUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return VisibilityUnknown
	}
	var payload struct {
		Visibility string `json:"visibility"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return VisibilityUnknown
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return VisibilityUnknown
	}
	switch strings.ToLower(strings.TrimSpace(payload.Visibility)) {
	case "public":
		return VisibilityPublic
	case "private":
		return VisibilityPrivate
	default:
		return VisibilityUnknown
	}
}
