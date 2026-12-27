package setup

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseRemoteIdentity(t *testing.T) {
	const fallbackName = "my-repo"
	root := "work/my-repo"
	cases := []struct {
		name string
		url  string
		want RemoteIdentity
	}{
		{
			name: "github https",
			url:  "https://github.com/acme/widgets",
			want: RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"},
		},
		{
			name: "github https .git trailing slash",
			url:  "https://github.com/acme/widgets.git/",
			want: RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"},
		},
		{
			name: "github scp ssh",
			url:  "git@github.com:acme/widgets.git",
			want: RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"},
		},
		{
			name: "github ssh url with port",
			url:  "ssh://git@github.com:22/acme/widgets.git",
			want: RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"},
		},
		{
			name: "github host case insensitive",
			url:  "https://GitHub.COM/acme/widgets",
			want: RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"},
		},
		{
			name: "ado https new",
			url:  "https://dev.azure.com/contoso/Fabrikam/_git/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{
			name: "ado https with org userinfo and .git",
			url:  "https://contoso@dev.azure.com/contoso/Fabrikam/_git/widgets.git",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{
			name: "ado https escaped project",
			url:  "https://dev.azure.com/contoso/My%20Project/_git/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "My Project", Repository: "widgets", DisplayName: "My Project/widgets"},
		},
		{
			name: "ado scp ssh",
			url:  "git@ssh.dev.azure.com:v3/contoso/Fabrikam/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{
			name: "ado ssh url",
			url:  "ssh://git@ssh.dev.azure.com/v3/contoso/Fabrikam/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{
			name: "ado legacy visualstudio https",
			url:  "https://contoso.visualstudio.com/Fabrikam/_git/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{
			name: "ado legacy visualstudio DefaultCollection",
			url:  "https://contoso.visualstudio.com/DefaultCollection/Fabrikam/_git/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{
			name: "ado legacy visualstudio scp ssh",
			url:  "contoso@vs-ssh.visualstudio.com:v3/contoso/Fabrikam/widgets",
			want: RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"},
		},
		{name: "empty remote", url: "", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "local path", url: "/tmp/bare/origin.git", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "windows local path", url: `C:/Users/test/origin.git`, want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "file url", url: "file:///tmp/origin.git", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "unrecognized host", url: "https://gitlab.com/acme/widgets", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "malformed github missing repo", url: "https://github.com/acme", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "malformed github extra segment", url: "https://github.com/acme/widgets/extra", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "malformed github dot segment", url: "https://github.com/../widgets", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "malformed ado missing _git", url: "https://dev.azure.com/contoso/Fabrikam/widgets", want: RemoteIdentity{DisplayName: fallbackName}},
		{name: "malformed ado ssh missing v3", url: "git@ssh.dev.azure.com:contoso/Fabrikam/widgets", want: RemoteIdentity{DisplayName: fallbackName}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRemoteIdentity(tc.url, root)
			if got != tc.want {
				t.Errorf("parseRemoteIdentity(%q, %q) = %+v, want %+v", tc.url, root, got, tc.want)
			}
		})
	}
}

func testVisibilityAPI(t *testing.T, handler http.HandlerFunc, env map[string]string) visibilityAPI {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return visibilityAPI{
		client:     srv.Client(),
		githubBase: srv.URL,
		azureBase:  srv.URL,
		getenv:     func(key string) string { return env[key] },
	}
}

