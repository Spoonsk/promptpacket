package redaction

import (
	"reflect"
	"strings"
	"testing"
)

func TestRedactExactAndIdempotent(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		want       string
		wantCounts map[Type]int
	}{
		{
			name:       "openai-legacy-key",
			in:         "Use sk-CORPUSfakekey000000000000000000000000 for the call.",
			want:       "Use [REDACTED:api-key] for the call.",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "openai-project-key",
			in:         "sk-proj-CORPUSfake000000000000000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "anthropic-key",
			in:         "key sk-ant-api03-CORPUSfakekey00000000000000000000000000000000",
			want:       "key [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "aws-access-key-id",
			in:         "AWS_ACCESS_KEY_ID=AKIAEXAMPLE000000000",
			want:       "AWS_ACCESS_KEY_ID=[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "github-classic-in-auth-header",
			in:         "Authorization: token ghp_CORPUSfake0000000000000000000000000000",
			want:       "Authorization: token [REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "github-fine-grained",
			in:         "github_pat_CORPUSfake000000000000000000000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "gitlab-pat",
			in:         "glpat-CORPUSfake0000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "slack-token",
			in:         "xoxb-CORPUS-000000000000-FAKESYNTH",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "stripe-key",
			in:         "sk_live_CORPUSfakeFAKE66",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "google-api-key",
			in:         "AIzaCORPUSfake0000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "sendgrid-key",
			in:         "SG.CORPUSfake0000000000.CORPUSfake0000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "npm-token",
			in:         "npm_CORPUSfake00000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "pypi-token",
			in:         "pypi-CORPUSfake00000000000000000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "huggingface-token",
			in:         "hf_CORPUSfake00000000000000000000",
			want:       "[REDACTED:api-key]",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "bearer-header-value-only",
			in:         "Authorization: Bearer CORPUSopaqueToken1234567890abcdef",
			want:       "Authorization: Bearer [REDACTED:bearer-token]",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-prose",
			in:         "Send Bearer CORPUSproseToken1234567890abcdef in the header.",
			want:       "Send Bearer [REDACTED:bearer-token] in the header.",
			wantCounts: map[Type]int{TypeBearerToken: 1},
		},
		{
			name:       "bearer-authentication-prose-untouched",
			in:         "Basic authentication is required; bearer authentication is optional.",
			want:       "Basic authentication is required; bearer authentication is optional.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "jwt-in-bearer-header-outranks-bearer",
			in:         "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJDT1JQVVMtZmFrZSJ9.CORPUSfakeSignature000000000000",
			want:       "Authorization: Bearer [REDACTED:jwt]",
			wantCounts: map[Type]int{TypeJWT: 1},
		},
		{
			name:       "basic-auth-header",
			in:         "Authorization: Basic Y29ycHVzOnNlY3JldA==",
			want:       "Authorization: Basic [REDACTED:basic-auth]",
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "curl-basic-auth-header",
			in:         `curl -H "Authorization: Basic Y29ycHVzOnNlY3JldA==" https://api.example.com/items`,
			want:       `curl -H "Authorization: Basic [REDACTED:basic-auth]" https://api.example.com/items`,
			wantCounts: map[Type]int{TypeBasicAuth: 1},
		},
		{
			name:       "curl-user-flag",
			in:         "curl -u deploy:CORPUSpass99 https://api.example.com/deploy",
			want:       "curl -u [REDACTED:credential] https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "curl-user-flag-equals",
			in:         "curl --user=deploy:CORPUSpass99 https://api.example.com/deploy",
			want:       "curl --user=[REDACTED:credential] https://api.example.com/deploy",
			wantCounts: map[Type]int{TypeCredential: 1},
		},
		{
			name:       "postgres-uri",
			in:         "db is postgres://svc_app:CORPUSpass@db.corp.internal:5432/app?sslmode=require now",
			want:       "db is [REDACTED:connection-string] now",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "postgres-uri-trailing-period",
			in:         "Connect to postgres://localhost:5432/app.",
			want:       "Connect to [REDACTED:connection-string].",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "mysql-uri-in-env",
			in:         "DATABASE_URL=mysql://root:CORPUSpass@db01.internal:3306/orders",
			want:       "DATABASE_URL=[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "mongodb-srv-uri",
			in:         "mongodb+srv://app:CORPUSpass@cluster0.example.net/appdb?retryWrites=true",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "redis-uri",
			in:         "redis://:CORPUSpass@redis.internal:6379/0",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "jdbc-uri",
			in:         "jdbc:postgresql://db.internal:5432/app?user=svc&password=CORPUSpass",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "ado-key-value-connection-string",
			in:         "Server=db01.corp.internal;Database=Orders;User Id=svc_app;Password=CORPUSpass99; timeout=30",
			want:       "[REDACTED:connection-string]",
			wantCounts: map[Type]int{TypeConnectionString: 1},
		},
		{
			name:       "key-value-without-password-not-connection-string",
			in:         "Server=db01;Database=Orders;Timeout=30",
			want:       "Server=db01;Database=Orders;Timeout=30",
			wantCounts: map[Type]int{},
		},
		{
			name:       "credentialed-https-url",
			in:         "clone https://deploy:CORPUSpass@git.example.com/org/repo.git now",
			want:       "clone [REDACTED:credentialed-url] now",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "credentialed-url-with-provider-token-outranks-api-key",
			in:         "https://x-access-token:ghp_CORPUSfake0000000000000000000000000000@github.com/org/repo.git",
			want:       "[REDACTED:credentialed-url]",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "ftp-credentialed-url",
			in:         "ftp://backup:CORPUSpass@files.internal/backups",
			want:       "[REDACTED:credentialed-url]",
			wantCounts: map[Type]int{TypeCredentialedURL: 1},
		},
		{
			name:       "private-key-block",
			in:         "key:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAfake\nCORPUSfakeKeyBody000000\n-----END RSA PRIVATE KEY-----\ndone",
			want:       "key:\n[REDACTED:private-key]\ndone",
			wantCounts: map[Type]int{TypePrivateKey: 1},
		},
		{
			name:       "pgp-private-key-block",
			in:         "-----BEGIN PGP PRIVATE KEY BLOCK-----\nCORPUSfakePgpBody\n-----END PGP PRIVATE KEY BLOCK-----",
			want:       "[REDACTED:private-key]",
			wantCounts: map[Type]int{TypePrivateKey: 1},
		},
		{
			name:       "password-natural-phrase",
			in:         "The password is CORPUS-pass-4821 for the staging login.",
			want:       "The password is [REDACTED:password] for the staging login.",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "password-quoted-env",
			in:         `PASSWORD="CORPUS pass with spaces 7f3a"`,
			want:       `PASSWORD="[REDACTED:password]"`,
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "passphrase-phrase",
			in:         "my passphrase is CORPUSphrase99 for the synthetic key",
			want:       "my passphrase is [REDACTED:password] for the synthetic key",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "json-password-and-host",
			in:         `{"database": {"password": "CORPUSpassJson99", "host": "db.corp.internal"}}`,
			want:       `{"database": {"password": "[REDACTED:password]", "host": "[REDACTED:hostname]"}}`,
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "yaml-config",
			in:         "database:\n  host: db.corp.internal\n  username: svc_app\n  password: CORPUSpassYaml99\n  ssl: true\n",
			want:       "database:\n  host: [REDACTED:hostname]\n  username: [REDACTED:username]\n  password: [REDACTED:password]\n  ssl: true\n",
			wantCounts: map[Type]int{TypeHostname: 1, TypeUsername: 1, TypePassword: 1},
		},
		{
			name:       "bare-env-pwd-is-not-password",
			in:         "PWD=/home/corpus/app\nPASSWORD=CORPUSpassEnv99\n",
			want:       "PWD=/home/corpus/app\nPASSWORD=[REDACTED:password]\n",
			wantCounts: map[Type]int{TypePassword: 1},
		},
		{
			name:       "shell-export-env",
			in:         "export API_KEY=CORPUSenvApiKey12345\nexport GITHUB_TOKEN=ghp_CORPUSfake0000000000000000000000000000\n",
			want:       "export API_KEY=[REDACTED:api-key]\nexport GITHUB_TOKEN=[REDACTED:api-key]\n",
			wantCounts: map[Type]int{TypeAPIKey: 2},
		},
		{
			name:       "aws-secret-access-key-context",
			in:         "AWS_SECRET_ACCESS_KEY=CORPUSfakeAwsSecret0000000000000000000000",
			want:       "AWS_SECRET_ACCESS_KEY=[REDACTED:secret]",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "natural-secret-and-token-phrases",
			in:         "The secret is CORPUSsecretValue12345 and my token is CORPUSphraseValue67890.",
			want:       "The secret is [REDACTED:secret] and my token is [REDACTED:token].",
			wantCounts: map[Type]int{TypeSecret: 1, TypeToken: 1},
		},
		{
			name:       "api-key-phrase-with-opaque-value",
			in:         "The API key is CORPUSphraseApiKey12345 for the synthetic endpoint.",
			want:       "The API key is [REDACTED:api-key] for the synthetic endpoint.",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "query-param-api-key",
			in:         "GET https://api.example.com/v1?api_key=CORPUSqueryKey12345&page=2",
			want:       "GET https://api.example.com/v1?api_key=[REDACTED:api-key]&page=2",
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "x-api-key-header",
			in:         `curl -H "X-API-Key: CORPUSheaderkey1234567890abcdef" https://api.example.com/data`,
			want:       `curl -H "X-API-Key: [REDACTED:api-key]" https://api.example.com/data`,
			wantCounts: map[Type]int{TypeAPIKey: 1},
		},
		{
			name:       "cookie-header",
			in:         "Cookie: session=CORPUSsession1234567890abcdef; theme=dark",
			want:       "Cookie: [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "authorization-raw-token",
			in:         "Authorization: CORPUSrawAuthToken1234567890abcd",
			want:       "Authorization: [REDACTED:token]",
			wantCounts: map[Type]int{TypeToken: 1},
		},
		{
			name:       "username-natural-phrase",
			in:         "The username is svc_deploy_corpus for the synthetic staging box.",
			want:       "The username is [REDACTED:username] for the synthetic staging box.",
			wantCounts: map[Type]int{TypeUsername: 1},
		},
		{
			name:       "username-env-assignments",
			in:         "DEPLOY_USER=corpusdeploy\nSSH_LOGIN=corpusadmin\n",
			want:       "DEPLOY_USER=[REDACTED:username]\nSSH_LOGIN=[REDACTED:username]\n",
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "username-json-camel-and-snake",
			in:         `{"userName": "corpususer", "db_user": "corpusdbuser"}`,
			want:       `{"userName": "[REDACTED:username]", "db_user": "[REDACTED:username]"}`,
			wantCounts: map[Type]int{TypeUsername: 2},
		},
		{
			name:       "internal-hostname-internal-suffix",
			in:         "Connect to db01.corp.internal on port 5432 (synthetic example).",
			want:       "Connect to [REDACTED:hostname] on port 5432 (synthetic example).",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "internal-hostname-local-suffix",
			in:         "the synthetic cache listens at cache.svc.local:11211",
			want:       "the synthetic cache listens at [REDACTED:hostname]:11211",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "host-natural-phrase",
			in:         "The host is db-01.staging for the example deployment.",
			want:       "The host is [REDACTED:hostname] for the example deployment.",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "host-phrase-ordinary-word-untouched",
			in:         "The server is running the synthetic example job.",
			want:       "The server is running the synthetic example job.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "internal-hostname-in-url",
			in:         "Open https://builds.corp.internal/job/42 for the synthetic artifacts.",
			want:       "Open https://[REDACTED:hostname]/job/42 for the synthetic artifacts.",
			wantCounts: map[Type]int{TypeHostname: 1},
		},
		{
			name:       "private-ipv4",
			in:         "Connect to 10.24.8.15 for the synthetic staging database.",
			want:       "Connect to [REDACTED:ip-address] for the synthetic staging database.",
			wantCounts: map[Type]int{TypeIPAddress: 1},
		},
		{
			name:       "public-ip-and-url-untouched",
			in:         "See https://example.com/docs/redaction?page=2 (public DNS 8.8.8.8) for the example docs.",
			want:       "See https://example.com/docs/redaction?page=2 (public DNS 8.8.8.8) for the example docs.",
			wantCounts: map[Type]int{},
		},
		{
			name:       "unquoted-value-with-colon-and-comma-redacted-whole",
			in:         "password: CORPUSpass:part,more\nhost is db01:5432 for the synthetic example",
			want:       "password: [REDACTED:password]\nhost is [REDACTED:hostname] for the synthetic example",
			wantCounts: map[Type]int{TypePassword: 1, TypeHostname: 1},
		},
		{
			name:       "opaque-high-entropy-token",
			in:         "bare value: Xk9Qm2Vr7pT4Lw8Zb3Nc6Hd1 from the synthetic harness",
			want:       "bare value: [REDACTED:secret] from the synthetic harness",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "opaque-high-entropy-16-char-token",
			in:         "bare value: Xk9Qm2Vr7pT4Lw8Z from the synthetic harness",
			want:       "bare value: [REDACTED:secret] from the synthetic harness",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "already-redacted-placeholders-untouched",
			in:         "Example prompt already redacted: [REDACTED:api-key] and [REDACTED:connection-string].",
			want:       "Example prompt already redacted: [REDACTED:api-key] and [REDACTED:connection-string].",
			wantCounts: map[Type]int{},
		},
		{
			// A UUID has enough entropy to be swept up by the entropy tier;
			// the amendment treats over-redacting UUIDs as acceptable loss.
			name:       "uuid-over-redacted-acceptable-loss",
			in:         "Example request id 3f2a9c4e-7b1d-4e8a-9c2f-6a0d1e3b5c7f is public.",
			want:       "Example request id [REDACTED:secret] is public.",
			wantCounts: map[Type]int{TypeSecret: 1},
		},
		{
			name:       "ordinary-prose-untouched",
			in:         "Please refactor the modular authentication pipeline and add synthetic example tests.",
			want:       "Please refactor the modular authentication pipeline and add synthetic example tests.",
			wantCounts: map[Type]int{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.in)
			if err != nil {
				t.Fatalf("Redact(%q) error = %v", tt.in, err)
			}
			if got.Text != tt.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", tt.in, got.Text, tt.want)
			}
			if got.Counts == nil {
				t.Fatalf("Counts is nil, want non-nil map")
			}
			if !reflect.DeepEqual(got.Counts, tt.wantCounts) {
				t.Fatalf("Counts = %v, want %v", got.Counts, tt.wantCounts)
			}

			// Redaction must be idempotent: re-running on redacted output
			// changes nothing and inserts no additional placeholders.
			again, err := Redact(got.Text)
			if err != nil {
				t.Fatalf("Redact(redacted) error = %v", err)
			}
			if again.Text != got.Text {
				t.Fatalf("Redact is not idempotent:\n first: %q\nsecond: %q", got.Text, again.Text)
			}
			if again.Total() != 0 {
				t.Fatalf("second pass inserted %d placeholders (%v), want 0", again.Total(), again.Counts)
			}
		})
	}
}