func TestVisibilityAPIGitHubMapping(t *testing.T) {
	identity := RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"}
	cases := []struct {
		name   string
		status int
		body   string
		want   Visibility
	}{
		{name: "public explicit", status: 200, body: `{"private":false,"visibility":"public"}`, want: VisibilityPublic},
		{name: "private explicit", status: 200, body: `{"private":true,"visibility":"private"}`, want: VisibilityPrivate},
		{name: "internal ambiguous", status: 200, body: `{"private":true,"visibility":"internal"}`, want: VisibilityUnknown},
		{name: "conflicting public with private true", status: 200, body: `{"private":true,"visibility":"public"}`, want: VisibilityUnknown},
		{name: "conflicting private with private false", status: 200, body: `{"private":false,"visibility":"private"}`, want: VisibilityUnknown},
		{name: "private without visibility field", status: 200, body: `{"private":true}`, want: VisibilityPrivate},
		{name: "public without visibility field", status: 200, body: `{"private":false}`, want: VisibilityPublic},
		{name: "missing fields", status: 200, body: `{}`, want: VisibilityUnknown},
		{name: "unknown visibility value", status: 200, body: `{"visibility":"mystery"}`, want: VisibilityUnknown},
		{name: "malformed json", status: 200, body: `{`, want: VisibilityUnknown},
		{name: "non object json", status: 200, body: `[]`, want: VisibilityUnknown},
		{name: "empty body", status: 200, body: ``, want: VisibilityUnknown},
		{name: "not found", status: 404, body: `{"message":"Not Found"}`, want: VisibilityUnknown},
		{name: "forbidden", status: 403, body: `{"message":"Forbidden"}`, want: VisibilityUnknown},
		{name: "server error", status: 500, body: `oops`, want: VisibilityUnknown},
		{name: "redirect", status: 302, body: ``, want: VisibilityUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotAuth, gotAccept, gotUserAgent string
			api := testVisibilityAPI(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotAuth = r.Header.Get("Authorization")
				gotAccept = r.Header.Get("Accept")
				gotUserAgent = r.Header.Get("User-Agent")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}, map[string]string{"GITHUB_TOKEN": "ghp_test_primary"})
			got := api.resolve(context.Background(), identity)
			if got != tc.want {
				t.Errorf("resolve = %q, want %q", got, tc.want)
			}
			if gotPath != "/repos/acme/widgets" {
				t.Errorf("request path = %q, want /repos/acme/widgets", gotPath)
			}
			if gotAuth != "Bearer ghp_test_primary" {
				t.Errorf("Authorization = %q, want Bearer token", gotAuth)
			}
			if gotAccept != "application/vnd.github+json" {
				t.Errorf("Accept = %q", gotAccept)
			}
			if gotUserAgent == "" {
				t.Errorf("User-Agent missing")
			}
		})
	}
}

func TestVisibilityAPIGitHubTokenFallbackAndNoToken(t *testing.T) {
	identity := RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"}
	cases := []struct {
		name     string
		env      map[string]string
		wantAuth string
	}{
		{name: "GITHUB_TOKEN preferred", env: map[string]string{"GITHUB_TOKEN": "primary", "GH_TOKEN": "fallback"}, wantAuth: "Bearer primary"},
		{name: "GH_TOKEN fallback", env: map[string]string{"GH_TOKEN": "fallback"}, wantAuth: "Bearer fallback"},
		{name: "no token", env: map[string]string{}, wantAuth: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth string
			api := testVisibilityAPI(t, func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				_, _ = w.Write([]byte(`{"private":false,"visibility":"public"}`))
			}, tc.env)
			if got := api.resolve(context.Background(), identity); got != VisibilityPublic {
				t.Errorf("resolve = %q, want public", got)
			}
			if gotAuth != tc.wantAuth {
				t.Errorf("Authorization = %q, want %q", gotAuth, tc.wantAuth)
			}
		})
	}
}

func TestVisibilityAPIAzureDevOpsMapping(t *testing.T) {
	identity := RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "Fabrikam", Repository: "widgets", DisplayName: "Fabrikam/widgets"}
	cases := []struct {
		name   string
		status int
		body   string
		want   Visibility
	}{
		{name: "public", status: 200, body: `{"visibility":"public"}`, want: VisibilityPublic},
		{name: "private", status: 200, body: `{"visibility":"private"}`, want: VisibilityPrivate},
		{name: "other visibility", status: 200, body: `{"visibility":"organization"}`, want: VisibilityUnknown},
		{name: "missing visibility", status: 200, body: `{}`, want: VisibilityUnknown},
		{name: "malformed json", status: 200, body: `{`, want: VisibilityUnknown},
		{name: "unauthorized", status: 401, body: ``, want: VisibilityUnknown},
		{name: "forbidden", status: 403, body: ``, want: VisibilityUnknown},
		{name: "not found", status: 404, body: ``, want: VisibilityUnknown},
		{name: "server error", status: 500, body: `oops`, want: VisibilityUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotQuery, gotAuth string
			api := testVisibilityAPI(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.EscapedPath()
				gotQuery = r.URL.RawQuery
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}, map[string]string{"AZURE_DEVOPS_EXT_PAT": "ado-test-pat"})
			got := api.resolve(context.Background(), identity)
			if got != tc.want {
				t.Errorf("resolve = %q, want %q", got, tc.want)
			}
			if gotPath != "/contoso/_apis/projects/Fabrikam" {
				t.Errorf("request path = %q, want /contoso/_apis/projects/Fabrikam", gotPath)
			}
			if gotQuery != "api-version=7.1" {
				t.Errorf("request query = %q, want api-version=7.1", gotQuery)
			}
			wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(":ado-test-pat"))
			if gotAuth != wantAuth {
				t.Errorf("Authorization = %q, want %q", gotAuth, wantAuth)
			}
		})
	}
}

func TestVisibilityAPIAzureTokenFallbackAndEscapedProject(t *testing.T) {
	identity := RemoteIdentity{Forge: "azuredevops", Organization: "contoso", Project: "My Project", Repository: "widgets", DisplayName: "My Project/widgets"}
	cases := []struct {
		name     string
		env      map[string]string
		wantAuth string
	}{
		{name: "EXT_PAT preferred", env: map[string]string{"AZURE_DEVOPS_EXT_PAT": "preferred", "AZURE_DEVOPS_PAT": "fallback"}, wantAuth: "Basic " + base64.StdEncoding.EncodeToString([]byte(":preferred"))},
		{name: "PAT fallback", env: map[string]string{"AZURE_DEVOPS_PAT": "fallback"}, wantAuth: "Basic " + base64.StdEncoding.EncodeToString([]byte(":fallback"))},
		{name: "no token", env: map[string]string{}, wantAuth: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotAuth string
			api := testVisibilityAPI(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.EscapedPath()
				gotAuth = r.Header.Get("Authorization")
				_, _ = w.Write([]byte(`{"visibility":"private"}`))
			}, tc.env)
			if got := api.resolve(context.Background(), identity); got != VisibilityPrivate {
				t.Errorf("resolve = %q, want private", got)
			}
			if gotPath != "/contoso/_apis/projects/My%20Project" {
				t.Errorf("request path = %q, want escaped project", gotPath)
			}
			if gotAuth != tc.wantAuth {
				t.Errorf("Authorization = %q, want %q", gotAuth, tc.wantAuth)
			}
		})
	}
}

func TestVisibilityAPIUnknownAndOffline(t *testing.T) {
	var requests atomic.Int32
	api := testVisibilityAPI(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"visibility":"public"}`))
	}, map[string]string{})

	if got := api.resolve(context.Background(), RemoteIdentity{DisplayName: "fallback"}); got != VisibilityUnknown {
		t.Errorf("no-forge identity = %q, want unknown", got)
	}
	if requests.Load() != 0 {
		t.Errorf("unrecognized identity made %d requests, want 0", requests.Load())
	}

	// Offline (connection refused): server is closed before the request.
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	offline := visibilityAPI{
		client:     &http.Client{Timeout: 250 * time.Millisecond},
		githubBase: closedURL,
		azureBase:  closedURL,
		getenv:     func(string) string { return "" },
	}
	github := RemoteIdentity{Forge: "github", Organization: "acme", Repository: "widgets", DisplayName: "acme/widgets"}
	if got := offline.resolve(context.Background(), github); got != VisibilityUnknown {
		t.Errorf("offline github = %q, want unknown", got)
	}

	// Timeout: short client timeout against a stalled handler.
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(stalled.Close)
	slow := visibilityAPI{
		client:     &http.Client{Timeout: 30 * time.Millisecond},
		githubBase: stalled.URL,
		azureBase:  stalled.URL,
		getenv:     func(string) string { return "" },
	}
	start := time.Now()
	if got := slow.resolve(context.Background(), github); got != VisibilityUnknown {
		t.Errorf("timed-out github = %q, want unknown", got)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timed-out request took %v, want short timeout", elapsed)
	}

	// Cancelled context maps to unknown as well.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := api.resolve(cancelled, github); got != VisibilityUnknown {
		t.Errorf("cancelled context = %q, want unknown", got)
	}
}

func TestVisibilityDefaultAPINoNetworkForFallbackIdentity(t *testing.T) {
	// A local path remote parses to an empty Forge, so the default detector
	// must return unknown without attempting any HTTP request.
	identity := parseRemoteIdentity(`C:/tmp/local/origin.git`, "work/local-repo")
	if identity.Forge != "" {
		t.Fatalf("identity.Forge = %q, want empty", identity.Forge)
	}
	if got := defaultVisibilityAPI().resolve(context.Background(), identity); got != VisibilityUnknown {
		t.Errorf("default resolve = %q, want unknown", got)
	}
}

func TestPublicRepoRiskStatementPlainLanguage(t *testing.T) {
	lower := strings.ToLower(PublicRepoRiskStatement)
	for _, phrase := range []string{
		"public repository",
		"anyone who can read this repository can read the redacted prompts",
		"git notes",
		"reduces the risk",
		"does not eliminate it",
	} {
		if !strings.Contains(lower, phrase) {
			t.Errorf("PublicRepoRiskStatement missing %q: %s", phrase, PublicRepoRiskStatement)
		}
	}
	if strings.ContainsAny(PublicRepoRiskStatement, "\r\n") {
		t.Errorf("PublicRepoRiskStatement should be a single line")
	}
}