func TestEmptyInput(t *testing.T) {
	got, err := Redact("")
	if err != nil {
		t.Fatalf("Redact(\"\") error = %v", err)
	}
	if got.Text != "" {
		t.Errorf("Text = %q, want empty", got.Text)
	}
	if got.Counts == nil || len(got.Counts) != 0 {
		t.Errorf("Counts = %v, want non-nil empty map", got.Counts)
	}
	if got.Total() != 0 || got.Summary() != "" {
		t.Errorf("Total=%d Summary=%q, want 0 and empty", got.Total(), got.Summary())
	}
}

func TestResultMetadataNeverContainsValues(t *testing.T) {
	const value = "sk-CORPUSfakekey000000000000000000000000"
	res, err := Redact("key=" + value)
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	if strings.Contains(res.Text, value) {
		t.Fatalf("redacted text still contains the raw value")
	}
	if strings.Contains(res.Summary(), value) || strings.Contains(res.Summary(), "CORPUS") {
		t.Fatalf("Summary leaked value data: %q", res.Summary())
	}
	if got := res.Summary(); got != "api-key=1" {
		t.Errorf("Summary = %q, want %q", got, "api-key=1")
	}
	if types := res.Types(); !reflect.DeepEqual(types, []Type{TypeAPIKey}) {
		t.Errorf("Types = %v, want [api-key]", types)
	}
	if res.Total() != 1 {
		t.Errorf("Total = %d, want 1", res.Total())
	}
}

func TestSummaryDeterministicOrder(t *testing.T) {
	res, err := Redact("PASSWORD=CORPUSpass && api key is CORPUSphraseApiKey12345")
	if err != nil {
		t.Fatalf("Redact error = %v", err)
	}
	if got := res.Summary(); got != "api-key=1, password=1" {
		t.Errorf("Summary = %q, want deterministic sorted %q", got, "api-key=1, password=1")
	}
}

func TestRedactErrorFailsSafeWithoutLeakingPanicValue(t *testing.T) {
	res, err := safeRedact(func(string) Result { panic("SECRET-PANIC-VALUE-CORPUS") }, "raw prompt CORPUS")
	if err == nil {
		t.Fatalf("safeRedact panic error = nil, want error")
	}
	if strings.Contains(err.Error(), "SECRET-PANIC-VALUE-CORPUS") {
		t.Errorf("error leaked panic value: %v", err)
	}
	if strings.Contains(err.Error(), "CORPUS") {
		t.Errorf("error leaked input: %v", err)
	}
	if res.Text != "" || res.Total() != 0 {
		t.Errorf("Result = %+v, want zero Result on error (never raw input)", res)
	}
}

func TestKnownTypeVocabulary(t *testing.T) {
	for _, typ := range knownTypes {
		if !IsKnownType(string(typ)) {
			t.Errorf("IsKnownType(%q) = false, want true", typ)
		}
		if Placeholder(typ) != "[REDACTED:"+string(typ)+"]" {
			t.Errorf("Placeholder(%q) = %q", typ, Placeholder(typ))
		}
	}
	for _, bad := range []string{"", "API-KEY", "generic-credential-uri", "REDACTED"} {
		if IsKnownType(bad) {
			t.Errorf("IsKnownType(%q) = true, want false", bad)
		}
	}
}
